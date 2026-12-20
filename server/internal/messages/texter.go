package messages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"syltech/internal/keyring"
)

const (
	maxBody      = 640
	demoProvider = "Test phone (development)" // made by seed_demo: lands on /dev/phone, nothing leaves the machine
	smsTries     = 5
)

// Actions are the automatic messages and their default wording (apps/sms/services.py ACTIONS).
var Actions = map[string]string{
	"payment_received": "Hi {{name}}, we received KES {{amount}} for {{package}}. You're connected until {{expires}}. Login: {{login}}. Receipt {{receipt}}. {{isp}}",
	"expiry_reminder":  "Hi {{name}}, your {{package}} internet ends {{expires}}. Renew by M-Pesa to stay connected. Questions? Call {{isp_phone}}. {{isp}}",
	"expired":          "Hi {{name}}, your {{package}} internet has ended. Renew by M-Pesa to get back online. {{isp}}",
}

var emailSubject = map[string]string{"payment_received": "Payment received", "expiry_reminder": "Your internet package ends soon",
	"expired": "Your internet package has ended"}

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

var placeholder = regexp.MustCompile(`\{\{\s*([a-z_]+)\s*\}\}`)

// Render fills a message's {{placeholders}} (unknown ones become empty).
func Render(body string, ctx map[string]string) string {
	return strings.TrimSpace(placeholder.ReplaceAllStringFunc(body, func(m string) string {
		return ctx[placeholder.FindStringSubmatch(m)[1]]
	}))
}

// When: "Tue 16 Nov, 9:00 PM" in Nairobi time.
func When(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.In(Nairobi).Format("Mon 02 Jan, 3:04 PM")
}

// Texter sends SMS.
type Texter struct {
	DB    *pgxpool.Pool
	Ring  *keyring.Ring
	Debug bool    // development: the demo provider "sends" to /dev/phone
	Hold  bool    // SYLD_OUTBOX=hold (the test server, a copy of real data): nothing is sent to anyone
	Only  *string // tests: one ISP's messages only
	Site  string

	mu      sync.Mutex
	tries   map[int64]try
	busy    map[int64]bool // broadcasts running
	resumed bool
}

// QueueSMS records a message; the texter sends it. False for a duplicate automatic message.
func QueueSMS(ctx context.Context, db DB, isp, to, body, purpose, action, dedupe string, broadcast *int64) (int64, error) {
	body = cut(body, maxBody)
	var id int64
	err := db.QueryRow(ctx, `INSERT INTO sms_message (isp_id, "to", body, units, purpose, action, dedupe, broadcast_id, status,
			provider_name, provider_message_id, error, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'queued', '', '', '', now())
		ON CONFLICT (isp_id, dedupe) WHERE dedupe <> '' DO NOTHING RETURNING id`,
		isp, to, body, Units(body), purpose, action, cut(dedupe, 80), broadcast).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil // already sent this automatic message
	}
	return id, err
}

type config struct {
	provider               Provider
	providerStatus, sender string
	enabled, alerts        bool
	alertPhone             string
	secrets                map[string]string // encrypted
	needed                 []string
}

func (c *config) ready() bool {
	if !c.enabled || c.providerStatus != "verified" || c.sender == "" {
		return false
	}
	for _, k := range c.needed {
		if c.secrets[k] == "" {
			return false
		}
	}
	return true
}

// CanSend: the ISP's SMS is switched on, its provider verified and its keys and sender name set.
func CanSend(ctx context.Context, db DB, isp string) (bool, error) {
	c, err := loadConfig(ctx, db, isp)
	if err != nil || c == nil {
		return false, err
	}
	return c.ready(), nil
}

func loadConfig(ctx context.Context, db DB, isp string) (*config, error) {
	c := &config{}
	var headers, params, secretFields, success, secrets []byte
	var name *string
	err := db.QueryRow(ctx, `SELECT s.sender_id, s.enabled, s.system_alerts, s.alert_phone, s.secrets,
			p.name, COALESCE(p.status, ''), COALESCE(p.method, ''), COALESCE(p.url, ''), COALESCE(p.body_format, ''),
			COALESCE(p.phone_format, ''), COALESCE(p.success_path, ''), COALESCE(p.message_id_path, ''), COALESCE(p.error_path, ''),
			COALESCE(p.headers, '{}'), COALESCE(p.params, '{}'), COALESCE(p.secret_fields, '[]'), COALESCE(p.success_values, '[]')
		FROM sms_ispsms s LEFT JOIN sms_provider p ON p.id = s.provider_id WHERE s.isp_id = $1`, isp).Scan(
		&c.sender, &c.enabled, &c.alerts, &c.alertPhone, &secrets, &name, &c.providerStatus, &c.provider.Method, &c.provider.URL,
		&c.provider.BodyFormat, &c.provider.PhoneFormat, &c.provider.SuccessPath, &c.provider.MessageIDPath, &c.provider.ErrorPath,
		&headers, &params, &secretFields, &success)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if name != nil {
		c.provider.Name = *name
	}
	_ = json.Unmarshal(secrets, &c.secrets)
	hs := map[string]any{}
	_ = json.Unmarshal(headers, &hs)
	c.provider.Headers = map[string]string{}
	for k, v := range hs {
		c.provider.Headers[k] = pyStr(v)
	}
	_ = json.Unmarshal(params, &c.provider.Params)
	_ = json.Unmarshal(success, &c.provider.SuccessValues)
	var fields []struct {
		Key string `json:"key"`
	}
	_ = json.Unmarshal(secretFields, &fields)
	for _, f := range fields {
		c.needed = append(c.needed, f.Key)
	}
	return c, nil
}

// Deliver sends what's queued (run every few seconds); a provider that can't be reached is tried again with
// backoff (10 s, 30 s, 90 s, 4.5 minutes), then the message is marked failed.
func (t *Texter) Deliver(ctx context.Context) error {
	rows, err := t.DB.Query(ctx, `SELECT id FROM sms_message WHERE status = 'queued' AND broadcast_id IS NULL
		AND created_at > now() - interval '2 days' AND ($1::uuid IS NULL OR isp_id = $1::uuid) ORDER BY id LIMIT 100`, t.Only)
	if err != nil {
		return err
	}
	var ids []int64
	now := time.Now()
	t.mu.Lock()
	if t.tries == nil {
		t.tries = map[int64]try{}
	}
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil && now.After(t.tries[id].next) {
			ids = append(ids, id)
		}
	}
	t.mu.Unlock()
	rows.Close()
	for _, id := range ids {
		out, err := t.deliver(ctx, id)
		if err != nil {
			return err
		}
		t.mu.Lock()
		if out != "retry" {
			delete(t.tries, id)
			t.mu.Unlock()
			continue
		}
		tr := t.tries[id]
		tr.n++
		tr.next = time.Now().Add(10 * time.Second * time.Duration(pow3(tr.n-1)))
		t.tries[id] = tr
		t.mu.Unlock()
		if tr.n >= smsTries {
			t.mu.Lock()
			delete(t.tries, id)
			t.mu.Unlock()
			if _, err := t.DB.Exec(ctx, `UPDATE sms_message SET status = 'failed', error = 'The provider couldn''t be reached. Tried 5 times.'
				WHERE id = $1 AND status = 'queued'`, id); err != nil {
				return err
			}
		}
	}
	return rows.Err()
}

func pow3(n int) int {
	out := 1
	for range n {
		out *= 3
	}
	return out
}

// deliver sends one queued message through its ISP's provider: sent, failed, retry or skipped.
func (t *Texter) deliver(ctx context.Context, id int64) (string, error) {
	var isp, to, body string
	err := t.DB.QueryRow(ctx, `SELECT isp_id::text, "to", body FROM sms_message WHERE id = $1 AND status = 'queued'`, id).Scan(&isp, &to, &body)
	if errors.Is(err, pgx.ErrNoRows) {
		return "skipped", nil
	}
	if err != nil {
		return "", err
	}
	fail := func(msg, provider string) (string, error) {
		_, err := t.DB.Exec(ctx, `UPDATE sms_message SET status = 'failed', error = $2, provider_name = $3 WHERE id = $1`, id, cut(msg, 255), provider)
		return "failed", err
	}
	c, err := loadConfig(ctx, t.DB, isp)
	if err != nil {
		return "", err
	}
	if c == nil || !c.ready() {
		return fail("SMS isn't set up or the provider isn't available.", "")
	}
	p := c.provider
	if t.Hold {
		return fail(Held, p.Name)
	}
	if t.Debug && p.Name == demoProvider {
		_, err := t.DB.Exec(ctx, `UPDATE sms_message SET status = 'sent', provider_name = $2, provider_message_id = $3, sent_at = now()
			WHERE id = $1`, id, p.Name, fmt.Sprintf("SIM-%d", id))
		return "sent", err
	}
	secrets := map[string]string{}
	for k, v := range c.secrets {
		if v == "" {
			continue
		}
		plain, err := t.Ring.Decrypt(ctx, v)
		if err != nil {
			return fail("The provider's credentials can't be read any more; enter them again in Settings → SMS.", p.Name)
		}
		secrets[k] = plain
	}
	req, err := p.Build(secrets, c.sender, to, body)
	if err != nil {
		return fail(err.Error(), p.Name)
	}
	res, err := p.Send(ctx, req)
	var se *sendError
	if errors.As(err, &se) {
		if se.retryable {
			return "retry", nil
		}
		return fail(se.msg, p.Name)
	}
	if err != nil {
		return "", err
	}
	status := "failed"
	var sent *time.Time
	if res.OK {
		now := time.Now()
		status, sent = "sent", &now
	}
	_, err = t.DB.Exec(ctx, `UPDATE sms_message SET status = $2, provider_name = $3, provider_message_id = $4, error = $5, sent_at = $6
		WHERE id = $1`, id, status, p.Name, res.MessageID, res.Error, sent)
	return status, err
}

// Customer is who an automatic message goes to.
type Customer struct {
	ID, ISP, FullName, Username, Phone, Email, Package string
	Expires                                            *time.Time
	ISPName, ISPPhone                                  string
	SMSOn                                              bool
	Prefs                                              []byte
}

func (c Customer) context(amount, receipt string) map[string]string {
	first := strings.SplitN(c.FullName, " ", 2)[0]
	if first == "" {
		first = "there"
	}
	return map[string]string{"name": first, "package": c.Package, "amount": amount, "expires": When(c.Expires),
		"receipt": receipt, "isp": c.ISPName, "isp_phone": c.ISPPhone, "login": c.Username}
}

// CustomerSelect reads a Customer (join on s = subscribers_subscriber); scan with ScanCustomer.
const CustomerSelect = `SELECT s.id::text, s.isp_id::text, s.full_name, s.username, s.phone, s.email, COALESCE(p.name, ''), s.expires_at,
		i.name, i.phone, COALESCE((i.addons->>'sms')::boolean, false), COALESCE(i.notify_prefs, '{}')` + customerFrom

const customerFrom = `
	FROM subscribers_subscriber s JOIN tenancy_isp i ON i.id = s.isp_id LEFT JOIN packages_package p ON p.id = s.package_id `

func ScanCustomer(row pgx.Row) (Customer, error) {
	var c Customer
	err := row.Scan(&c.ID, &c.ISP, &c.FullName, &c.Username, &c.Phone, &c.Email, &c.Package, &c.Expires, &c.ISPName,
		&c.ISPPhone, &c.SMSOn, &c.Prefs)
	return c, err
}

func templateBody(ctx context.Context, db DB, isp, action string) (string, bool, error) {
	var body string
	var enabled bool
	err := db.QueryRow(ctx, `SELECT body, enabled FROM sms_template WHERE isp_id = $1 AND action = $2`, isp, action).Scan(&body, &enabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return Actions[action], true, nil
	}
	return body, enabled, err
}

// SendAction sends an automatic message to a customer: by SMS if the ISP has SMS on, and by email if they have an
// address (and the ISP keeps customer emails on). The wording is the ISP's for both.
func SendAction(ctx context.Context, db DB, c Customer, action, dedupe, amount, receipt string) error {
	body, enabled, err := templateBody(ctx, db, c.ISP, action)
	if err != nil || !enabled {
		return err
	}
	text := Render(body, c.context(amount, receipt))
	if c.Email != "" && Prefs(c.Prefs)["customer_email"] {
		subject := emailSubject[action]
		if subject == "" {
			subject = "Your internet"
		}
		title := emailSubject[action]
		if title == "" {
			title = c.ISPName
		}
		if _, err := QueueEmail(ctx, db, Email{To: c.Email, Subject: subject + " · " + c.ISPName, Title: title, Lines: []string{text},
			Kind: "customer_" + action, ISP: &c.ISP, Dedupe: "c:" + dedupe, Footer: "From " + c.ISPName + ", your internet provider."}); err != nil {
			return err
		}
	}
	if !c.SMSOn || c.Phone == "" {
		return nil
	}
	cfg, err := loadConfig(ctx, db, c.ISP)
	if err != nil || cfg == nil || !cfg.ready() {
		return err
	}
	_, err = QueueSMS(ctx, db, c.ISP, c.Phone, text, "action", action, dedupe, nil)
	return err
}

// AlertISP texts the ISP itself (a critical outage, a broadcast finished) if they keep alerts on. Free.
func AlertISP(ctx context.Context, db DB, isp, text, dedupe string) error {
	cfg, err := loadConfig(ctx, db, isp)
	if err != nil || cfg == nil || !cfg.alerts || !cfg.ready() {
		return err
	}
	to := cfg.alertPhone
	if to == "" {
		err := db.QueryRow(ctx, `SELECT COALESCE(NULLIF(u.phone, ''), i.phone) FROM tenancy_isp i LEFT JOIN accounts_user u ON u.id = i.owner_id
			WHERE i.id = $1`, isp).Scan(&to)
		if err != nil {
			return err
		}
	}
	if to == "" {
		return nil
	}
	_, err = QueueSMS(ctx, db, isp, to, cut(text, 300), "system", "", dedupe, nil)
	return err
}

// ExpiryReminders: home customers whose package ends in 23-25 hours get a reminder, once per period (hourly).
func (t *Texter) ExpiryReminders(ctx context.Context) error {
	return t.each(ctx, CustomerSelect+`WHERE s.kind = 'pppoe' AND NOT s.is_disabled
		AND s.expires_at > now() + interval '23 hours' AND s.expires_at <= now() + interval '25 hours'
		AND ((COALESCE((i.addons->>'sms')::boolean, false) AND s.phone <> '') OR s.email <> '') LIMIT 2000`, "expiry_reminder", "rem")
}

// Expired tells home customers whose package just ended (the expiry sweep passes their ids).
func (t *Texter) Expired(ctx context.Context, ids []string) error {
	rows, err := t.DB.Query(ctx, CustomerSelect+`WHERE s.id = ANY($1::uuid[])
		AND ((COALESCE((i.addons->>'sms')::boolean, false) AND s.phone <> '') OR s.email <> '')`, ids)
	if err != nil {
		return err
	}
	cs, err := collect(rows)
	if err != nil {
		return err
	}
	for _, c := range cs {
		if err := SendAction(ctx, t.DB, c, "expired", fmt.Sprintf("exp:%s:%d", c.ID, c.Expires.Unix()), "", ""); err != nil {
			return err
		}
	}
	return nil
}

func collect(rows pgx.Rows) ([]Customer, error) {
	defer rows.Close()
	var out []Customer
	for rows.Next() {
		c, err := ScanCustomer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (t *Texter) each(ctx context.Context, query, action, prefix string) error {
	rows, err := t.DB.Query(ctx, query)
	if err != nil {
		return err
	}
	cs, err := collect(rows)
	if err != nil {
		return err
	}
	for _, c := range cs {
		if err := SendAction(ctx, t.DB, c, action, fmt.Sprintf("%s:%s:%d", prefix, c.ID, c.Expires.Unix()), "", ""); err != nil {
			return err
		}
	}
	return nil
}

// Broadcasts starts every broadcast waiting to go out (run every few seconds); each runs in its own goroutine.
// The first run also resumes those a restart cut short (one syld sends, so "sending" with nobody on it is orphaned).
func (t *Texter) Broadcasts(ctx context.Context) error {
	t.mu.Lock()
	resume := !t.resumed
	t.resumed = true
	t.mu.Unlock()
	// literal statuses, so the planner uses the small partial index (broadcast_pending_idx)
	rows, err := t.DB.Query(ctx, `SELECT id, status FROM sms_broadcast WHERE status IN ('queued', 'sending') ORDER BY id LIMIT 10`)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		var status string
		if rows.Scan(&id, &status) == nil && (status == "queued" || resume) {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		t.mu.Lock()
		if t.busy == nil {
			t.busy = map[int64]bool{}
		}
		running := t.busy[id]
		t.busy[id] = true
		t.mu.Unlock()
		if running {
			continue
		}
		go func() {
			defer func() { t.mu.Lock(); delete(t.busy, id); t.mu.Unlock() }()
			if err := t.broadcast(ctx, id); err != nil && ctx.Err() == nil {
				slog.Warn("broadcast failed", "broadcast", id, "err", err)
			}
		}()
	}
	return rows.Err()
}

// broadcast sends one message per phone, in pages; progress is saved as it goes. One cut short by a restart is
// picked up again: phones already done are skipped (their dedupe), a message queued but not yet sent is sent.
func (t *Texter) broadcast(ctx context.Context, id int64) error {
	var isp, body, label, ispName, ispPhone string
	var audience []byte
	tag, err := t.DB.Exec(ctx, `UPDATE sms_broadcast SET status = 'sending' WHERE id = $1 AND status IN ('queued', 'sending')`, id)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	if err := t.DB.QueryRow(ctx, `SELECT b.isp_id::text, b.body, b.audience, b.audience_label, i.name, i.phone FROM sms_broadcast b
		JOIN tenancy_isp i ON i.id = b.isp_id WHERE b.id = $1`, id).Scan(&isp, &body, &audience, &label, &ispName, &ispPhone); err != nil {
		return err
	}
	a := ParseAudience(audience)
	seen := map[string]bool{}
	last := "00000000-0000-0000-0000-000000000000"
	for {
		// keyset paging on the primary key: each page is an index range, however far in
		page, err := t.DB.Query(ctx, audienceQuery+` AND s.id > $6::uuid ORDER BY s.id LIMIT 200`,
			isp, a.Kind, a.State, a.RouterID, a.PackageID, last)
		if err != nil {
			return err
		}
		cs, err := collect(page)
		if err != nil {
			return err
		}
		if len(cs) == 0 {
			break
		}
		last = cs[len(cs)-1].ID
		for _, c := range cs {
			if seen[c.Phone] {
				continue
			}
			seen[c.Phone] = true
			bid := id
			mid, err := QueueSMS(ctx, t.DB, isp, c.Phone, Render(body, c.context("", "")), "broadcast", "", fmt.Sprintf("b%d:%s", id, c.Phone), &bid)
			if err != nil {
				return err
			}
			if mid == 0 { // done before a restart, unless it never went out
				err := t.DB.QueryRow(ctx, `SELECT id FROM sms_message WHERE isp_id = $1 AND dedupe = $2 AND status = 'queued'`,
					isp, fmt.Sprintf("b%d:%s", id, c.Phone)).Scan(&mid)
				if errors.Is(err, pgx.ErrNoRows) {
					continue
				}
				if err != nil {
					return err
				}
			}
			out, err := t.deliver(ctx, mid)
			if err == nil && out == "retry" { // one more go, then count it as failed
				out, err = t.deliver(ctx, mid)
				if err == nil && out == "retry" {
					_, err = t.DB.Exec(ctx, `UPDATE sms_message SET status = 'failed', error = 'The provider couldn''t be reached.' WHERE id = $1`, mid)
					out = "failed"
				}
			}
			if err != nil {
				return err
			}
			if _, err := t.DB.Exec(ctx, `UPDATE sms_broadcast SET sent = sent + CASE WHEN $2 THEN 1 ELSE 0 END,
				failed = failed + CASE WHEN $2 THEN 0 ELSE 1 END WHERE id = $1`, id, out == "sent"); err != nil {
				return err
			}
		}
	}
	var sent, failed int
	if err := t.DB.QueryRow(ctx, `UPDATE sms_broadcast SET status = 'done', finished_at = now() WHERE id = $1 RETURNING sent, failed`, id).
		Scan(&sent, &failed); err != nil {
		return err
	}
	summary := fmt.Sprintf("%d sent", sent)
	severity := "info"
	if failed > 0 {
		summary += fmt.Sprintf(", %d failed", failed)
		severity = "low"
	}
	short := []rune(body)
	if len(short) > 60 {
		short = short[:60]
	}
	if err := Notify(ctx, t.DB, t.Site, Notification{ISP: isp, Kind: "broadcast_done", Severity: severity,
		Link: "/analytics/customers?tab=broadcasts", Title: "Broadcast sent", Body: summary + ". \"" + string(short) + "…\""}); err != nil {
		return err
	}
	if label == "" {
		label = "customers"
	}
	return AlertISP(ctx, t.DB, isp, "Syltech: your broadcast to "+label+" is done: "+summary+".", fmt.Sprintf("bdone:%d", id))
}

// AudienceFilter is who a broadcast reaches (apps/sms/services.py audience_qs).
type AudienceFilter struct{ Kind, State, RouterID, PackageID string }

// ParseAudience reads the saved filters; anything unexpected is ignored.
func ParseAudience(raw []byte) AudienceFilter {
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	str := func(k string) string { s, _ := m[k].(string); return s }
	id := func(k string) string { // a router or package id, or nothing: never anything else
		if s := str(k); uuidRe.MatchString(s) {
			return s
		}
		return ""
	}
	a := AudienceFilter{Kind: str("kind"), State: str("state"), RouterID: id("router_id"), PackageID: id("package_id")}
	if a.State == "" {
		a.State = "active"
	}
	return a
}

// audienceQuery: customers with a phone, on a package that allows broadcasts, matching the filters. One fixed
// statement; every filter is a parameter ($1 ISP, $2 kind, $3 state, $4 router, $5 package; ” = any).
const audienceQuery = CustomerSelect + audienceWhere

const audienceWhere = `WHERE s.isp_id = $1 AND NOT s.is_disabled AND p.allow_broadcasts AND s.phone <> ''
	AND ($2::text NOT IN ('pppoe', 'hotspot') OR s.kind = $2::text)
	AND CASE $3::text
		WHEN 'active' THEN s.expires_at > now()
		WHEN 'expiring' THEN s.expires_at > now() AND s.expires_at <= now() + interval '3 days'
		WHEN 'expired' THEN s.expires_at <= now() AND s.expires_at > now() - interval '30 days'
		ELSE true END
	AND ($4::text = '' OR s.router_id = NULLIF($4::text, '')::uuid OR (s.kind = 'hotspot' AND s.router_id IS NULL))
	AND ($5::text = '' OR s.package_id = NULLIF($5::text, '')::uuid)`

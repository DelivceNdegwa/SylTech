package messages

// apps/sms/tests.py and apps/mail/tests.py.

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"syltech/internal/fernet"
	"syltech/internal/keyring"
)

func celcom() Provider {
	return Provider{Name: "Celcom test", Method: "POST", URL: "https://isms.celcomafrica.com/api/services/sendsms/", BodyFormat: "json",
		Headers: map[string]string{},
		Params: map[string]any{"apikey": "{{secret.api_key}}", "partnerID": "{{secret.partner_id}}", "message": "{{message}}",
			"shortcode": "{{sender}}", "mobile": "{{to}}"},
		PhoneFormat: "254", SuccessPath: "responses.0.respose-code", SuccessValues: []any{"200"},
		MessageIDPath: "responses.0.messageid", ErrorPath: "responses.0.response-description"}
}

var celcomOK = `{"responses": [{"respose-code": 200, "response-description": "Success", "messageid": 8290842}]}`

func TestUnits(t *testing.T) {
	for text, want := range map[string]int{strings.Repeat("a", 160): 1, strings.Repeat("a", 161): 2, strings.Repeat("€", 80): 1,
		strings.Repeat("€", 81): 2, "Habari 😀": 1, strings.Repeat("😀", 40): 2} {
		if got := Units(text); got != want {
			t.Errorf("%q: %d, want %d", text[:min(len(text), 12)], got, want)
		}
	}
}

func TestPhoneFormats(t *testing.T) {
	for f, want := range map[string]string{"254": "254712345678", "+254": "+254712345678", "0": "0712345678"} {
		if got := PhoneFor(f, "254712345678"); got != want {
			t.Errorf("%s: %s", f, got)
		}
	}
	if PhoneFor("254", "0712345678") != "254712345678" {
		t.Error("a leading 0 becomes 254")
	}
}

func TestValuesCannotBreakOutOfTheirField(t *testing.T) {
	nasty := `hi", "apikey": "stolen`
	req, err := celcom().Build(map[string]string{"api_key": "K", "partner_id": "P"}, "SYL", "0712345678", nasty)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	raw, _ := io.ReadAll(req.Body)
	_ = json.Unmarshal(raw, &body)
	if body["message"] != nasty || body["apikey"] != "K" || body["mobile"] != "254712345678" {
		t.Fatalf("%s", raw)
	}
	form := celcom()
	form.BodyFormat = "form"
	req, _ = form.Build(map[string]string{"api_key": "K", "partner_id": "P"}, "SYL", "0712345678", "a&apikey=x")
	raw, _ = io.ReadAll(req.Body)
	if !strings.Contains(string(raw), "apikey=K") || !strings.Contains(string(raw), "a%26apikey%3Dx") {
		t.Fatalf("%s", raw)
	}
	h := Provider{Method: "POST", URL: "https://a.example.com", Headers: map[string]string{"X-Key": "{{secret.k}}"},
		Params: map[string]any{"to": "{{to}}", "message": "{{message}}"}}
	if _, err := h.Build(map[string]string{"k": "a\r\nInjected: 1"}, "", "0712345678", "x"); err == nil {
		t.Fatal("a header can't take a line break")
	}
}

func TestPrivateAddressesAreBlockedWhenSending(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, celcomOK) }))
	defer srv.Close()
	p := celcom()
	p.URL = srv.URL // https://127.0.0.1:port
	req, _ := p.Build(map[string]string{"api_key": "K", "partner_id": "P"}, "S", "0712345678", "x")
	_, err := p.Send(context.Background(), req)
	if se, ok := err.(*sendError); !ok || se.retryable || !strings.Contains(se.msg, "public internet") {
		t.Fatalf("%v", err)
	}
	for _, a := range []string{"10.0.0.5", "169.254.169.254", "100.64.1.1", "192.168.1.1", "::1", "fc00::1"} {
		if public(mustAddr(a)) {
			t.Errorf("%s must not be reachable", a)
		}
	}
	if !public(mustAddr("196.201.214.10")) {
		t.Error("a public address is fine")
	}
}

// answering points the provider client at a test server for one test.
func answering(t *testing.T, status int, body string, seen *[]string) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if seen != nil {
			b, _ := io.ReadAll(r.Body)
			*seen = append(*seen, string(b))
		}
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	old := Client
	c := srv.Client()
	inner := c.Transport.(*http.Transport)
	inner.TLSClientConfig.ServerName = "example.com" // the test certificate's name
	inner.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	Client = c
	t.Cleanup(func() { Client = old; srv.Close() })
}

func TestSendReadsSuccessAndMessageID(t *testing.T) {
	p := celcom()
	answering(t, 200, celcomOK, nil)
	req, _ := p.Build(map[string]string{"api_key": "K", "partner_id": "P"}, "S", "0712345678", "x")
	ok, err := p.Send(context.Background(), req)
	if err != nil || !ok.OK || ok.MessageID != "8290842" {
		t.Fatal(ok, err)
	}
	answering(t, 200, `{"responses": [{"respose-code": 1006, "response-description": "Invalid credentials"}]}`, nil)
	req, _ = p.Build(map[string]string{"api_key": "K", "partner_id": "P"}, "S", "0712345678", "x")
	bad, _ := p.Send(context.Background(), req)
	if bad.OK || bad.Error != "Invalid credentials" {
		t.Fatal(bad)
	}
}

func TestRenderAndWhen(t *testing.T) {
	at := time.Date(2026, 11, 16, 18, 0, 0, 0, time.UTC)
	if When(&at) != "Mon 16 Nov, 9:00 PM" || Render("Hi {{name}}, {{nope}}!", map[string]string{"name": "Jane"}) != "Hi Jane, !" {
		t.Fatal(When(&at))
	}
}

// ---- with the database ----------------------------------------------------------------------------------

type world struct {
	db       *pgxpool.Pool
	isp      string
	keys     fernet.Keys
	ring     *keyring.Ring
	cleanups []string
}

func setup(t *testing.T) *world {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	keys, _ := fernet.Parse("cw_0x689RpI-jtRR7oE8h_eQsKImvJapLeSbXpwF4e4=")
	w := &world{db: db, keys: keys, ring: &keyring.Ring{DB: db, Master: keys}}
	if err := db.QueryRow(ctx, `INSERT INTO tenancy_isp SELECT (jsonb_populate_record(NULL::tenancy_isp, to_jsonb(i) ||
			jsonb_build_object('id', gen_random_uuid(), 'slug', 'go-msg-' || substr(md5(random()::text), 1, 10), 'name', 'NeraBand',
				'phone', '254700000001', 'addons', '{"sms": true}'::jsonb, 'notify_prefs', '{}'::jsonb))).*
		FROM (SELECT * FROM tenancy_isp LIMIT 1) i RETURNING id::text`).Scan(&w.isp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, q := range []string{`DELETE FROM sms_message WHERE isp_id = $1`, `DELETE FROM sms_broadcast WHERE isp_id = $1`,
			`DELETE FROM sms_ispsms WHERE isp_id = $1`, `DELETE FROM mail_email WHERE isp_id = $1`,
			`DELETE FROM notifications_notification WHERE isp_id = $1`, `DELETE FROM subscribers_subscriber WHERE isp_id = $1`,
			`DELETE FROM packages_package WHERE isp_id = $1`, `DELETE FROM packages_bandwidth WHERE isp_id = $1`,
			`DELETE FROM tenancy_membership WHERE isp_id = $1`, `DELETE FROM security_datakey WHERE isp_id = $1`,
			`DELETE FROM tenancy_isp WHERE id = $1`} {
			if _, err := db.Exec(ctx, q, w.isp); err != nil {
				t.Error(q, err)
			}
		}
		for _, q := range w.cleanups {
			if _, err := db.Exec(ctx, q); err != nil {
				t.Error(q, err)
			}
		}
		db.Close()
	})
	return w
}

// ready gives the ISP a verified Celcom-style provider with its keys (encrypted with the master key, as old rows are).
func (w *world) ready(t *testing.T, srvURL string) {
	t.Helper()
	ctx := context.Background()
	var provider string
	p := celcom()
	params, _ := json.Marshal(p.Params)
	if err := w.db.QueryRow(ctx, `INSERT INTO sms_provider (id, name, website, status, method, url, body_format, headers, params,
			secret_fields, sender_label, phone_format, success_path, success_values, message_id_path, error_path, notes, builtin, version,
			last_test_message, created_at, updated_at)
		VALUES (gen_random_uuid(), 'Go test ' || substr(md5(random()::text), 1, 8), '', 'verified', 'POST', $1, 'json', '{}', $2,
			'[{"key": "api_key", "label": "API key"}, {"key": "partner_id", "label": "Partner ID"}]', 'Sender ID', '254',
			'responses.0.respose-code', '["200"]', 'responses.0.messageid', 'responses.0.response-description', '', false, 1, '', now(), now())
		RETURNING id::text`, srvURL, params).Scan(&provider); err != nil {
		t.Fatal(err)
	}
	w.cleanups = append([]string{`DELETE FROM sms_provider WHERE id = '` + provider + `'`}, w.cleanups...)
	k1, _ := w.keys.Encrypt("SECRETKEY123")
	k2, _ := w.keys.Encrypt("P1")
	secrets, _ := json.Marshal(map[string]string{"api_key": k1, "partner_id": k2})
	if _, err := w.db.Exec(ctx, `INSERT INTO sms_ispsms (isp_id, provider_id, secrets, sender_id, enabled, system_alerts, alert_phone,
		last_test_message, updated_at) VALUES ($1, $2, $3, 'SYLTECH', true, true, '', '', now())`, w.isp, provider, secrets); err != nil {
		t.Fatal(err)
	}
}

func TestDeliverAndDedupe(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	var seen []string
	answering(t, 200, celcomOK, &seen)
	w.ready(t, "https://isms.celcomafrica.com/api/services/sendsms/")
	id, err := QueueSMS(ctx, w.db, w.isp, "254712345678", "Hello", "action", "", "pay:1", nil)
	if err != nil || id == 0 {
		t.Fatal(id, err)
	}
	if again, _ := QueueSMS(ctx, w.db, w.isp, "254712345678", "Hello", "action", "", "pay:1", nil); again != 0 {
		t.Fatal("the same automatic message goes once")
	}
	tx := &Texter{DB: w.db, Ring: w.ring, Only: &w.isp}
	if err := tx.Deliver(ctx); err != nil {
		t.Fatal(err)
	}
	var status, mid string
	_ = w.db.QueryRow(ctx, `SELECT status, provider_message_id FROM sms_message WHERE id = $1`, id).Scan(&status, &mid)
	if status != "sent" || mid != "8290842" || len(seen) != 1 || !strings.Contains(seen[0], `"apikey":"SECRETKEY123"`) {
		t.Fatal(status, mid, seen)
	}
	// a holding server (the test server) sends nothing, whatever is set up
	held, _ := QueueSMS(ctx, w.db, w.isp, "254712345678", "Hello", "action", "", "pay:2", nil)
	hold := &Texter{DB: w.db, Ring: w.ring, Hold: true, Only: &w.isp}
	if err := hold.Deliver(ctx); err != nil {
		t.Fatal(err)
	}
	var note string
	_ = w.db.QueryRow(ctx, `SELECT status, error FROM sms_message WHERE id = $1`, held).Scan(&status, &note)
	if status != "failed" || note != Held || len(seen) != 1 {
		t.Fatal(status, note, len(seen))
	}
}

func TestBroadcastRunsAndReports(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	answering(t, 200, celcomOK, nil)
	w.ready(t, "https://isms.celcomafrica.com/api/services/sendsms/")
	var bw, on, off string
	_ = w.db.QueryRow(ctx, `INSERT INTO packages_bandwidth SELECT (jsonb_populate_record(NULL::packages_bandwidth, to_jsonb(b) ||
		jsonb_build_object('id', gen_random_uuid(), 'isp_id', $1::uuid, 'name', '5'))).* FROM (SELECT * FROM packages_bandwidth LIMIT 1) b
		RETURNING id::text`, w.isp).Scan(&bw)
	mk := func(name string, allow bool) (id string) {
		_ = w.db.QueryRow(ctx, `INSERT INTO packages_package SELECT (jsonb_populate_record(NULL::packages_package, to_jsonb(p) ||
			jsonb_build_object('id', gen_random_uuid(), 'isp_id', $1::uuid, 'bandwidth_id', $2::uuid, 'kind', 'hotspot', 'name', $3::text,
				'allow_broadcasts', $4::boolean))).* FROM (SELECT * FROM packages_package LIMIT 1) p RETURNING id::text`, w.isp, bw, name, allow).Scan(&id)
		return id
	}
	on, off = mk("Day", true), mk("VIP", false)
	sub := func(mac, phone, pkg string) {
		if _, err := w.db.Exec(ctx, `INSERT INTO subscribers_subscriber SELECT (jsonb_populate_record(NULL::subscribers_subscriber, to_jsonb(s) ||
			jsonb_build_object('id', gen_random_uuid(), 'isp_id', $1::uuid, 'kind', 'hotspot', 'username', '', 'mac_address', $2::text,
				'phone', $3::text, 'package_id', $4::uuid, 'expires_at', now() + interval '1 day', 'is_disabled', false, 'router_id', NULL,
				'full_name', 'Jane Wanjiku', 'email', '', 'notes', ''))).* FROM (SELECT * FROM subscribers_subscriber LIMIT 1) s`,
			w.isp, mac, phone, pkg); err != nil {
			t.Fatal(err)
		}
	}
	for i, ph := range []string{"254712000000", "254712000001", "254712000002"} {
		sub("02:00:00:00:01:0"+string(rune('0'+i)), ph, on)
	}
	sub("02:00:00:00:02:01", "254712999999", off) // broadcasts off on this package
	sub("02:00:00:00:02:02", "", on)              // no phone
	var b int64
	if err := w.db.QueryRow(ctx, `INSERT INTO sms_broadcast (isp_id, body, audience, audience_label, status, total, sent, failed, error, created_at)
		VALUES ($1, 'Hi {{name}}, offer!', '{}', '', 'queued', 3, 0, 0, '', now()) RETURNING id`, w.isp).Scan(&b); err != nil {
		t.Fatal(err)
	}
	tx := &Texter{DB: w.db, Ring: w.ring, Site: "https://syl.example"}
	if err := tx.broadcast(ctx, b); err != nil {
		t.Fatal(err)
	}
	var status string
	var sent, failed, notes int
	var body string
	_ = w.db.QueryRow(ctx, `SELECT status, sent, failed FROM sms_broadcast WHERE id = $1`, b).Scan(&status, &sent, &failed)
	_ = w.db.QueryRow(ctx, `SELECT count(*) FROM notifications_notification WHERE isp_id = $1 AND kind = 'broadcast_done'`, w.isp).Scan(&notes)
	_ = w.db.QueryRow(ctx, `SELECT body FROM sms_message WHERE broadcast_id = $1 LIMIT 1`, b).Scan(&body)
	if status != "done" || sent != 3 || failed != 0 || notes != 1 || body != "Hi Jane, offer!" {
		t.Fatal(status, sent, failed, notes, body)
	}
}

func TestAlertsAreEmailedToTheRolesTheyConcernOnce(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	member := func(email, role string) {
		var uid string
		if err := w.db.QueryRow(ctx, `INSERT INTO accounts_user SELECT (jsonb_populate_record(NULL::accounts_user, to_jsonb(u) ||
			jsonb_build_object('id', gen_random_uuid(), 'email', $1::text, 'full_name', 'Wanjiru Kamau', 'is_active', true, 'phone', ''))).*
			FROM (SELECT * FROM accounts_user LIMIT 1) u RETURNING id::text`, email).Scan(&uid); err != nil {
			t.Fatal(err)
		}
		w.cleanups = append(w.cleanups, `DELETE FROM accounts_user WHERE id = '`+uid+`'`)
		if _, err := w.db.Exec(ctx, `INSERT INTO tenancy_membership (id, created_at, updated_at, role, is_active, isp_id, user_id)
			VALUES ((SELECT COALESCE(max(id), 0) + 1 FROM tenancy_membership), now(), now(), $3, true, $1, $2)`, w.isp, uid, role); err != nil {
			t.Fatal(err)
		}
	}
	member("tech-"+w.isp[:8]+"@example.com", "technician")
	member("money-"+w.isp[:8]+"@example.com", "finance")
	down := Notification{ISP: w.isp, Kind: "router_down", Severity: "critical", Title: "Kasarani is down", Body: "Down 30 minutes.", Link: "/routers/x"}
	if err := Notify(ctx, w.db, "https://syl.example", down); err != nil {
		t.Fatal(err)
	}
	var to, text string
	if err := w.db.QueryRow(ctx, `SELECT "to", text FROM mail_email WHERE isp_id = $1`, w.isp).Scan(&to, &text); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(to, "tech-") || !strings.Contains(text, "Hi Wanjiru,") || !strings.Contains(text, "https://syl.example/routers/x") {
		t.Fatal(to, text)
	}
	// a small blip isn't emailed; neither is an alert the ISP switched off
	_ = Notify(ctx, w.db, "", Notification{ISP: w.isp, Kind: "router_down", Severity: "low", Title: "blip"})
	_, _ = w.db.Exec(ctx, `UPDATE tenancy_isp SET notify_prefs = '{"invoice_due": false}' WHERE id = $1`, w.isp)
	_ = Notify(ctx, w.db, "", Notification{ISP: w.isp, Kind: "invoice_due", Title: "Invoice"})
	var emails, bell int
	_ = w.db.QueryRow(ctx, `SELECT (SELECT count(*) FROM mail_email WHERE isp_id = $1), (SELECT count(*) FROM notifications_notification
		WHERE isp_id = $1)`, w.isp).Scan(&emails, &bell)
	if emails != 1 || bell != 3 {
		t.Fatal("emails", emails, "bell", bell)
	}
}

// fakeSMTP accepts one message and hands it over.
func fakeSMTP(t *testing.T) (port int, got chan string) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	got = make(chan string, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		say := func(s string) { io.WriteString(c, s+"\r\n") }
		say("220 fake")
		var data strings.Builder
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			switch cmd := strings.ToUpper(strings.TrimSpace(line)); {
			case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
				say("250 fake")
			case cmd == "DATA":
				say("354 go")
				for {
					l, _ := r.ReadString('\n')
					if l == ".\r\n" {
						break
					}
					data.WriteString(l)
				}
				say("250 queued")
				got <- data.String()
			case cmd == "QUIT":
				say("221 bye")
				return
			default:
				say("250 ok")
			}
		}
	}()
	t.Cleanup(func() { l.Close() })
	return l.Addr().(*net.TCPAddr).Port, got
}

func TestTheMailerSendsQueuedEmail(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	isp := w.isp
	ok, err := QueueEmail(ctx, w.db, Email{To: "Jane@Example.com", Subject: "Malipo yamepokelewa ✓", Title: "Payment received",
		Lines: []string{"We received KES 60."}, Kind: "customer_payment_received", ISP: &isp, Dedupe: "c:pay:1",
		Button: &[2]string{"Open", "https://syl.example/account"}})
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if again, _ := QueueEmail(ctx, w.db, Email{To: "jane@example.com", Subject: "x", Kind: "x", ISP: &isp, Dedupe: "c:pay:1"}); again {
		t.Fatal("once per person and event")
	}
	port, got := fakeSMTP(t)
	m := &Mailer{DB: w.db, Only: &isp, SMTP: SMTP{Host: "127.0.0.1", Port: port, From: "Syltech <no-reply@syltech.co.ke>"}}
	if err := m.Deliver(ctx); err != nil {
		t.Fatal(err)
	}
	msg := <-got
	if !strings.Contains(msg, "To: jane@example.com") || !strings.Contains(msg, "Subject: =?utf-8?q?") ||
		!strings.Contains(msg, "multipart/alternative") || !strings.Contains(msg, "We received KES 60.") {
		t.Fatal(msg)
	}
	var status string
	_ = w.db.QueryRow(ctx, `SELECT status FROM mail_email WHERE isp_id = $1`, isp).Scan(&status)
	if status != "sent" {
		t.Fatal(status)
	}
}

func mustAddr(s string) netip.Addr { return netip.MustParseAddr(s) }

package api

// The activity log (apps/audit/api.py, activity.py): audit records as plain sentences, grouped into categories,
// for an ISP (owners and admins) and for the whole platform (super admins). Pages are numbered with a capped count:
// counting stops at 10,000 rows ("10,000+"), so a log of millions answers as fast as a small one.

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"syltech/internal/messages"
)

const (
	countCap    = 10_000
	engineering = "Syltech engineering"
)

type category struct{ key, label string }

var categories = []category{{"sign_in", "Sign-ins"}, {"team", "Team"}, {"network", "Routers"}, {"packages", "Packages"},
	{"customers", "Customers"}, {"payments", "Payments"}, {"messages", "SMS and alerts"}, {"settings", "Settings"},
	{"billing", "Billing"}, {"security", "Security"}, {"platform", "Platform"}, {"support", "Support"}}

// actions: what each recorded action means in words. One missing still shows, as its raw name.
var actions = map[string][2]string{
	"auth.login": {"sign_in", "signed in"}, "auth.platform_login": {"sign_in", "signed in to the platform console"},
	"auth.invite_accepted": {"team", "accepted their invitation and joined"}, "auth.password_reset_requested": {"sign_in", "asked for a password reset link"},
	"auth.password_reset": {"sign_in", "reset their password"}, "auth.profile_updated": {"settings", "updated their profile"},
	"isp.registered": {"platform", "signed up the business"}, "isp.profile_updated": {"settings", "updated the business details"},
	"isp.notify_prefs": {"settings", "changed who gets notified"}, "isp.charges_accepted": {"billing", "switched on a paid add-on"},
	"isp.export": {"settings", "downloaded a report"}, "isp.staff_invited": {"team", "invited"},
	"isp.staff_changed": {"team", "changed the role or access of"}, "isp.owner_reinvited": {"platform", "sent a new invitation to the owner of"},
	"isp.marked_paid": {"billing", "marked as paid (trial no longer applies)"}, "isp.trial_changed": {"billing", "changed the free trial of"},
	"isp.trial_ended": {"billing", "free trial ended, locked until paid:"}, "isp.setup_handed_over": {"platform", "left the remaining setup steps to"},
	"isp.status_changed": {"platform", "changed the account status of"}, "isp.tier_changed": {"platform", "changed the plan of"},
	"router.created": {"network", "added the router"}, "router.deleted": {"network", "deleted the router"},
	"router.enabled": {"network", "switched on or off the router"}, "router.credentials_rotated": {"security", "renewed the sign-in Syltech uses on"},
	"router.hotspot_setup": {"network", "asked Syltech to set up the hotspot on"}, "router.pppoe_setup": {"network", "asked Syltech to set up PPPoE on"},
	"router.session_cut": {"network", "disconnected a live session on"}, "subscriber.device_linked": {"customers", "linked a phone to"},
	"subscriber.device_moved": {"customers", "moved a phone away from"}, "router.wifi_changed": {"network", "changed the Wi-Fi name of"},
	"router.setup_downloaded": {"network", "downloaded the setup (the router ran the one-paste script) for"},
	"bandwidth.created":       {"packages", "created the speed"}, "bandwidth.updated": {"packages", "changed the speed"},
	"bandwidth.deleted": {"packages", "deleted the speed"}, "package.created": {"packages", "created the package"},
	"package.updated": {"packages", "changed the package"}, "package.deleted": {"packages", "deleted the package"},
	"package.activated": {"packages", "switched on or off the package"}, "subscriber.created": {"customers", "added the customer"},
	"subscriber.deleted": {"customers", "deleted the customer"}, "subscriber.disabled": {"customers", "blocked or unblocked"},
	"subscriber.located": {"customers", "pinned the location of"}, "subscriber.package_assigned": {"customers", "changed the package of"},
	"subscriber.expiry_changed": {"customers", "changed when the service ends for"}, "subscriber.password_viewed": {"security", "viewed the PPPoE password of"},
	"subscriber.password_reset": {"security", "reset the PPPoE password of"}, "vouchers.batch_created": {"payments", "printed vouchers"},
	"vouchers.batch_voided": {"payments", "cancelled a voucher batch"}, "vouchers.exported": {"payments", "downloaded voucher codes"},
	"payments.gateway_selected": {"payments", "chose the payment gateway"}, "payments.paybill_assigned": {"payments", "matched a paybill payment to"},
	"mpesa.settings_saved": {"payments", "saved the M-Pesa settings"}, "mpesa.connection_tested": {"payments", "tested the M-Pesa connection"},
	"kopokopo.settings_saved": {"payments", "saved the Kopo Kopo settings"}, "sms.settings_saved": {"messages", "saved the SMS settings"},
	"sms.broadcast": {"messages", "sent a broadcast"}, "sms.provider_saved": {"platform", "saved the SMS provider"},
	"sms.provider_tested": {"platform", "tested the SMS provider"}, "sms.provider_verified": {"platform", "verified the SMS provider"},
	"sms.provider_failed": {"platform", "marked as failing the SMS provider"}, "sms.pricing_updated": {"billing", "changed the SMS price"},
	"invoice.payment_recorded": {"billing", "recorded a payment on"}, "invoice.payment_reversed": {"billing", "reversed a payment on"},
	"invoice.status_changed": {"billing", "changed the status of"}, "tariff.updated": {"billing", "changed the tariff"},
	"tier.created": {"billing", "created the plan"}, "tier.updated": {"billing", "changed the plan"},
	"platform.router_setup_changed": {"platform", "changed a router setup template"}, "platform.addon_pricing": {"billing", "changed add-on prices"},
	"platform.staff_invited": {"team", "invited to the Syltech team"}, "platform.staff_changed": {"team", "changed the role or access of"},
	"platform.staff_link": {"team", "sent a new sign-in link to"}, "security.key_rotated": {"security", "rotated the encryption key for"},
	"security.payment_mode_changed": {"security", "switched payment test mode"}, "security.rotation_schedule_changed": {"security", "changed the key rotation schedule"},
	"content.directory_changed": {"platform", "changed the ISP directory"}, "content.legal_saved": {"platform", "edited"},
	"content.faq_saved": {"platform", "edited the FAQ"}, "content.post_saved": {"platform", "edited the post"},
	"support.platform_ticket_opened": {"support", "asked Syltech for help:"}, "support.platform_ticket_changed": {"support", "updated the support request"},
}

func categoryOf(action string) string {
	if a, ok := actions[action]; ok {
		return a[0]
	}
	return "settings"
}

func actionsIn(cat string) []string {
	var out []string
	for a, v := range actions {
		if v[0] == cat {
			out = append(out, a)
		}
	}
	return out
}

// ---- payloads, in the order they were saved (jsonb's order, as Django read them) -------------------------------

type kv struct {
	k string
	v any
}

type object []kv // a JSON object with its order kept

func (o object) get(k string) (any, bool) {
	for _, e := range o {
		if e.k == k {
			return e.v, true
		}
	}
	return nil, false
}

func parseOrdered(raw []byte) any {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	v, err := readValue(d)
	if err != nil {
		return nil
	}
	return v
}

func readValue(d *json.Decoder) (any, error) {
	tok, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		if t == '{' {
			var o object
			for d.More() {
				kt, err := d.Token()
				if err != nil {
					return nil, err
				}
				v, err := readValue(d)
				if err != nil {
					return nil, err
				}
				o = append(o, kv{kt.(string), v})
			}
			_, err := d.Token()
			return o, err
		}
		var list []any
		for d.More() {
			v, err := readValue(d)
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
		_, err := d.Token()
		return list, err
	}
	return tok, nil
}

func isContainer(v any) bool {
	switch v.(type) {
	case object, []any:
		return true
	}
	return false
}

// pyStr is a value as Python's str() writes it.
func pyStr(v any) string {
	switch t := v.(type) {
	case nil:
		return "None"
	case bool:
		if t {
			return "True"
		}
		return "False"
	case string:
		return t
	case json.Number:
		return t.String()
	}
	return ""
}

func value(v any) string {
	switch t := v.(type) {
	case bool:
		if t {
			return "yes"
		}
		return "no"
	case []any:
		if len(t) == 2 && !isContainer(t[0]) && !isContainer(t[1]) {
			return value(t[0]) + " → " + value(t[1])
		}
		parts := []string{}
		for i, x := range t {
			if i == 6 {
				break
			}
			parts = append(parts, value(x))
		}
		s := strings.Join(parts, ", ")
		if len(t) > 6 {
			s += "…"
		}
		return s
	case object:
		parts := []string{}
		for i, e := range t {
			if i == 6 {
				break
			}
			parts = append(parts, e.k+" "+value(e.v))
		}
		return strings.Join(parts, ", ")
	case nil:
		return "—"
	case string:
		if t == "" {
			return "—"
		}
		return t
	}
	return pyStr(v)
}

var secretish = []string{"token", "secret", "password", "passkey", "key", "pin"}

func details(payload any) string {
	o, _ := payload.(object)
	var out []string
	for _, e := range o {
		if e.k == "name" || e.k == "title" {
			continue
		}
		low := strings.ToLower(e.k)
		hidden := false
		for _, s := range secretish {
			if strings.Contains(low, s) {
				hidden = true
			}
		}
		if hidden && e.k != "secrets_changed" {
			continue
		}
		out = append(out, strings.ReplaceAll(e.k, "_", " ")+": "+value(e.v))
	}
	s := []rune(strings.Join(out, "; "))
	if len(s) > 300 {
		s = s[:300]
	}
	return string(s)
}

func sentence(action, label string, payload any) string {
	phrase := action
	if a, ok := actions[action]; ok {
		phrase = a[1]
	}
	name := label
	if name == "" {
		o, _ := payload.(object)
		for _, k := range []string{"name", "title"} {
			if v, ok := o.get(k); ok && v != nil && v != "" && v != false {
				name = pyStr(v)
				break
			}
		}
	}
	if name == "" {
		return phrase
	}
	return strings.TrimSpace(phrase + " " + name)
}

// orderedCategories marshals as an object with the categories in their order.
type orderedCategories struct{}

func (orderedCategories) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, c := range categories {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(c.key)
		v, _ := json.Marshal(c.label)
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// ---- the endpoints ----------------------------------------------------------------------------------------------

func (s *Server) activityRoutes() {
	s.handle("GET /isp/activity", ispAuth, func(r *Request) (int, any, error) {
		t, err := s.tenant(r)
		if err != nil {
			return 0, nil, err
		}
		return s.activityPage(r, &t.ISP.ID, false)
	})
	s.handle("GET /isp/activity/people", ispAuth, func(r *Request) (int, any, error) {
		t, err := s.tenant(r)
		if err != nil {
			return 0, nil, err
		}
		return s.activityPeople(r, ispPeopleQuery, t.ISP.ID)
	})
	s.handle("GET /platform/activity", platAuth, func(r *Request) (int, any, error) {
		var isp *string
		if raw := r.URL.Query().Get("isp"); raw != "" {
			if !isUUID(raw) {
				return 0, nil, invalid("isp", "Input should be a valid UUID")
			}
			isp = &raw
		}
		return s.activityPage(r, isp, true)
	})
	s.handle("GET /platform/activity/people", platAuth, func(r *Request) (int, any, error) {
		return s.activityPeople(r, `SELECT DISTINCT a.actor_id FROM audit_auditlog a JOIN accounts_user u ON u.id = a.actor_id
			WHERE u.is_platform_admin LIMIT 200`)
	})
}

type activityFilter struct {
	actions        []string
	actor          *string
	since, until   *time.Time
	term           *string
	page, pageSize int
}

func (r *Request) activityFilter() (*activityFilter, error) {
	q := r.URL.Query()
	f := &activityFilter{}
	cat := q.Get("category")
	if len([]rune(cat)) > 20 {
		return nil, invalid("category", "String should have at most 20 characters")
	}
	for _, c := range categories {
		if c.key == cat {
			f.actions = actionsIn(cat)
			if f.actions == nil {
				f.actions = []string{}
			}
		}
	}
	if a := q.Get("actor"); a != "" {
		if !isUUID(a) {
			return nil, invalid("actor", "Input should be a valid UUID")
		}
		f.actor = &a
	}
	day := func(name string) (*time.Time, error) {
		raw := q.Get(name)
		if raw == "" {
			return nil, nil
		}
		d, err := time.ParseInLocation("2006-01-02", raw, messages.Nairobi)
		if err != nil {
			return nil, invalid(name, "Input should be a valid date in the format YYYY-MM-DD")
		}
		return &d, nil
	}
	var err error
	if f.since, err = day("since"); err != nil {
		return nil, err
	}
	if f.until, err = day("until"); err != nil {
		return nil, err
	}
	if f.until != nil {
		next := f.until.AddDate(0, 0, 1)
		f.until = &next
	}
	term := strings.TrimSpace(q.Get("q"))
	if len([]rune(q.Get("q"))) > 80 {
		return nil, invalid("q", "String should have at most 80 characters")
	}
	if term != "" {
		like := "%" + likeEscape(term) + "%"
		f.term = &like
	}
	if f.page, err = r.queryInt("page", 1, 1, 2000); err != nil {
		return nil, err
	}
	if f.pageSize, err = r.queryInt("page_size", 50, 10, 100); err != nil {
		return nil, err
	}
	return f, nil
}

// likeEscape makes typed text match literally in ILIKE (as Django's icontains does).
func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// One query text: the ISP is always given on the dashboard (so the (isp, created_at) index serves it) and optional
// on the platform; every other filter is optional. Every value is a parameter.
const ispPeopleQuery = `SELECT DISTINCT actor_id FROM audit_auditlog WHERE isp_id = $1 AND actor_id IS NOT NULL LIMIT 200`

const activityWhere = ` FROM audit_auditlog a LEFT JOIN accounts_user u ON u.id = a.actor_id LEFT JOIN tenancy_isp i ON i.id = a.isp_id
	WHERE ($1::uuid IS NULL OR a.isp_id = $1) AND ($2::text[] IS NULL OR a.action = ANY($2)) AND ($3::uuid IS NULL OR a.actor_id = $3)
		AND ($4::timestamptz IS NULL OR a.created_at >= $4) AND ($5::timestamptz IS NULL OR a.created_at < $5)
		AND ($6::text IS NULL OR a.target_label ILIKE $6 OR u.full_name ILIKE $6 OR u.email ILIKE $6 OR a.action ILIKE $6)`

func (s *Server) activityPage(r *Request, isp *string, platform bool) (int, any, error) {
	f, err := r.activityFilter()
	if err != nil {
		return 0, nil, err
	}
	var acts any
	if f.actions != nil {
		acts = f.actions
	}
	args := []any{isp, acts, f.actor, f.since, f.until, f.term}
	var total int
	if err := s.DB.QueryRow(r.Context(), `SELECT count(*) FROM (SELECT 1`+activityWhere+` LIMIT 10001) c`, args...).Scan(&total); err != nil {
		return 0, nil, err
	}
	rows, err := s.DB.Query(r.Context(), activitySelect+activityWhere+`
		ORDER BY a.created_at DESC, a.id DESC LIMIT $7 OFFSET $8`, append(args, f.pageSize, (f.page-1)*f.pageSize)...)
	if err != nil {
		return 0, nil, err
	}
	items, err := pgx.CollectRows(rows, activityItem(r.User.Superuser, platform))
	if err != nil {
		return 0, nil, err
	}
	return 200, map[string]any{"items": items, "page": f.page, "page_size": f.pageSize, "total": min(total, countCap),
		"more": total > countCap, "categories": orderedCategories{}}, nil
}

// activitySelect: the columns activityItem reads (after it, activityWhere).
const activitySelect = `SELECT a.id, a.created_at, a.action, a.target_label, a.payload, COALESCE(host(a.ip_address), ''),
			u.id IS NOT NULL, COALESCE(u.full_name, ''), COALESCE(u.email, ''), COALESCE(u.is_superuser, false),
			COALESCE(u.is_platform_admin, false), COALESCE(i.name, '')`

// activityItem: one log entry as the pages show it (and the download writes it).
func activityItem(viewerSuper, platform bool) func(row pgx.CollectableRow) (map[string]any, error) {
	return func(row pgx.CollectableRow) (map[string]any, error) {
		var id int64
		var at time.Time
		var action, label, ip, name, email, ispName string
		var payload []byte
		var hasActor, super, staff bool
		if err := row.Scan(&id, &at, &action, &label, &payload, &ip, &hasActor, &name, &email, &super, &staff, &ispName); err != nil {
			return nil, err
		}
		who := "System"
		switch {
		case !hasActor && (strings.HasPrefix(action, "security.") || strings.HasPrefix(action, "invoice.")):
			who = "Syltech"
		case !hasActor:
		case super && !viewerSuper:
			who = engineering // internal accounts stay out of sight
		case name != "":
			who = name
		default:
			who = email
		}
		if !platform && hasActor && staff && who != engineering {
			who += " (Syltech)"
		}
		p := parseOrdered(payload)
		if !platform {
			ispName = ""
		}
		return map[string]any{"id": id, "at": Time(at), "who": who, "category": categoryOf(action), "action": action,
			"what": sentence(action, label, p), "details": details(p), "ip": ip, "isp": ispName}, nil
	}
}

// categoryLabel: a category's name on the page.
func categoryLabel(key string) string {
	for _, c := range categories {
		if c.key == key {
			return c.label
		}
	}
	return ""
}

// activityPeople: everyone who appears in the log (for the "who" filter); hidden accounts are left out.
func (s *Server) activityPeople(r *Request, idsQuery string, args ...any) (int, any, error) {
	rows, err := s.DB.Query(r.Context(), idsQuery, args...)
	if err != nil {
		return 0, nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, nil, err
	}
	rows, err = s.DB.Query(r.Context(), `SELECT id::text, COALESCE(NULLIF(full_name, ''), email) FROM accounts_user
		WHERE id = ANY($1::uuid[]) AND ($2 OR NOT is_superuser) ORDER BY full_name, email`, ids, r.User.Superuser)
	if err != nil {
		return 0, nil, err
	}
	people, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (map[string]string, error) {
		var id, name string
		err := row.Scan(&id, &name)
		return map[string]string{"id": id, "name": name}, err
	})
	if people == nil {
		people = []map[string]string{}
	}
	return 200, people, err
}

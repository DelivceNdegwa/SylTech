package api

// GET /exports/<table>?<the screen's filters>&format=csv|xlsx|pdf: one dashboard table as a download. Each is
// limited to the ISP and to what the person's role may see (the table's own read right), streamed from the
// database (CSV and Excel: no memory spike, capped), protected against spreadsheet formulas, dated in Nairobi
// time, and recorded in the audit log (exports carry customer data).

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"syltech/internal/billing"
	"syltech/internal/messages"
	"syltech/internal/payments"
	"syltech/internal/report"
)

func (s *Server) exportRoutes() {
	s.handle("GET /exports/{name}", ispAuth, s.export)
}

// streamed: a download written as it is produced.
type streamed struct {
	Name, Type string
	Write      func(io.Writer) error
}

type exportTable struct {
	path, title string
	build       func(s *Server, r *Request, t *Tenant, p map[string]string) ([]string, report.Rows, error)
}

var exportTables = map[string]exportTable{
	"subscribers":     {"/subscribers", "Subscribers", exportSubscribers},
	"payments":        {"/isp/payments/transactions", "Payments", exportPayments},
	"routers":         {"/routers", "Routers", exportRouters},
	"packages":        {"/packages", "Packages", exportPackages},
	"vouchers":        {"/vouchers", "Voucher codes", exportVouchers},
	"tickets":         {"/tickets", "Customer tickets", exportTickets},
	"outages":         {"/analytics/incidents", "Downtime log", exportOutages},
	"customer-issues": {"/analytics/live/issues", "Customer problems", exportIssues},
	"online-now":      {"/analytics/live/devices", "Online now", exportOnline},
	"sms":             {"/isp/sms", "SMS sent", exportSMS},
	"invoices":        {"/isp/billing", "Syltech invoices", exportInvoices},
	"team":            {"/isp/team", "Team", exportTeam},
	"activity":        {"/isp/activity", "Activity log", exportActivity},
}

// queryInOrder: the query's parameters in the order they came (the last value of a repeated one), as the
// filters line shows them.
func queryInOrder(raw string) ([]string, map[string]string) {
	var keys []string
	vals := map[string]string{}
	for _, part := range strings.Split(raw, "&") {
		if part == "" {
			continue
		}
		k, v, _ := strings.Cut(part, "=")
		k, err1 := url.QueryUnescape(k)
		v, err2 := url.QueryUnescape(v)
		if err1 != nil || err2 != nil {
			continue
		}
		if _, seen := vals[k]; !seen {
			keys = append(keys, k)
		}
		vals[k] = v
	}
	return keys, vals
}

func (s *Server) export(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	name := r.PathValue("name")
	table, ok := exportTables[name]
	if !ok {
		return 0, nil, notFound("No such table.")
	}
	if !ispAllowed(t.Role, "GET", table.path) {
		return 0, nil, Fail(403, "role_forbidden", "Your role doesn't include this table.")
	}
	if name == "vouchers" && !addonOn(t.ISP, "vouchers") {
		return 0, nil, notFound("Vouchers are off.")
	}
	if err := r.limit("export", t.ISP.ID+":"+r.User.ID, 30, 10*time.Minute); err != nil {
		return 0, nil, err
	}
	keys, all := queryInOrder(r.URL.RawQuery)
	params := map[string]string{}
	var order []string
	for _, k := range keys {
		if k == "format" {
			continue
		}
		v := all[k]
		if utf8.RuneCountInString(v) > 120 {
			v = string([]rune(v)[:120])
		}
		params[k] = v
		order = append(order, k)
	}
	format := "csv"
	if v, ok := all["format"]; ok {
		format = v
	}
	if format != "csv" && format != "xlsx" && format != "pdf" {
		return 0, nil, notFound("Choose csv, xlsx or pdf.")
	}
	header, rows, err := table.build(s, r, t, params)
	if err != nil {
		return 0, nil, err
	}
	filters := orderedMap{keys: order, vals: params}
	if err := s.auditIn(r, s.DB, "isp.export", &t.ISP.ID, "", "", "", map[string]any{"table": name, "format": format,
		"filters": filters}); err != nil {
		return 0, nil, err
	}
	now := time.Now().In(messages.Nairobi)
	filename := t.ISP.Slug + "-" + name + "-" + now.Format("2006-01-02") + "." + format
	var shown []string
	for _, k := range order {
		if params[k] != "" {
			shown = append(shown, k+": "+params[k])
		}
	}
	who := r.User.FullName
	if who == "" {
		who = r.User.Email
	}
	title := t.ISP.Name + " · " + table.title
	subtitle := "Downloaded " + now.Format("02 Jan 2006, 15:04") + " by " + who
	if len(shown) > 0 {
		subtitle += " · Filters: " + strings.Join(shown, ", ")
	}
	out := streamed{Name: filename}
	switch format {
	case "xlsx":
		out.Type = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
		out.Write = func(w io.Writer) error { return report.Excel(w, header, rows, table.title, title+" · "+subtitle) }
	case "pdf":
		out.Type = "application/pdf"
		out.Write = func(w io.Writer) error { return report.PDF(w, header, rows, title, subtitle) }
	default:
		out.Type = "text/csv; charset=utf-8"
		out.Write = func(w io.Writer) error { return report.CSV(w, header, rows) }
	}
	return 200, out, nil
}

// orderedMap: JSON keys in a given order (the audit record's filters, as typed).
type orderedMap struct {
	keys []string
	vals map[string]string
}

func (m orderedMap) MarshalJSON() ([]byte, error) {
	b := []byte{'{'}
	for i, k := range m.keys {
		if i > 0 {
			b = append(b, ',')
		}
		b = strconv.AppendQuote(b, k)
		b = append(b, ':')
		b = strconv.AppendQuote(b, m.vals[k])
	}
	return append(b, '}'), nil
}

func writeStreamed(w http.ResponseWriter, status int, d streamed) {
	w.Header().Set("Content-Type", d.Type)
	w.Header().Set("Content-Disposition", `attachment; filename="`+d.Name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := d.Write(w); err != nil && !report.IsStop(err) {
		slog.Error("export", "file", d.Name, "err", err) // the headers are gone: the file ends early
	}
}

// ---- the tables ---------------------------------------------------------------------------------------------

// queryRows streams a query's rows through scan (one []any per row).
func (s *Server) queryRows(sql string, args []any, scan func(pgx.Rows) ([]any, error)) report.Rows {
	return func(yield func([]any) error) error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		rows, err := s.DB.Query(ctx, sql, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			row, err := scan(rows)
			if err != nil {
				return err
			}
			if err := yield(row); err != nil {
				return err
			}
		}
		return rows.Err()
	}
}

func money(text string) any {
	c, err := billing.Cents(text)
	if err != nil {
		return text
	}
	return report.Money(c)
}

func moneyPtr(text *string) any {
	if text == nil {
		return nil
	}
	return money(*text)
}

func choiceLabel(m map[string]string, k string) string {
	if v, ok := m[k]; ok {
		return v
	}
	return k
}

func exportKind(kind string) string {
	if kind == "pppoe" {
		return "Home (PPPoE)"
	}
	return "Hotspot"
}

func exportSubscribers(s *Server, _ *Request, t *Tenant, p map[string]string) ([]string, report.Rows, error) {
	now := time.Now()
	var kind, state, like, phone, mac any
	if p["kind"] == "pppoe" || p["kind"] == "hotspot" {
		kind = p["kind"]
	}
	if subStates[p["state"]] {
		state = p["state"]
	}
	if term := cut(strings.TrimSpace(p["q"]), 64); term != "" {
		like = "%" + likeEscape(term) + "%"
		if ph := payments.NormalizePhone(term); ph != "" {
			phone = ph
		}
		if m := NormalizeMAC(term); m != "" {
			mac = m
		}
	}
	start, end := today(now)
	header := []string{"Name", "Type", "Username / MAC", "Phone", "Email", "Location", "Router", "Package", "Service ends",
		"Status", "Credit (KES)", "Last seen online", "Added"}
	sql := `SELECT s.full_name, s.kind, COALESCE(NULLIF(s.username, ''), s.mac_address, ''), s.phone, s.email, s.location,
			COALESCE(r.name, ''), COALESCE(p.name, ''), s.expires_at, s.is_disabled, s.credit::text, s.last_seen_at, s.created_at
		FROM subscribers_subscriber s LEFT JOIN routers_router r ON r.id = s.router_id LEFT JOIN packages_package p ON p.id = s.package_id
		WHERE s.isp_id = $1 AND ($2::text IS NULL OR s.kind = $2) AND ($3::text IS NULL OR ` + subStateSQL + `)
			AND ($8::text IS NULL OR s.full_name ILIKE $8 OR s.username ILIKE $8 OR s.phone = $9::text OR s.mac_address = $10::text)
		ORDER BY s.created_at DESC, s.id DESC`
	args := []any{t.ISP.ID, kind, state, now, now.Add(expiringWithin), start, end, like, phone, mac}
	return header, s.queryRows(sql, args, func(row pgx.Rows) ([]any, error) {
		var name, kind, login, phone, email, location, router, pkg, credit string
		var expires, seen *time.Time
		var created time.Time
		var disabled bool
		if err := row.Scan(&name, &kind, &login, &phone, &email, &location, &router, &pkg, &expires, &disabled, &credit, &seen, &created); err != nil {
			return nil, err
		}
		return []any{name, exportKind(kind), login, phone, email, location, router, pkg, expires, subState(kind, disabled, expires, now),
			money(credit), seen, created}, nil
	}), nil
}

var (
	payPurposeLabels = map[string]string{"test": "Test payment", "isp_invoice": "ISP pays Syltech", "subscriber": "Customer pays ISP",
		"c2b": "Customer paid the paybill"}
	payStatusLabels = map[string]string{"queued": "Queued", "prompted": "Prompt sent to phone",
		"awaiting": "Waiting for the customer to pay the till/paybill", "merged": "Counted on the customer's payment", "paid": "Paid",
		"failed": "Failed"}
)

func exportPayments(s *Server, _ *Request, t *Tenant, p map[string]string) ([]string, report.Rows, error) {
	status := ""
	if contains(payStatuses, p["status"]) {
		status = p["status"]
	}
	term := cut(strings.TrimSpace(p["q"]), 40)
	header := []string{"Date", "Paid at", "Kind", "Phone", "Account / reference", "Payer", "Amount (KES)", "Charged (KES)",
		"Status", "M-Pesa receipt", "Gateway", "Reason", "Test mode"}
	sql := `SELECT created_at, paid_at, purpose, phone, COALESCE(NULLIF(meta->>'account', ''), reference), COALESCE(meta->>'payer', ''),
			amount::text, COALESCE(charged_amount, amount)::text, status, receipt, gateway, COALESCE(NULLIF(failure_reason, ''), fulfil_error),
			test_mode
		FROM payments_mpesatransaction WHERE isp_id = $1 AND ($2 = '' OR status = $2)
			AND (NOT $3 OR (purpose = 'c2b' AND meta @> '{"needs_customer": true}'))
			AND ($4 = '' OR upper(receipt) = upper($4) OR phone = $4 OR reference ILIKE $5)
		ORDER BY created_at DESC, id DESC`
	args := []any{t.ISP.ID, status, p["needs_customer"] == "true", term, "%" + likeEscape(term) + "%"}
	return header, s.queryRows(sql, args, func(row pgx.Rows) ([]any, error) {
		var created time.Time
		var paid *time.Time
		var purpose, phone, account, payer, amount, charged, status, gateway, reason string
		var receipt *string
		var test bool
		if err := row.Scan(&created, &paid, &purpose, &phone, &account, &payer, &amount, &charged, &status, &receipt, &gateway, &reason, &test); err != nil {
			return nil, err
		}
		return []any{created, paid, choiceLabel(payPurposeLabels, purpose), phone, account, payer, money(amount), money(charged),
			choiceLabel(payStatusLabels, status), receipt, gateway, reason, test}, nil
	}), nil
}

var (
	routerModeLabels   = map[string]string{"hotspot": "Hotspot", "pppoe": "PPPoE", "both": "Hotspot and PPPoE"}
	routerStatusLabels = map[string]string{"pending": "Waiting for router", "connecting": "Tunnel up, verifying", "online": "Online",
		"offline": "Offline", "error": "Needs attention"}
)

func exportRouters(s *Server, _ *Request, t *Tenant, _ map[string]string) ([]string, report.Rows, error) {
	header := []string{"Name", "Area", "Serves", "Status", "Switched on", "Model", "RouterOS", "Last seen", "Customers",
		"Latitude", "Longitude"}
	sql := `SELECT r.name, r.site, r.mode, r.status, r.enabled, r.model, r.ros_version, r.last_seen_at,
			(SELECT count(*) FROM subscribers_subscriber s WHERE s.router_id = r.id), r.latitude::text, r.longitude::text
		FROM routers_router r WHERE r.isp_id = $1 ORDER BY r.name, r.id`
	return header, s.queryRows(sql, []any{t.ISP.ID}, func(row pgx.Rows) ([]any, error) {
		var name, site, mode, status, model, ros string
		var enabled bool
		var seen *time.Time
		var customers int64
		var lat, lng *string
		if err := row.Scan(&name, &site, &mode, &status, &enabled, &model, &ros, &seen, &customers, &lat, &lng); err != nil {
			return nil, err
		}
		return []any{name, site, choiceLabel(routerModeLabels, mode), choiceLabel(routerStatusLabels, status), enabled, model, ros, seen, customers,
			decimalOrNil(lat), decimalOrNil(lng)}, nil
	}), nil
}

func decimalOrNil(v *string) any {
	if v == nil {
		return nil
	}
	return report.Decimal(*v)
}

func exportPackages(s *Server, _ *Request, t *Tenant, _ map[string]string) ([]string, report.Rows, error) {
	header := []string{"Type", "Name", "Price (KES)", "Lasts", "Download (kbps)", "Upload (kbps)", "Devices",
		"Data limit (MB)", "On sale", "Broadcasts allowed"}
	sql := `SELECT p.kind, p.name, p.price::text, p.validity_value::text || ' ' || p.validity_unit, b.download_kbps, b.upload_kbps,
			p.shared_users, p.data_limit_mb, p.is_active, p.allow_broadcasts
		FROM packages_package p JOIN packages_bandwidth b ON b.id = p.bandwidth_id WHERE p.isp_id = $1 ORDER BY p.kind, p.price, p.id`
	return header, s.queryRows(sql, []any{t.ISP.ID}, func(row pgx.Rows) ([]any, error) {
		var kind, name, price, lasts string
		var down, up, devices int64
		var limit *int64
		var active, broadcasts bool
		if err := row.Scan(&kind, &name, &price, &lasts, &down, &up, &devices, &limit, &active, &broadcasts); err != nil {
			return nil, err
		}
		var data any = "Unlimited"
		if limit != nil && *limit != 0 {
			data = *limit
		}
		return []any{exportKind(kind), name, money(price), lasts, down, up, devices, data, active, broadcasts}, nil
	}), nil
}

var voucherPurposeLabels = map[string]string{"sale": "Cards to sell", "cash": "Paid in cash", "mpesa_issue": "M-Pesa problem",
	"goodwill": "Goodwill / compensation"}

func exportVouchers(s *Server, _ *Request, t *Tenant, _ map[string]string) ([]string, report.Rows, error) {
	header := []string{"Code", "Batch", "Purpose", "Package", "Status", "Used at", "Use by"}
	sql := `SELECT v.code, COALESCE(NULLIF(b.name, ''), b.issued_to), b.purpose, p.name, v.status, v.used_at, b.valid_until
		FROM subscribers_voucher v JOIN subscribers_voucherbatch b ON b.id = v.batch_id JOIN packages_package p ON p.id = v.package_id
		WHERE b.isp_id = $1 ORDER BY b.created_at DESC, v.code`
	return header, s.queryRows(sql, []any{t.ISP.ID}, func(row pgx.Rows) ([]any, error) {
		var code, batch, purpose, pkg, status string
		var used, until *time.Time
		if err := row.Scan(&code, &batch, &purpose, &pkg, &status, &used, &until); err != nil {
			return nil, err
		}
		return []any{code, batch, choiceLabel(voucherPurposeLabels, purpose), pkg, status, used, until}, nil
	}), nil
}

var (
	ticketCategoryLabels = map[string]string{"no_internet": "No internet", "slow": "Slow internet", "payment": "Payment or package",
		"device": "Device or Wi-Fi", "install": "Installation or move", "other": "Other"}
	ticketPriorityLabels = map[string]string{"low": "Low", "normal": "Normal", "high": "High"}
	ticketStatusLabels   = map[string]string{"open": "Open", "in_progress": "Being worked on", "resolved": "Resolved"}
)

func exportTickets(s *Server, _ *Request, t *Tenant, p map[string]string) ([]string, report.Rows, error) {
	header := []string{"#", "Title", "Customer", "Router", "Category", "Priority", "Status", "Assigned to", "Opened", "Resolved"}
	sql := `SELECT t.id, t.title, CASE WHEN s.id IS NULL THEN t.contact ELSE COALESCE(NULLIF(s.full_name, ''), s.username) END,
			COALESCE(r.name, ''), t.category, t.priority, t.status, COALESCE(u.full_name, ''), t.created_at, t.resolved_at
		FROM support_ticket t LEFT JOIN subscribers_subscriber s ON s.id = t.subscriber_id LEFT JOIN routers_router r ON r.id = t.router_id
			LEFT JOIN accounts_user u ON u.id = t.assignee_id
		WHERE t.isp_id = $1 AND ($2 = '' OR ($2 = 'resolved') = (t.status = 'resolved')) ORDER BY t.id DESC`
	status := ""
	if p["status"] == "resolved" || p["status"] == "unresolved" {
		status = p["status"]
	}
	return header, s.queryRows(sql, []any{t.ISP.ID, status}, func(row pgx.Rows) ([]any, error) {
		var id int64
		var title, customer, router, category, priority, status, assignee string
		var opened time.Time
		var resolved *time.Time
		if err := row.Scan(&id, &title, &customer, &router, &category, &priority, &status, &assignee, &opened, &resolved); err != nil {
			return nil, err
		}
		return []any{id, title, customer, router, choiceLabel(ticketCategoryLabels, category), choiceLabel(ticketPriorityLabels, priority),
			choiceLabel(ticketStatusLabels, status), assignee, opened, resolved}, nil
	}), nil
}

var severityLabels = map[string]string{"low": "Low", "high": "High", "critical": "Critical"}

// lasted: "2h 5m", or minutes (at least 1) under an hour; still open counts to now.
func lasted(start time.Time, end *time.Time) string {
	e := time.Now()
	if end != nil {
		e = *end
	}
	secs := int64(e.Sub(start).Seconds())
	if secs >= 3600 {
		return strconv.FormatInt(secs/3600, 10) + "h " + strconv.FormatInt(secs%3600/60, 10) + "m"
	}
	return strconv.FormatInt(max(1, secs/60), 10) + "m"
}

func exportOutages(s *Server, _ *Request, t *Tenant, p map[string]string) ([]string, report.Rows, error) {
	days := 90
	if v := p["days"]; v != "" && strings.Trim(v, "0123456789") == "" {
		if n, err := strconv.Atoi(v); err == nil {
			days = n
		}
	}
	header := []string{"Router", "Area", "Started", "Ended", "Lasted", "Urgency", "Customers on the router", "Cause"}
	sql := `SELECT r.name, r.site, i.started_at, i.ended_at, i.severity, i.customers, i.cause
		FROM routers_routerincident i JOIN routers_router r ON r.id = i.router_id
		WHERE i.isp_id = $1 AND i.started_at >= $2 ORDER BY i.started_at DESC, i.id DESC`
	since := time.Now().Add(-time.Duration(min(days, 400)) * 24 * time.Hour)
	return header, s.queryRows(sql, []any{t.ISP.ID, since}, func(row pgx.Rows) ([]any, error) {
		var router, site, severity, cause string
		var started time.Time
		var ended *time.Time
		var customers int64
		if err := row.Scan(&router, &site, &started, &ended, &severity, &customers, &cause); err != nil {
			return nil, err
		}
		return []any{router, site, started, ended, lasted(started, ended), choiceLabel(severityLabels, severity), customers, cause}, nil
	}), nil
}

func exportIssues(s *Server, _ *Request, t *Tenant, p map[string]string) ([]string, report.Rows, error) {
	header := []string{"Customer", "Phone", "Problem", "Set up wrong", "Router", "Since", "Cleared"}
	sql := `SELECT COALESCE(NULLIF(s.full_name, ''), NULLIF(s.username, ''), s.mac_address, ''), s.phone, i.kind, i.evidence, i.anomaly,
			COALESCE(r.name, ''), i.started_at, i.ended_at
		FROM devices_customerissue i JOIN subscribers_subscriber s ON s.id = i.subscriber_id LEFT JOIN routers_router r ON r.id = i.router_id
		WHERE i.isp_id = $1 AND (NOT $2 OR i.ended_at IS NULL) ORDER BY i.id DESC`
	return header, s.queryRows(sql, []any{t.ISP.ID, p["status"] == "open"}, func(row pgx.Rows) ([]any, error) {
		var name, phone, kind, router string
		var ev []byte
		var anomaly bool
		var since time.Time
		var cleared *time.Time
		if err := row.Scan(&name, &phone, &kind, &ev, &anomaly, &router, &since, &cleared); err != nil {
			return nil, err
		}
		return []any{name, phone, issueWords(kind, readEvidence(ev)), anomaly, router, since, cleared}, nil
	}), nil
}

func exportOnline(s *Server, r *Request, t *Tenant, p map[string]string) ([]string, report.Rows, error) {
	kind := "all"
	if p["kind"] == "pppoe" || p["kind"] == "hotspot" {
		kind = p["kind"]
	}
	site := p["site"]
	if utf8.RuneCountInString(site) > 120 {
		site = string([]rune(site)[:120])
	}
	live, _, _, err := s.liveRows(r.Context(), t.ISP.ID, kind, site, nil)
	if err != nil {
		return nil, nil, err
	}
	header := []string{"Customer", "Type", "Login / MAC", "Device", "Maker", "Wi-Fi signal (dBm)", "Speed now (kbps)",
		"Plan (kbps)", "Online for (min)", "IP", "Router", "Problems"}
	return header, func(yield func([]any) error) error {
		for _, x := range live {
			var signal, plan any
			if x.Signal != nil {
				signal = *x.Signal
			}
			if x.PlanKbps != nil {
				plan = *x.PlanKbps
			}
			if err := yield([]any{x.Name, x.Kind, x.Login, x.Device, x.Maker, signal, x.DownBps / 1000, plan, x.Uptime / 60, x.IP,
				x.Router, strings.Join(x.Issues, " ")}); err != nil {
				return err
			}
		}
		return nil
	}, nil
}

var (
	smsPurposeLabels = map[string]string{"action": "Automatic message", "broadcast": "Broadcast", "system": "Alert to the ISP", "test": "Test"}
	smsStatusLabels  = map[string]string{"queued": "Queued", "sent": "Sent", "failed": "Failed"}
)

func exportSMS(s *Server, _ *Request, t *Tenant, _ map[string]string) ([]string, report.Rows, error) {
	header := []string{"Date", "To", "Message", "Kind", "Units", "Status", "Provider", "Error"}
	sql := `SELECT created_at, "to", body, purpose, units, status, provider_name, error FROM sms_message WHERE isp_id = $1 ORDER BY id DESC`
	return header, s.queryRows(sql, []any{t.ISP.ID}, func(row pgx.Rows) ([]any, error) {
		var at time.Time
		var to, body, purpose, status, provider, problem string
		var units int64
		if err := row.Scan(&at, &to, &body, &purpose, &units, &status, &provider, &problem); err != nil {
			return nil, err
		}
		return []any{at, to, body, choiceLabel(smsPurposeLabels, purpose), units, choiceLabel(smsStatusLabels, status), provider, problem}, nil
	}), nil
}

var invoiceStatusLabels = map[string]string{"accruing": "Accruing", "due": "Due", "partially_paid": "Partially paid", "paid": "Paid",
	"failed": "Payment failed", "reversed": "Reversed"}

func exportInvoices(s *Server, _ *Request, t *Tenant, _ map[string]string) ([]string, report.Rows, error) {
	header := []string{"Invoice", "Month", "Due", "Status", "PPPoE customers", "Hotspot users", "SMS units", "Staff",
		"Amount (KES)", "Paid (KES)", "Balance (KES)"}
	sql := `SELECT number, period_start, due_date::text, status, pppoe_count, hotspot_count, sms_units, staff_count, amount::text,
			amount_paid::text, greatest(0, amount - amount_paid)::text
		FROM billing_invoice WHERE isp_id = $1 ORDER BY period_start DESC, id`
	return header, s.queryRows(sql, []any{t.ISP.ID}, func(row pgx.Rows) ([]any, error) {
		var number, due, status, amount, paid, balance string
		var start time.Time
		var pppoe, hotspot, units, staff int64
		if err := row.Scan(&number, &start, &due, &status, &pppoe, &hotspot, &units, &staff, &amount, &paid, &balance); err != nil {
			return nil, err
		}
		return []any{number, start.Format("January 2006"), due, choiceLabel(invoiceStatusLabels, status), pppoe, hotspot, units, staff,
			money(amount), money(paid), money(balance)}, nil
	}), nil
}

var memberRoleLabels = map[string]string{"owner": "Owner", "admin": "Administrator", "support": "Customer support", "finance": "Finance",
	"technician": "Technician"}

func exportTeam(s *Server, _ *Request, t *Tenant, _ map[string]string) ([]string, report.Rows, error) {
	header := []string{"Name", "Email", "Role", "Has access", "Last signed in"}
	sql := `SELECT u.full_name, u.email, m.role, m.is_active AND u.is_active, u.last_login
		FROM tenancy_membership m JOIN accounts_user u ON u.id = m.user_id WHERE m.isp_id = $1 ORDER BY m.created_at, m.id`
	return header, s.queryRows(sql, []any{t.ISP.ID}, func(row pgx.Rows) ([]any, error) {
		var name, email, role string
		var access bool
		var last *time.Time
		if err := row.Scan(&name, &email, &role, &access, &last); err != nil {
			return nil, err
		}
		return []any{name, email, choiceLabel(memberRoleLabels, role), access, last}, nil
	}), nil
}

func exportActivity(s *Server, r *Request, t *Tenant, _ map[string]string) ([]string, report.Rows, error) {
	f, err := r.activityFilter()
	if err != nil {
		return nil, nil, err
	}
	var acts any
	if f.actions != nil {
		acts = f.actions
	}
	header := []string{"When", "Who", "What", "Area", "Details", "IP address"}
	sql := activitySelect + activityWhere + ` ORDER BY a.created_at DESC, a.id DESC LIMIT 200000`
	args := []any{&t.ISP.ID, acts, f.actor, f.since, f.until, f.term}
	item := activityItem(r.User.Superuser, false)
	return header, func(yield func([]any) error) error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		rows, err := s.DB.Query(ctx, sql, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			m, err := item(rows)
			if err != nil {
				return err
			}
			if err := yield([]any{time.Time(m["at"].(Time)), m["who"], m["what"], categoryLabel(m["category"].(string)), m["details"],
				m["ip"]}); err != nil {
				return err
			}
		}
		return rows.Err()
	}, nil
}

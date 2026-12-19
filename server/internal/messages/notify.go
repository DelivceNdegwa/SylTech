package messages

import (
	"context"
	"encoding/json"
	"strings"
)

// event: which team roles an alert concerns, whether it's emailed by default, and the least severity that is.
type event struct {
	roles       []string
	email       bool
	minSeverity string
}

// events as apps/notifications/prefs.py (the ISP changes them in Settings → Notifications).
var events = map[string]event{
	"router_down":     {[]string{"owner", "admin", "technician"}, true, "high"},
	"router_up":       {[]string{"owner", "admin", "technician"}, false, ""},
	"broadcast_done":  {[]string{"owner", "admin", "support"}, true, ""},
	"invoice_due":     {[]string{"owner", "admin", "finance"}, true, ""},
	"invoice_paid":    {[]string{"owner", "admin", "finance"}, true, ""},
	"trial_ending":    {[]string{"owner", "admin", "finance"}, true, ""},
	"trial_ended":     {[]string{"owner", "admin", "finance"}, true, ""},
	"customer_ticket": {[]string{"owner", "admin", "support"}, false, ""},
	"support_reply":   {[]string{"owner", "admin"}, false, ""},
}

// EventOrder and EventLabels: the alerts as the Settings → Notifications page lists them.
var EventOrder = []string{"router_down", "router_up", "broadcast_done", "invoice_due", "invoice_paid", "trial_ending",
	"trial_ended", "customer_ticket", "support_reply"}

var EventLabels = map[string]string{
	"router_down":     "A router is down (urgent outages only)",
	"router_up":       "A router is back online",
	"broadcast_done":  "A broadcast finished sending",
	"invoice_due":     "Your Syltech invoice is ready",
	"invoice_paid":    "Payment to Syltech received",
	"trial_ending":    "Your free trial is ending",
	"trial_ended":     "Your free trial has ended",
	"customer_ticket": "A customer reported a problem from their account",
	"support_reply":   "Syltech replied to a support request",
}

// EventRoles: who on the team an alert concerns.
func EventRoles(kind string) []string { return events[kind].roles }

var rank = map[string]int{"info": 0, "low": 1, "high": 2, "critical": 3}

// Prefs is an ISP's saved choices ({"router_down": true, ..., "customer_email": true}) with the defaults filled in.
func Prefs(raw []byte) map[string]bool {
	saved := map[string]any{}
	_ = json.Unmarshal(raw, &saved)
	out := map[string]bool{}
	for k, e := range events {
		out[k] = e.email
		if v, ok := saved[k]; ok {
			out[k] = truthy(v)
		}
	}
	out["customer_email"] = true
	if v, ok := saved["customer_email"]; ok {
		out["customer_email"] = truthy(v)
	}
	return out
}

func truthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case string:
		return x != ""
	}
	return v != nil
}

// Notification is one alert on an ISP's dashboard.
type Notification struct {
	ISP, Kind, Title, Body, Link, Severity string
}

// Notify puts an alert on the dashboard's bell, always, and emails the team members it concerns if the ISP keeps
// that alert on. Pass a transaction to make it part of the change that caused it.
func Notify(ctx context.Context, db DB, siteURL string, n Notification) error {
	if n.Severity == "" {
		n.Severity = "info"
	}
	var id int64
	var name string
	var prefs []byte
	err := db.QueryRow(ctx, `WITH n AS (INSERT INTO notifications_notification (isp_id, kind, title, body, link, severity, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, now()) RETURNING id)
		SELECT n.id, i.name, COALESCE(i.notify_prefs, '{}') FROM n, tenancy_isp i WHERE i.id = $1`,
		n.ISP, n.Kind, cut(n.Title, 140), cut(n.Body, 280), cut(n.Link, 200), n.Severity).Scan(&id, &name, &prefs)
	if err != nil {
		return err
	}
	e, ok := events[n.Kind]
	if !ok || !Prefs(prefs)[n.Kind] || rank[n.Severity] < rank[e.minSeverity] {
		return nil
	}
	people, err := recipients(ctx, db, n.ISP, e.roles)
	if err != nil {
		return err
	}
	for _, p := range people {
		greeting := ""
		if p[1] != "" {
			greeting = "Hi " + p[1] + ","
		}
		m := Email{To: p[0], Subject: n.Title, Title: n.Title, Kind: n.Kind, ISP: &n.ISP, Dedupe: "notif:" + itoa(id),
			Lines:  []string{greeting, n.Body},
			Footer: "You get this as part of " + name + "'s team. Choose which alerts come by email in Settings → Notifications."}
		if n.Link != "" {
			m.Button = &[2]string{"Open in Syltech", strings.TrimRight(siteURL, "/") + n.Link}
		}
		if _, err := QueueEmail(ctx, db, m); err != nil {
			return err
		}
	}
	return nil
}

// recipients: (email, first name) of the active team members whose role an alert concerns.
func recipients(ctx context.Context, db DB, isp string, roles []string) ([][2]string, error) {
	var raw []byte
	err := db.QueryRow(ctx, `SELECT COALESCE(json_agg(json_build_array(u.email, split_part(u.full_name, ' ', 1))), '[]')
		FROM (SELECT u.email, u.full_name FROM tenancy_membership m JOIN accounts_user u ON u.id = m.user_id
			WHERE m.isp_id = $1 AND m.is_active AND u.is_active AND m.role = ANY($2) LIMIT 50) u`, isp, roles).Scan(&raw)
	if err != nil {
		return nil, err
	}
	var out [][2]string
	return out, json.Unmarshal(raw, &out)
}

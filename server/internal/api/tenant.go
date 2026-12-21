package api

// Which ISP a request acts on, and what the caller may do there (apps/accounts/auth.py get_tenant, roles.py).
// The tables map API path prefixes to the roles that may read and write; the longest matching prefix wins.
// The dashboard builds its menu from the same tables (/auth/me), so the menu and the server never disagree.

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	roleSuper, roleNetwork, roleTech, roleSupport, roleFinance = "super_admin", "network_admin", "tech", "support", "finance"
	owner, admin, ispSupport, ispFinance, technician           = "owner", "admin", "support", "finance", "technician"
)

var platformRoleNames = map[string]string{roleSuper: "Super admin", roleNetwork: "Network admin", roleTech: "Tech",
	roleSupport: "Customer support", roleFinance: "Finance"}

var ispRoleNames = map[string]string{owner: "Owner", admin: "Administrator", ispSupport: "Customer support", ispFinance: "Finance",
	technician: "Technician"}

var assistRoles = map[string]bool{roleSuper: true, roleSupport: true, roleNetwork: true, roleTech: true}

// roles is a set; nil means everyone.
type roles map[string]bool

func set(rs ...string) roles {
	out := roles{}
	for _, r := range rs {
		out[r] = true
	}
	return out
}

func (rs roles) has(role string) bool { return rs == nil || rs[role] }

type section struct {
	name        string
	prefixes    []string
	read, write roles
}

var managers = set(owner, admin)

var platformSections = []section{
	{"account", []string{"/platform-auth"}, nil, nil},
	{"places", []string{"/geo"}, nil, nil},
	{"overview", []string{"/platform/stats"}, nil, set(roleSuper)},
	{"network", []string{"/platform/network"}, set(roleSuper, roleNetwork, roleTech, roleSupport), set(roleSuper, roleNetwork)},
	{"isps", []string{"/platform/isps"}, nil, set(roleSuper, roleSupport, roleFinance)},
	{"onboarding", []string{"/platform/onboarding"}, nil, set(roleSuper, roleSupport, roleNetwork, roleTech)},
	{"billing", []string{"/platform/billing"}, set(roleSuper, roleFinance, roleSupport), set(roleSuper, roleFinance)},
	{"tariff", []string{"/platform/tariff", "/platform/tiers", "/platform/addon-pricing"}, set(roleSuper, roleFinance, roleSupport), set(roleSuper, roleFinance)},
	{"content", []string{"/platform/content"}, set(roleSuper, roleSupport), set(roleSuper, roleSupport)},
	{"sms", []string{"/platform/sms"}, set(roleSuper, roleTech, roleSupport), set(roleSuper, roleTech)},
	{"sms_pricing", []string{"/platform/sms/pricing"}, set(roleSuper, roleTech, roleFinance), set(roleSuper, roleFinance)},
	{"payments", []string{"/platform/payments"}, set(roleSuper, roleTech, roleFinance), set(roleSuper, roleTech)},
	{"security", []string{"/platform/security"}, set(roleSuper, roleTech), set(roleSuper, roleTech)},
	{"payment_mode", []string{"/platform/security/payment-mode"}, nil, set(roleSuper, roleTech)},
	{"staff", []string{"/platform/staff"}, set(roleSuper), set(roleSuper)},
	{"activity", []string{"/platform/activity"}, set(roleSuper), set(roleSuper)},
	{"router_setup", []string{"/platform/router-setup"}, set(roleSuper, roleTech, roleNetwork), set(roleSuper, roleTech)},
	{"inbox", []string{"/platform/inbox"}, nil, nil},
	{"health", []string{"/platform/health"}, set(roleSuper, roleTech), set(roleSuper)},
}

var ispSections = []section{
	{"overview", []string{"/isp/current", "/analytics/down-now"}, nil, managers},
	{"alerts", []string{"/notifications"}, nil, nil},
	{"notify_settings", []string{"/notifications/prefs"}, managers, managers},
	{"routers", []string{"/routers"}, set(owner, admin, technician, ispSupport), set(owner, admin, technician)},
	{"packages", []string{"/packages", "/bandwidths", "/package-sync"}, nil, set(owner, admin)},
	{"subscribers", []string{"/subscribers"}, set(owner, admin, ispSupport, ispFinance, technician), set(owner, admin, ispSupport)},
	{"payments", []string{"/isp/payments/transactions"}, set(owner, admin, ispFinance, ispSupport), set(owner, admin, ispFinance, ispSupport)},
	{"payment_settings", []string{"/isp/payments"}, set(owner, admin, ispFinance), set(owner, admin)},
	{"vouchers", []string{"/vouchers"}, set(owner, admin, ispSupport, ispFinance), set(owner, admin, ispSupport)},
	{"availability", []string{"/analytics/availability", "/analytics/incidents", "/analytics/live"}, set(owner, admin, technician, ispSupport), set(owner, admin, technician)},
	{"customer_analytics", []string{"/analytics/customers"}, set(owner, admin, ispSupport, ispFinance), set(owner, admin)},
	{"payment_analytics", []string{"/analytics/payments"}, set(owner, admin, ispFinance), set(owner, admin)},
	{"tickets", []string{"/tickets"}, set(owner, admin, ispSupport, technician), set(owner, admin, ispSupport, technician)},
	{"sms", []string{"/isp/sms"}, set(owner, admin, ispSupport), set(owner, admin)},
	{"billing", []string{"/isp/billing"}, set(owner, admin, ispFinance), set(owner, admin, ispFinance)},
	{"team", []string{"/isp/team"}, managers, managers},
	{"activity", []string{"/isp/activity"}, managers, managers},
	{"syltech_support", []string{"/isp/support"}, nil, nil},
}

func match(table []section, path string) *section {
	var best *section
	bestLen := -1
	for i := range table {
		for _, p := range table[i].prefixes {
			if (path == p || strings.HasPrefix(path, strings.TrimRight(p, "/")+"/") || strings.HasPrefix(path, p+"?")) && len(p) > bestLen {
				best, bestLen = &table[i], len(p)
			}
		}
	}
	return best
}

func allowed(table []section, role, method, path string, defRead, defWrite roles) bool {
	read, write := defRead, defWrite
	if s := match(table, path); s != nil {
		read, write = s.read, s.write
	}
	if safeMethod(method) {
		return read.has(role)
	}
	return write.has(role)
}

// access is {section: "write"|"read"} for the menu.
func access(table []section, role string) map[string]string {
	out := map[string]string{}
	for _, s := range table {
		switch {
		case s.write.has(role):
			out[s.name] = "write"
		case s.read.has(role):
			out[s.name] = "read"
		}
	}
	return out
}

func platformAllowed(role, method, path string) bool {
	if role == roleSuper {
		return true
	}
	// anything not listed is for super admins only, so a new platform endpoint is safe by default
	return allowed(platformSections, role, method, path, set(roleSuper), set(roleSuper))
}

var technicianPin = regexp.MustCompile(`^/subscribers/[0-9a-f-]{36}/location$`)

func ispAllowed(role, method, path string) bool {
	if role == owner {
		return true
	}
	if role == technician && method == "PUT" && technicianPin.MatchString(path) {
		return true
	}
	return allowed(ispSections, role, method, path, nil, nil)
}

// ---- tenant ----------------------------------------------------------------------------------------------

// ISP is the workspace a request acts on.
type ISP struct {
	ID, Name, Slug, Status, Phone string
	TrialEnds, PaidAt             *time.Time
	Addons, NotifyPrefs           json.RawMessage
}

func (i *ISP) trialOver() bool {
	return i.PaidAt == nil && i.TrialEnds != nil && !i.TrialEnds.After(time.Now())
}

// Tenant: the caller, their ISP and their role in it.
type Tenant struct {
	ISP       *ISP
	Role      string
	Assisting bool // Syltech staff setting the ISP up (an admin's rights, marked "via Syltech")
}

const ispCols = `i.id::text, i.name, i.slug, i.status, i.phone, i.trial_ends_at, i.paid_at, COALESCE(i.addons, '{}'), COALESCE(i.notify_prefs, '{}')`

// After an unpaid trial ends, only what's needed to pay or ask for help still works.
var lockedOK = []string{"/isp/billing", "/isp/support", "/notifications"}

func openWhenLocked(r *Request) bool {
	path := strings.TrimRight(apiPath(r), "/")
	if path == "/isp/current" && r.Method == "GET" {
		return true
	}
	for _, p := range lockedOK {
		if strings.HasPrefix(path, p) {
			return true
		}
	}
	return false
}

// tenant resolves the ISP (X-ISP-ID, or the caller's only one) and checks the caller's role; only lists the
// roles allowed if given.
func (s *Server) tenant(r *Request, only ...string) (*Tenant, error) {
	if r.Ten != nil {
		return r.Ten, s.roleCheck(r, r.Ten, only)
	}
	if r.User == nil {
		return nil, errSignIn()
	}
	isp := &ISP{}
	dest := []any{&isp.ID, &isp.Name, &isp.Slug, &isp.Status, &isp.Phone, &isp.TrialEnds, &isp.PaidAt, &isp.Addons, &isp.NotifyPrefs}
	if raw := r.Header.Get("X-Assist-ISP"); raw != "" {
		if !isUUID(raw) {
			raw = "00000000-0000-0000-0000-000000000000"
		}
		err := s.DB.QueryRow(r.Context(), `SELECT `+ispCols+` FROM tenancy_isp i WHERE i.id = $1`, raw).Scan(dest...)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, Fail(403, "no_isp_access", "That ISP doesn't exist.")
		}
		if err != nil {
			return nil, err
		}
		if isp.Status == "suspended" {
			return nil, Fail(403, "isp_suspended", "This ISP account is suspended.")
		}
		t := &Tenant{ISP: isp, Role: admin, Assisting: true}
		if len(only) > 0 && !contains(only, admin) {
			return nil, Fail(403, "role_forbidden", "Only the ISP's owner can do this.")
		}
		path := apiPath(r)
		if strings.HasPrefix(path, "/isp/team") || !ispAllowed(admin, r.Method, path) {
			return nil, Fail(403, "role_forbidden", "Only the ISP's own team can do this.")
		}
		r.Ten = t
		return t, nil
	}
	want := r.Header.Get("X-ISP-ID")
	var rows pgx.Rows
	var err error
	const cols = `SELECT m.role, ` + ispCols + ` FROM tenancy_membership m JOIN tenancy_isp i ON i.id = m.isp_id WHERE m.user_id = $1 AND m.is_active`
	if want != "" {
		if !isUUID(want) {
			want = "00000000-0000-0000-0000-000000000000"
		}
		rows, err = s.DB.Query(r.Context(), cols+` AND m.isp_id = $2 LIMIT 1`, r.User.ID, want)
	} else {
		rows, err = s.DB.Query(r.Context(), cols+` LIMIT 2`, r.User.ID)
	}
	if err != nil {
		return nil, err
	}
	var role string
	n := 0
	for rows.Next() {
		n++
		if err := rows.Scan(append([]any{&role}, dest...)...); err != nil {
			rows.Close()
			return nil, err
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	switch {
	case n > 1:
		return nil, Fail(403, "isp_required", "Choose an ISP workspace (X-ISP-ID header).")
	case n == 0:
		return nil, Fail(403, "no_isp_access", "You don't have access to this ISP.")
	case isp.Status == "suspended":
		return nil, Fail(403, "isp_suspended", "This ISP account is suspended. Contact Syltech support.")
	case isp.trialOver() && !openWhenLocked(r):
		return nil, Fail(403, "trial_ended", "Your free trial has ended. Pay Syltech to continue (Settings → Billing).")
	}
	t := &Tenant{ISP: isp, Role: role}
	if err := s.roleCheck(r, t, only); err != nil {
		return nil, err
	}
	r.Ten = t
	return t, nil
}

func (s *Server) roleCheck(r *Request, t *Tenant, only []string) error {
	if len(only) > 0 && !contains(only, t.Role) {
		return Fail(403, "role_forbidden", "Your role doesn't allow this action.")
	}
	if !ispAllowed(t.Role, r.Method, apiPath(r)) {
		return Fail(403, "role_forbidden", "Your role doesn't include this part of the dashboard.")
	}
	return nil
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

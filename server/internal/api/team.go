package api

// Settings → Team (an ISP's staff; the paid "team" add-on, owners and admins only) and Platform → Staff
// (Syltech's own team; super admins only, by the platform sections table). New people get a three-day
// set-password link by email; someone who already has a sign-in just gets access. Changing access or re-sending
// a link bumps token_version, so older links and sessions stop working.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"syltech/internal/messages"
)

var (
	teamRoles  = []string{admin, ispSupport, ispFinance, technician}
	staffRoles = []string{roleSuper, roleNetwork, roleTech, roleSupport, roleFinance}
)

func (s *Server) teamRoutes() {
	s.handle("GET /isp/team", ispAuth, s.team)
	s.handle("POST /isp/team", ispAuth, s.inviteMember)
	s.handle("PATCH /isp/team/{id}", ispAuth, s.updateMember)
	s.handle("POST /isp/team/{id}/link", ispAuth, s.memberLink)
	s.handle("GET /platform/staff", platAuth, s.staff)
	s.handle("POST /platform/staff", platAuth, s.inviteStaff)
	s.handle("PATCH /platform/staff/{id}", platAuth, s.updateStaff)
	s.handle("POST /platform/staff/{id}/link", platAuth, s.staffLink)
}

// ---- shared ---------------------------------------------------------------------------------------------------

type inviteIn struct {
	Email    *string `json:"email"`
	FullName *string `json:"full_name"`
	Role     *string `json:"role"`
}

// check reports every bad field at once, as Django does; the email comes back lowercased, the name tidied.
func (in inviteIn) check(allowed []string) (string, string, error) {
	fields := map[string]string{}
	var addr string
	switch {
	case in.Email == nil:
		fields["email"] = "Field required"
	default:
		a, e := email("email", *in.Email)
		if e != nil || reservedDomain(a) {
			fields["email"] = "value is not a valid email address"
		}
		addr = a
	}
	switch {
	case in.FullName == nil:
		fields["full_name"] = "Field required"
	default:
		if e := required("full_name", *in.FullName, 2, 150); e != nil {
			fields["full_name"] = e.Message
		}
	}
	switch {
	case in.Role == nil:
		fields["role"] = "Field required"
	case !contains(allowed, *in.Role):
		fields["role"] = "Input should be " + quoteList(allowed)
	}
	if len(fields) > 0 {
		var first string
		for _, k := range []string{"email", "full_name", "role"} {
			if m, ok := fields[k]; ok {
				first = m
				break
			}
		}
		return "", "", Fail(422, "validation_error", first).With(map[string]any{"fields": fields})
	}
	return addr, strings.Join(strings.Fields(*in.FullName), " "), nil
}

type accessPatch struct {
	Role   *string `json:"role"`
	Active *bool   `json:"is_active"`
}

func (p accessPatch) check(allowed []string) error {
	if p.Role != nil && !contains(allowed, *p.Role) {
		return invalid("role", "Input should be "+quoteList(allowed))
	}
	return nil
}

// reservedDomain: special-use names (RFC 6761) that can never receive mail; Django's validator refuses them.
func reservedDomain(addr string) bool {
	host := strings.ToLower(addr[strings.LastIndexByte(addr, '@')+1:])
	for _, tld := range []string{"arpa", "invalid", "local", "localhost", "onion", "test"} {
		if host == tld || strings.HasSuffix(host, "."+tld) {
			return true
		}
	}
	return false
}

// quoteList: 'a', 'b' or 'c' (pydantic's wording for a Literal).
func quoteList(vs []string) string {
	q := make([]string, len(vs))
	for i, v := range vs {
		q[i] = "'" + v + "'"
	}
	if len(q) == 1 {
		return q[0]
	}
	return strings.Join(q[:len(q)-1], ", ") + " or " + q[len(q)-1]
}

// unusablePassword is Django's "no password yet" marker: never matches any password.
func unusablePassword() string {
	p, _ := randomFrom("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789", 40)
	return "!" + p
}

func userLabel(fullName, addr string) string {
	if n := strings.TrimSpace(fullName); n != "" {
		return n
	}
	return addr
}

// bumpVersion ends the person's sessions and earlier links; it returns the new version for a fresh link.
func bumpVersion(ctx context.Context, q pgx.Tx, id string) (int, error) {
	var v int
	err := q.QueryRow(ctx, `UPDATE accounts_user SET token_version = token_version + 1 WHERE id = $1 RETURNING token_version`, id).Scan(&v)
	return v, err
}

func byName(r *Request, fallback string) string {
	if r.User != nil && strings.TrimSpace(r.User.FullName) != "" {
		return r.User.FullName
	}
	return fallback
}

// ---- Settings → Team ----------------------------------------------------------------------------------------

type member struct {
	UserID    string `json:"user_id"`
	Email     string `json:"email"`
	FullName  string `json:"full_name"`
	Role      string `json:"role"`
	RoleLabel string `json:"role_label"`
	Active    bool   `json:"is_active"`
	Joined    bool   `json:"joined"`
	LastLogin *Time  `json:"last_login"`
	You       bool   `json:"you"`

	memberActive bool
	version      int
}

const memberCols = `u.id::text, u.email, u.full_name, m.role, m.is_active, u.is_active, u.password, u.last_login, u.token_version
	FROM tenancy_membership m JOIN accounts_user u ON u.id = m.user_id`

func scanMember(row pgx.Row, me string) (*member, error) {
	m := &member{}
	var userActive bool
	var pw string
	var last *time.Time
	if err := row.Scan(&m.UserID, &m.Email, &m.FullName, &m.Role, &m.memberActive, &userActive, &pw, &last, &m.version); err != nil {
		return nil, err
	}
	m.RoleLabel, m.Active, m.Joined, m.LastLogin, m.You = ispRoleNames[m.Role], m.memberActive && userActive, usable(pw), timePtr(last), m.UserID == me
	return m, nil
}

func addonOn(isp *ISP, name string) bool {
	var addons map[string]any
	_ = json.Unmarshal(isp.Addons, &addons)
	return truthy(addons[name])
}

var errTeamOff = func() *Error { return Fail(400, "addon_off", "Switch on Team in Settings → General first.") }

func (s *Server) team(r *Request) (int, any, error) {
	t, err := s.tenant(r, owner, admin)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	// owner first, then active people, each in the order they joined
	rows, err := s.DB.Query(ctx, `SELECT `+memberCols+` WHERE m.isp_id = $1
		ORDER BY m.role <> 'owner', NOT m.is_active, m.created_at LIMIT 300`, t.ISP.ID)
	if err != nil {
		return 0, nil, err
	}
	members := []*member{}
	billed := 0
	for rows.Next() {
		m, err := scanMember(rows, r.User.ID)
		if err != nil {
			rows.Close()
			return 0, nil, err
		}
		if m.memberActive && m.Role != owner {
			billed++
		}
		members = append(members, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	rate, currency := "0.00", "KES"
	_ = s.DB.QueryRow(ctx, `SELECT staff_monthly_fee::text, currency FROM billing_addonpricing WHERE id = 1`).Scan(&rate, &currency)
	return 200, map[string]any{"enabled": addonOn(t.ISP, "team"), "rate": rate, "currency": currency, "billed": billed,
		"members": members}, nil
}

func (s *Server) inviteMember(r *Request) (int, any, error) {
	t, err := s.tenant(r, owner, admin)
	if err != nil {
		return 0, nil, err
	}
	var in inviteIn
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	addr, name, err := in.check(teamRoles)
	if err != nil {
		return 0, nil, err
	}
	if !addonOn(t.ISP, "team") {
		return 0, nil, errTeamOff()
	}
	if *in.Role == admin && t.Role != owner {
		return 0, nil, Fail(403, "permission_denied", "Only the owner can add another admin.")
	}
	ctx := r.Context()
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback(ctx)
	var uid, fullName, pw string
	var platform bool
	var version int
	err = tx.QueryRow(ctx, `SELECT id::text, full_name, password, is_platform_admin, token_version FROM accounts_user
		WHERE lower(email) = $1 LIMIT 1 FOR UPDATE`, addr).Scan(&uid, &fullName, &pw, &platform, &version)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		uid, fullName, pw = "", name, unusablePassword()
		if err := tx.QueryRow(ctx, `INSERT INTO accounts_user (id, password, is_superuser, email, full_name, phone, is_active,
			is_staff, is_platform_admin, date_joined, token_version, tour, platform_role)
			VALUES (gen_random_uuid(), $1, false, $2, $3, '', true, false, false, now(), 0, '{}', '') RETURNING id::text`,
			pw, addr, name).Scan(&uid); err != nil {
			return 0, nil, err
		}
	case err != nil:
		return 0, nil, err
	case platform:
		return 0, nil, conflict("platform_account", "That email belongs to a Syltech platform account. Use another email.")
	default:
		var elsewhere bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tenancy_membership WHERE user_id = $1 AND is_active AND isp_id <> $2)`,
			uid, t.ISP.ID).Scan(&elsewhere); err != nil {
			return 0, nil, err
		}
		if elsewhere {
			// one sign-in, one business for now: the dashboard has no workspace switcher yet
			return 0, nil, conflict("other_workspace", "That email already uses Syltech for another business. Ask them for a different email.")
		}
	}
	var role string
	var active bool
	err = tx.QueryRow(ctx, `SELECT role, is_active FROM tenancy_membership WHERE user_id = $1 AND isp_id = $2`, uid, t.ISP.ID).Scan(&role, &active)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if _, err := tx.Exec(ctx, `INSERT INTO tenancy_membership (created_at, updated_at, role, is_active, isp_id, user_id)
			VALUES (now(), now(), $1, true, $2, $3)`, *in.Role, t.ISP.ID, uid); err != nil {
			return 0, nil, err
		}
	case err != nil:
		return 0, nil, err
	case active:
		return 0, nil, conflict("already_member", "They're already on your team.")
	case role == owner:
		return 0, nil, conflict("owner", "That's the owner's account.")
	default: // someone who left and is coming back
		if _, err := tx.Exec(ctx, `UPDATE tenancy_membership SET role = $1, is_active = true, updated_at = now()
			WHERE user_id = $2 AND isp_id = $3`, *in.Role, uid, t.ISP.ID); err != nil {
			return 0, nil, err
		}
	}
	if err := s.auditIn(r, tx, "isp.staff_invited", &t.ISP.ID, "User", uid, userLabel(fullName, addr), map[string]any{"role": *in.Role}); err != nil {
		return 0, nil, err
	}
	var token any
	if !usable(pw) {
		tk := s.MakeInvite(uid, version, scopeISP)
		if err := s.queueInviteIn(ctx, tx, addr, fullName, scopeISP, tk, t.ISP.Name, ispRoleNames[*in.Role], byName(r, t.ISP.Name)); err != nil {
			return 0, nil, err
		}
		token = tk
	}
	m, err := scanMember(tx.QueryRow(ctx, `SELECT `+memberCols+` WHERE m.isp_id = $1 AND m.user_id = $2`, t.ISP.ID, uid), r.User.ID)
	if err != nil {
		return 0, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, nil, err
	}
	return 201, map[string]any{"member": m, "token": token}, nil
}

// queueInviteIn queues the set-password email (accounts/invites.py send_invite_email) in the same transaction as
// the access it grants.
func (s *Server) queueInviteIn(ctx context.Context, tx pgx.Tx, to, fullName, sc, token, workspace, role, by string) error {
	path := "/join"
	if sc == scopePlatform {
		path = "/platform/join"
	}
	hi := ""
	if first := strings.SplitN(fullName, " ", 2)[0]; first != "" {
		hi = "Hi " + first + ","
	}
	_, err := messages.QueueEmail(ctx, tx, messages.Email{To: to, Kind: "invite",
		Subject: "You've been added to " + workspace + " on Syltech", Title: "Welcome to " + workspace,
		Lines: []string{hi, by + " added you as " + role + ". Choose a password to start; you'll sign in with " + to + ".",
			"The link works once and expires in 3 days. If it has expired, ask for a new one."},
		Button: &[2]string{"Choose your password", strings.TrimRight(s.Cfg.SiteURL, "/") + path + "?t=" + token},
		Footer: "Didn't expect this? You can ignore this email."})
	return err
}

// teamMember: someone on this ISP's team whose access the caller may change.
func (s *Server) teamMember(r *Request, q pgx.Tx, t *Tenant) (*member, error) {
	id := r.PathValue("id")
	if !isUUID(id) {
		return nil, invalid("path.user_id", "Input should be a valid UUID")
	}
	m, err := scanMember(q.QueryRow(r.Context(), `SELECT `+memberCols+` WHERE m.isp_id = $1 AND m.user_id = $2 FOR UPDATE OF m`,
		t.ISP.ID, id), r.User.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("Not on your team.")
	}
	if err != nil {
		return nil, err
	}
	if m.Role == owner {
		return nil, Fail(403, "permission_denied", "The owner's access can't be changed here.")
	}
	if m.Role == admin && t.Role != owner {
		return nil, Fail(403, "permission_denied", "Only the owner can change an admin.")
	}
	return m, nil
}

func (s *Server) updateMember(r *Request) (int, any, error) {
	t, err := s.tenant(r, owner, admin)
	if err != nil {
		return 0, nil, err
	}
	var p accessPatch
	if !isUUID(r.PathValue("id")) {
		return 0, nil, invalid("path.user_id", "Input should be a valid UUID")
	}
	if err := r.decode(&p); err != nil {
		return 0, nil, err
	}
	if err := p.check(teamRoles); err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback(ctx)
	m, err := s.teamMember(r, tx, t)
	if err != nil {
		return 0, nil, err
	}
	if m.You {
		return 0, nil, Fail(400, "self", "Ask the owner to change your own access.")
	}
	if p.Role != nil && *p.Role == admin && t.Role != owner {
		return 0, nil, Fail(403, "permission_denied", "Only the owner can make someone an admin.")
	}
	if p.Active != nil && *p.Active && !m.memberActive && !addonOn(t.ISP, "team") {
		return 0, nil, errTeamOff()
	}
	changes := map[string]any{}
	if p.Role != nil && *p.Role != m.Role {
		changes["role"] = []string{m.Role, *p.Role}
		m.Role = *p.Role
	}
	if p.Active != nil && *p.Active != m.memberActive {
		changes["active"] = *p.Active
		m.memberActive = *p.Active
	}
	if len(changes) > 0 {
		if _, err := tx.Exec(ctx, `UPDATE tenancy_membership SET role = $1, is_active = $2, updated_at = now()
			WHERE isp_id = $3 AND user_id = $4`, m.Role, m.memberActive, t.ISP.ID, m.UserID); err != nil {
			return 0, nil, err
		}
		if err := s.auditIn(r, tx, "isp.staff_changed", &t.ISP.ID, "User", m.UserID, userLabel(m.FullName, m.Email), changes); err != nil {
			return 0, nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, nil, err
	}
	m, err = scanMember(s.DB.QueryRow(ctx, `SELECT `+memberCols+` WHERE m.isp_id = $1 AND m.user_id = $2`, t.ISP.ID, m.UserID), r.User.ID)
	return 200, m, err
}

func (s *Server) memberLink(r *Request) (int, any, error) {
	t, err := s.tenant(r, owner, admin)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback(ctx)
	m, err := s.teamMember(r, tx, t)
	if err != nil {
		return 0, nil, err
	}
	if !m.memberActive {
		return 0, nil, Fail(400, "inactive", "Give them access again first.")
	}
	if m.Joined {
		return 0, nil, Fail(400, "already_joined", "They've already set a password and can sign in.")
	}
	v, err := bumpVersion(ctx, tx, m.UserID)
	if err != nil {
		return 0, nil, err
	}
	tk := s.MakeInvite(m.UserID, v, scopeISP)
	if err := s.queueInviteIn(ctx, tx, m.Email, m.FullName, scopeISP, tk, t.ISP.Name, ispRoleNames[m.Role], byName(r, t.ISP.Name)); err != nil {
		return 0, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, nil, err
	}
	return 200, map[string]any{"member": m, "token": tk}, nil
}

// ---- Platform → Staff ---------------------------------------------------------------------------------------

type staffer struct {
	ID         string `json:"id"`
	Email      string `json:"email"`
	FullName   string `json:"full_name"`
	Role       string `json:"role"`
	RoleLabel  string `json:"role_label"`
	Active     bool   `json:"is_active"`
	Joined     bool   `json:"joined"`
	LastLogin  *Time  `json:"last_login"`
	DateJoined Time   `json:"date_joined"`
}

// Superusers (Syltech's engineering accounts) sit above super admin: they never appear here, so nobody in the
// console can see, change or remove them.
const staffCols = `id::text, email, full_name, platform_role, is_active, password, last_login, date_joined
	FROM accounts_user WHERE is_platform_admin AND NOT is_superuser`

func scanStaffer(row pgx.Row) (*staffer, error) {
	u := &staffer{}
	var pw string
	var last *time.Time
	var joined time.Time
	if err := row.Scan(&u.ID, &u.Email, &u.FullName, &u.Role, &u.Active, &pw, &last, &joined); err != nil {
		return nil, err
	}
	u.RoleLabel, u.Joined, u.LastLogin, u.DateJoined = platformRoleNames[u.Role], usable(pw), timePtr(last), Time(joined)
	return u, nil
}

func (s *Server) staff(r *Request) (int, any, error) {
	rows, err := s.DB.Query(r.Context(), `SELECT `+staffCols+` ORDER BY is_active DESC, full_name LIMIT 500`)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	out := []*staffer{}
	for rows.Next() {
		u, err := scanStaffer(rows)
		if err != nil {
			return 0, nil, err
		}
		out = append(out, u)
	}
	return 200, out, rows.Err()
}

func (s *Server) inviteStaff(r *Request) (int, any, error) {
	var in inviteIn
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	addr, name, err := in.check(staffRoles)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	var platform bool
	err = s.DB.QueryRow(ctx, `SELECT is_platform_admin FROM accounts_user WHERE lower(email) = $1 LIMIT 1`, addr).Scan(&platform)
	switch {
	case err == nil && platform:
		return 0, nil, conflict("already_staff", "They're already on the Syltech team.")
	case err == nil:
		return 0, nil, conflict("isp_account", "This email already has an ISP account. Platform accounts are separate: use another email.")
	case !errors.Is(err, pgx.ErrNoRows):
		return 0, nil, err
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback(ctx)
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO accounts_user (id, password, is_superuser, email, full_name, phone, is_active,
		is_staff, is_platform_admin, date_joined, token_version, tour, platform_role)
		VALUES (gen_random_uuid(), $1, false, $2, $3, '', true, false, true, now(), 0, '{}', $4) RETURNING id::text`,
		unusablePassword(), addr, name, *in.Role).Scan(&id); err != nil {
		if isUniqueViolation(err) { // the same email, twice at once
			return 0, nil, conflict("already_staff", "They're already on the Syltech team.")
		}
		return 0, nil, err
	}
	if err := s.auditIn(r, tx, "platform.staff_invited", nil, "User", id, userLabel(name, addr), map[string]any{"role": *in.Role}); err != nil {
		return 0, nil, err
	}
	tk := s.MakeInvite(id, 0, scopePlatform)
	if err := s.queueInviteIn(ctx, tx, addr, name, scopePlatform, tk, "the Syltech console", platformRoleNames[*in.Role],
		byName(r, "A Syltech admin")); err != nil {
		return 0, nil, err
	}
	u, err := scanStaffer(tx.QueryRow(ctx, `SELECT `+staffCols+` AND id = $1`, id))
	if err != nil {
		return 0, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, nil, err
	}
	return 201, map[string]any{"staff": u, "token": tk}, nil
}

func staffID(r *Request) (string, error) {
	id := r.PathValue("id")
	if !isUUID(id) {
		return "", invalid("path.staff_id", "Input should be a valid UUID")
	}
	return id, nil
}

func (s *Server) updateStaff(r *Request) (int, any, error) {
	id, err := staffID(r)
	if err != nil {
		return 0, nil, err
	}
	var p accessPatch
	if err := r.decode(&p); err != nil {
		return 0, nil, err
	}
	if err := p.check(staffRoles); err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback(ctx)
	u, err := scanStaffer(tx.QueryRow(ctx, `SELECT `+staffCols+` AND id = $1 FOR UPDATE`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, notFound("No such staff member.")
	}
	if err != nil {
		return 0, nil, err
	}
	losingSuper := u.Role == roleSuper && ((p.Role != nil && *p.Role != roleSuper) || (p.Active != nil && !*p.Active))
	if losingSuper {
		// lock the other super admins too, so two people can't demote each other at once
		var others int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM (SELECT 1 FROM accounts_user WHERE is_platform_admin AND NOT is_superuser
			AND is_active AND platform_role = 'super_admin' AND id <> $1 FOR UPDATE) o`, id).Scan(&others); err != nil {
			return 0, nil, err
		}
		if others == 0 {
			return 0, nil, Fail(400, "last_super_admin", "Keep at least one active super admin.")
		}
	}
	if id == r.User.ID && p.Active != nil && !*p.Active {
		return 0, nil, Fail(400, "self", "You can't remove your own access.")
	}
	if id == r.User.ID && p.Role != nil && *p.Role != u.Role {
		return 0, nil, Fail(400, "self", "You can't change your own role. Ask another super admin.")
	}
	changes := map[string]any{}
	if p.Role != nil && *p.Role != u.Role {
		changes["role"] = []string{u.Role, *p.Role}
		u.Role, u.RoleLabel = *p.Role, platformRoleNames[*p.Role]
	}
	if p.Active != nil && *p.Active != u.Active {
		changes["active"] = *p.Active
		u.Active = *p.Active
	}
	if len(changes) > 0 {
		// new permissions apply at once: their sessions end, so the next request gets the new menu
		if _, err := tx.Exec(ctx, `UPDATE accounts_user SET platform_role = $1, is_active = $2, token_version = token_version + 1
			WHERE id = $3`, u.Role, u.Active, id); err != nil {
			return 0, nil, err
		}
		if err := s.auditIn(r, tx, "platform.staff_changed", nil, "User", id, userLabel(u.FullName, u.Email), changes); err != nil {
			return 0, nil, err
		}
	}
	return 200, u, tx.Commit(ctx)
}

func (s *Server) staffLink(r *Request) (int, any, error) {
	id, err := staffID(r)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback(ctx)
	u, err := scanStaffer(tx.QueryRow(ctx, `SELECT `+staffCols+` AND id = $1 FOR UPDATE`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, notFound("No such staff member.")
	}
	if err != nil {
		return 0, nil, err
	}
	if !u.Active {
		return 0, nil, Fail(400, "inactive", "Give them access again first.")
	}
	v, err := bumpVersion(ctx, tx, id)
	if err != nil {
		return 0, nil, err
	}
	if err := s.auditIn(r, tx, "platform.staff_link", nil, "User", id, userLabel(u.FullName, u.Email), nil); err != nil {
		return 0, nil, err
	}
	tk := s.MakeInvite(id, v, scopePlatform)
	if err := s.queueInviteIn(ctx, tx, u.Email, u.FullName, scopePlatform, tk, "the Syltech console", u.RoleLabel,
		byName(r, "A Syltech admin")); err != nil {
		return 0, nil, err
	}
	return 200, map[string]any{"staff": u, "token": tk}, tx.Commit(ctx)
}

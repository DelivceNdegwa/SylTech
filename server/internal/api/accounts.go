package api

// Signing in and out, the signed-in person's profile, invitations and password resets, for both sides: the ISP
// dashboard (/auth) and Syltech's console (/platform-auth). apps/accounts/api.py.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/mail"
	"sort"
	"strconv"
	"strings"
	"time"

	"syltech/internal/messages"
)

func (s *Server) routes() {
	for _, sc := range []string{scopeISP, scopePlatform} {
		base, auth := "/auth", ispAuth
		if sc == scopePlatform {
			base, auth = "/platform-auth", platAuth
		}
		s.handle("POST "+base+"/login", public, s.login(sc))
		s.handle("POST "+base+"/refresh", public, s.refresh(sc))
		s.handle("POST "+base+"/logout", public, s.logout(sc))
		s.handle("GET "+base+"/me", auth, s.me)
		s.handle("PUT "+base+"/me/tour", auth, s.saveTour)
		s.handle("GET "+base+"/join", public, s.inviteInfo(sc))
		s.handle("POST "+base+"/join", public, s.join(sc))
		s.handle("POST "+base+"/password/forgot", public, s.forgot(sc))
		s.handle("POST "+base+"/password/reset", public, s.reset(sc))
	}
	s.handle("GET /auth/csrf", public, s.csrf)
	s.handle("PATCH /auth/me", ispAuth, s.updateMe)
	s.handle("POST /auth/password-check", public, s.passwordCheck)
	s.paymentRoutes()
	s.notificationRoutes()
	s.geoRoutes()
	s.activityRoutes()
	s.healthRoutes()
	s.portalRoutes()
	s.customerRoutes()
	s.packageRoutes()
	s.supportRoutes()
	s.voucherRoutes()
	s.subscriberRoutes()
	s.deviceRoutes()
	s.analyticsRoutes()
	s.teamRoutes()
	s.securityRoutes()
	s.ispRoutes()
	s.platformRoutes()
	s.billingRoutes()
	s.contentRoutes()
	s.smsRoutes()
	s.paySettingsRoutes()
	s.exportRoutes()
	s.devRoutes()
	s.routerRoutes()
	s.availabilityRoutes()
}

var ok = map[string]bool{"ok": true}

// ---- input checks ------------------------------------------------------------------------------------------

func required(field, v string, min, max int) *Error {
	n := len([]rune(v))
	switch {
	case n < min:
		return invalid(field, "String should have at least "+itoa(min)+" characters")
	case n > max:
		return invalid(field, "String should have at most "+itoa(max)+" characters")
	}
	return nil
}

func itoa(n int) string { return strconv.Itoa(n) }

// email: a valid address, lowercased (as accounts are stored).
func email(field, v string) (string, *Error) {
	v = strings.TrimSpace(v)
	a, err := mail.ParseAddress(v)
	at := strings.LastIndexByte(v, '@')
	if err != nil || a.Address != v || at < 1 || !strings.Contains(v[at:], ".") || len(v) > 254 {
		return "", invalid(field, "value is not a valid email address: The email address is not valid.")
	}
	return strings.ToLower(v), nil
}

const phoneHelp = "Kenyan mobile number, e.g. 0712345678 or +254712345678"

// normalizePhone: any common way of writing a Kenyan mobile number becomes +2547XXXXXXXX.
func normalizePhone(v string) (string, bool) {
	var d strings.Builder
	for _, c := range v {
		if c >= '0' && c <= '9' {
			d.WriteRune(c)
		}
	}
	digits := d.String()
	switch {
	case strings.HasPrefix(digits, "0") && len(digits) == 10:
		digits = "254" + digits[1:]
	case len(digits) == 9 && (digits[0] == '1' || digits[0] == '7'):
		digits = "254" + digits
	}
	if !strings.HasPrefix(digits, "254") || len(digits) != 12 || (digits[3] != '1' && digits[3] != '7') {
		return "", false
	}
	return "+" + digits, true
}

// ---- audit -------------------------------------------------------------------------------------------------

func (s *Server) audit(ctx context.Context, r *Request, action, actor string, isp *string, payload map[string]any) error {
	if payload == nil {
		payload = map[string]any{}
	}
	if r.Ten != nil && r.Ten.Assisting {
		payload["via"] = "Syltech"
	}
	var a *string
	if actor != "" {
		a = &actor
	}
	_, err := s.DB.Exec(ctx, `INSERT INTO audit_auditlog (action, actor_id, isp_id, target_type, target_id, target_label, payload, ip_address, created_at)
		VALUES ($1, $2, $3, '', '', '', $4, NULLIF($5, '')::inet, now())`, action, a, isp, payload, r.ip)
	return err
}

// ---- the signed-in person ----------------------------------------------------------------------------------

func (s *Server) userOut(r *Request, u *User) (map[string]any, error) {
	rows, err := s.DB.Query(r.Context(), `SELECT m.isp_id::text, i.name, i.slug, m.role FROM tenancy_membership m
		JOIN tenancy_isp i ON i.id = m.isp_id WHERE m.user_id = $1 AND m.is_active ORDER BY m.created_at`, u.ID)
	if err != nil {
		return nil, err
	}
	members := []map[string]string{}
	for rows.Next() {
		var id, name, slug, role string
		if err := rows.Scan(&id, &name, &slug, &role); err != nil {
			rows.Close()
			return nil, err
		}
		members = append(members, map[string]string{"isp_id": id, "isp_name": name, "isp_slug": slug, "role": role})
	}
	rows.Close()
	platform := map[string]string{}
	if u.PlatformAdmin {
		if u.PlatformRole == roleSuper {
			for _, sec := range platformSections {
				platform[sec.name] = "write"
			}
		} else {
			platform = access(platformSections, u.PlatformRole)
		}
	}
	tour := u.Tour
	if len(tour) == 0 || string(tour) == "null" {
		tour = json.RawMessage("{}")
	}
	return map[string]any{"id": u.ID, "email": u.Email, "full_name": u.FullName, "phone": u.Phone,
		"is_platform_admin": u.PlatformAdmin, "tour": tour, "platform_role": u.PlatformRole,
		"platform_access": platform, "memberships": members}, rows.Err()
}

func (s *Server) me(r *Request) (int, any, error) {
	out, err := s.userOut(r, r.User)
	return 200, out, err
}

func (s *Server) updateMe(r *Request) (int, any, error) {
	var in struct {
		FullName *string `json:"full_name"`
		Phone    *string `json:"phone"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	u := r.User
	var changed []string
	if in.FullName != nil {
		if e := required("full_name", *in.FullName, 2, 150); e != nil {
			return 0, nil, e
		}
		name := strings.Join(strings.Fields(*in.FullName), " ")
		if len([]rune(name)) < 2 {
			return 0, nil, invalid("full_name", "Enter your name.")
		}
		if name != u.FullName {
			u.FullName = name
			changed = append(changed, "full_name")
		}
	}
	if in.Phone != nil {
		if e := required("phone", *in.Phone, 0, 20); e != nil {
			return 0, nil, e
		}
		phone := *in.Phone
		if phone != "" {
			p, ok := normalizePhone(phone)
			if !ok {
				return 0, nil, invalid("phone", "Enter a valid "+phoneHelp+".")
			}
			phone = p
		}
		if phone != u.Phone {
			u.Phone = phone
			changed = append(changed, "phone")
		}
	}
	if len(changed) > 0 {
		if _, err := s.DB.Exec(r.Context(), `UPDATE accounts_user SET full_name = $2, phone = $3 WHERE id = $1`, u.ID, u.FullName, u.Phone); err != nil {
			return 0, nil, err
		}
		if err := s.audit(r.Context(), r, "auth.profile_updated", u.ID, nil, map[string]any{"fields": changed}); err != nil {
			return 0, nil, err
		}
	}
	return s.me(r)
}

var tourChapters = set("start", "routers", "packages", "customers", "payments", "vouchers", "analytics", "tickets", "sms",
	"settings", "p_start", "p_inbox", "p_network", "p_isps", "p_money", "p_integrations", "p_content", "p_staff", "p_activity")

// saveTour remembers which guide chapters this person finished.
func (s *Server) saveTour(r *Request) (int, any, error) {
	var in struct {
		Done      []string `json:"done"`
		Dismissed bool     `json:"dismissed"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if len(in.Done) > 20 {
		return 0, nil, invalid("done", "List should have at most 20 items after validation")
	}
	seen := map[string]bool{}
	done := []string{}
	for i, c := range in.Done {
		if !tourChapters[c] {
			return 0, nil, invalid("done."+itoa(i), "Input should be one of the guide's chapters")
		}
		if !seen[c] {
			seen[c] = true
			done = append(done, c)
		}
	}
	sort.Strings(done)
	tour := map[string]any{"seen": time.Now().In(messages.Nairobi).Format("2006-01-02"), "done": done, "dismissed": in.Dismissed}
	_, err := s.DB.Exec(r.Context(), `UPDATE accounts_user SET tour = $2 WHERE id = $1`, r.User.ID, tour)
	return 200, ok, err
}

// ---- sessions ----------------------------------------------------------------------------------------------

func (s *Server) csrf(r *Request) (int, any, error) {
	s.ensureCSRF(r)
	return 200, ok, nil
}

func (s *Server) login(sc string) handler {
	return func(r *Request) (int, any, error) {
		var in struct{ Email, Password string }
		if err := r.decode(&in); err != nil {
			return 0, nil, err
		}
		addr, e := email("email", in.Email)
		if e != nil {
			return 0, nil, e
		}
		if e := required("password", in.Password, 1, 128); e != nil {
			return 0, nil, e
		}
		ipLimit, mailLimit, mailWindow, prefix := 30, 8, 5*time.Minute, "login"
		if sc == scopePlatform {
			ipLimit, mailLimit, mailWindow, prefix = 10, 5, 15*time.Minute, "plogin"
		}
		if err := r.limit(prefix+"-ip", r.ip, ipLimit, 5*time.Minute); err != nil {
			return 0, nil, err
		}
		if err := r.limit(prefix+"-email", addr, mailLimit, mailWindow); err != nil {
			return 0, nil, err
		}
		u, err := s.userByEmail(r, addr)
		if err != nil {
			return 0, nil, err
		}
		hash := dummyHash() // no such account: the same work, so the answer takes as long
		if u != nil {
			hash = u.Password
		}
		match, upgrade, err := s.checkPassword(r.Context(), in.Password, hash)
		if err != nil {
			return 0, nil, err
		}
		wrong := Fail(401, "invalid_credentials", "Incorrect email or password.")
		if u == nil || !match || !u.Active {
			return 0, nil, wrong
		}
		if sc == scopePlatform && !u.PlatformAdmin {
			return 0, nil, wrong // says nothing about whether the account exists
		}
		if sc == scopeISP && u.PlatformAdmin {
			return 0, nil, Fail(403, "use_platform_login", "This is a Syltech platform account. Sign in at /platform/login.")
		}
		if upgrade { // an older hash: store it as Argon2id now that we have the password
			if h, err := s.hashPassword(r.Context(), in.Password); err == nil {
				_, _ = s.DB.Exec(r.Context(), `UPDATE accounts_user SET password = $2 WHERE id = $1`, u.ID, h)
			}
		}
		if _, err := s.DB.Exec(r.Context(), `UPDATE accounts_user SET last_login = now() WHERE id = $1`, u.ID); err != nil {
			return 0, nil, err
		}
		if sc == scopePlatform {
			err = s.audit(r.Context(), r, "auth.platform_login", u.ID, nil, nil)
		} else {
			var isp *string // shown in their workspace's activity log
			_ = s.DB.QueryRow(r.Context(), `SELECT isp_id::text FROM tenancy_membership WHERE user_id = $1 AND is_active ORDER BY id LIMIT 1`, u.ID).Scan(&isp)
			err = s.audit(r.Context(), r, "auth.login", u.ID, isp, nil)
		}
		if err != nil {
			return 0, nil, err
		}
		out, err := s.issue(r, u, sc)
		return 200, out, err
	}
}

// refresh swaps the refresh cookie for a new pair (rotation).
func (s *Server) refresh(sc string) handler {
	return func(r *Request) (int, any, error) {
		var u *User
		c, valid := s.verify(r.cookie(scopes[sc].refresh), "refresh", sc)
		if valid {
			var err error
			if u, err = s.userByID(r, c.Sub); err != nil {
				return 0, nil, err
			}
		}
		if u == nil || u.TokenVersion != c.Ver || u.PlatformAdmin != (sc == scopePlatform) {
			s.clearCookies(r, sc)
			msg := "Your session has expired. Please sign in again."
			if sc == scopePlatform {
				msg = "Your platform session has ended. Please sign in again."
			}
			return 0, nil, Fail(401, "session_expired", msg)
		}
		out, err := s.issue(r, u, sc)
		return 200, out, err
	}
}

func (s *Server) logout(sc string) handler {
	return func(r *Request) (int, any, error) {
		s.clearCookies(r, sc)
		return 200, ok, nil
	}
}

// ---- invitations ---------------------------------------------------------------------------------------------

const (
	inviteSalt   = "syltech.invite"
	inviteMaxAge = 3 * 24 * time.Hour
	resetSalt    = "syltech.reset"
	resetMaxAge  = time.Hour
)

type linkData struct {
	U string `json:"u"`
	V int    `json:"v"`
	S string `json:"s"`
	P string `json:"p,omitempty"`
}

// MakeInvite is a three-day link to set a password (accounts/invites.py make).
func (s *Server) MakeInvite(userID string, tokenVersion int, sc string) string {
	return s.signObject(inviteSalt, linkData{U: userID, V: tokenVersion, S: sc})
}

func (s *Server) readInvite(r *Request, token, sc string) (*User, error) {
	if err := r.limit("join-"+sc, r.ip, 20, 5*time.Minute); err != nil {
		return nil, err
	}
	var d linkData
	var u *User
	if s.readObject(inviteSalt, token, inviteMaxAge, &d) && d.S == sc {
		var err error
		if u, err = s.userByID(r, d.U); err != nil {
			return nil, err
		}
	}
	if u == nil || u.TokenVersion != d.V {
		return nil, Fail(400, "invite_invalid", "This invitation link has expired or was already used. Ask for a new one.")
	}
	return u, nil
}

func (s *Server) inviteInfo(sc string) handler {
	return func(r *Request) (int, any, error) {
		u, err := s.readInvite(r, r.URL.Query().Get("t"), sc)
		if err != nil {
			return 0, nil, err
		}
		out := map[string]string{"email": u.Email, "full_name": u.FullName, "workspace": "", "role": ""}
		if sc == scopePlatform {
			out["workspace"], out["role"] = "Syltech", platformRoleNames[u.PlatformRole]
			return 200, out, nil
		}
		var workspace, role string
		_ = s.DB.QueryRow(r.Context(), `SELECT i.name, m.role FROM tenancy_membership m JOIN tenancy_isp i ON i.id = m.isp_id
			WHERE m.user_id = $1 AND m.is_active ORDER BY m.created_at DESC LIMIT 1`, u.ID).Scan(&workspace, &role)
		out["workspace"], out["role"] = workspace, ispRoleNames[role]
		return 200, out, nil
	}
}

type tokenPassword struct{ Token, Password string }

func (in tokenPassword) check() *Error {
	if e := required("token", in.Token, 10, 600); e != nil {
		return e
	}
	return required("password", in.Password, 8, 128)
}

// setPassword stores a new password and bumps token_version: the link is spent and other sessions end.
func (s *Server) setPassword(r *Request, u *User, password string, verify bool) error {
	h, err := s.hashPassword(r.Context(), password)
	if err != nil {
		return err
	}
	q := `UPDATE accounts_user SET password = $2, token_version = token_version + 1 WHERE id = $1 RETURNING token_version, password`
	if verify {
		q = `UPDATE accounts_user SET password = $2, token_version = token_version + 1,
			email_verified_at = COALESCE(email_verified_at, now()) WHERE id = $1 RETURNING token_version, password`
	}
	return s.DB.QueryRow(r.Context(), q, u.ID, h).Scan(&u.TokenVersion, &u.Password)
}

func (s *Server) join(sc string) handler {
	return func(r *Request) (int, any, error) {
		var in tokenPassword
		if err := r.decode(&in); err != nil {
			return 0, nil, err
		}
		if e := in.check(); e != nil {
			return 0, nil, e
		}
		u, err := s.readInvite(r, in.Token, sc)
		if err != nil {
			return 0, nil, err
		}
		if p := passwordProblems(in.Password, [][2]string{{"email", u.Email}}); len(p) > 0 {
			return 0, nil, weak(p, false)
		}
		if err := s.setPassword(r, u, in.Password, true); err != nil {
			return 0, nil, err
		}
		if err := s.audit(r.Context(), r, "auth.invite_accepted", u.ID, nil, map[string]any{"scope": sc}); err != nil {
			return 0, nil, err
		}
		out, err := s.issue(r, u, sc)
		return 200, out, err
	}
}

// ---- forgotten passwords --------------------------------------------------------------------------------------

// fingerprint changes whenever the password does, so a reset link works once; it reveals nothing about it.
func fingerprint(hash string) string {
	sum := sha256.Sum256([]byte("reset:" + hash))
	return hex.EncodeToString(sum[:])[:16]
}

// forgot always gives the same answer, whether or not the email has an account.
func (s *Server) forgot(sc string) handler {
	return func(r *Request) (int, any, error) {
		var in struct{ Email string }
		if err := r.decode(&in); err != nil {
			return 0, nil, err
		}
		addr, e := email("email", in.Email)
		if e != nil {
			return 0, nil, e
		}
		if err := r.limit("forgot-ip-"+sc, r.ip, 10, 15*time.Minute); err != nil {
			return 0, nil, err
		}
		if err := r.limit("forgot-email-"+sc, addr, 3, 15*time.Minute); err != nil {
			return 0, nil, err
		}
		// any capitalisation of the address (a small table: staff only)
		u, err := scanUser(s.DB.QueryRow(r.Context(), `SELECT `+userCols+` FROM accounts_user u WHERE lower(u.email) = $1 AND u.is_active LIMIT 1`, addr))
		if err != nil || u == nil || !u.Active || u.PlatformAdmin != (sc == scopePlatform) || !usable(u.Password) {
			return 200, ok, err
		}
		path := "/reset"
		if sc == scopePlatform {
			path = "/platform/reset"
		}
		link := s.signObject(resetSalt, linkData{U: u.ID, V: u.TokenVersion, S: sc, P: fingerprint(u.Password)})
		hi := "Hi,"
		if first := strings.SplitN(u.FullName, " ", 2)[0]; first != "" {
			hi = "Hi " + first + ","
		}
		if _, err := messages.QueueEmail(r.Context(), s.DB, messages.Email{To: u.Email, Kind: "password_reset",
			Subject: "Reset your Syltech password", Title: "Reset your password",
			Lines:  []string{hi, "Someone (hopefully you) asked to reset the password for this Syltech account. The link works once, for one hour."},
			Button: &[2]string{"Choose a new password", strings.TrimRight(s.Cfg.SiteURL, "/") + path + "?t=" + link},
			Footer: "Didn't ask for this? Ignore this email; your password stays the same."}); err != nil {
			return 0, nil, err
		}
		return 200, ok, s.audit(r.Context(), r, "auth.password_reset_requested", u.ID, nil, map[string]any{"scope": sc})
	}
}

func (s *Server) reset(sc string) handler {
	return func(r *Request) (int, any, error) {
		var in tokenPassword
		if err := r.decode(&in); err != nil {
			return 0, nil, err
		}
		if e := in.check(); e != nil {
			return 0, nil, e
		}
		if err := r.limit("reset-"+sc, r.ip, 20, 15*time.Minute); err != nil {
			return 0, nil, err
		}
		var d linkData
		var u *User
		if s.readObject(resetSalt, in.Token, resetMaxAge, &d) {
			var err error
			if u, err = s.userByID(r, d.U); err != nil {
				return 0, nil, err
			}
		}
		if u == nil || d.S != sc || u.TokenVersion != d.V || fingerprint(u.Password) != d.P {
			return 0, nil, Fail(400, "reset_invalid", "This reset link has expired or was already used. Ask for a new one.")
		}
		if p := passwordProblems(in.Password, [][2]string{{"email", u.Email}}); len(p) > 0 {
			return 0, nil, weak(p, false)
		}
		if err := s.setPassword(r, u, in.Password, false); err != nil {
			return 0, nil, err
		}
		if err := s.audit(r.Context(), r, "auth.password_reset", u.ID, nil, map[string]any{"scope": sc}); err != nil {
			return 0, nil, err
		}
		out, err := s.issue(r, u, sc)
		return 200, out, err
	}
}

// passwordCheck: which sign-up rules a password passes, for the form's live checklist. Nothing is stored.
func (s *Server) passwordCheck(r *Request) (int, any, error) {
	var in struct {
		Password string `json:"password"`
		Email    string `json:"email"`
		FullName string `json:"full_name"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if e := required("password", in.Password, 0, 128); e != nil {
		return 0, nil, e
	}
	if err := r.limit("pwcheck", r.ip, 120, time.Minute); err != nil {
		return 0, nil, err
	}
	_, similar := tooSimilar(in.Password, [][2]string{{"email", strings.ToLower(strings.TrimSpace(in.Email))},
		{"full name", strings.TrimSpace(in.FullName)}})
	return 200, map[string]bool{"length": len([]rune(in.Password)) >= 8, "not_numeric": !isNumeric(in.Password),
		"not_common": !isCommon(in.Password), "not_personal": !similar}, nil
}

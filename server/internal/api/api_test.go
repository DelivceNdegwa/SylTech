package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// testdata/django.json was made by Django itself (signing.dumps, make_password, the validators, CSRF masking),
// so these tests prove the Go side reads and writes the same formats.
type vectors struct {
	Invite, Big, Argon, Pbkdf2, Masked string
	Cases                              []struct {
		Pw, Email, Name string
		Msgs            []string
		Personal        bool
	}
}

func load(t *testing.T) vectors {
	b, err := os.ReadFile("testdata/django.json")
	if err != nil {
		t.Fatal(err)
	}
	var v vectors
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func testServer() *Server {
	return New(nil, nil, Config{SigningKey: "jwt-test-key", SecretKey: "test-secret-key", AccessTTL: 15 * time.Minute,
		RefreshTTL: 14 * 24 * time.Hour, PlatformAccess: 10 * time.Minute, PlatformRefresh: 8 * time.Hour}, nil)
}

func TestDjangoFormats(t *testing.T) {
	v, s := load(t), testServer()
	ctx := context.Background()
	forever := 100 * 365 * 24 * time.Hour

	var d linkData
	if !s.readObject(inviteSalt, v.Invite, forever, &d) || d.U != "0b6f2c1e-5d0a-4c39-9a7e-2f1d3b4c5d6e" || d.V != 3 || d.S != "isp" {
		t.Fatalf("Django invite not read: %+v", d)
	}
	if s.readObject(resetSalt, v.Invite, forever, &d) {
		t.Fatal("an invite must not pass as a reset link")
	}
	if s.readObject(inviteSalt, v.Invite, time.Second, &d) {
		t.Fatal("old link accepted")
	}
	if !s.readObject(resetSalt, v.Big, forever, &d) || len(d.P) != 300 || !strings.Contains(v.Big[:2], ".") {
		t.Fatalf("compressed link not read")
	}
	tampered := strings.Replace(v.Invite, v.Invite[5:6], "x", 1)
	if tampered != v.Invite && s.readObject(inviteSalt, tampered, forever, &d) {
		t.Fatal("tampered link accepted")
	}
	mine := s.signObject(inviteSalt, linkData{U: "u1", V: 7, S: "platform"})
	if !s.readObject(inviteSalt, mine, time.Minute, &d) || d.U != "u1" || d.V != 7 {
		t.Fatal("own link not read back")
	}

	for _, enc := range []string{v.Argon, v.Pbkdf2} {
		ok, upgrade, err := s.checkPassword(ctx, "Correct horse 9", enc)
		if err != nil || !ok {
			t.Fatalf("%s: Django hash not accepted", enc[:8])
		}
		if upgrade != strings.HasPrefix(enc, "pbkdf2") {
			t.Fatalf("%s: upgrade=%v", enc[:8], upgrade)
		}
		if ok, _, _ := s.checkPassword(ctx, "correct horse 9", enc); ok {
			t.Fatal("wrong password accepted")
		}
	}
	h, err := s.hashPassword(ctx, "Another one 7")
	if err != nil || !strings.HasPrefix(h, "argon2$argon2id$v=19$m=102400,t=2,p=8$") {
		t.Fatalf("hash format: %s %v", h, err)
	}
	if ok, up, _ := s.checkPassword(ctx, "Another one 7", h); !ok || up {
		t.Fatal("own hash not verified")
	}
	for _, bad := range []string{"", "!unusable", "argon2$argon2id$v=19$m=99999999,t=2,p=8$c2FsdA$aGFzaA", "md5$x$y"} {
		if ok, _, _ := s.checkPassword(ctx, "x", bad); ok {
			t.Fatalf("%q accepted", bad)
		}
	}

	if got, ok := unmask(v.Masked); !ok || got != "abcdefghijklmnopqrstuvwxyzABCDEF" {
		t.Fatalf("CSRF unmask: %q", got)
	}

	for _, c := range v.Cases {
		got := passwordProblems(c.Pw, [][2]string{{"email", c.Email}})
		if strings.Join(got, "|") != strings.Join(c.Msgs, "|") {
			t.Errorf("%q: got %q, Django %q", c.Pw, got, c.Msgs)
		}
		_, similar := tooSimilar(c.Pw, [][2]string{{"email", c.Email}, {"full name", c.Name}})
		if similar == c.Personal {
			t.Errorf("%q: personal=%v, Django %v", c.Pw, !similar, c.Personal)
		}
	}
}

func TestTokens(t *testing.T) {
	s := testServer()
	now := time.Now().Unix()
	tok := s.sign(claims{Sub: "u", Typ: "access", Scp: scopeISP, Ver: 1, Iat: now, Exp: now + 60, Jti: "j"})
	if c, ok := s.verify(tok, "access", scopeISP); !ok || c.Sub != "u" {
		t.Fatal("valid token rejected")
	}
	for name, bad := range map[string]bool{
		"wrong scope": func() bool { _, ok := s.verify(tok, "access", scopePlatform); return ok }(),
		"wrong type":  func() bool { _, ok := s.verify(tok, "refresh", scopeISP); return ok }(),
		"expired": func() bool {
			_, ok := s.verify(s.sign(claims{Sub: "u", Typ: "access", Scp: scopeISP, Exp: now - 1}), "access", scopeISP)
			return ok
		}(),
		"other key": func() bool {
			o := testServer()
			o.Cfg.SigningKey = "else"
			_, ok := s.verify(o.sign(claims{Sub: "u", Typ: "access", Scp: scopeISP, Exp: now + 60}), "access", scopeISP)
			return ok
		}(),
		"alg none": func() bool {
			p := strings.Split(tok, ".")
			_, ok := s.verify(b64.EncodeToString([]byte(`{"alg":"none"}`))+"."+p[1]+".", "access", scopeISP)
			return ok
		}(),
		"changed body": func() bool {
			p := strings.Split(tok, ".")
			body := b64.EncodeToString([]byte(fmt.Sprintf(`{"sub":"admin","typ":"access","scp":"isp","exp":%d}`, now+60)))
			_, ok := s.verify(p[0]+"."+body+"."+p[2], "access", scopeISP)
			return ok
		}(),
	} {
		if bad {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestRoles(t *testing.T) {
	cases := []struct {
		role, method, path string
		platform, want     bool
	}{
		{roleFinance, "GET", "/platform/billing/invoices", true, true},
		{roleFinance, "POST", "/platform/tariff", true, true},
		{roleSupport, "POST", "/platform/billing/x", true, false},
		{roleTech, "GET", "/platform/something-new", true, false}, // unknown: super only
		{roleSuper, "DELETE", "/platform/something-new", true, true},
		{roleFinance, "PUT", "/platform/security/payment-mode", true, false},
		{roleTech, "PUT", "/platform/security/payment-mode", true, true},
		{technician, "GET", "/routers", false, true},
		{technician, "GET", "/isp/team", false, false},
		{technician, "PUT", "/subscribers/0b6f2c1e-5d0a-4c39-9a7e-2f1d3b4c5d6e/location", false, true},
		{technician, "PUT", "/subscribers/0b6f2c1e-5d0a-4c39-9a7e-2f1d3b4c5d6e", false, false},
		{ispFinance, "GET", "/isp/payments/settings", false, true},
		{ispSupport, "GET", "/isp/payments/settings", false, false},
		{ispSupport, "POST", "/isp/payments/transactions/x/retry", false, true},
		{ispSupport, "GET", "/notifications/prefs", false, false},
		{ispSupport, "GET", "/notifications", false, true},
		{owner, "DELETE", "/isp/team/1", false, true},
	}
	for _, c := range cases {
		got := ispAllowed(c.role, c.method, c.path)
		if c.platform {
			got = platformAllowed(c.role, c.method, c.path)
		}
		if got != c.want {
			t.Errorf("%s %s %s: %v", c.role, c.method, c.path, got)
		}
	}
	if a := access(ispSections, ispFinance); a["billing"] != "write" || a["routers"] != "" || a["overview"] != "read" {
		t.Errorf("finance menu: %v", a)
	}
}

func TestRateLimit(t *testing.T) {
	l := newLimiter()
	for i := range 3 {
		if !l.allow("k", 3, time.Minute) {
			t.Fatalf("attempt %d refused", i+1)
		}
	}
	if l.allow("k", 3, time.Minute) || !l.allow("other", 3, time.Minute) {
		t.Fatal("limit not per key")
	}
	if !l.allow("short", 1, time.Millisecond) || func() bool { time.Sleep(3 * time.Millisecond); return !l.allow("short", 1, time.Millisecond) }() {
		t.Fatal("window did not reset")
	}
}

// ---- the endpoints over HTTP, against the test database ---------------------------------------------------

type client struct {
	t    *testing.T
	base string
	hc   *http.Client
	csrf bool
}

func (c *client) do(method, path string, body any, hdr ...string) (int, map[string]any) {
	c.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = strings.NewReader(string(b))
	}
	req, _ := http.NewRequest(method, c.base+"/api/v1"+path, rd)
	req.Header.Set("Content-Type", "application/json")
	if c.csrf {
		u, _ := req.URL.Parse("/")
		for _, ck := range c.hc.Jar.Cookies(u) {
			if ck.Name == "csrftoken" {
				req.Header.Set("X-CSRFToken", ck.Value)
			}
		}
		req.Header.Set("Origin", c.base)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func code(body map[string]any) string {
	if e, ok := body["error"].(map[string]any); ok {
		return fmt.Sprint(e["code"])
	}
	return ""
}

func TestSignIn(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := New(db, nil, Config{SigningKey: "jwt-test-key", SecretKey: "test-secret-key", SiteURL: "https://example.test",
		AccessTTL: 15 * time.Minute, RefreshTTL: 14 * 24 * time.Hour, PlatformAccess: 10 * time.Minute, PlatformRefresh: 8 * time.Hour}, nil)
	s.handle("GET /isp/current", ispAuth, func(r *Request) (int, any, error) {
		ten, err := s.tenant(r)
		if err != nil {
			return 0, nil, err
		}
		return 200, map[string]any{"id": ten.ISP.ID, "role": ten.Role, "assist": ten.Assisting}, nil
	})
	srv := httptest.NewServer(s)
	defer srv.Close()

	var isp string
	if err := db.QueryRow(ctx, `SELECT id::text FROM tenancy_isp WHERE status = 'active'
		AND (paid_at IS NOT NULL OR trial_ends_at IS NULL OR trial_ends_at > now()) ORDER BY id LIMIT 1`).Scan(&isp); err != nil {
		t.Skip("no active ISP in the test database")
	}
	stamp := time.Now().UnixNano()
	staffEmail, adminEmail := fmt.Sprintf("go-api-%d@example.test", stamp), fmt.Sprintf("go-padmin-%d@example.test", stamp)
	hash, _ := s.hashPassword(ctx, "Kilimanjaro#2026")
	var staff, padmin string
	insert := `INSERT INTO accounts_user (id, email, full_name, phone, password, is_active, is_staff, is_platform_admin,
		is_superuser, platform_role, token_version, tour, date_joined) VALUES (gen_random_uuid(), $1, $2, '', $3, true, false,
		$4, false, $5, 0, '{}', now()) RETURNING id::text`
	if err := db.QueryRow(ctx, insert, staffEmail, "Amina Otieno", hash, false, "").Scan(&staff); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, insert, adminEmail, "Paul Admin", hash, true, roleSupport).Scan(&padmin); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO tenancy_membership (id, created_at, updated_at, role, is_active, isp_id, user_id)
		VALUES ((SELECT COALESCE(max(id), 0) + 1 FROM tenancy_membership), now(), now(), 'finance', true, $1, $2)`, isp, staff); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, q := range []string{`DELETE FROM tenancy_membership WHERE user_id = ANY($1::uuid[])`,
			`DELETE FROM audit_auditlog WHERE actor_id = ANY($1::uuid[])`} {
			_, _ = db.Exec(ctx, q, []string{staff, padmin})
		}
		_, _ = db.Exec(ctx, `DELETE FROM mail_email WHERE "to" = ANY($1)`, []string{staffEmail, adminEmail})
		_, _ = db.Exec(ctx, `DELETE FROM accounts_user WHERE id = ANY($1::uuid[])`, []string{staff, padmin})
	})

	jar, _ := cookiejar.New(nil)
	c := &client{t: t, base: srv.URL, hc: &http.Client{Jar: jar}}

	// signing in
	if st, b := c.do("POST", "/auth/login", map[string]string{"email": staffEmail, "password": "wrong-password"}); st != 401 || code(b) != "invalid_credentials" {
		t.Fatalf("wrong password: %d %v", st, b)
	}
	if st, b := c.do("POST", "/auth/login", map[string]string{"email": "nobody-" + staffEmail, "password": "x"}); st != 401 || code(b) != "invalid_credentials" {
		t.Fatalf("no account: %d %v", st, b)
	}
	if st, b := c.do("POST", "/auth/login", map[string]string{"email": "not-an-email", "password": "x"}); st != 422 || code(b) != "validation_error" {
		t.Fatalf("bad email: %d %v", st, b)
	}
	if st, b := c.do("POST", "/auth/login", map[string]string{"email": adminEmail, "password": "Kilimanjaro#2026"}); st != 403 || code(b) != "use_platform_login" {
		t.Fatalf("platform account on the dashboard: %d %v", st, b)
	}
	st, b := c.do("POST", "/auth/login", map[string]string{"email": strings.ToUpper(staffEmail), "password": "Kilimanjaro#2026"})
	if st != 200 || b["access"] == nil {
		t.Fatalf("login: %d %v", st, b)
	}
	user := b["user"].(map[string]any)
	if user["email"] != staffEmail || len(user["memberships"].([]any)) != 1 || user["platform_access"] == nil {
		t.Fatalf("session body: %v", user)
	}

	// the cookie session
	if st, b := c.do("GET", "/auth/me", nil); st != 200 || b["id"] != staff {
		t.Fatalf("me: %d %v", st, b)
	}
	if st, b := c.do("GET", "/isp/current", nil); st != 200 || b["id"] != isp || b["role"] != "finance" {
		t.Fatalf("tenant: %d %v", st, b)
	}
	if st, b := c.do("GET", "/isp/current", nil, "X-ISP-ID", "4e5a946e-8a4e-427b-a518-f2f44ee56f00"); st != 403 || code(b) != "no_isp_access" {
		t.Fatalf("someone else's ISP: %d %v", st, b)
	}
	if st, b := c.do("PATCH", "/auth/me", map[string]string{"full_name": "Amina O."}); st != 403 || code(b) != "csrf_failed" {
		t.Fatalf("write without CSRF: %d %v", st, b)
	}
	c.csrf = true
	if st, b := c.do("PATCH", "/auth/me", map[string]string{"phone": "0712 345 678"}); st != 200 || b["phone"] != "+254712345678" {
		t.Fatalf("patch me: %d %v", st, b)
	}
	if st, b := c.do("PATCH", "/auth/me", map[string]string{"phone": "12345"}); st != 422 {
		t.Fatalf("bad phone: %d %v", st, b)
	}
	if st, _ := c.do("PATCH", "/auth/me", map[string]string{"full_name": "Amina O."}, "Origin", "https://evil.example"); st != 403 {
		t.Fatalf("other site accepted: %d", st)
	}
	if st, _ := c.do("PUT", "/auth/me/tour", map[string]any{"done": []string{"routers", "start", "routers"}}); st != 200 {
		t.Fatal("tour")
	}
	if _, b := c.do("GET", "/auth/me", nil); fmt.Sprint(b["tour"].(map[string]any)["done"]) != "[routers start]" {
		t.Fatalf("tour stored: %v", b["tour"])
	}
	if st, _ := c.do("GET", "/platform-auth/me", nil); st != 401 {
		t.Fatal("dashboard session opened the platform console")
	}

	// refresh, logout
	if st, b := c.do("POST", "/auth/refresh", nil); st != 200 || b["access"] == nil {
		t.Fatalf("refresh: %d %v", st, b)
	}
	c.do("POST", "/auth/logout", nil)
	if st, b := c.do("GET", "/auth/me", nil); st != 401 || code(b) != "not_authenticated" {
		t.Fatalf("after logout: %d %v", st, b)
	}

	// bearer: no CSRF needed
	_, b = c.do("POST", "/auth/login", map[string]string{"email": staffEmail, "password": "Kilimanjaro#2026"})
	bearer := b["access"].(string)
	plain := &client{t: t, base: srv.URL, hc: &http.Client{}}
	if st, _ := plain.do("PATCH", "/auth/me", map[string]string{"full_name": "Amina Otieno"}, "Authorization", "Bearer "+bearer); st != 200 {
		t.Fatalf("bearer write: %d", st)
	}

	// platform console and assisting an ISP
	pj, _ := cookiejar.New(nil)
	p := &client{t: t, base: srv.URL, hc: &http.Client{Jar: pj}}
	if st, b := p.do("POST", "/platform-auth/login", map[string]string{"email": staffEmail, "password": "Kilimanjaro#2026"}); st != 401 {
		t.Fatalf("ISP staff on the console: %d %v", st, b)
	}
	if st, b := p.do("POST", "/platform-auth/login", map[string]string{"email": adminEmail, "password": "Kilimanjaro#2026"}); st != 200 ||
		b["user"].(map[string]any)["platform_access"].(map[string]any)["isps"] != "write" {
		t.Fatalf("platform login: %d %v", st, b)
	}
	if st, b := p.do("GET", "/isp/current", nil, "X-Assist-ISP", isp); st != 200 || b["role"] != admin || b["assist"] != true {
		t.Fatalf("assist: %d %v", st, b)
	}
	if st, _ := p.do("GET", "/auth/me", nil); st != 401 {
		t.Fatal("console session opened the dashboard")
	}

	// password reset: the email is queued, the link works once
	if st, _ := c.do("POST", "/auth/password/forgot", map[string]string{"email": staffEmail}); st != 200 {
		t.Fatal("forgot")
	}
	var link string
	if err := db.QueryRow(ctx, `SELECT html FROM mail_email WHERE "to" = $1 AND kind = 'password_reset'`, staffEmail).Scan(&link); err != nil {
		t.Fatal("no reset email:", err)
	}
	i := strings.Index(link, "/reset?t=")
	token := link[i+len("/reset?t="):]
	token = token[:strings.IndexAny(token, `"&<`)]
	if st, b := c.do("POST", "/auth/password/reset", map[string]string{"token": token, "password": "12345678"}); st != 400 || code(b) != "weak_password" {
		t.Fatalf("weak reset: %d %v", st, b)
	}
	if st, _ := c.do("POST", "/auth/password/reset", map[string]string{"token": token, "password": "Baobab-tree-44"}); st != 200 {
		t.Fatal("reset")
	}
	if st, b := c.do("POST", "/auth/password/reset", map[string]string{"token": token, "password": "Baobab-tree-45"}); st != 400 || code(b) != "reset_invalid" {
		t.Fatalf("reset link reused: %d %v", st, b)
	}
	if st, _ := plain.do("GET", "/auth/me", nil, "Authorization", "Bearer "+bearer); st != 401 {
		t.Fatal("old session survived the reset")
	}
	if st, _ := c.do("POST", "/auth/password/forgot", map[string]string{"email": "nobody@example.test"}); st != 200 {
		t.Fatal("forgot must answer the same for unknown emails")
	}

	// invitation
	var ver int
	_ = db.QueryRow(ctx, `SELECT token_version FROM accounts_user WHERE id = $1`, staff).Scan(&ver)
	inv := s.MakeInvite(staff, ver, scopeISP)
	if st, b := c.do("GET", "/auth/join?t="+inv, nil); st != 200 || b["role"] != "Finance" || b["email"] != staffEmail {
		t.Fatalf("invite info: %d %v", st, b)
	}
	if st, _ := c.do("GET", "/platform-auth/join?t="+inv, nil); st != 400 {
		t.Fatal("ISP invite opened on the console")
	}
	if st, _ := c.do("POST", "/auth/join", map[string]string{"token": inv, "password": "Savannah-Sunset-3"}); st != 200 {
		t.Fatal("join")
	}
	if st, _ := c.do("POST", "/auth/join", map[string]string{"token": inv, "password": "Savannah-Sunset-4"}); st != 400 {
		t.Fatal("invite reused")
	}
	if st, b := c.do("POST", "/auth/password-check", map[string]string{"password": "amina.otieno", "email": "amina.otieno@x.co"}); st != 200 ||
		b["not_personal"] != false || b["length"] != true {
		t.Fatalf("password check: %v", b)
	}
	var audits int
	_ = db.QueryRow(ctx, `SELECT count(*) FROM audit_auditlog WHERE actor_id = $1`, staff).Scan(&audits)
	if audits < 6 {
		t.Fatalf("audit rows: %d", audits)
	}
}

func TestNotificationsAndPrefs(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := New(db, nil, Config{SigningKey: "k", SecretKey: "k", AccessTTL: time.Hour, RefreshTTL: time.Hour, PlatformAccess: time.Hour, PlatformRefresh: time.Hour}, nil)
	srv := httptest.NewServer(s)
	defer srv.Close()
	var isp string
	if err := db.QueryRow(ctx, `SELECT id::text FROM tenancy_isp WHERE status = 'active' AND (paid_at IS NOT NULL OR trial_ends_at IS NULL OR trial_ends_at > now()) ORDER BY id LIMIT 1`).Scan(&isp); err != nil {
		t.Skip("no active ISP")
	}
	var prefsBefore []byte
	_ = db.QueryRow(ctx, `SELECT COALESCE(notify_prefs, '{}') FROM tenancy_isp WHERE id = $1`, isp).Scan(&prefsBefore)
	var user string
	_ = db.QueryRow(ctx, `INSERT INTO accounts_user (id, email, full_name, phone, password, is_active, is_staff, is_platform_admin, is_superuser,
		platform_role, token_version, tour, date_joined) VALUES (gen_random_uuid(), $1, 'N Test', '', '!', true, false, false, false, '', 0, '{}', now())
		RETURNING id::text`, fmt.Sprintf("notif-%d@example.test", time.Now().UnixNano())).Scan(&user)
	_, _ = db.Exec(ctx, `INSERT INTO tenancy_membership (id, created_at, updated_at, role, is_active, isp_id, user_id)
		VALUES ((SELECT COALESCE(max(id), 0) + 1 FROM tenancy_membership), now(), now(), 'admin', true, $1, $2)`, isp, user)
	var first int64
	_ = db.QueryRow(ctx, `INSERT INTO notifications_notification (kind, severity, title, body, link, created_at, isp_id)
		SELECT 'router_up', 'info', 'go-notif ' || g, '', '', now(), $1 FROM generate_series(1, 5) g RETURNING id`, isp).Scan(&first)
	t.Cleanup(func() {
		_, _ = db.Exec(ctx, `DELETE FROM notifications_notification WHERE isp_id = $1 AND title LIKE 'go-notif %'`, isp)
		_, _ = db.Exec(ctx, `UPDATE tenancy_isp SET notify_prefs = $2 WHERE id = $1`, isp, prefsBefore)
		_, _ = db.Exec(ctx, `DELETE FROM audit_auditlog WHERE actor_id = $1`, user)
		_, _ = db.Exec(ctx, `DELETE FROM tenancy_membership WHERE user_id = $1`, user)
		_, _ = db.Exec(ctx, `DELETE FROM accounts_user WHERE id = $1`, user)
	})
	now := time.Now().Unix()
	c := &client{t: t, base: srv.URL, hc: &http.Client{}}
	auth := []string{"Authorization", "Bearer " + s.sign(claims{Sub: user, Typ: "access", Scp: scopeISP, Iat: now, Exp: now + 600, Jti: "n"}), "X-ISP-ID", isp}

	_, b := c.do("GET", "/notifications/unread", nil, auth...)
	before := int(b["unread"].(float64))
	// keyset pages: two at a time, no overlap
	_, p1 := c.do("GET", "/notifications?limit=2&unread=true", nil, auth...)
	next := int64(p1["next"].(float64))
	_, p2 := c.do("GET", fmt.Sprintf("/notifications?limit=2&unread=true&before=%d", next), nil, auth...)
	if p1["items"].([]any)[1].(map[string]any)["id"].(float64) != float64(next) || p2["items"].([]any)[0].(map[string]any)["id"].(float64) >= float64(next) {
		t.Fatalf("pages overlap: %v / %v", p1, p2)
	}
	ids := []int64{}
	for _, it := range p1["items"].([]any) {
		ids = append(ids, int64(it.(map[string]any)["id"].(float64)))
	}
	if st, b := c.do("POST", "/notifications/read", map[string]any{"ids": ids}, auth...); st != 200 || int(b["unread"].(float64)) != min(before, 100)-2 {
		t.Fatalf("mark read: %d %v (before %d)", st, b, before)
	}
	if st, b := c.do("POST", "/notifications/read", map[string]any{"all": true}, auth...); st != 200 || b["unread"].(float64) != 0 {
		t.Fatalf("mark all: %d %v", st, b)
	}
	// settings: unknown keys ignored, a change is audited
	_, cur := c.do("GET", "/notifications/prefs", nil, auth...)
	flip := !(cur["events"].([]any)[1].(map[string]any)["email"].(bool))
	st, b := c.do("PUT", "/notifications/prefs", map[string]any{"email": map[string]bool{"router_up": flip, "nonsense": true}}, auth...)
	if st != 200 || b["events"].([]any)[1].(map[string]any)["email"] != flip || b["events"].([]any)[0].(map[string]any)["key"] != "router_down" {
		t.Fatalf("prefs: %d %v", st, b)
	}
	var audits int
	_ = db.QueryRow(ctx, `SELECT count(*) FROM audit_auditlog WHERE actor_id = $1 AND action = 'isp.notify_prefs'`, user).Scan(&audits)
	if audits != 1 {
		t.Fatalf("audit rows: %d", audits)
	}
	if st, _ := c.do("PUT", "/notifications/prefs", map[string]any{"email": map[string]bool{"router_up": flip}}, auth...); st != 200 {
		t.Fatal("unchanged prefs")
	}
	_ = db.QueryRow(ctx, `SELECT count(*) FROM audit_auditlog WHERE actor_id = $1 AND action = 'isp.notify_prefs'`, user).Scan(&audits)
	if audits != 1 {
		t.Fatal("an unchanged save was audited")
	}
}

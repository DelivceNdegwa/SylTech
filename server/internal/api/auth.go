package api

// Who is calling (apps/accounts/auth.py, tokens.py). Browsers carry an httpOnly access cookie; because a cookie is
// sent automatically, changes also need the CSRF header (double submit, the same token Django issues). Other
// clients send "Authorization: Bearer <access token>". Two sessions never mix: the ISP dashboard and Syltech's
// own console have separate cookies, lifetimes and tokens, and a token of one is rejected by the other.
//
// Tokens are HS256 JWTs: HMAC-SHA256 is checked in microseconds with nothing but the standard library. Each request
// still reads the user (one indexed join with their workspace), so "sign out everywhere" (token_version) and a
// removed team member take effect at once.

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	scopeISP      = "isp"
	scopePlatform = "platform"
)

type scope struct {
	name, access, refresh, refreshPath, hint string
	persistent                               bool // false: cookies end when the browser closes
}

var scopes = map[string]scope{
	scopeISP:      {scopeISP, "syl_access", "syl_refresh", "/api/v1/auth", "syl_session", true},
	scopePlatform: {scopePlatform, "syl_padmin_access", "syl_padmin_refresh", "/api/v1/platform-auth", "syl_padmin_session", false},
}

func (s *Server) ttls(sc string) (access, refresh time.Duration) {
	if sc == scopePlatform {
		return s.Cfg.PlatformAccess, s.Cfg.PlatformRefresh
	}
	return s.Cfg.AccessTTL, s.Cfg.RefreshTTL
}

var b64 = base64.RawURLEncoding

type claims struct {
	Sub string `json:"sub"`
	Typ string `json:"typ"`
	Scp string `json:"scp"`
	Ver int    `json:"ver"`
	Iat int64  `json:"iat"`
	Exp int64  `json:"exp"`
	Jti string `json:"jti"`
}

var jwtHeader = b64.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))

func (s *Server) sign(c claims) string {
	body, _ := json.Marshal(c)
	msg := jwtHeader + "." + b64.EncodeToString(body)
	mac := hmac.New(sha256.New, []byte(s.Cfg.SigningKey))
	mac.Write([]byte(msg))
	return msg + "." + b64.EncodeToString(mac.Sum(nil))
}

// verify checks a token's signature, type, scope and expiry. Only HS256 is accepted: the header is never trusted
// to choose the algorithm.
func (s *Server) verify(token, typ, sc string) (*claims, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || len(token) > 4096 {
		return nil, false
	}
	head, err := b64.DecodeString(parts[0])
	if err != nil {
		return nil, false
	}
	var h struct {
		Alg string `json:"alg"`
	}
	if json.Unmarshal(head, &h) != nil || h.Alg != "HS256" {
		return nil, false
	}
	sig, err := b64.DecodeString(parts[2])
	if err != nil {
		return nil, false
	}
	mac := hmac.New(sha256.New, []byte(s.Cfg.SigningKey))
	mac.Write([]byte(parts[0] + "." + parts[1]))
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return nil, false
	}
	body, err := b64.DecodeString(parts[1])
	if err != nil {
		return nil, false
	}
	var c claims
	if json.Unmarshal(body, &c) != nil || c.Sub == "" || c.Exp == 0 || c.Typ != typ {
		return nil, false
	}
	if c.Scp == "" {
		c.Scp = scopeISP
	}
	if c.Scp != sc || time.Now().Unix() >= c.Exp {
		return nil, false
	}
	return &c, true
}

// issue signs an access and refresh pair, sets the cookies, and returns the session body.
func (s *Server) issue(r *Request, u *User, sc string) (map[string]any, error) {
	access, refresh := s.ttls(sc)
	now := time.Now()
	jti := func() string {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		return hex.EncodeToString(b)
	}
	at := s.sign(claims{Sub: u.ID, Typ: "access", Scp: sc, Ver: u.TokenVersion, Iat: now.Unix(), Exp: now.Add(access).Unix(), Jti: jti()})
	rt := s.sign(claims{Sub: u.ID, Typ: "refresh", Scp: sc, Ver: u.TokenVersion, Iat: now.Unix(), Exp: now.Add(refresh).Unix(), Jti: jti()})
	c := scopes[sc]
	age := func(d time.Duration) int {
		if !c.persistent {
			return 0 // a browser-session cookie
		}
		return int(d.Seconds())
	}
	http.SetCookie(r.W, &http.Cookie{Name: c.access, Value: at, Path: "/", MaxAge: age(access), HttpOnly: true, Secure: s.Cfg.Secure, SameSite: http.SameSiteLaxMode})
	http.SetCookie(r.W, &http.Cookie{Name: c.refresh, Value: rt, Path: c.refreshPath, MaxAge: age(refresh), HttpOnly: true, Secure: s.Cfg.Secure, SameSite: http.SameSiteStrictMode})
	http.SetCookie(r.W, &http.Cookie{Name: c.hint, Value: "1", Path: "/", MaxAge: age(refresh), Secure: s.Cfg.Secure, SameSite: http.SameSiteLaxMode})
	s.ensureCSRF(r)
	out, err := s.userOut(r, u)
	if err != nil {
		return nil, err
	}
	return map[string]any{"user": out, "access": at, "access_expires_at": Time(now.Add(access))}, nil
}

func (s *Server) clearCookies(r *Request, sc string) {
	c := scopes[sc]
	for _, k := range [][2]string{{c.access, "/"}, {c.refresh, c.refreshPath}, {c.hint, "/"}} {
		http.SetCookie(r.W, &http.Cookie{Name: k[0], Value: "", Path: k[1], MaxAge: -1, Expires: time.Unix(0, 0), SameSite: http.SameSiteLaxMode})
	}
}

// ---- CSRF: Django's double-submit cookie, so the same token works on both sides during the move -------------

const csrfChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

func randomString(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = csrfChars[int(b[i])%len(csrfChars)]
	}
	return string(b)
}

func validCSRFSecret(v string) bool {
	if len(v) != 32 {
		return false
	}
	for _, c := range v {
		if !strings.ContainsRune(csrfChars, c) {
			return false
		}
	}
	return true
}

// ensureCSRF sets the csrftoken cookie if the browser has none (a year, readable by the page's script).
func (s *Server) ensureCSRF(r *Request) {
	if c, err := r.Cookie("csrftoken"); err == nil && validCSRFSecret(c.Value) {
		return
	}
	http.SetCookie(r.W, &http.Cookie{Name: "csrftoken", Value: randomString(32), Path: "/", MaxAge: 31449600, SameSite: http.SameSiteLaxMode})
}

// unmask turns the header's token into the secret: 32 characters as is, or Django's 64-character masked form.
func unmask(token string) (string, bool) {
	if len(token) == 32 {
		return token, validCSRFSecret(token)
	}
	if len(token) != 64 {
		return "", false
	}
	mask, cipher := token[:32], token[32:]
	out := make([]byte, 32)
	for i := range 32 {
		m, c := strings.IndexByte(csrfChars, mask[i]), strings.IndexByte(csrfChars, cipher[i])
		if m < 0 || c < 0 {
			return "", false
		}
		out[i] = csrfChars[(c-m+len(csrfChars))%len(csrfChars)]
	}
	return string(out), true
}

// csrfOK: the header token matches the cookie, and the request comes from our own pages (Origin, or Referer on
// HTTPS), so another site can't make a signed-in browser change anything.
func (s *Server) csrfOK(r *Request) bool {
	c, err := r.Cookie("csrftoken")
	if err != nil || !validCSRFSecret(c.Value) {
		return false
	}
	got, ok := unmask(r.Header.Get("X-CSRFToken"))
	if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(c.Value)) != 1 {
		return false
	}
	host := r.Header.Get("X-Forwarded-Host")
	if host == "" {
		host = r.Host
	}
	proto := "http"
	if r.Header.Get("X-Forwarded-Proto") == "https" || r.TLS != nil {
		proto = "https"
	}
	good := func(origin string) bool {
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" {
			return false
		}
		if u.Host == host && u.Scheme == proto {
			return true
		}
		for _, t := range s.Cfg.TrustedOrigins {
			if strings.EqualFold(strings.TrimRight(t, "/"), u.Scheme+"://"+u.Host) {
				return true
			}
		}
		return false
	}
	if o := r.Header.Get("Origin"); o != "" {
		return good(o)
	}
	if proto == "https" {
		ref := r.Header.Get("Referer")
		return ref != "" && good(ref)
	}
	return true
}

// ---- users -----------------------------------------------------------------------------------------------

// User is a person who signs in.
type User struct {
	ID, Email, FullName, Phone, PlatformRole, Password string
	Active, PlatformAdmin, Superuser                   bool
	TokenVersion                                       int
	Tour                                               json.RawMessage
}

// role on the platform side ("" for ISP staff).
func (u *User) role() string {
	if u.PlatformRole == "" && u.Superuser {
		return roleSuper
	}
	return u.PlatformRole
}

const userCols = `u.id::text, u.email, u.full_name, u.phone, u.platform_role, u.password, u.is_active, u.is_platform_admin,
	u.is_superuser, u.token_version, COALESCE(u.tour, '{}')`

func scanUser(row pgx.Row) (*User, error) {
	u := &User{}
	err := row.Scan(&u.ID, &u.Email, &u.FullName, &u.Phone, &u.PlatformRole, &u.Password, &u.Active, &u.PlatformAdmin,
		&u.Superuser, &u.TokenVersion, &u.Tour)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return u, err
}

func (s *Server) userByID(r *Request, id string) (*User, error) {
	if !isUUID(id) {
		return nil, nil
	}
	return scanUser(s.DB.QueryRow(r.Context(), `SELECT `+userCols+` FROM accounts_user u WHERE u.id = $1 AND u.is_active`, id))
}

func (s *Server) userByEmail(r *Request, email string) (*User, error) {
	return scanUser(s.DB.QueryRow(r.Context(), `SELECT `+userCols+` FROM accounts_user u WHERE u.email = $1`, email))
}

// fromToken: the signed-in user for a token of this scope, or nil.
func (s *Server) fromToken(r *Request, token, sc string) (*User, error) {
	if token == "" {
		return nil, nil
	}
	c, ok := s.verify(token, "access", sc)
	if !ok {
		return nil, nil
	}
	u, err := s.userByID(r, c.Sub)
	if err != nil || u == nil || u.TokenVersion != c.Ver || (sc == scopePlatform) != u.PlatformAdmin {
		return nil, err
	}
	return u, nil
}

func (r *Request) bearer() (string, bool) {
	h := r.Header.Get("Authorization")
	if t, ok := strings.CutPrefix(h, "Bearer "); ok {
		return strings.TrimSpace(t), true
	}
	return "", false
}

func (r *Request) cookie(name string) string {
	c, err := r.Cookie(name)
	if err != nil {
		return ""
	}
	return c.Value
}

func safeMethod(m string) bool { return m == "GET" || m == "HEAD" || m == "OPTIONS" }

type authKind int

const (
	public   authKind = iota // anyone
	ispAuth                  // the ISP dashboard's session (or Syltech staff assisting an ISP)
	platAuth                 // Syltech's console
	anyAuth                  // either (shared tools like the maps); no section rules
)

var errCSRF = func() *Error { return Fail(403, "csrf_failed", "CSRF check failed. Refresh the page and try again.") }

// authenticate resolves the caller for endpoints that need one.
func (s *Server) authenticate(r *Request, kind authKind) error {
	if kind == public {
		return nil
	}
	if kind == anyAuth {
		if err := s.authenticate(r, ispAuth); err == nil {
			return nil
		} else if e, ok := err.(*Error); !ok || e.Code != "not_authenticated" {
			return err
		}
		r.User = nil
		var u *User
		var err error
		if t, ok := r.bearer(); ok {
			u, err = s.fromToken(r, t, scopePlatform)
		} else {
			u, err = s.fromToken(r, r.cookie(scopes[scopePlatform].access), scopePlatform)
			if err == nil && u != nil && !safeMethod(r.Method) && !s.csrfOK(r) {
				return errCSRF()
			}
		}
		if err != nil {
			return err
		}
		if u == nil {
			return errSignIn()
		}
		r.User = u
		return nil
	}
	sc := scopeISP
	if kind == platAuth {
		sc = scopePlatform
	}
	if kind == ispAuth && r.Header.Get("X-Assist-ISP") != "" {
		return s.assist(r)
	}
	var u *User
	var err error
	if t, ok := r.bearer(); ok {
		u, err = s.fromToken(r, t, sc)
	} else {
		u, err = s.fromToken(r, r.cookie(scopes[sc].access), sc)
		if err == nil && u != nil && !safeMethod(r.Method) && !s.csrfOK(r) {
			return errCSRF()
		}
	}
	if err != nil {
		return err
	}
	if u == nil {
		return errSignIn()
	}
	r.User = u
	if kind == platAuth && !platformAllowed(u.role(), r.Method, apiPath(r)) {
		return Fail(403, "role_forbidden", "Your role doesn't include this part of the platform.")
	}
	return nil
}

// assist: Syltech staff setting up an ISP for them (their console session plus X-Assist-ISP).
func (s *Server) assist(r *Request) error {
	token, bearer := r.bearer()
	if !bearer {
		token = r.cookie(scopes[scopePlatform].access)
	}
	u, err := s.fromToken(r, token, scopePlatform)
	if err != nil {
		return err
	}
	if u == nil {
		return errSignIn()
	}
	if !assistRoles[u.role()] {
		return Fail(403, "role_forbidden", "Your role can't set up ISPs.")
	}
	if !bearer && !safeMethod(r.Method) && !s.csrfOK(r) {
		return errCSRF()
	}
	r.User = u
	return nil
}

func apiPath(r *Request) string { return strings.TrimPrefix(r.URL.Path, "/api/v1") }

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
				return false
			}
		}
	}
	return true
}

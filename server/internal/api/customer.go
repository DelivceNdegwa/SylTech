package api

// A customer's own account (apps/subscribers/customer_api.py; /account on the site): their package and time left,
// usage right now, buying or renewing, past packages, vouchers, and asking the ISP for help.
//
// Signing in: username + password (home/PPPoE), or the hotspot login code alone (it is also the password), or a
// code sent by SMS to the phone on their account. The session is a signed token (no table, the same format as
// Django's, so sessions carry over): it names the ISP and each service with a fingerprint of its login, so a new
// password or login code ends the sessions that used the old one. 30 days. Sign-in codes live in memory for 10
// minutes (one process serves every request, so no shared store is needed).

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"syltech/internal/billing"
	"syltech/internal/live"
	"syltech/internal/messages"
	"syltech/internal/payments"
)

const (
	custSalt     = "customer-session"
	custMaxAge   = 30 * 24 * time.Hour
	otpTTL       = 10 * time.Minute
	maxServices  = 10
	custWrong    = "That doesn't match an account. Check your username (or Wi-Fi login code) and password."
	custSMSOff   = "Signing in with an SMS code isn't available. Use your username or Wi-Fi login code."
	expiringDays = 7 // home customers are flagged a week before their package ends
)

// LiveStates is the live collector, as the customer pages read it.
type LiveStates interface {
	States(ids []string) map[string]live.State
}

// ---- services --------------------------------------------------------------------------------------------------

type custPkg struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Price       string `json:"price"`
	Value       int    `json:"validity_value"`
	Unit        string `json:"validity_unit"`
	Down        *int   `json:"download_kbps"`
	Up          *int   `json:"upload_kbps"`
	Devices     int    `json:"devices"`
	DataMB      *int   `json:"data_limit_mb"`
	price       int64  // cents
	kind        string // hotspot | pppoe
}

type custSub struct {
	ID, ISP, Kind, Username, MAC, Name, Phone, Location, Credit, PasswordEnc string
	Expires, LastSeen, Created                                               *time.Time
	Disabled, RouterEnabled                                                  bool
	Router, Account                                                          *string
	RouterStatus                                                             string
	Pkg                                                                      *custPkg
}

const custSubCols = `SELECT s.id::text, s.isp_id::text, s.kind, s.username, s.mac_address, s.full_name, s.phone, s.location, s.credit::text,
		s.password_enc, s.expires_at, s.last_seen_at, s.created_at, s.is_disabled, COALESCE(r.enabled, false), s.router_id::text,
		s.account_id::text, COALESCE(r.status, ''),
		p.id::text, p.name, p.description, p.price::text, p.validity_value, p.validity_unit, b.download_kbps, b.upload_kbps,
		p.shared_users, p.data_limit_mb, p.kind
	FROM subscribers_subscriber s LEFT JOIN routers_router r ON r.id = s.router_id
		LEFT JOIN packages_package p ON p.id = s.package_id LEFT JOIN packages_bandwidth b ON b.id = p.bandwidth_id `

// custWhere is SQL written in this file (a typed constant), never text from a request.
type custWhere string

const (
	custByIDs       custWhere = `WHERE s.isp_id = $1 AND s.id = ANY($2::uuid[]) ORDER BY s.kind, s.created_at`
	custByAccount   custWhere = `WHERE s.account_id = $1 AND s.id <> $2 ORDER BY s.created_at LIMIT 9`
	custByLoginAny  custWhere = `JOIN tenancy_isp i ON i.id = s.isp_id WHERE upper(s.username) = upper($1) AND i.status = 'active' ORDER BY s.created_at LIMIT 20`
	custByLoginISP  custWhere = `WHERE s.isp_id = $1 AND upper(s.username) = upper($2) ORDER BY s.kind DESC, s.created_at DESC LIMIT 1`
	custByPhoneAny  custWhere = `JOIN tenancy_isp i ON i.id = s.isp_id WHERE s.phone = $1 AND i.status = 'active' ORDER BY s.kind, s.created_at LIMIT 30`
	custByPhoneISP  custWhere = `WHERE s.isp_id = $1 AND s.phone = $2 ORDER BY s.kind, s.created_at LIMIT 10`
	maxBuyPerWindow           = 8
)

func (s *Server) custSubs(ctx context.Context, where custWhere, args ...any) ([]*custSub, error) {
	rows, err := s.DB.Query(ctx, custSubCols+string(where), args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*custSub, error) {
		c := &custSub{}
		var pid, pname, pdesc, pprice, punit, pkind *string
		var pval, pdev *int
		p := &custPkg{}
		err := row.Scan(&c.ID, &c.ISP, &c.Kind, &c.Username, &c.MAC, &c.Name, &c.Phone, &c.Location, &c.Credit, &c.PasswordEnc,
			&c.Expires, &c.LastSeen, &c.Created, &c.Disabled, &c.RouterEnabled, &c.Router, &c.Account, &c.RouterStatus,
			&pid, &pname, &pdesc, &pprice, &pval, &punit, &p.Down, &p.Up, &pdev, &p.DataMB, &pkind)
		if err != nil || pid == nil {
			return c, err
		}
		p.ID, p.Name, p.Description, p.Price, p.Value, p.Unit, p.Devices, p.kind = *pid, *pname, *pdesc, *pprice, *pval, *punit, *pdev, *pkind
		p.price, err = billing.Cents(p.Price)
		c.Pkg = p
		return c, err
	})
}

func (c *custSub) state(now time.Time) string {
	switch {
	case c.Disabled:
		return "disabled"
	case c.Expires == nil:
		return "never"
	case !c.Expires.After(now):
		return "expired"
	case c.Kind == "pppoe" && c.Expires.Sub(now) <= expiringDays*24*time.Hour:
		return "expiring"
	}
	return "active"
}

// fp: a fingerprint of the service's login; a new password or login code changes it.
func (c *custSub) fp() string {
	sum := sha256.Sum256([]byte(c.ID + "|" + c.Username + "|" + c.PasswordEnc))
	return hex.EncodeToString(sum[:])[:12]
}

func optTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return Time(*t)
}

func (c *custSub) out(now time.Time) map[string]any {
	var pkg any
	if c.Pkg != nil {
		pkg = c.Pkg
	}
	return map[string]any{"id": c.ID, "kind": c.Kind, "username": c.Username, "mac": c.MAC, "name": c.Name, "phone": c.Phone,
		"location": c.Location, "package": pkg, "expires_at": optTime(c.Expires), "state": c.state(now), "credit": c.Credit,
		"last_seen_at": optTime(c.LastSeen)}
}

// ---- sessions ----------------------------------------------------------------------------------------------------

type custISP struct {
	ID, Name, Slug, Phone, Wifi string
	addons                      map[string]any
}

func (i *custISP) out() map[string]string {
	return map[string]string{"name": i.Name, "slug": i.Slug, "support": i.Phone}
}

type custWhereISP string

const (
	ispBySlug custWhereISP = `WHERE slug = $1 AND status = 'active'`
	ispByID   custWhereISP = `WHERE id = $1 AND status = 'active'`
)

func (s *Server) custISP(ctx context.Context, where custWhereISP, arg string) (*custISP, error) {
	i := &custISP{}
	var addons []byte
	err := s.DB.QueryRow(ctx, `SELECT id::text, name, slug, phone, wifi_name, COALESCE(addons, '{}') FROM tenancy_isp `+string(where), arg).
		Scan(&i.ID, &i.Name, &i.Slug, &i.Phone, &i.Wifi, &addons)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	_ = json.Unmarshal(addons, &i.addons)
	return i, err
}

type custSession struct {
	isp  *custISP
	subs []*custSub // stable order: kind, then when added
}

func (cs *custSession) get(id string) (*custSub, error) {
	for _, x := range cs.subs {
		if x.ID == id {
			return x, nil
		}
	}
	return nil, Fail(404, "not_found", "That service isn't on your account.")
}

func (cs *custSession) name() string {
	for _, x := range cs.subs {
		if x.Name != "" {
			return x.Name
		}
	}
	return ""
}

type custClaims struct {
	I string            `json:"i"`
	S map[string]string `json:"s"`
}

func (s *Server) custToken(isp string, subs []*custSub) map[string]any {
	c := custClaims{I: isp, S: map[string]string{}}
	for i, x := range subs {
		if i == maxServices {
			break
		}
		c.S[x.ID] = x.fp()
	}
	return map[string]any{"token": s.signObject(custSalt, c), "expires_in": int(custMaxAge.Seconds())}
}

// custSession reads a session token; nil when it's no good (expired, forged, or every login changed since).
func (s *Server) custSession(ctx context.Context, token string) (*custSession, error) {
	var c custClaims
	if token == "" || !s.readObject(custSalt, token, custMaxAge, &c) || !isUUID(c.I) {
		return nil, nil
	}
	isp, err := s.custISP(ctx, ispByID, c.I)
	if err != nil || isp == nil {
		return nil, err
	}
	ids := make([]string, 0, len(c.S))
	for id := range c.S {
		if isUUID(id) {
			ids = append(ids, id)
		}
	}
	subs, err := s.custSubs(ctx, custByIDs, isp.ID, ids)
	if err != nil {
		return nil, err
	}
	cs := &custSession{isp: isp}
	for _, x := range subs {
		if hmac.Equal([]byte(x.fp()), []byte(c.S[x.ID])) {
			cs.subs = append(cs.subs, x)
		}
	}
	if len(cs.subs) == 0 {
		return nil, nil
	}
	return cs, nil
}

func (s *Server) customer(r *Request) (*custSession, error) {
	tok, ok := r.bearer()
	if !ok {
		return nil, errSignIn()
	}
	cs, err := s.custSession(r.Context(), tok)
	if err != nil {
		return nil, err
	}
	if cs == nil {
		return nil, errSignIn()
	}
	return cs, nil
}

// wholeCustomer: the service they signed in with, then their other services (grouped under one account).
func (s *Server) wholeCustomer(ctx context.Context, sub *custSub) ([]*custSub, error) {
	if sub.Account == nil {
		return []*custSub{sub}, nil
	}
	others, err := s.custSubs(ctx, custByAccount, *sub.Account, sub.ID)
	return append([]*custSub{sub}, others...), err
}

// accounts: one session per provider, each covering the whole customer there.
func (s *Server) custAccounts(ctx context.Context, subs []*custSub) (map[string]any, error) {
	type group struct {
		isp  *custISP
		subs []*custSub
		seen map[string]bool
	}
	var order []*group
	byISP := map[string]*group{}
	for _, sub := range subs {
		g := byISP[sub.ISP]
		if g == nil {
			isp, err := s.custISP(ctx, ispByID, sub.ISP)
			if err != nil {
				return nil, err
			}
			if isp == nil {
				continue
			}
			g = &group{isp: isp, seen: map[string]bool{}}
			byISP[sub.ISP] = g
			order = append(order, g)
		}
		whole, err := s.wholeCustomer(ctx, sub)
		if err != nil {
			return nil, err
		}
		for _, x := range whole {
			if !g.seen[x.ID] {
				g.seen[x.ID] = true
				g.subs = append(g.subs, x)
			}
		}
	}
	out := []map[string]any{}
	for _, g := range order {
		a := s.custToken(g.isp.ID, g.subs)
		a["isp"] = g.isp.out()
		out = append(out, a)
	}
	return map[string]any{"accounts": out}, nil
}

// ---- sign-in codes by SMS ---------------------------------------------------------------------------------------

type otp struct {
	hash  string
	tries int
	until time.Time
}

var otps = struct {
	sync.Mutex
	m map[string]*otp
}{m: map[string]*otp{}}

func newOTP(key string) string {
	n, _ := rand.Int(rand.Reader, big.NewInt(1_000_000))
	code := fmt.Sprintf("%06d", n.Int64())
	sum := sha256.Sum256([]byte(code))
	otps.Lock()
	defer otps.Unlock()
	now := time.Now()
	if len(otps.m) > 50_000 { // drop expired codes before a flood can grow the map
		for k, o := range otps.m {
			if now.After(o.until) {
				delete(otps.m, k)
			}
		}
	}
	otps.m[key] = &otp{hash: hex.EncodeToString(sum[:]), until: now.Add(otpTTL)}
	return code
}

func checkOTP(key, code string) error {
	field := map[string]any{"field": "code"}
	otps.Lock()
	defer otps.Unlock()
	o := otps.m[key]
	if o == nil || time.Now().After(o.until) {
		delete(otps.m, key)
		return Fail(400, "code_expired", "That code has expired. Ask for a new one.").With(field)
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(code)))
	if !hmac.Equal([]byte(o.hash), []byte(hex.EncodeToString(sum[:]))) {
		o.tries++
		if o.tries >= 5 {
			delete(otps.m, key)
			return Fail(400, "code_expired", "Too many wrong tries. Ask for a new code.").With(field)
		}
		return Fail(400, "code_wrong", "That code isn't right. Check the SMS and try again.").With(field)
	}
	delete(otps.m, key)
	return nil
}

func (s *Server) smsSignIn(ctx context.Context) (bool, error) {
	var on bool
	err := s.DB.QueryRow(ctx, `SELECT customer_sms_sign_in FROM security_securitysettings WHERE id = 1`).Scan(&on)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return on, err
}

func (s *Server) smsAllowed(ctx context.Context) error {
	on, err := s.smsSignIn(ctx)
	if err != nil {
		return err
	}
	if !on {
		return Fail(400, "sms_off", custSMSOff)
	}
	return nil
}

func (s *Server) ispTexts(ctx context.Context, isp *custISP) (bool, error) {
	if !truthy(isp.addons["sms"]) {
		return false, nil
	}
	return messages.CanSend(ctx, s.DB, isp.ID)
}

func custPhone(v string) (string, error) {
	p := payments.NormalizePhone(v)
	if p == "" {
		return "", Fail(400, "validation_error", "Enter the phone number on your account, e.g. 0712 345 678.").With(map[string]any{"field": "phone"})
	}
	return p, nil
}

// ---- request bodies ------------------------------------------------------------------------------------------------

type signInIn struct {
	Username *string `json:"username"`
	Password *string `json:"password"`
}

func (b *signInIn) check() error {
	switch {
	case b.Username == nil:
		return invalid("username", "Field required")
	case len([]rune(*b.Username)) < 3:
		return invalid("username", "String should have at least 3 characters")
	case len([]rune(*b.Username)) > 64:
		return invalid("username", "String should have at most 64 characters")
	case b.Password != nil && len([]rune(*b.Password)) > 128:
		return invalid("password", "String should have at most 128 characters")
	}
	if b.Password == nil {
		b.Password = new(string)
	}
	return nil
}

type phoneIn struct {
	Phone *string `json:"phone"`
	Code  *string `json:"code"`
}

func (b *phoneIn) check(withCode bool) error {
	switch {
	case b.Phone == nil:
		return invalid("phone", "Field required")
	case len([]rune(*b.Phone)) > 20:
		return invalid("phone", "String should have at most 20 characters")
	case withCode && b.Code == nil:
		return invalid("code", "Field required")
	case withCode && len([]rune(*b.Code)) != 6:
		if len([]rune(*b.Code)) < 6 {
			return invalid("code", "String should have at least 6 characters")
		}
		return invalid("code", "String should have at most 6 characters")
	}
	return nil
}

// ---- routes --------------------------------------------------------------------------------------------------------

func (s *Server) customerRoutes() {
	s.handle("GET /customer/sign-in-ways", public, func(r *Request) (int, any, error) {
		on, err := s.smsSignIn(r.Context())
		return 200, map[string]bool{"sms": on}, err
	})
	s.handle("POST /customer/sign-in", public, s.custSignInAnywhere)
	s.handle("POST /customer/sms-code", public, s.custCodeAnywhere)
	s.handle("POST /customer/sms-code/verify", public, s.custVerifyAnywhere)
	s.handle("POST /customer/accounts", public, s.custAccountsList)
	s.handle("GET /customer/{slug}", public, s.custProvider)
	s.handle("POST /customer/{slug}/sign-in", public, s.custSignIn)
	s.handle("POST /customer/{slug}/sms-code", public, s.custCode)
	s.handle("POST /customer/{slug}/sms-code/verify", public, s.custVerify)
	s.handle("GET /customer/me/account", public, s.custMe)
	s.handle("GET /customer/me/services/{sub}", public, s.custService)
	s.handle("POST /customer/me/services/{sub}/buy", public, s.custBuy)
	s.handle("GET /customer/me/vouchers", public, s.custVouchers)
	s.handle("POST /customer/me/services/{sub}/voucher", public, s.custVoucher)
	s.handle("GET /customer/me/tickets", public, s.custTickets)
	s.handle("POST /customer/me/tickets", public, s.custReport)
	s.handle("GET /customer/me/payments/{tx}", public, s.custPayment)
}

func (s *Server) password(ctx context.Context, sub *custSub) string {
	if sub.PasswordEnc == "" || s.Ring == nil {
		return ""
	}
	p, err := s.Ring.Decrypt(ctx, sub.PasswordEnc)
	if err != nil {
		return ""
	}
	return p
}

func passwordRequired() error {
	return Fail(400, "password_required", "Enter your password too (home internet accounts have one).").With(map[string]any{"field": "password"})
}

func signInFailed(field string) error {
	return Fail(400, "sign_in_failed", custWrong).With(map[string]any{"field": field})
}

// Username + password, or a Wi-Fi login code, at whichever provider(s) it belongs to. A home (PPPoE) username always
// needs its password, even when the same text is also a Wi-Fi code elsewhere, so a username alone never opens a
// stranger's Wi-Fi account. A Wi-Fi code then counts only when the password is empty or the code again.
func (s *Server) custSignInAnywhere(r *Request) (int, any, error) {
	var in signInIn
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if err := in.check(); err != nil {
		return 0, nil, err
	}
	if err := r.limit("cust-signin-ip", r.ip, 20, 15*time.Minute); err != nil {
		return 0, nil, err
	}
	name := strings.ReplaceAll(strings.TrimSpace(*in.Username), " ", "")
	if err := r.limit("cust-signin-any", strings.ToLower(name), 8, 15*time.Minute); err != nil {
		return 0, nil, err
	}
	found, err := s.custSubs(r.Context(), custByLoginAny, name)
	if err != nil {
		return 0, nil, err
	}
	pw := *in.Password
	var homes, ok []*custSub
	for _, x := range found {
		if x.Kind == "pppoe" {
			homes = append(homes, x)
		}
	}
	if len(homes) > 0 && pw == "" {
		return 0, nil, passwordRequired()
	}
	for _, x := range homes {
		if hmac.Equal([]byte(s.password(r.Context(), x)), []byte(pw)) {
			ok = append(ok, x)
		}
	}
	for _, x := range found {
		if x.Kind == "hotspot" && (pw == "" || strings.ToUpper(pw) == strings.ToUpper(x.Username)) {
			ok = append(ok, x)
		}
	}
	if len(ok) == 0 {
		field := "username"
		if pw != "" {
			field = "password"
		}
		return 0, nil, signInFailed(field)
	}
	out, err := s.custAccounts(r.Context(), ok)
	return 200, out, err
}

// A sign-in code to the phone, sent by one of its providers that has SMS. The same answer for every number.
func (s *Server) custCodeAnywhere(r *Request) (int, any, error) {
	var in phoneIn
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if err := in.check(false); err != nil {
		return 0, nil, err
	}
	if err := s.smsAllowed(r.Context()); err != nil {
		return 0, nil, err
	}
	if err := r.limit("cust-otp-ip", r.ip, 6, 15*time.Minute); err != nil {
		return 0, nil, err
	}
	phone, err := custPhone(*in.Phone)
	if err != nil {
		return 0, nil, err
	}
	if err := r.limit("cust-otp-phone", "any:"+phone, 3, 15*time.Minute); err != nil {
		return 0, nil, err
	}
	rows, err := s.DB.Query(r.Context(), `SELECT i.id::text FROM tenancy_isp i WHERE i.status = 'active' AND i.id IN (
			SELECT DISTINCT isp_id FROM subscribers_subscriber WHERE phone = $1 LIMIT 10) ORDER BY i.name`, phone)
	if err != nil {
		return 0, nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, nil, err
	}
	for _, id := range ids {
		isp, err := s.custISP(r.Context(), ispByID, id)
		if err != nil {
			return 0, nil, err
		}
		if isp == nil {
			continue
		}
		if texts, err := s.ispTexts(r.Context(), isp); err != nil {
			return 0, nil, err
		} else if texts {
			code := newOTP("any:" + phone)
			if _, err := messages.QueueSMS(r.Context(), s.DB, isp.ID, phone,
				code+" is your internet account sign-in code. It works for 10 minutes. Don't share it.", "action", "sign_in_code", "", nil); err != nil {
				return 0, nil, err
			}
			break
		}
	}
	return 200, map[string]any{"sent": true, "expires_in": int(otpTTL.Seconds())}, nil
}

func (s *Server) custVerifyAnywhere(r *Request) (int, any, error) {
	var in phoneIn
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if err := in.check(true); err != nil {
		return 0, nil, err
	}
	if err := s.smsAllowed(r.Context()); err != nil {
		return 0, nil, err
	}
	if err := r.limit("cust-otp-verify-ip", r.ip, 20, 15*time.Minute); err != nil {
		return 0, nil, err
	}
	phone, err := custPhone(*in.Phone)
	if err != nil {
		return 0, nil, err
	}
	if err := checkOTP("any:"+phone, *in.Code); err != nil {
		return 0, nil, err
	}
	subs, err := s.custSubs(r.Context(), custByPhoneAny, phone)
	if err != nil {
		return 0, nil, err
	}
	if len(subs) == 0 {
		return 0, nil, Fail(400, "sign_in_failed", "No account uses this phone number.").With(map[string]any{"field": "phone"})
	}
	out, err := s.custAccounts(r.Context(), subs)
	return 200, out, err
}

// The providers this phone is signed in to: is their network up, and does the customer have internet there. In
// the order given; a session that has ended comes back as {"ok": false}.
func (s *Server) custAccountsList(r *Request) (int, any, error) {
	var in struct {
		Tokens *[]string `json:"tokens"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if in.Tokens == nil {
		return 0, nil, invalid("tokens", "Field required")
	}
	if len(*in.Tokens) > 20 {
		return 0, nil, invalid("tokens", "List should have at most 20 items after validation")
	}
	if err := r.limit("cust-accounts-ip", r.ip, 120, 10*time.Minute); err != nil {
		return 0, nil, err
	}
	now := time.Now()
	out := []map[string]any{}
	for _, tok := range *in.Tokens {
		cs, err := s.custSession(r.Context(), tok)
		if err != nil {
			return 0, nil, err
		}
		if cs == nil {
			out = append(out, map[string]any{"ok": false})
			continue
		}
		network, err := s.network(r.Context(), cs.isp.ID, cs.subs)
		if err != nil {
			return 0, nil, err
		}
		services := []map[string]any{}
		for _, x := range cs.subs {
			pkg := ""
			if x.Pkg != nil {
				pkg = x.Pkg.Name
			}
			services = append(services, map[string]any{"id": x.ID, "kind": x.Kind, "username": x.Username, "mac": x.MAC,
				"package": pkg, "state": x.state(now), "expires_at": optTime(x.Expires)})
		}
		out = append(out, map[string]any{"ok": true, "isp": cs.isp.out(), "name": cs.name(), "network": network, "services": services})
	}
	return 200, out, nil
}

// network: is the provider's network up where this customer is: their own router(s), else the provider as a whole.
func (s *Server) network(ctx context.Context, isp string, subs []*custSub) (map[string]any, error) {
	var down []string
	mine := false
	for _, x := range subs {
		if x.Router != nil && x.RouterEnabled {
			mine = true
			if x.RouterStatus == "offline" || x.RouterStatus == "error" {
				down = append(down, *x.Router)
			}
		}
	}
	if mine && len(down) == 0 {
		return map[string]any{"state": "online", "since": nil}, nil
	}
	if !mine {
		var any_, online bool
		err := s.DB.QueryRow(ctx, `SELECT count(*) > 0, COALESCE(bool_or(status = 'online'), false) FROM (SELECT status FROM routers_router
			WHERE isp_id = $1 AND enabled AND status NOT IN ('pending', 'connecting') LIMIT 200) r`, isp).Scan(&any_, &online)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		if !any_ {
			return map[string]any{"state": "unknown", "since": nil}, nil
		}
		if online {
			return map[string]any{"state": "online", "since": nil}, nil
		}
	}
	var first *time.Time
	var routers any
	if len(down) > 0 {
		routers = down
	}
	err := s.DB.QueryRow(ctx, `SELECT min(started_at) FROM routers_routerincident WHERE isp_id = $1 AND ended_at IS NULL
		AND ($2::uuid[] IS NULL OR router_id = ANY($2::uuid[]))`, isp, routers).Scan(&first)
	if err != nil {
		return nil, err
	}
	return map[string]any{"state": "outage", "since": optTime(first)}, nil
}

// health: one plain verdict on the customer's connection, for the top of their account.
func (s *Server) health(ctx context.Context, sub *custSub, isp *custISP, online bool, network map[string]any, now time.Time) (map[string]any, error) {
	v := func(key, tone, title, detail string, since any) map[string]any {
		return map[string]any{"state": key, "tone": tone, "title": title, "detail": detail, "since": since}
	}
	home := sub.Kind == "pppoe"
	switch sub.state(now) {
	case "disabled":
		return v("paused", "bad", "Switched off", isp.Name+" has switched this service off. Call them to sort it out.", nil), nil
	case "expired", "never":
		return v("no_package", "off", "No active package", "Buy a package to get back online.", nil), nil
	}
	if network["state"] == "outage" {
		return v("outage", "bad", "Network problem in your area",
			isp.Name+"'s equipment near you isn't responding. They've been alerted and are working on it.", network["since"]), nil
	}
	rows, err := s.DB.Query(ctx, `SELECT kind, started_at FROM devices_customerissue WHERE subscriber_id = $1 AND ended_at IS NULL AND NOT anomaly`, sub.ID)
	if err != nil {
		return nil, err
	}
	issues := map[string]any{}
	for rows.Next() {
		var kind string
		var at time.Time
		if err := rows.Scan(&kind, &at); err != nil {
			rows.Close()
			return nil, err
		}
		issues[kind] = Time(at)
	}
	rows.Close()
	if at, ok := issues["reconnects"]; ok {
		detail := "Your device keeps reconnecting. Move closer to the Wi-Fi, or report it."
		if home {
			detail = "Your router keeps reconnecting. Check its power and the cable, or report it."
		}
		return v("unstable", "warn", "Your connection keeps dropping", detail, at), nil
	}
	if at, ok := issues["weak_signal"]; online && ok {
		return v("weak", "warn", "Weak Wi-Fi signal", "You're connected, but the signal is weak. Move closer to the router or access point for better speed.", at), nil
	}
	if online {
		return v("healthy", "good", "Working well", "You're connected and your provider's network is up.", nil), nil
	}
	if home {
		tone := "warn"
		if _, ok := issues["paid_offline"]; ok {
			tone = "bad"
		}
		return v("offline", tone, "Not connected", "Your router isn't connected. Check it's plugged in and its lights are on, then restart it. Still off? Report it below.",
			issues["paid_offline"]), nil
	}
	return v("offline", "warn", "Not connected", "Join the Wi-Fi and your phone signs in by itself.", nil), nil
}

// The sign-in page: whose account this is, and which ways to sign in it offers.
func (s *Server) custProvider(r *Request) (int, any, error) {
	isp, err := s.custISPOr404(r)
	if err != nil {
		return 0, nil, err
	}
	on, err := s.smsSignIn(r.Context())
	if err != nil {
		return 0, nil, err
	}
	if on {
		if on, err = s.ispTexts(r.Context(), isp); err != nil {
			return 0, nil, err
		}
	}
	return 200, map[string]any{"isp": isp.out(), "sms_sign_in": on}, nil
}

func (s *Server) custISPOr404(r *Request) (*custISP, error) {
	isp, err := s.custISP(r.Context(), ispBySlug, r.PathValue("slug"))
	if err == nil && isp == nil {
		return nil, Fail(404, "not_found", "This provider isn't on Syltech.")
	}
	return isp, err
}

func (s *Server) custSignIn(r *Request) (int, any, error) {
	var in signInIn
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if err := in.check(); err != nil {
		return 0, nil, err
	}
	if err := r.limit("cust-signin-ip", r.ip, 20, 15*time.Minute); err != nil {
		return 0, nil, err
	}
	isp, err := s.custISPOr404(r)
	if err != nil {
		return 0, nil, err
	}
	name := strings.ReplaceAll(strings.TrimSpace(*in.Username), " ", "")
	if err := r.limit("cust-signin-user", isp.ID+":"+strings.ToLower(name), 8, 15*time.Minute); err != nil {
		return 0, nil, err
	}
	found, err := s.custSubs(r.Context(), custByLoginISP, isp.ID, name) // home (pppoe) first
	if err != nil {
		return 0, nil, err
	}
	if len(found) == 0 {
		return 0, nil, signInFailed("username")
	}
	sub := found[0]
	if sub.Kind == "pppoe" {
		if *in.Password == "" {
			return 0, nil, passwordRequired()
		}
		if !hmac.Equal([]byte(s.password(r.Context(), sub)), []byte(*in.Password)) {
			return 0, nil, signInFailed("password")
		}
	}
	whole, err := s.wholeCustomer(r.Context(), sub)
	if err != nil {
		return 0, nil, err
	}
	return 200, s.custToken(isp.ID, whole), nil
}

// Text a 6-digit code to the phone on their account. The answer is the same whether or not the number is a
// customer's, so the page can't be used to find out who buys from whom.
func (s *Server) custCode(r *Request) (int, any, error) {
	var in phoneIn
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if err := in.check(false); err != nil {
		return 0, nil, err
	}
	if err := s.smsAllowed(r.Context()); err != nil {
		return 0, nil, err
	}
	if err := r.limit("cust-otp-ip", r.ip, 6, 15*time.Minute); err != nil {
		return 0, nil, err
	}
	isp, err := s.custISPOr404(r)
	if err != nil {
		return 0, nil, err
	}
	phone, err := custPhone(*in.Phone)
	if err != nil {
		return 0, nil, err
	}
	if err := r.limit("cust-otp-phone", isp.ID+":"+phone, 3, 15*time.Minute); err != nil {
		return 0, nil, err
	}
	texts, err := s.ispTexts(r.Context(), isp)
	if err != nil {
		return 0, nil, err
	}
	if !texts {
		return 0, nil, Fail(400, "sms_off", isp.Name+" doesn't send sign-in codes by SMS. Use your username or Wi-Fi login code.")
	}
	var known bool
	if err := s.DB.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM subscribers_subscriber WHERE isp_id = $1 AND phone = $2)`,
		isp.ID, phone).Scan(&known); err != nil {
		return 0, nil, err
	}
	if known {
		code := newOTP(isp.ID + ":" + phone)
		if _, err := messages.QueueSMS(r.Context(), s.DB, isp.ID, phone,
			code+" is your "+isp.Name+" sign-in code. It works for 10 minutes. Don't share it.", "action", "sign_in_code", "", nil); err != nil {
			return 0, nil, err
		}
	}
	return 200, map[string]any{"sent": true, "expires_in": int(otpTTL.Seconds())}, nil
}

func (s *Server) custVerify(r *Request) (int, any, error) {
	var in phoneIn
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if err := in.check(true); err != nil {
		return 0, nil, err
	}
	if err := s.smsAllowed(r.Context()); err != nil {
		return 0, nil, err
	}
	if err := r.limit("cust-otp-verify-ip", r.ip, 20, 15*time.Minute); err != nil {
		return 0, nil, err
	}
	isp, err := s.custISPOr404(r)
	if err != nil {
		return 0, nil, err
	}
	phone, err := custPhone(*in.Phone)
	if err != nil {
		return 0, nil, err
	}
	if err := checkOTP(isp.ID+":"+phone, *in.Code); err != nil {
		return 0, nil, err
	}
	subs, err := s.custSubs(r.Context(), custByPhoneISP, isp.ID, phone)
	if err != nil {
		return 0, nil, err
	}
	if len(subs) == 0 {
		return 0, nil, Fail(400, "sign_in_failed", "No account uses this phone number.").With(map[string]any{"field": "phone"})
	}
	return 200, s.custToken(isp.ID, subs), nil
}

// ---- the account ---------------------------------------------------------------------------------------------------

func (s *Server) custMe(r *Request) (int, any, error) {
	cs, err := s.customer(r)
	if err != nil {
		return 0, nil, err
	}
	now := time.Now()
	ids := make([]string, len(cs.subs))
	for i, x := range cs.subs {
		ids[i] = x.ID
	}
	// when the current run began: the earliest period still running (renewals stack after it)
	rows, err := s.DB.Query(r.Context(), `SELECT subscriber_id::text, min(starts_at) FROM subscribers_subscription
		WHERE subscriber_id = ANY($1::uuid[]) AND expires_at > now() GROUP BY subscriber_id`, ids)
	if err != nil {
		return 0, nil, err
	}
	starts := map[string]any{}
	for rows.Next() {
		var id string
		var at time.Time
		if err := rows.Scan(&id, &at); err != nil {
			rows.Close()
			return 0, nil, err
		}
		starts[id] = Time(at)
	}
	rows.Close()
	services := []map[string]any{}
	for _, x := range cs.subs {
		o := x.out(now)
		o["started_at"] = starts[x.ID]
		services = append(services, o)
	}
	wifi := cs.isp.Wifi
	if wifi == "" {
		wifi = cs.isp.Name
	}
	return 200, map[string]any{"isp": map[string]string{"name": cs.isp.Name, "slug": cs.isp.Slug, "support": cs.isp.Phone, "wifi": wifiName(wifi)},
		"name": cs.name(), "services": services}, nil
}

func (s *Server) custSubFromPath(r *Request, cs *custSession) (*custSub, error) {
	id := r.PathValue("sub")
	if !isUUID(id) {
		return nil, invalid("path.sub_id", "Input should be a valid UUID")
	}
	return cs.get(strings.ToLower(id))
}

// liveSessions: this customer's sessions right now, from syld's collector (routers in id order, as Django read them).
func (s *Server) liveSessions(ctx context.Context, isp string, sub *custSub) ([]map[string]any, error) {
	if s.Live == nil {
		return []map[string]any{}, nil
	}
	rows, err := s.DB.Query(ctx, `SELECT id::text FROM routers_router WHERE isp_id = $1 AND enabled AND status = 'online'
		AND ($2::uuid IS NULL OR id = $2) ORDER BY name LIMIT 500`, isp, sub.Router)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	states := s.Live.States(ids)
	keys := make([]string, 0, len(states))
	for k := range states {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := []map[string]any{}
	for _, k := range keys {
		for _, row := range states[k].Rows {
			if row.Sub == nil || *row.Sub != sub.ID || len(out) == 10 {
				continue
			}
			device := row.Device
			if device == "" {
				device = row.Maker
			}
			if device == "" {
				device = "Device"
			}
			out = append(out, map[string]any{"device": device, "maker": row.Maker, "mac": row.MAC, "uptime": row.Uptime,
				"down_bps": row.DownBps, "up_bps": row.UpBps, "plan_kbps": row.PlanKbps, "signal": row.Signal, "down_bytes": row.DownBytes, "up_bytes": row.UpBytes})
		}
	}
	return out, nil
}

// Everything the account shows for one service: usage right now, what they can buy, and their history.
func (s *Server) custService(r *Request) (int, any, error) {
	cs, err := s.customer(r)
	if err != nil {
		return 0, nil, err
	}
	sub, err := s.custSubFromPath(r, cs)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	sessions, err := s.liveSessions(ctx, cs.isp.ID, sub)
	if err != nil {
		return 0, nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT p.package_name, p.price::text, p.starts_at, p.expires_at, p.source, COALESCE(t.receipt, '')
		FROM subscribers_subscription p LEFT JOIN payments_mpesatransaction t ON t.id = p.payment_id
		WHERE p.subscriber_id = $1 ORDER BY p.starts_at DESC LIMIT 30`, sub.ID)
	if err != nil {
		return 0, nil, err
	}
	history, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (map[string]any, error) {
		var name, price, source, receipt string
		var start, end time.Time
		err := row.Scan(&name, &price, &start, &end, &source, &receipt)
		return map[string]any{"package": name, "price": price, "starts_at": Time(start), "expires_at": Time(end), "source": source,
			"receipt": receipt}, err
	})
	if err != nil {
		return 0, nil, err
	}
	if history == nil {
		history = []map[string]any{}
	}
	pkgs, err := s.custPackages(ctx, cs.isp.ID, sub.Kind)
	if err != nil {
		return 0, nil, err
	}
	setup, err := payments.ConfigOf(ctx, s.DB, &cs.isp.ID)
	if err != nil {
		return 0, nil, err
	}
	var paybill any
	if setup.Prompt() && setup.Gateway == "mpesa" && setup.Mpesa.Registered && sub.Username != "" {
		paybill = map[string]string{"number": setup.Mpesa.Number, "kind": setup.Mpesa.Kind, "account": sub.Username}
	}
	network, err := s.network(ctx, cs.isp.ID, []*custSub{sub})
	if err != nil {
		return 0, nil, err
	}
	now := time.Now()
	health, err := s.health(ctx, sub, cs.isp, len(sessions) > 0, network, now)
	if err != nil {
		return 0, nil, err
	}
	return 200, map[string]any{"service": sub.out(now), "online": len(sessions) > 0, "sessions": sessions, "network": network,
		"health": health, "history": history, "packages": pkgs, "ways": setup.Ways(), "paybill": paybill}, nil
}

func (s *Server) custPackages(ctx context.Context, isp, kind string) ([]*custPkg, error) {
	rows, err := s.DB.Query(ctx, `SELECT p.id::text, p.name, p.description, p.price::text, p.validity_value, p.validity_unit,
			b.download_kbps, b.upload_kbps, p.shared_users, p.data_limit_mb
		FROM packages_package p LEFT JOIN packages_bandwidth b ON b.id = p.bandwidth_id
		WHERE p.isp_id = $1 AND p.kind = $2 AND p.is_active ORDER BY p.price LIMIT 30`, isp, kind)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*custPkg, error) {
		p := &custPkg{kind: kind}
		err := row.Scan(&p.ID, &p.Name, &p.Description, &p.Price, &p.Value, &p.Unit, &p.Down, &p.Up, &p.Devices, &p.DataMB)
		return p, err
	})
	if out == nil {
		out = []*custPkg{}
	}
	return out, err
}

// Buy or renew from the account: an M-Pesa prompt, or the till/paybill from the M-Pesa menu. The page then follows
// the payment with the returned token.
func (s *Server) custBuy(r *Request) (int, any, error) {
	cs, err := s.customer(r)
	if err != nil {
		return 0, nil, err
	}
	var in struct {
		PackageID *string `json:"package_id"`
		Phone     *string `json:"phone"`
		Method    *string `json:"method"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	switch {
	case in.PackageID == nil:
		return 0, nil, invalid("package_id", "Field required")
	case !isUUID(*in.PackageID):
		return 0, nil, invalid("package_id", "Input should be a valid UUID")
	case in.Phone == nil:
		return 0, nil, invalid("phone", "Field required")
	case len([]rune(*in.Phone)) > 20:
		return 0, nil, invalid("phone", "String should have at most 20 characters")
	case in.Method != nil && *in.Method != "prompt" && *in.Method != "direct":
		return 0, nil, invalid("method", `String should match pattern '^(prompt|direct)$'`)
	}
	sub, err := s.custSubFromPath(r, cs)
	if err != nil {
		return 0, nil, err
	}
	if err := r.limit("cust-buy", sub.ID, maxBuyPerWindow, 10*time.Minute); err != nil {
		return 0, nil, err
	}
	var pid, pname, price string
	err = s.DB.QueryRow(r.Context(), `SELECT id::text, name, price::text FROM packages_package WHERE isp_id = $1 AND id = $2 AND kind = $3 AND is_active`,
		cs.isp.ID, *in.PackageID, sub.Kind).Scan(&pid, &pname, &price)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, Fail(400, "package_unavailable", "That package isn't available any more. Pick another.")
	}
	if err != nil {
		return 0, nil, err
	}
	amount, err := billing.Cents(price)
	if err != nil {
		return 0, nil, err
	}
	phone, err := custPhone(*in.Phone)
	if err != nil {
		return 0, nil, err
	}
	meta := map[string]any{"subscriber_id": sub.ID, "package_id": pid, "account": true}
	ref := sub.Username
	if ref == "" {
		ref = pname
	}
	ref = cut(ref, 12)
	if in.Method != nil && *in.Method == "direct" {
		t, err := payments.Direct(r.Context(), s.DB, s.Cfg.Debug, cs.isp.ID, "subscriber", phone, amount, ref, meta)
		if err != nil {
			return 0, nil, paymentError(err)
		}
		return 200, map[string]any{"id": t.ID, "token": t.Token, "kind": t.Kind, "number": t.Number, "account": t.Account,
			"amount": t.Charged, "direct": true}, nil
	}
	setup, err := payments.ConfigOf(r.Context(), s.DB, &cs.isp.ID)
	if err != nil {
		return 0, nil, err
	}
	if !setup.Prompt() {
		return 0, nil, Fail(400, "payments_off", cs.isp.Name+" isn't sending M-Pesa prompts. Pay from the M-Pesa menu instead.")
	}
	t, err := payments.Request(r.Context(), s.DB, s.Cfg.Debug, cs.isp.ID, "subscriber", phone, amount, ref, meta)
	if err != nil {
		return 0, nil, paymentError(err)
	}
	return 200, map[string]any{"id": t.ID, "token": t.Token, "amount": t.Amount, "charged": t.Charged, "test_mode": t.TestMode,
		"direct": false}, nil
}

// ---- vouchers ------------------------------------------------------------------------------------------------------

// Codes given to them (issued for the phone on their account) still to use, and codes they've used.
func (s *Server) custVouchers(r *Request) (int, any, error) {
	cs, err := s.customer(r)
	if err != nil {
		return 0, nil, err
	}
	var phones, ids []string
	labels := map[string]string{}
	for _, x := range cs.subs {
		if x.Phone != "" {
			phones = append(phones, x.Phone)
		}
		ids = append(ids, x.ID)
		labels[x.ID] = x.Username
		if labels[x.ID] == "" {
			labels[x.ID] = x.MAC
		}
	}
	const cols = `SELECT v.code, p.name, p.kind, p.validity_value, p.validity_unit, b.valid_until, v.used_at, v.used_by_id::text
		FROM subscribers_voucher v JOIN packages_package p ON p.id = v.package_id JOIN subscribers_voucherbatch b ON b.id = v.batch_id `
	scan := func(rows pgx.Rows) ([]map[string]any, error) {
		out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (map[string]any, error) {
			var code, name, kind, unit string
			var value int
			var until, used *time.Time
			var by *string
			err := row.Scan(&code, &name, &kind, &value, &unit, &until, &used, &by)
			on := ""
			if by != nil {
				on = labels[*by]
			}
			return map[string]any{"code": code, "package": name, "kind": kind, "validity_value": value, "validity_unit": unit,
				"valid_until": optTime(until), "used_at": optTime(used), "used_on": on}, err
		})
		if out == nil {
			out = []map[string]any{}
		}
		return out, err
	}
	available := []map[string]any{}
	if len(phones) > 0 {
		rows, err := s.DB.Query(r.Context(), cols+`WHERE v.isp_id = $1 AND v.status = 'unused' AND b.for_phone = ANY($2)
			AND (b.valid_until IS NULL OR b.valid_until > now()) ORDER BY v.id DESC LIMIT 30`, cs.isp.ID, phones)
		if err != nil {
			return 0, nil, err
		}
		if available, err = scan(rows); err != nil {
			return 0, nil, err
		}
	}
	rows, err := s.DB.Query(r.Context(), cols+`WHERE v.isp_id = $1 AND v.used_by_id = ANY($2::uuid[]) ORDER BY v.used_at DESC LIMIT 30`,
		cs.isp.ID, ids)
	if err != nil {
		return 0, nil, err
	}
	used, err := scan(rows)
	return 200, map[string]any{"available": available, "used": used}, err
}

func (s *Server) custVoucher(r *Request) (int, any, error) {
	cs, err := s.customer(r)
	if err != nil {
		return 0, nil, err
	}
	var in struct {
		Code *string `json:"code"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	switch {
	case in.Code == nil:
		return 0, nil, invalid("code", "Field required")
	case len([]rune(*in.Code)) < 4:
		return 0, nil, invalid("code", "String should have at least 4 characters")
	case len([]rune(*in.Code)) > 20:
		return 0, nil, invalid("code", "String should have at most 20 characters")
	}
	sub, err := s.custSubFromPath(r, cs)
	if err != nil {
		return 0, nil, err
	}
	if err := r.limit("cust-voucher", sub.ID, 8, 15*time.Minute); err != nil {
		return 0, nil, err
	}
	if !truthy(cs.isp.addons["vouchers"]) {
		return 0, nil, Fail(400, "vouchers_disabled", "Vouchers are off for your business. Switch them on in Settings → General.")
	}
	code := strings.NewReplacer("-", "", " ", "").Replace(strings.ToUpper(strings.TrimSpace(*in.Code)))
	if err := s.redeem(r.Context(), cs.isp.ID, code, sub.ID, nil); err != nil {
		return 0, nil, err
	}
	var name string
	var until time.Time
	if err := s.DB.QueryRow(r.Context(), `SELECT package_name, expires_at FROM subscribers_subscription WHERE subscriber_id = $1
		ORDER BY created_at DESC LIMIT 1`, sub.ID).Scan(&name, &until); err != nil {
		return 0, nil, err
	}
	return 200, map[string]any{"package": name, "expires_at": Time(until)}, nil
}

// ---- support -------------------------------------------------------------------------------------------------------

var ticketCategories = map[string]string{"no_internet": "No internet", "slow": "Slow internet", "payment": "Payment or package",
	"device": "Device or Wi-Fi", "install": "Installation or move", "other": "Other"}

const ticketCols = `SELECT id, title, category, status, description, created_at, updated_at, resolved_at, subscriber_id::text FROM support_ticket `

func scanTicket(row pgx.CollectableRow) (map[string]any, error) {
	var id int64
	var title, cat, status, desc string
	var created, updated time.Time
	var resolved *time.Time
	var sub *string
	err := row.Scan(&id, &title, &cat, &status, &desc, &created, &updated, &resolved, &sub)
	var service any
	if sub != nil {
		service = *sub
	}
	return map[string]any{"id": id, "title": title, "category": cat, "status": status, "description": desc,
		"created_at": Time(created), "updated_at": Time(updated), "resolved_at": optTime(resolved), "service_id": service}, err
}

func (s *Server) custTickets(r *Request) (int, any, error) {
	cs, err := s.customer(r)
	if err != nil {
		return 0, nil, err
	}
	ids := make([]string, len(cs.subs))
	for i, x := range cs.subs {
		ids[i] = x.ID
	}
	rows, err := s.DB.Query(r.Context(), ticketCols+`WHERE isp_id = $1 AND subscriber_id = ANY($2::uuid[]) ORDER BY id DESC LIMIT 30`, cs.isp.ID, ids)
	if err != nil {
		return 0, nil, err
	}
	out, err := pgx.CollectRows(rows, scanTicket)
	if out == nil {
		out = []map[string]any{}
	}
	return 200, out, err
}

// 'Contact support': lands in the ISP's Tickets → Customers with the service attached, and rings the bell.
func (s *Server) custReport(r *Request) (int, any, error) {
	cs, err := s.customer(r)
	if err != nil {
		return 0, nil, err
	}
	var in struct {
		ServiceID   *string `json:"service_id"`
		Category    *string `json:"category"`
		Description *string `json:"description"`
		Contact     *string `json:"contact"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	switch {
	case in.ServiceID == nil:
		return 0, nil, invalid("service_id", "Field required")
	case !isUUID(*in.ServiceID):
		return 0, nil, invalid("service_id", "Input should be a valid UUID")
	case in.Category == nil:
		return 0, nil, invalid("category", "Field required")
	case ticketCategories[*in.Category] == "":
		return 0, nil, invalid("category", `String should match pattern '^(no_internet|slow|payment|device|install|other)$'`)
	case in.Description == nil:
		return 0, nil, invalid("description", "Field required")
	case len([]rune(*in.Description)) < 5:
		return 0, nil, invalid("description", "String should have at least 5 characters")
	case len([]rune(*in.Description)) > 2000:
		return 0, nil, invalid("description", "String should have at most 2000 characters")
	case in.Contact != nil && len([]rune(*in.Contact)) > 20:
		return 0, nil, invalid("contact", "String should have at most 20 characters")
	}
	sub, err := cs.get(strings.ToLower(*in.ServiceID))
	if err != nil {
		return 0, nil, err
	}
	if err := r.limit("cust-ticket", sub.ID, 5, time.Hour); err != nil {
		return 0, nil, err
	}
	var dup bool
	if err := s.DB.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM support_ticket WHERE subscriber_id = $1 AND status = 'open'
		AND created_at >= now() - interval '1 hour' AND category = $2)`, sub.ID, *in.Category).Scan(&dup); err != nil {
		return 0, nil, err
	}
	if dup {
		return 0, nil, Fail(400, "duplicate", "You already reported this in the last hour. We're on it.")
	}
	label := ticketCategories[*in.Category]
	who := sub.Name
	if who == "" {
		who = sub.Username
	}
	if who == "" {
		who = sub.Phone
	}
	contact := ""
	if in.Contact != nil {
		contact = payments.NormalizePhone(*in.Contact)
	}
	if contact == "" {
		contact = sub.Phone
	}
	desc := strings.TrimSpace(*in.Description)
	var out map[string]any
	err = pgx.BeginFunc(r.Context(), s.DB, func(q pgx.Tx) error {
		rows, err := q.Query(r.Context(), `INSERT INTO support_ticket (title, description, category, priority, status, contact, created_at,
				updated_at, isp_id, router_id, subscriber_id)
			VALUES ($1, $2, $3, 'normal', 'open', $4, now(), now(), $5, $6, $7)
			RETURNING id, title, category, status, description, created_at, updated_at, resolved_at, subscriber_id::text`,
			cut(label+": "+who, 140), desc, *in.Category, contact, cs.isp.ID, sub.Router, sub.ID)
		if err != nil {
			return err
		}
		if out, err = pgx.CollectExactlyOneRow(rows, scanTicket); err != nil {
			return err
		}
		return messages.Notify(r.Context(), q, s.Cfg.SiteURL, messages.Notification{ISP: cs.isp.ID, Kind: "customer_ticket",
			Link: fmt.Sprintf("/tickets/customers?t=%d", out["id"]), Severity: "info", Title: who + " reported: " + label, Body: cut(desc, 200)})
	})
	return 200, out, err
}

// A payment started from the account, followed until it's paid (or failed).
func (s *Server) custPayment(r *Request) (int, any, error) {
	cs, err := s.customer(r)
	if err != nil {
		return 0, nil, err
	}
	id := r.PathValue("tx")
	if !isUUID(id) {
		return 0, nil, invalid("path.tx_id", "Input should be a valid UUID")
	}
	var st, code, reason string
	var receipt *string
	var done bool
	var meta map[string]any
	err = s.DB.QueryRow(r.Context(), `SELECT status, result_code, failure_reason, receipt, fulfilled_at IS NOT NULL, meta
		FROM payments_mpesatransaction WHERE id = $1 AND isp_id = $2`, id, cs.isp.ID).Scan(&st, &code, &reason, &receipt, &done, &meta)
	notFound := Fail(404, "not_found", "Payment not found.")
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, notFound
	}
	if err != nil {
		return 0, nil, err
	}
	sid, _ := meta["subscriber_id"].(string)
	if _, err := cs.get(sid); err != nil {
		return 0, nil, notFound
	}
	out := ""
	if st == "failed" {
		out = genericFailure
		if customerReasons[code] {
			out = reason
		}
	}
	rc := ""
	if receipt != nil {
		rc = *receipt
	}
	return 200, map[string]any{"status": st, "failure_reason": out, "done": done, "receipt": rc}, nil
}

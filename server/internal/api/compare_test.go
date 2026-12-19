package api

// The contract check: the same requests, signed in as the same people, sent to Django and to syld over the same
// database, must get the same JSON. Run it with a Django on DJANGO_URL whose DJANGO_SECRET_KEY is COMPARE_SECRET:
//
//	DJANGO_URL=http://127.0.0.1:18000 COMPARE_SECRET=... TEST_DATABASE_URL=... go test -run TestSameAsDjango ./internal/api/

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"syltech/internal/fernet"
	"syltech/internal/keyring"
)

type comparer struct {
	t            *testing.T
	django, syld string
}

func (c *comparer) get(base, path, token string, hdr map[string]string) (int, any, []byte) {
	return c.send(base, "GET", path, token, hdr, nil)
}

func (c *comparer) send(base, method, path, token string, hdr map[string]string, body any) (int, any, []byte) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = strings.NewReader(string(b))
	}
	req, _ := http.NewRequest(method, base+"/api/v1"+path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var v any
	_ = json.Unmarshal(raw, &v)
	return resp.StatusCode, v, raw
}

// diff lists where two JSON values differ (at most a few, with their paths).
func diff(path string, a, b any, out *[]string) {
	if len(*out) > 8 {
		return
	}
	switch x := a.(type) {
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok {
			*out = append(*out, fmt.Sprintf("%s: %T vs %T", path, a, b))
			return
		}
		keys := map[string]bool{}
		for k := range x {
			keys[k] = true
		}
		for k := range y {
			keys[k] = true
		}
		sorted := make([]string, 0, len(keys))
		for k := range keys {
			sorted = append(sorted, k)
		}
		sort.Strings(sorted)
		for _, k := range sorted {
			diff(path+"."+k, x[k], y[k], out)
		}
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			*out = append(*out, fmt.Sprintf("%s: %d items vs %v", path, len(x), describe(b)))
			return
		}
		for i := range x {
			diff(fmt.Sprintf("%s[%d]", path, i), x[i], y[i], out)
		}
	default:
		if !reflect.DeepEqual(a, b) {
			*out = append(*out, fmt.Sprintf("%s: django %v, go %v", path, short(a), short(b)))
		}
	}
}

func tokensOnly(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			if s, ok := x.(string); ok && k == "token" && s != "" {
				t[k] = "<token>"
			} else {
				t[k] = tokensOnly(x)
			}
		}
	case []any:
		for i := range t {
			t[i] = tokensOnly(t[i])
		}
	}
	return v
}

func fieldsOnly(v any) any {
	m, _ := v.(map[string]any)
	e, _ := m["error"].(map[string]any)
	d, _ := e["details"].(map[string]any)
	f, _ := d["fields"].(map[string]any)
	keys := []string{}
	for k := range f {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return map[string]any{"code": e["code"], "fields": strings.Join(keys, ",")}
}

func describe(v any) string {
	if l, ok := v.([]any); ok {
		return fmt.Sprintf("%d items", len(l))
	}
	return fmt.Sprintf("%T", v)
}

func short(v any) string {
	s := fmt.Sprint(v)
	if len(s) > 80 {
		s = s[:80] + "…"
	}
	return s
}

func (c *comparer) same(path, token string, hdr map[string]string) {
	c.t.Helper()
	c.sameSend("GET", path, token, hdr, nil)
}

func (c *comparer) sameSend(method, path, token string, hdr map[string]string, body any) {
	c.t.Helper()
	ds, dv, draw := c.send(c.django, method, path, token, hdr, body)
	gs, gv, graw := c.send(c.syld, method, path, token, hdr, body)
	if ds != gs {
		c.t.Errorf("%s %s: status django %d, go %d\n  django: %.300s\n  go:     %.300s", method, path, ds, gs, draw, graw)
		return
	}
	if ds == 422 { // validation: the same code and the same fields; Pydantic's exact wording isn't part of the contract
		dv, gv = fieldsOnly(dv), fieldsOnly(gv)
	}
	dv, gv = tokensOnly(dv), tokensOnly(gv) // fresh session tokens carry the time they were signed
	var out []string
	diff("", dv, gv, &out)
	if len(out) > 0 {
		c.t.Errorf("%s %s (%d):\n  %s", method, path, ds, strings.Join(out, "\n  "))
	}
}

func TestSameAsDjango(t *testing.T) {
	django, secret, dsn := os.Getenv("DJANGO_URL"), os.Getenv("COMPARE_SECRET"), os.Getenv("TEST_DATABASE_URL")
	if django == "" || secret == "" || dsn == "" {
		t.Skip("DJANGO_URL, COMPARE_SECRET and TEST_DATABASE_URL are needed")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close) // registered first, so it runs after the test's own cleanups
	var ring *keyring.Ring
	if k := os.Getenv("COMPARE_FERNET"); k != "" { // local Django's FIELD_ENCRYPTION_KEY: home customers' passwords
		keys, err := fernet.Parse(k)
		if err != nil {
			t.Fatal(err)
		}
		ring = &keyring.Ring{DB: db, Master: keys}
	}
	s := New(db, ring, Config{SigningKey: secret, SecretKey: secret, AccessTTL: time.Hour, RefreshTTL: time.Hour,
		PlatformAccess: time.Hour, PlatformRefresh: time.Hour, Debug: os.Getenv("COMPARE_DEBUG") != ""}, nil)
	srv := httptest.NewServer(s)
	defer srv.Close()
	c := &comparer{t: t, django: strings.TrimRight(django, "/"), syld: srv.URL}

	// the ISP with the most history, an owner of it, and a platform super admin
	var isp string
	if err := db.QueryRow(ctx, `SELECT isp_id::text FROM audit_auditlog WHERE isp_id IS NOT NULL GROUP BY isp_id ORDER BY count(*) DESC LIMIT 1`).Scan(&isp); err != nil {
		t.Skip("no activity in the test database")
	}
	stamp := time.Now().UnixNano()
	insert := `INSERT INTO accounts_user (id, email, full_name, phone, password, is_active, is_staff, is_platform_admin,
		is_superuser, platform_role, token_version, tour, date_joined) VALUES (gen_random_uuid(), $1, $2, '', '!', true, false,
		$3, false, $4, 0, '{}', now()) RETURNING id::text`
	var owner, super, support string
	_ = db.QueryRow(ctx, insert, fmt.Sprintf("cmp-owner-%d@example.test", stamp), "Compare Owner", false, "").Scan(&owner)
	_ = db.QueryRow(ctx, insert, fmt.Sprintf("cmp-super-%d@example.test", stamp), "Compare Super", true, "super_admin").Scan(&super)
	_ = db.QueryRow(ctx, insert, fmt.Sprintf("cmp-support-%d@example.test", stamp), "Compare Support", true, "support").Scan(&support)
	_, err = db.Exec(ctx, `INSERT INTO tenancy_membership (id, created_at, updated_at, role, is_active, isp_id, user_id)
		VALUES ((SELECT COALESCE(max(id), 0) + 1 FROM tenancy_membership), now(), now(), 'owner', true, $1, $2)`, isp, owner)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ids := []string{owner, super, support}
		_, _ = db.Exec(ctx, `DELETE FROM tenancy_membership WHERE user_id = ANY($1::uuid[])`, ids)
		_, _ = db.Exec(ctx, `DELETE FROM accounts_user WHERE id = ANY($1::uuid[])`, ids)
	})
	tok := func(id, sc string) string {
		now := time.Now().Unix()
		return s.sign(claims{Sub: id, Typ: "access", Scp: sc, Ver: 0, Iat: now, Exp: now + 600, Jti: fmt.Sprint(stamp)})
	}
	ownerTok, superTok, supportTok := tok(owner, scopeISP), tok(super, scopePlatform), tok(support, scopePlatform)
	assist := map[string]string{"X-Assist-ISP": isp}

	for _, p := range []string{"/notifications", "/notifications?limit=2", "/notifications?unread=true&limit=50",
		"/notifications?limit=0", "/notifications?limit=500", "/notifications/unread", "/notifications/prefs",
		"/isp/activity", "/isp/activity?page=2&page_size=10", "/isp/activity?category=customers", "/isp/activity?category=nope",
		"/isp/activity?q=router", "/isp/activity?q=%25", "/isp/activity?since=2026-01-01&until=2026-12-31",
		"/isp/activity?page_size=5", "/isp/activity?actor=not-a-uuid", "/isp/activity/people",
		"/geo/counties", "/geo/counties/Nope/wards.geojson", "/geo/search?q=a",
		"/geo/reverse?lat=-1.1&lng=37.01", "/geo/reverse?lat=-1.2921&lng=36.8219", "/geo/reverse?lat=9&lng=37", "/geo/reverse?lat=x&lng=37",
		"/geo/counties.geojson", "/geo/counties/Kiambu/wards.geojson", "/geo/counties/kiambu/wards.geojson", "/geo/search?q=Juja"} {
		c.same(p, ownerTok, nil)
	}
	for _, p := range []string{"/platform/activity", "/platform/activity?isp=" + isp, "/platform/activity?category=sign_in",
		"/platform/activity/people", "/geo/counties"} {
		c.same(p, superTok, nil)
	}
	c.same("/platform/activity", supportTok, nil) // not their section
	c.same("/notifications/prefs", superTok, assist)
	c.same("/notifications", "not-a-token", nil)
	c.same("/isp/activity", superTok, nil) // a console session on the dashboard

	comparePortal(t, c, db)
	compareCustomer(t, c, s, db)
}

// A customer's account: sign-in (at a provider and anywhere), the account, a service, vouchers, tickets.
func compareCustomer(t *testing.T, c *comparer, s *Server, db *pgxpool.Pool) {
	ctx := context.Background()
	type pick struct{ isp, slug, id, username string }
	var home, spot pick
	_ = db.QueryRow(ctx, `SELECT s.isp_id::text, i.slug, s.id::text, s.username FROM subscribers_subscriber s JOIN tenancy_isp i ON i.id = s.isp_id
		WHERE s.kind = 'pppoe' AND i.status = 'active' AND s.username <> '' AND s.password_enc <> '' ORDER BY s.account_id IS NULL, s.created_at LIMIT 1`).
		Scan(&home.isp, &home.slug, &home.id, &home.username)
	_ = db.QueryRow(ctx, `SELECT s.isp_id::text, i.slug, s.id::text, s.username FROM subscribers_subscriber s JOIN tenancy_isp i ON i.id = s.isp_id
		WHERE s.kind = 'hotspot' AND i.status = 'active' AND s.username <> '' ORDER BY s.expires_at DESC NULLS LAST LIMIT 1`).
		Scan(&spot.isp, &spot.slug, &spot.id, &spot.username)
	if home.id == "" || spot.id == "" {
		t.Log("no customers to compare")
		return
	}
	session := func(p pick) string {
		subs, err := s.custSubs(ctx, custByIDs, p.isp, []string{p.id})
		if err != nil || len(subs) == 0 {
			t.Fatal("customer", err)
		}
		whole, _ := s.wholeCustomer(ctx, subs[0])
		return s.custToken(p.isp, whole)["token"].(string)
	}
	homeTok, spotTok := session(home), session(spot)
	for _, p := range []string{"/customer/sign-in-ways", "/customer/" + home.slug, "/customer/no-such-isp"} {
		c.same(p, "", nil)
	}
	for _, tok := range []string{homeTok, spotTok} {
		for _, p := range []string{"/customer/me/account", "/customer/me/vouchers", "/customer/me/tickets",
			"/customer/me/payments/00000000-0000-0000-0000-000000000000", "/customer/me/payments/nope",
			"/customer/me/services/00000000-0000-0000-0000-000000000000", "/customer/me/services/bad"} {
			c.same(p, tok, nil)
		}
	}
	c.same("/customer/me/services/"+home.id, homeTok, nil)
	c.same("/customer/me/services/"+spot.id, spotTok, nil)
	c.same("/customer/me/account", "forged", nil)
	c.same("/customer/me/account", "", nil)
	posts := []struct {
		path, tok string
		body      any
	}{
		{"/customer/accounts", "", map[string]any{"tokens": []string{homeTok, "forged", "", spotTok}}},
		{"/customer/" + spot.slug + "/sign-in", "", map[string]any{"username": strings.ToLower(spot.username)}},
		{"/customer/" + home.slug + "/sign-in", "", map[string]any{"username": home.username}},
		{"/customer/" + home.slug + "/sign-in", "", map[string]any{"username": home.username, "password": "wrong-password"}},
		{"/customer/" + home.slug + "/sign-in", "", map[string]any{"username": "nobody-at-all"}},
		{"/customer/sign-in", "", map[string]any{"username": spot.username}},
		{"/customer/sign-in", "", map[string]any{"username": home.username}},
		{"/customer/sign-in", "", map[string]any{"username": home.username, "password": "wrong-password"}},
		{"/customer/sign-in", "", map[string]any{"username": "zz"}},
		{"/customer/sms-code", "", map[string]any{"phone": "0712345678"}},
		{"/customer/" + home.slug + "/sms-code/verify", "", map[string]any{"phone": "0712345678", "code": "123"}},
		{"/customer/me/services/" + home.id + "/buy", homeTok, map[string]any{"package_id": "00000000-0000-0000-0000-000000000000", "phone": "0712345678"}},
		{"/customer/me/services/" + home.id + "/buy", homeTok, map[string]any{"package_id": "x", "phone": "0712345678"}},
		{"/customer/me/services/" + home.id + "/buy", homeTok, map[string]any{"package_id": "00000000-0000-0000-0000-000000000000", "phone": "0712345678", "method": "cash"}},
		{"/customer/me/services/" + home.id + "/voucher", homeTok, map[string]any{"code": "NOPE-NOPE"}},
		{"/customer/me/tickets", homeTok, map[string]any{"service_id": home.id, "category": "nonsense", "description": "It is slow"}},
		{"/customer/me/tickets", homeTok, map[string]any{"service_id": spot.id, "category": "slow", "description": "It is slow"}},
	}
	for _, p := range posts {
		c.sameSend("POST", p.path, p.tok, nil, p.body)
	}
}

// The hotspot portal and the public map: reads, and writes that stop before changing anything.
func comparePortal(t *testing.T, c *comparer, db *pgxpool.Pool) {
	ctx := context.Background()
	var slug, mac, user string
	err := db.QueryRow(ctx, `SELECT i.slug, COALESCE((SELECT mac_address FROM subscribers_subscriber s WHERE s.isp_id = i.id AND s.kind = 'hotspot'
			AND s.mac_address <> '' ORDER BY s.created_at LIMIT 1), ''),
			COALESCE((SELECT username FROM subscribers_subscriber s WHERE s.isp_id = i.id AND s.kind = 'hotspot' AND s.username <> '' LIMIT 1), '')
		FROM tenancy_isp i WHERE i.status = 'active' AND EXISTS (SELECT 1 FROM packages_package p WHERE p.isp_id = i.id AND p.kind = 'hotspot' AND p.is_active)
		ORDER BY (SELECT count(*) FROM packages_package p WHERE p.isp_id = i.id) DESC LIMIT 1`).Scan(&slug, &mac, &user)
	if err != nil {
		t.Logf("no hotspot ISP: %v", err)
		return
	}
	var tx, token string
	_ = db.QueryRow(ctx, `SELECT t.id::text, t.public_token FROM payments_mpesatransaction t JOIN tenancy_isp i ON i.id = t.isp_id
		WHERE i.slug = $1 ORDER BY t.created_at DESC LIMIT 1`, slug).Scan(&tx, &token)
	var lat, lng float64
	_ = db.QueryRow(ctx, `SELECT round(latitude, 2)::float8, round(longitude, 2)::float8 FROM routers_router WHERE latitude IS NOT NULL AND enabled LIMIT 1`).Scan(&lat, &lng)
	gets := []string{"/portal?q=a", "/portal?q=" + slug[:3], "/portal?q=net", "/portal/coverage",
		fmt.Sprintf("/portal/near?lat=%v&lng=%v", lat, lng), "/portal/near?lat=-1.29&lng=36.82", "/portal/near?lat=9&lng=37",
		"/portal/near?lat=x&lng=37", "/portal/near?lng=37", "/portal/places?q=a",
		"/portal/" + slug, "/portal/no-such-isp", "/portal/" + slug + "/device?mac=" + mac, "/portal/" + slug + "/device?mac=bad",
		"/portal/" + slug + "/device?mac=02:00:00:00:00:01", "/portal/" + slug + "/device",
		"/portal/" + slug + "/payments/" + tx + "?token=" + token, "/portal/" + slug + "/payments/" + tx + "?token=wrong",
		"/portal/" + slug + "/payments/not-a-uuid", "/portal/" + slug + "/payments/00000000-0000-0000-0000-000000000000"}
	for _, p := range gets {
		c.same(p, "", nil)
	}
	posts := []struct {
		path string
		body any
	}{
		{"/portal/" + slug + "/login", map[string]any{"username": "nobody-here"}},
		{"/portal/" + slug + "/login", map[string]any{"username": "ab"}},
		{"/portal/" + slug + "/login", map[string]any{"username": strings.ToLower(user)}},
		{"/portal/no-such-isp/login", map[string]any{"username": "abc"}},
		{"/portal/" + slug + "/reconnect", map[string]any{"receipt": "ZZZZ 0000 99"}},
		{"/portal/" + slug + "/reconnect", map[string]any{"receipt": "short"}},
		{"/portal/" + slug + "/buy", map[string]any{"mac": "bad", "phone": "0712345678", "package_id": "00000000-0000-0000-0000-000000000000"}},
		{"/portal/" + slug + "/buy", map[string]any{"mac": "02:00:00:00:00:02", "phone": "12", "package_id": "00000000-0000-0000-0000-000000000000"}},
		{"/portal/" + slug + "/buy", map[string]any{"mac": "02:00:00:00:00:02", "phone": "0712345678", "package_id": "x"}},
		{"/portal/" + slug + "/buy", map[string]any{"mac": "02:00:00:00:00:02", "phone": "0712345678", "package_id": "00000000-0000-0000-0000-000000000000"}},
		{"/portal/" + slug + "/pay-direct", map[string]any{"mac": "02:00:00:00:00:02", "phone": "0712345678", "package_id": "00000000-0000-0000-0000-000000000000"}},
		{"/portal/" + slug + "/voucher", map[string]any{"mac": "02-00-00-00-00-02", "code": "ab"}},
		{"/portal/no-such-isp/voucher", map[string]any{"mac": "02-00-00-00-00-02", "code": "ABCD-EFGH"}},
	}
	for _, p := range posts {
		c.sameSend("POST", p.path, "", nil, p.body)
	}
}

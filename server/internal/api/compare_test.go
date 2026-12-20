package api

// The contract check: the same requests, signed in as the same people, sent to Django and to syld over the same
// database, must get the same JSON. Run it with a Django on DJANGO_URL whose DJANGO_SECRET_KEY is COMPARE_SECRET:
//
//	DJANGO_URL=http://127.0.0.1:18000 COMPARE_SECRET=... TEST_DATABASE_URL=... go test -run TestSameAsDjango ./internal/api/

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"syltech/internal/fernet"
	"syltech/internal/keyring"
	"syltech/internal/routers"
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

// Lists Django returned in no particular order (grouped queries drop the model's ordering).
var unordered = map[string]bool{"/bandwidths": true, "/vouchers/batches": true}

func byID(v any) any {
	list, ok := v.([]any)
	if !ok {
		return v
	}
	sort.Slice(list, func(i, j int) bool {
		a, _ := list[i].(map[string]any)
		b, _ := list[j].(map[string]any)
		return fmt.Sprint(a["id"]) < fmt.Sprint(b["id"])
	})
	return list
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
	dv, gv = tokensOnly(dv), tokensOnly(gv)         // fresh session tokens carry the time they were signed
	if unordered[strings.SplitN(path, "?", 2)[0]] { // Django left these unordered; syld sorts them
		dv, gv = byID(dv), byID(gv)
	}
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
		PlatformAccess: time.Hour, PlatformRefresh: time.Hour, Debug: os.Getenv("COMPARE_DEBUG") != "",
		// Django's defaults on a development machine
		AllowDirect: os.Getenv("COMPARE_DEBUG") != "", SetupBase: "https://example.invalid", PublicBase: "https://example.invalid",
		Scripts: routers.Scripts{Endpoint: "10.231.0.10:51820", WGSubnet: "10.66.0.0/16", OVPNSubnet: "10.67.0.0/16", OVPNPort: 1194}}, nil)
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
	_, err = db.Exec(ctx, `INSERT INTO tenancy_membership (created_at, updated_at, role, is_active, isp_id, user_id)
		VALUES (now(), now(), 'owner', true, $1, $2)`, isp, owner)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ids := []string{owner, super, support}
		_, _ = db.Exec(ctx, `DELETE FROM audit_auditlog WHERE actor_id = ANY($1::uuid[])`, ids) // whatever the test did as them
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
	comparePackages(t, c, db, isp, ownerTok)
	var tech string
	_ = db.QueryRow(ctx, insert, fmt.Sprintf("cmp-tech-%d@example.test", stamp), "Compare Tech", true, "tech").Scan(&tech)
	t.Cleanup(func() { _, _ = db.Exec(context.Background(), `DELETE FROM accounts_user WHERE id = $1`, tech) })
	compareSupport(t, c, db, isp, owner, ownerTok, superTok, supportTok, tok(tech, scopePlatform))
	compareVouchers(t, c, db, isp, ownerTok)
	compareSubscribers(t, c, db, isp, ownerTok)
	compareRouters(t, c, db, isp, ownerTok, superTok)
	compareDevices(t, c, s, db, isp, ownerTok)
	compareAnalytics(t, c, ownerTok)
	compareTeam(t, c, db, isp, owner, super, ownerTok, superTok, supportTok)
	compareSecurity(t, c, db, superTok, supportTok)
	compareISP(t, c, s, db, isp, ownerTok, superTok)
	comparePlatform(t, c, db, isp, superTok, supportTok)
	compareBilling(t, c, db, isp, ownerTok, superTok, supportTok)
	compareContent(t, c, db, superTok, supportTok)
	compareSMS(t, c, db, isp, ownerTok, superTok, supportTok)
	comparePaySettings(t, c, db, isp, ownerTok, superTok, supportTok)
	compareExports(t, c, db, isp, ownerTok)
	compareDev(t, c, db, isp)
}

// Customers: the list and its counts every way it filters, details of real customers, and writes made on each
// side read back on both.
func compareSubscribers(t *testing.T, c *comparer, db *pgxpool.Pool, isp, tok string) {
	ctx := context.Background()
	start := time.Now()
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = db.Exec(ctx, `DELETE FROM audit_auditlog WHERE target_type = 'Subscriber' AND created_at >= $1 AND (target_label LIKE 'Cmp%' OR target_label LIKE 'cmp%')`, start)
		_, _ = db.Exec(ctx, `DELETE FROM subscribers_subscriber WHERE isp_id = $1 AND created_at >= $2 AND (username ILIKE 'cmp%' OR full_name LIKE 'Cmp%')`, isp, start)
		_, _ = db.Exec(ctx, `DELETE FROM subscribers_customeraccount a WHERE a.isp_id = $1 AND a.created_at >= $2
			AND NOT EXISTS (SELECT 1 FROM subscribers_subscriber s WHERE s.account_id = a.id)`, isp, start)
	})
	var pppoe, hotspot, grouped, hotPkg, pppPkg, hotRouter string
	_ = db.QueryRow(ctx, `SELECT id::text FROM subscribers_subscriber WHERE isp_id = $1 AND kind = 'pppoe' ORDER BY created_at LIMIT 1`, isp).Scan(&pppoe)
	_ = db.QueryRow(ctx, `SELECT id::text FROM subscribers_subscriber WHERE isp_id = $1 AND kind = 'hotspot' ORDER BY created_at LIMIT 1`, isp).Scan(&hotspot)
	_ = db.QueryRow(ctx, `SELECT id::text FROM subscribers_subscriber WHERE isp_id = $1 AND account_id IS NOT NULL LIMIT 1`, isp).Scan(&grouped)
	_ = db.QueryRow(ctx, `SELECT id::text FROM packages_package WHERE isp_id = $1 AND kind = 'hotspot' LIMIT 1`, isp).Scan(&hotPkg)
	_ = db.QueryRow(ctx, `SELECT id::text FROM packages_package WHERE isp_id = $1 AND kind = 'pppoe' LIMIT 1`, isp).Scan(&pppPkg)
	_ = db.QueryRow(ctx, `SELECT id::text FROM routers_router WHERE isp_id = $1 AND mode IN ('hotspot', 'both') LIMIT 1`, isp).Scan(&hotRouter)
	for _, p := range []string{"/subscribers", "/subscribers?kind=pppoe", "/subscribers?kind=hotspot&page=2&page_size=5", "/subscribers?state=active",
		"/subscribers?state=expired", "/subscribers?state=expiring", "/subscribers?state=never", "/subscribers?state=disabled",
		"/subscribers?state=today", "/subscribers?q=a", "/subscribers?q=0712345678", "/subscribers?q=%25", "/subscribers?router_id=" + hotRouter,
		"/subscribers?state=bad", "/subscribers?page=0", "/subscribers?page_size=101", "/subscribers/bad",
		"/subscribers/00000000-0000-0000-0000-000000000000"} {
		c.same(p, tok, nil)
	}
	for _, id := range []string{pppoe, hotspot, grouped} {
		if id != "" {
			c.same("/subscribers/"+id, tok, nil)
		}
	}
	type req struct {
		method, path string
		body         any
	}
	fails := []req{
		{"POST", "/subscribers", map[string]any{"kind": "cable", "username": "cmp-x"}},
		{"POST", "/subscribers", map[string]any{"kind": "pppoe", "username": "no spaces allowed"}},
		{"POST", "/subscribers", map[string]any{"kind": "pppoe", "username": "cmp-x", "phone": "12345"}},
		{"POST", "/subscribers", map[string]any{"kind": "hotspot", "username": "cmp-x", "mac_address": "zz"}},
		{"POST", "/subscribers", map[string]any{"kind": "hotspot", "username": "cmp-x", "latitude": 9}},
		{"POST", "/subscribers", map[string]any{"kind": "hotspot", "username": "cmp-x", "router_id": "00000000-0000-0000-0000-000000000000"}},
		{"POST", "/subscribers", map[string]any{"kind": "pppoe", "username": "cmp-x", "package_id": "00000000-0000-0000-0000-000000000000"}},
		{"POST", "/subscribers", map[string]any{"kind": "pppoe", "username": "cmp-x", "same_customer_as": "00000000-0000-0000-0000-000000000000"}},
	}
	if pppoe != "" {
		fails = append(fails, req{"POST", "/subscribers/" + pppoe + "/new-code", nil}, req{"PUT", "/subscribers/" + pppoe + "/location", map[string]any{"latitude": -1.2}},
			req{"PUT", "/subscribers/" + pppoe + "/expiry", map[string]any{"expires_at": "2099-01-01T00:00:00Z"}},
			req{"PUT", "/subscribers/" + pppoe + "/expiry", map[string]any{"expires_at": "tomorrow"}},
			req{"POST", "/subscribers/" + pppoe + "/package", map[string]any{"package_id": "00000000-0000-0000-0000-000000000000"}},
			req{"POST", "/subscribers/" + pppoe + "/disabled", map[string]any{}},
			req{"PATCH", "/subscribers/" + pppoe, map[string]any{"username": "x"}})
		if hotPkg != "" {
			fails = append(fails, req{"POST", "/subscribers/" + pppoe + "/package", map[string]any{"package_id": hotPkg}},
				req{"POST", "/subscribers/" + pppoe + "/pay", map[string]any{"package_id": hotPkg}})
		}
	}
	if hotspot != "" {
		fails = append(fails, req{"POST", "/subscribers/" + hotspot + "/password", nil})
	}
	for _, x := range fails {
		c.sameSend(x.method, x.path, tok, nil, x.body)
	}
	ok := func(side, method, path string, body any, want int) map[string]any {
		t.Helper()
		base := c.django
		if side == "go" {
			base = c.syld
		}
		st, b, raw := c.send(base, method, path, tok, nil, body)
		if st != want {
			t.Fatalf("%s %s %s: %d %s", side, method, path, st, raw)
		}
		m, _ := b.(map[string]any)
		return m
	}
	// a PPPoE customer from Django, pinned on the map; a second service for them from syld (a group of two)
	body := map[string]any{"kind": "pppoe", "username": "cmp-jane", "full_name": "Cmp Jane", "phone": "0712 000 111", "password": "s3cret-pw",
		"latitude": -1.28333, "longitude": 36.81667, "location": " Kilimani ", "notes": "gate B"}
	if pppPkg != "" {
		body["package_id"] = pppPkg
	}
	jane := ok("django", "POST", "/subscribers", body, 201)["id"].(string)
	jp := "/subscribers/" + jane
	c.same(jp, tok, nil)
	c.same("/subscribers?q=cmp-jane", tok, nil)
	c.sameSend("POST", jp+"/password", tok, nil, nil) // Django's encryption, read by syld
	second := ok("go", "POST", "/subscribers", map[string]any{"kind": "hotspot", "username": "cmp-jane", "same_customer_as": jane}, 201)
	if second["username"] != "cmp-jane1" { // taken in any case: the next free one
		t.Errorf("free username: %v", second["username"])
	}
	sp := "/subscribers/" + second["id"].(string)
	for _, p := range []string{jp, sp, "/subscribers?q=cmp", "/subscribers"} {
		c.same(p, tok, nil)
	}
	ok("go", "PATCH", jp, map[string]any{"full_name": " Cmp Jane W ", "phone": "+254712000222", "notes": nil, "router_id": hotRouter}, 200)
	c.same(jp, tok, nil)
	c.sameSend("PATCH", sp, tok, nil, map[string]any{"username": "CMP-JANE"}) // taken, any case
	ok("django", "PUT", sp+"/location", map[string]any{"latitude": -0.0917, "longitude": 34.768}, 200)
	c.same(sp, tok, nil)
	ok("go", "PUT", jp+"/location", map[string]any{"latitude": nil, "longitude": nil, "location": "Moved"}, 200)
	c.same(jp, tok, nil)
	if hotPkg != "" {
		ok("go", "POST", sp+"/package", map[string]any{"package_id": hotPkg, "price": "12.50"}, 200)
		c.same(sp, tok, nil)
		ok("django", "POST", sp+"/package", map[string]any{"package_id": hotPkg}, 200) // renewing early adds time after
		c.same(sp, tok, nil)
		ok("go", "PUT", sp+"/expiry", map[string]any{"expires_at": "2027-01-15T09:00:00+03:00", "reason": "goodwill"}, 200)
		c.same(sp, tok, nil)
	}
	ok("django", "POST", sp+"/disabled", map[string]any{"disabled": true}, 200)
	c.same("/subscribers?state=disabled", tok, nil)
	ok("go", "POST", sp+"/disabled", map[string]any{"disabled": false}, 200)
	code := ok("go", "POST", sp+"/new-code", nil, 200)["username"].(string)
	if len(code) != 6 {
		t.Errorf("new login code %q", code)
	}
	c.same(sp, tok, nil)
	reset := ok("go", "POST", jp+"/password?reset=true", nil, 200)
	if pw, _ := reset["password"].(string); len(pw) != 10 {
		t.Errorf("reset password %v", reset)
	}
	c.sameSend("POST", jp+"/password", tok, nil, nil) // syld's encryption, read by Django
	ok("go", "POST", sp+"/separate", nil, 200)
	c.same(jp, tok, nil)
	c.same(sp, tok, nil)
	var accounts int
	_ = db.QueryRow(ctx, `SELECT count(*) FROM subscribers_customeraccount WHERE isp_id = $1 AND created_at >= $2`, isp, start).Scan(&accounts)
	if accounts != 0 {
		t.Errorf("a group of one was kept: %d", accounts)
	}
	ok("go", "DELETE", sp, nil, 204)
	ok("django", "DELETE", jp, nil, 204)
	var left int
	_ = db.QueryRow(ctx, `SELECT count(*) FROM subscribers_subscription WHERE subscriber_id = ANY($1::uuid[])`, []string{jane, second["id"].(string)}).Scan(&left)
	if left != 0 {
		t.Errorf("history left behind: %d", left)
	}
}

// Vouchers: batches made on each side, read on both (the codes and the printable list included).
func compareVouchers(t *testing.T, c *comparer, db *pgxpool.Pool, isp, tok string) {
	ctx := context.Background()
	var addons []byte
	_ = db.QueryRow(ctx, `SELECT COALESCE(addons, '{}') FROM tenancy_isp WHERE id = $1`, isp).Scan(&addons)
	var pkg, kind, otherSub string
	_ = db.QueryRow(ctx, `SELECT id::text, kind FROM packages_package WHERE isp_id = $1 ORDER BY created_at LIMIT 1`, isp).Scan(&pkg, &kind)
	_ = db.QueryRow(ctx, `SELECT id::text FROM subscribers_subscriber WHERE isp_id = $1 AND kind <> $2 LIMIT 1`, isp, kind).Scan(&otherSub)
	if pkg == "" {
		t.Log("no packages: vouchers not compared")
		return
	}
	start := time.Now()
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = db.Exec(ctx, `UPDATE tenancy_isp SET addons = $2 WHERE id = $1`, isp, addons)
		_, _ = db.Exec(ctx, `DELETE FROM audit_auditlog WHERE target_type = 'VoucherBatch' AND target_id IN
			(SELECT id::text FROM subscribers_voucherbatch WHERE isp_id = $1 AND created_at >= $2)`, isp, start)
		_, _ = db.Exec(ctx, `DELETE FROM subscribers_voucher WHERE batch_id IN (SELECT id FROM subscribers_voucherbatch WHERE isp_id = $1 AND created_at >= $2)`, isp, start)
		_, _ = db.Exec(ctx, `DELETE FROM subscribers_voucherbatch WHERE isp_id = $1 AND created_at >= $2`, isp, start)
	})
	switched := func(on bool) {
		_, _ = db.Exec(ctx, `UPDATE tenancy_isp SET addons = COALESCE(addons, '{}') || jsonb_build_object('vouchers', $2::boolean) WHERE id = $1`, isp, on)
	}
	sendBoth := func(method, path string, body any) {
		t.Helper()
		c.sameSend(method, path, tok, nil, body)
	}
	switched(false)
	sendBoth("POST", "/vouchers/batches", map[string]any{"package_id": pkg, "count": 2})
	sendBoth("POST", "/vouchers/redeem", map[string]any{"code": "ABCD-EFGH", "subscriber_id": "00000000-0000-0000-0000-000000000000"})
	switched(true)
	for _, p := range []string{"/vouchers/batches", "/vouchers/batches/bad/codes", "/vouchers/batches/00000000-0000-0000-0000-000000000000/codes"} {
		c.same(p, tok, nil)
	}
	for _, body := range []map[string]any{
		{"package_id": pkg, "count": 0}, {"package_id": pkg, "count": 1001}, {"package_id": "00000000-0000-0000-0000-000000000000", "count": 2},
		{"package_id": pkg, "count": 2, "valid_until": "2020-01-01T00:00:00Z"}, {"count": 2},
	} {
		sendBoth("POST", "/vouchers/batches", body)
	}
	for _, body := range []map[string]any{
		{"package_id": pkg, "purpose": "sale"}, {"package_id": pkg, "purpose": "goodwill", "note": "  "}, {"package_id": pkg, "purpose": "gift"},
		{"package_id": pkg, "amount_received": -1},
	} {
		sendBoth("POST", "/vouchers/issue", body)
	}
	sendBoth("POST", "/vouchers/redeem", map[string]any{"code": "ab", "subscriber_id": otherSub})
	if otherSub != "" {
		sendBoth("POST", "/vouchers/redeem", map[string]any{"code": "NOPE-NOPE", "subscriber_id": otherSub})
	}
	// a printed batch from Django; a cash code and a second batch from syld; the first voided by syld
	st, made, raw := c.send(c.django, "POST", "/vouchers/batches", tok, nil, map[string]any{"package_id": pkg, "count": 3, "valid_until": "2030-01-01T10:00:00+03:00"})
	if st != 201 {
		t.Fatalf("django batch: %d %s", st, raw)
	}
	first := made.(map[string]any)["id"].(string)
	view := func(id string) {
		t.Helper()
		for _, p := range []string{"/vouchers/batches", "/vouchers/batches/" + id + "/codes", "/vouchers/batches/" + id + "/codes?page=2&page_size=2"} {
			c.same(p, tok, nil)
		}
		ds, _, draw := c.get(c.django, "/vouchers/batches/"+id+"/codes.csv", tok, nil)
		gs, _, graw := c.get(c.syld, "/vouchers/batches/"+id+"/codes.csv", tok, nil)
		if ds != gs || string(draw) != string(graw) {
			t.Errorf("codes.csv: django %d %q, syld %d %q", ds, draw, gs, graw)
		}
	}
	view(first)
	st, made, raw = c.send(c.syld, "POST", "/vouchers/issue", tok, nil, map[string]any{"package_id": pkg, "amount_received": "30", "issued_to": "0712 345 678", "note": "paid at the shop"})
	if st != 201 {
		t.Fatalf("syld issue: %d %s", st, raw)
	}
	if code, _ := made.(map[string]any)["code"].(string); len(code) != 8 {
		t.Errorf("issued code %q", code)
	}
	view(made.(map[string]any)["batch"].(map[string]any)["id"].(string))
	var forPhone string
	_ = db.QueryRow(ctx, `SELECT for_phone FROM subscribers_voucherbatch WHERE id = $1`, made.(map[string]any)["batch"].(map[string]any)["id"]).Scan(&forPhone)
	if forPhone != "254712345678" {
		t.Errorf("for_phone %q", forPhone)
	}
	if st, _, raw := c.send(c.syld, "POST", "/vouchers/batches/"+first+"/void", tok, nil, nil); st != 200 {
		t.Fatalf("syld void: %d %s", st, raw)
	}
	view(first)
	st, made, raw = c.send(c.syld, "POST", "/vouchers/batches", tok, nil, map[string]any{"package_id": pkg, "count": 250})
	if st != 201 {
		t.Fatalf("syld batch: %d %s", st, raw)
	}
	view(made.(map[string]any)["id"].(string))
	var distinct int
	_ = db.QueryRow(ctx, `SELECT count(DISTINCT code) FROM subscribers_voucher WHERE batch_id = $1`, made.(map[string]any)["id"]).Scan(&distinct)
	if distinct != 250 {
		t.Errorf("codes made: %d, want 250", distinct)
	}
}

// Tickets on both sides: each write made by one, every read compared on both.
func compareSupport(t *testing.T, c *comparer, db *pgxpool.Pool, isp, owner, ownerTok, superTok, supportTok, techTok string) {
	ctx := context.Background()
	var tickets, requests []int64
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = db.Exec(ctx, `DELETE FROM support_ticketnote WHERE ticket_id = ANY($1)`, tickets)
		_, _ = db.Exec(ctx, `DELETE FROM support_ticket WHERE id = ANY($1)`, tickets)
		_, _ = db.Exec(ctx, `DELETE FROM support_platformticketnote WHERE ticket_id = ANY($1)`, requests)
		_, _ = db.Exec(ctx, `DELETE FROM support_platformticket WHERE id = ANY($1)`, requests)
		for _, id := range requests {
			_, _ = db.Exec(ctx, `DELETE FROM mail_email WHERE dedupe LIKE $1 OR dedupe LIKE $2 OR dedupe LIKE 'notif:%' AND subject LIKE 'Syltech replied: Cmp%'`,
				fmt.Sprintf("pt:%d:%%", id), fmt.Sprintf("ptr:%d:%%", id))
			_, _ = db.Exec(ctx, `DELETE FROM notifications_notification WHERE isp_id = $1 AND link = $2`, isp, fmt.Sprintf("/tickets/syltech?t=%d", id))
			_, _ = db.Exec(ctx, `DELETE FROM audit_auditlog WHERE target_type = 'PlatformTicket' AND target_id = $1`, fmt.Sprint(id))
		}
	})
	ok := func(side, method, path, tok string, body any, want int) map[string]any {
		t.Helper()
		base := c.django
		if side == "go" {
			base = c.syld
		}
		st, b, raw := c.send(base, method, path, tok, nil, body)
		if st != want {
			t.Fatalf("%s %s %s: %d %s", side, method, path, st, raw)
		}
		m, _ := b.(map[string]any)
		return m
	}
	for _, p := range []string{"/tickets", "/tickets?status=all", "/tickets/stats", "/tickets/stats?days=91", "/tickets/team/members",
		"/tickets/bad", "/tickets/999999999", "/tickets?status=bad", "/tickets?limit=0", "/isp/support", "/isp/support/1x"} {
		c.same(p, ownerTok, nil)
	}
	for _, x := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/tickets", map[string]any{"title": "ab"}},
		{"POST", "/tickets", map[string]any{"title": "Fine title", "category": "x"}},
		{"POST", "/tickets", map[string]any{"title": "Fine title", "subscriber_id": "00000000-0000-0000-0000-000000000000"}},
		{"POST", "/tickets", map[string]any{"title": "Fine title", "router_id": "00000000-0000-0000-0000-000000000000"}},
		{"POST", "/isp/support", map[string]any{"title": "abc"}},
		{"PATCH", "/tickets/999999999", map[string]any{"status": "resolved"}},
		{"POST", "/tickets/999999999/notes", map[string]any{"body": "x"}},
	} {
		c.sameSend(x.method, x.path, ownerTok, nil, x.body)
	}
	// a customer ticket: opened by Django, worked on by syld, resolved by Django, a note from syld
	id := int64(ok("django", "POST", "/tickets", ownerTok, map[string]any{"title": "Cmp no internet", "category": "no_internet",
		"priority": "high", "contact": " 0712 "}, 201)["id"].(float64))
	tickets = append(tickets, id)
	tp := fmt.Sprintf("/tickets/%d", id)
	for _, p := range []string{tp, "/tickets", "/tickets?q=Cmp", fmt.Sprintf("/tickets?q=%%23%d", id), "/tickets?page=1&limit=1", "/tickets?limit=1",
		"/tickets?category=no_internet", "/tickets/stats"} {
		c.same(p, ownerTok, nil)
	}
	c.sameSend("PATCH", tp, ownerTok, nil, map[string]any{"assignee_id": "00000000-0000-0000-0000-000000000000"})
	ok("go", "PATCH", tp, ownerTok, map[string]any{"status": "in_progress", "note": " On it ", "assignee_id": owner, "title": " Cmp no internet at all "}, 200)
	c.same(tp, ownerTok, nil)
	ok("django", "PATCH", tp, ownerTok, map[string]any{"status": "resolved", "priority": "low"}, 200)
	c.same(tp, ownerTok, nil)
	ok("go", "PATCH", tp, ownerTok, map[string]any{"status": "resolved", "note": "Checked again"}, 200) // same status: a plain note
	ok("go", "POST", tp+"/notes", ownerTok, map[string]any{"body": " Called back "}, 200)
	ok("go", "PATCH", tp, ownerTok, map[string]any{"assignee_id": nil}, 200)
	for _, p := range []string{tp, "/tickets?status=resolved", "/tickets/stats"} {
		c.same(p, ownerTok, nil)
	}
	if st, _, raw := c.send(c.syld, "POST", "/tickets", ownerTok, nil, map[string]any{"title": "Cmp from syld"}); st != 201 {
		t.Fatalf("syld open: %d %s", st, raw)
	} else {
		var gid int64
		_ = db.QueryRow(ctx, `SELECT max(id) FROM support_ticket WHERE isp_id = $1`, isp).Scan(&gid)
		tickets = append(tickets, gid)
		c.same(fmt.Sprintf("/tickets/%d", gid), ownerTok, nil)
	}
	// a request to Syltech: the network team's, so tech staff don't see it until it's forwarded to them
	rid := int64(ok("django", "POST", "/isp/support", ownerTok, map[string]any{"title": "Cmp router down", "category": "routers",
		"description": "Since 9", "context": map[string]any{"router": "R1", "n": 2}}, 201)["id"].(float64))
	requests = append(requests, rid)
	ip, pp := fmt.Sprintf("/isp/support/%d", rid), fmt.Sprintf("/platform/inbox/%d", rid)
	view := func() {
		t.Helper()
		c.same(ip, ownerTok, nil)
		c.same("/isp/support?status=all", ownerTok, nil)
		for _, tok := range []string{superTok, supportTok, techTok} {
			c.same(pp, tok, nil)
			c.same("/platform/inbox/stats", tok, nil)
			c.same("/platform/inbox?status=all&q=Cmp", tok, nil)
		}
		c.same("/platform/inbox?team=mine", supportTok, nil)
		c.same(fmt.Sprintf("/platform/inbox?q=%d", rid), superTok, nil)
		c.same("/platform/inbox?page=1&limit=2", superTok, nil)
	}
	view()
	c.sameSend("PATCH", pp, techTok, nil, map[string]any{"team": "finance"}) // not theirs to see
	ok("go", "POST", pp+"/reply", supportTok, map[string]any{"body": "Looking now"}, 200)
	view()
	ok("django", "POST", pp+"/reply", superTok, map[string]any{"body": "Staff only", "internal": true}, 200)
	view()
	ok("go", "PATCH", pp, supportTok, map[string]any{"team": "tech", "priority": "high"}, 200)
	view()
	c.sameSend("PATCH", pp, techTok, nil, map[string]any{"team": "finance"}) // only support forwards
	ok("django", "PATCH", pp, techTok, map[string]any{"assign": "me", "status": "resolved"}, 200)
	view()
	ok("go", "POST", ip+"/reply", ownerTok, map[string]any{"body": "It's back"}, 200)
	view()
	// handed back to support and unassigned: tech no longer sees it, so the answer is a 404 (Django's too)
	ok("go", "PATCH", pp, techTok, map[string]any{"assign": "nobody", "team": "support", "status": "waiting"}, 404)
	view()
	gid := int64(ok("go", "POST", "/isp/support", ownerTok, map[string]any{"title": "Cmp sms failing", "category": "sms"}, 201)["id"].(float64))
	requests = append(requests, gid)
	c.same(fmt.Sprintf("/isp/support/%d", gid), ownerTok, nil)
	c.same(fmt.Sprintf("/platform/inbox/%d", gid), techTok, nil)
	var emails, alerts int
	_ = db.QueryRow(ctx, `SELECT count(*) FROM mail_email WHERE dedupe LIKE $1`, fmt.Sprintf("pt:%d:%%", gid)).Scan(&emails)
	_ = db.QueryRow(ctx, `SELECT count(*) FROM notifications_notification WHERE isp_id = $1 AND link = $2`, isp,
		fmt.Sprintf("/tickets/syltech?t=%d", rid)).Scan(&alerts)
	var staff int // the SMS request goes to tech; support and super admins hear of everything
	_ = db.QueryRow(ctx, `SELECT count(*) FROM accounts_user WHERE is_platform_admin AND is_active AND platform_role IN ('tech', 'support', 'super_admin')`).Scan(&staff)
	if emails != staff || alerts != 2 { // alerts: a reply (syld) and a resolved (Django)
		t.Errorf("staff emails %d (want %d), ISP alerts %d (want 2)", emails, staff, alerts)
	}
}

// Packages and speeds: reads, refusals, and writes made on one side read back the same on both.
func comparePackages(t *testing.T, c *comparer, db *pgxpool.Pool, isp, tok string) {
	ctx := context.Background()
	var pkg, router, bw string
	_ = db.QueryRow(ctx, `SELECT id::text, bandwidth_id::text FROM packages_package WHERE isp_id = $1 ORDER BY created_at LIMIT 1`, isp).Scan(&pkg, &bw)
	_ = db.QueryRow(ctx, `SELECT id::text FROM routers_router WHERE isp_id = $1 AND status <> 'online' LIMIT 1`, isp).Scan(&router)
	for _, p := range []string{"/bandwidths", "/packages", "/packages?kind=hotspot", "/packages?active=false", "/packages?active=yes",
		"/packages?q=hour", "/packages?q=%25", "/packages?kind=bad", "/packages?active=maybe", "/packages/" + pkg, "/packages/bad",
		"/packages/00000000-0000-0000-0000-000000000000", "/package-sync"} {
		c.same(p, tok, nil)
	}
	type req struct {
		method, path string
		body         any
	}
	for _, x := range []req{
		{"POST", "/bandwidths", map[string]any{"name": "x", "download_kbps": 1000, "upload_kbps": 1000}},
		{"POST", "/bandwidths", map[string]any{"name": "Cmp speed", "download_kbps": 1000, "upload_kbps": 1000, "burst_seconds": 5}},
		{"POST", "/bandwidths", map[string]any{"name": "Cmp speed", "download_kbps": 1000, "upload_kbps": 1000, "burst_download_kbps": 900,
			"burst_upload_kbps": 2000, "burst_seconds": 5}},
		{"POST", "/bandwidths", map[string]any{"name": "!bad", "download_kbps": 1000, "upload_kbps": 1000}},
		{"DELETE", "/bandwidths/" + bw, nil},
		{"POST", "/packages", map[string]any{"kind": "cable", "name": "Cmp", "bandwidth_id": bw, "price": 10, "validity_value": 1, "validity_unit": "days"}},
		{"POST", "/packages", map[string]any{"kind": "hotspot", "name": "Cmp", "bandwidth_id": bw, "price": "10.123", "validity_value": 1, "validity_unit": "days"}},
		{"POST", "/packages", map[string]any{"kind": "hotspot", "name": "Cmp", "bandwidth_id": bw, "price": 10, "validity_value": 1, "validity_unit": "weeks"}},
		{"POST", "/packages", map[string]any{"kind": "hotspot", "name": "Cmp", "bandwidth_id": bw, "price": 10, "validity_value": 1, "validity_unit": "days", "all_routers": false}},
		{"POST", "/packages", map[string]any{"kind": "hotspot", "name": "Cmp", "bandwidth_id": "00000000-0000-0000-0000-000000000000", "price": 10,
			"validity_value": 1, "validity_unit": "days"}},
		{"POST", "/packages", map[string]any{"kind": "hotspot", "name": "Cmp", "bandwidth_id": bw, "price": 10, "validity_value": 1, "validity_unit": "days",
			"all_routers": false, "router_ids": []string{"00000000-0000-0000-0000-000000000000"}}},
		{"PUT", "/packages/" + pkg, map[string]any{"kind": "pppoe", "name": "Cmp", "bandwidth_id": bw, "price": 10, "validity_value": 1, "validity_unit": "days"}},
		{"PATCH", "/packages/" + pkg, map[string]any{}},
		{"POST", "/package-sync/" + router, nil},
		{"POST", "/package-sync/00000000-0000-0000-0000-000000000000", nil},
	} {
		c.sameSend(x.method, x.path, tok, nil, x.body)
	}
	// a speed made by Django, renamed by syld, deleted by Django; the same on both sides throughout
	auth := tok
	st, made, _ := c.send(c.django, "POST", "/bandwidths", auth, nil, map[string]any{"name": "Cmp speed", "download_kbps": 3000,
		"upload_kbps": 1000, "burst_download_kbps": 6000, "burst_upload_kbps": 2000, "burst_seconds": 8})
	if st != 201 {
		t.Fatalf("django create: %d %v", st, made)
	}
	id := made.(map[string]any)["id"].(string)
	t.Cleanup(func() { _, _ = db.Exec(context.Background(), `DELETE FROM packages_bandwidth WHERE id = $1`, id) })
	c.same("/bandwidths", tok, nil)
	c.sameSend("POST", "/bandwidths", tok, nil, map[string]any{"name": "Cmp speed", "download_kbps": 1000, "upload_kbps": 1000}) // name taken
	if st, b, raw := c.send(c.syld, "PUT", "/bandwidths/"+id, auth, nil, map[string]any{"name": "Cmp speed 2", "download_kbps": 4000,
		"upload_kbps": 1500}); st != 200 || b.(map[string]any)["rate_limit"] != "1500k/4M" {
		t.Fatalf("syld update: %d %s", st, raw)
	}
	c.same("/bandwidths", tok, nil)
	// a package on it, made by syld; read by both; paused by Django; deleted by syld
	st, made, raw := c.send(c.syld, "POST", "/packages", auth, nil, map[string]any{"kind": "hotspot", "name": "Cmp 2 Hours ", "bandwidth_id": id,
		"price": 25, "validity_value": 2, "validity_unit": "hours", "address_pool": "ignored", "shared_users": 2})
	if st != 201 {
		t.Fatalf("syld create package: %d %s", st, raw)
	}
	pid := made.(map[string]any)["id"].(string)
	t.Cleanup(func() { _, _ = db.Exec(context.Background(), `DELETE FROM packages_package WHERE id = $1`, pid) })
	c.same("/packages/"+pid, tok, nil)
	c.same("/packages", tok, nil)
	c.sameSend("DELETE", "/bandwidths/"+id, tok, nil, nil) // in use
	if st, _, raw := c.send(c.django, "PATCH", "/packages/"+pid, auth, nil, map[string]any{"is_active": false}); st != 200 {
		t.Fatalf("django pause: %d %s", st, raw)
	}
	c.same("/packages/"+pid, tok, nil)
	if st, _, raw := c.send(c.syld, "DELETE", "/packages/"+pid, auth, nil, nil); st != 204 {
		t.Fatalf("syld delete: %d %s", st, raw)
	}
	if st, _, raw := c.send(c.django, "DELETE", "/bandwidths/"+id, auth, nil, nil); st != 204 {
		t.Fatalf("django delete: %d %s", st, raw)
	}
	var audits int
	_ = db.QueryRow(ctx, `SELECT count(*) FROM audit_auditlog WHERE target_id = ANY($1) AND action IN ('bandwidth.created', 'bandwidth.updated',
		'package.created', 'package.deactivated', 'package.deleted', 'bandwidth.deleted')`, []string{id, pid}).Scan(&audits)
	if audits != 6 {
		t.Errorf("audit records: %d, want 6", audits)
	}
	_, _ = db.Exec(ctx, `DELETE FROM audit_auditlog WHERE target_id = ANY($1)`, []string{id, pid})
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

var setupLink = regexp.MustCompile(`/routers/setup/[^/"]+/`)

// Routers: the list, details, charts, maps and availability of real routers; then routers added, changed, re-keyed,
// given scripts and deleted on each side and read back on both. The setup link each side signs works on the other.
func compareRouters(t *testing.T, c *comparer, db *pgxpool.Pool, isp, tok, superTok string) {
	ctx := context.Background()
	start := time.Now()
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = db.Exec(ctx, `DELETE FROM audit_auditlog WHERE created_at >= $1 AND (target_label LIKE 'Cmp%' OR action = 'platform.router_setup_changed')`, start)
		_, _ = db.Exec(ctx, `DELETE FROM routers_router WHERE isp_id = $1 AND name LIKE 'Cmp%'`, isp)
		_, _ = db.Exec(ctx, `DELETE FROM routers_setuptemplateversion WHERE saved_at >= $1`, start)
		_, _ = db.Exec(ctx, `DELETE FROM routers_setuptemplate WHERE updated_at >= $1`, start)
		routers.ForgetTemplate("routeros7")
	})
	rows, _ := db.Query(ctx, `SELECT id::text FROM routers_router WHERE isp_id = $1 ORDER BY first_online_at NULLS LAST LIMIT 3`, isp)
	ids, _ := pgx.CollectRows(rows, pgx.RowTo[string])
	var county string
	_ = db.QueryRow(ctx, `SELECT county FROM routers_router WHERE county <> '' GROUP BY county ORDER BY count(*) DESC LIMIT 1`).Scan(&county)
	paths := []string{"/routers", "/routers?status=online", "/routers?status=bad", "/routers?enabled=false", "/routers?enabled=maybe",
		"/routers?q=a", "/routers?q=%25", "/routers?page=2&page_size=1", "/routers?page_size=101", "/routers/map",
		"/routers/map?county=" + url.QueryEscape(county), "/routers/bad", "/routers/00000000-0000-0000-0000-000000000000",
		"/analytics/availability", "/analytics/availability?days=7", "/analytics/availability?days=0", "/analytics/incidents",
		"/analytics/incidents?state=open", "/analytics/incidents?page=1", "/analytics/incidents?page=2&limit=5",
		"/analytics/incidents?severity=bad", "/analytics/incidents?router_id=bad", "/analytics/incidents?limit=3", "/analytics/down-now"}
	for _, id := range ids {
		paths = append(paths, "/routers/"+id, "/routers/"+id+"/samples", "/routers/"+id+"/samples?hours=48", "/routers/"+id+"/samples?hours=0",
			"/routers/"+id+"/reliability", "/routers/"+id+"/reliability?days=80", "/analytics/incidents?router_id="+id)
	}
	for _, p := range paths {
		c.same(p, tok, nil)
	}
	if _, page, _ := c.send(c.django, "GET", "/analytics/incidents?limit=3", tok, nil, nil); page != nil { // keyset: the next page
		if next, ok := page.(map[string]any)["next"].(string); ok {
			c.same("/analytics/incidents?limit=3&before="+url.QueryEscape(next), tok, nil)
		}
	}
	for _, p := range []string{"/platform/network", "/platform/network?status=down", "/platform/network?q=a", "/platform/network?page_size=10",
		"/platform/network?page_size=10&page=2", "/platform/network?status=bad", "/platform/network?page_size=5",
		"/platform/network?county=" + url.QueryEscape(county), "/platform/network/map", "/platform/network/map?county=" + url.QueryEscape(county),
		"/platform/router-setup", "/platform/router-setup/routeros7/history", "/platform/router-setup/nope/history"} {
		c.same(p, superTok, nil)
	}
	c.same("/platform/network", tok, nil) // an ISP's session

	// setup templates: previews, a bad save, a save by syld, a reset by Django
	def := routers.Spec("routeros7").Default
	for _, x := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/platform/router-setup/routeros7/preview", map[string]any{"body": def}},
		{"POST", "/platform/router-setup/routeros7/preview", map[string]any{"body": "{{router_name}} only"}},
		{"POST", "/platform/router-setup/routeros7/preview", map[string]any{"body": def + "{{nope}} {{other}}"}},
		{"POST", "/platform/router-setup/routeros7/preview", map[string]any{"body": "  "}},
		{"POST", "/platform/router-setup/nope/preview", map[string]any{"body": def}},
		{"PUT", "/platform/router-setup/starter", map[string]any{"body": "no link"}},
		{"PUT", "/platform/router-setup/starter", map[string]any{}},
	} {
		c.sameSend(x.method, x.path, superTok, nil, x.body)
	}
	if st, _, raw := c.send(c.syld, "PUT", "/platform/router-setup/routeros7", superTok, nil, map[string]any{"body": def + "# cmp\n", "note": " Cmp "}); st != 200 {
		t.Fatalf("syld save template: %d %s", st, raw)
	}
	c.same("/platform/router-setup", superTok, nil)
	c.same("/platform/router-setup/routeros7/history", superTok, nil)
	if st, _, raw := c.send(c.django, "POST", "/platform/router-setup/routeros7/reset", superTok, nil, nil); st != 200 {
		t.Fatalf("django reset template: %d %s", st, raw)
	}
	routers.ForgetTemplate("routeros7")
	c.same("/platform/router-setup", superTok, nil)
	c.same("/platform/router-setup/routeros7/history", superTok, nil)

	// adding: refusals first, then one router on each side
	for _, body := range []map[string]any{{"name": "x"}, {"name": "Cmp bad", "latitude": 9, "longitude": 37}, {"name": "Cmp bad", "mode": "cable"},
		{"name": "Cmp bad", "connection": "demo"}, {"name": "Cmp bad", "api_username": "a b"}, {"name": "Cmp bad", "reach_km": 50, "latitude": -1, "longitude": 37}} {
		c.sameSend("POST", "/routers", tok, nil, body)
	}
	st, made, raw := c.send(c.django, "POST", "/routers", tok, nil, map[string]any{"name": "Cmp router A", "site": " Juja ", "latitude": -1.10234567,
		"longitude": 37.0123456, "reach_km": 2.25, "mode": "hotspot"})
	if st == 402 {
		t.Log("the ISP's plan is full: router writes not compared")
		return
	}
	if st != 201 {
		t.Fatalf("django create router: %d %s", st, raw)
	}
	a := made.(map[string]any)["id"].(string)
	st, made, raw = c.send(c.syld, "POST", "/routers", tok, nil, map[string]any{"name": "Cmp router B"})
	if st != 201 {
		t.Fatalf("syld create router: %d %s", st, raw)
	}
	b := made.(map[string]any)["id"].(string)
	c.sameSend("POST", "/routers", tok, nil, map[string]any{"name": "cmp ROUTER a"}) // taken
	for _, id := range []string{a, b} {
		c.same("/routers/"+id, tok, nil)
	}
	c.same("/routers", tok, nil)
	c.same("/routers/map", tok, nil)

	// changes, each side's read back on both
	if st, _, raw := c.send(c.syld, "PATCH", "/routers/"+b, tok, nil, map[string]any{"name": " Cmp router B2 ", "site": "Ruiru", "latitude": -1.15,
		"longitude": 36.96, "enabled": false}); st != 200 {
		t.Fatalf("syld patch: %d %s", st, raw)
	}
	c.same("/routers/"+b, tok, nil)
	if st, _, raw := c.send(c.django, "PATCH", "/routers/"+b, tok, nil, map[string]any{"enabled": true, "latitude": nil}); st != 200 {
		t.Fatalf("django patch: %d %s", st, raw)
	}
	c.same("/routers/"+b, tok, nil)
	for _, body := range []map[string]any{{"latitude": 7}, {"name": "x"}, {"mode": "bad"}, {}} {
		c.sameSend("PATCH", "/routers/"+a, tok, nil, body)
	}
	c.sameSend("POST", "/routers/"+a+"/wifi", tok, nil, map[string]any{"name": "  Cmp   Wi-Fi  ", "switch_on": true})
	c.sameSend("POST", "/routers/"+a+"/wifi", tok, nil, map[string]any{"name": ""})
	c.sameSend("POST", "/routers/"+a+"/hotspot", tok, nil, nil)
	c.sameSend("POST", "/routers/"+a+"/pppoe", tok, nil, nil)
	c.sameSend("POST", "/routers/"+a+"/check", tok, nil, nil)
	c.sameSend("POST", "/routers/wifi/apply-all", tok, nil, nil)

	// scripts: the starter (its link is signed each time), RouterOS 6 (byte for byte), and each side's link on the other
	starter := func(base string) (string, string) {
		_, v, raw := c.send(base, "GET", "/routers/"+a+"/setup-script", tok, nil, nil)
		m, _ := v.(map[string]any)
		script, _ := m["script"].(string)
		if m != nil {
			m["script"] = setupLink.ReplaceAllString(script, "/routers/setup/T/")
		}
		out, _ := json.Marshal(m)
		_ = raw
		return string(out), setupLink.FindString(script)
	}
	dj, djLink := starter(c.django)
	gs, goLink := starter(c.syld)
	if dj != gs || djLink == "" || goLink == "" {
		t.Errorf("starter differs:\n  django %.400s\n  go     %.400s", dj, gs)
	}
	c.same("/routers/"+a+"/setup-script?version=6", tok, nil) // Django moves it to OpenVPN first, then both render the same
	c.same("/routers/"+a, tok, nil)
	c.same("/routers/"+a+"/setup-script?version=9", tok, nil)
	text := func(base, link, file string) (int, string) {
		req, _ := http.NewRequest("GET", base+"/api/v1"+link+file, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header.Get("Content-Type") + "\n" + string(b)
	}
	for _, link := range []string{djLink, goLink} {
		ds, dt := text(c.django, link, "6.rsc")
		gs, gt := text(c.syld, link, "6.rsc")
		if ds != 200 || ds != gs || dt != gt {
			t.Errorf("download %s: django %d, go %d\n  django %.300s\n  go     %.300s", link, ds, gs, dt, gt)
		}
	}
	for _, bad := range []string{"/routers/setup/nope/", goLink[:len(goLink)-3] + "xx/"} {
		ds, dt := text(c.django, bad, "7.rsc")
		gs, gt := text(c.syld, bad, "7.rsc")
		if ds != gs || dt != gt {
			t.Errorf("expired link %s: django %d %q, go %d %q", bad, ds, dt, gs, gt)
		}
	}
	if st, body := text(c.syld, djLink, "7.rsc"); st != 200 || !strings.Contains(body, "syltech-wg") { // back to WireGuard
		t.Errorf("syld RouterOS 7 download: %d %.200s", st, body)
	}
	c.same("/routers/"+a, tok, nil)

	// re-keying: the old link stops working on both sides
	if st, _, raw := c.send(c.syld, "POST", "/routers/"+a+"/rotate-credentials", tok, nil, nil); st != 200 {
		t.Fatalf("syld rotate: %d %s", st, raw)
	}
	c.same("/routers/"+a, tok, nil)
	for _, base := range []string{c.django, c.syld} {
		if st, _ := text(base, goLink, "7.rsc"); st != 404 {
			t.Errorf("%s: a link from before the new credentials still works (%d)", base, st)
		}
	}

	// deleting: one on each side
	if st, _, raw := c.send(c.syld, "DELETE", "/routers/"+a, tok, nil, nil); st != 200 {
		t.Fatalf("syld delete: %d %s", st, raw)
	}
	if st, _, raw := c.send(c.django, "DELETE", "/routers/"+b, tok, nil, nil); st != 200 {
		t.Fatalf("django delete: %d %s", st, raw)
	}
	for _, id := range []string{a, b} {
		c.same("/routers/"+id, tok, nil)
	}
	var audits int
	_ = db.QueryRow(ctx, `SELECT count(*) FROM audit_auditlog WHERE target_id = ANY($1) AND target_type = 'Router'`, []string{a, b}).Scan(&audits)
	if audits < 10 {
		t.Errorf("audit records for the two routers: %d", audits)
	}
}

// strip drops keys that differ by nature (ids, times, random logins) from a JSON value, everywhere in it.
func strip(v any, keys ...string) any {
	switch x := v.(type) {
	case map[string]any:
		for _, k := range keys {
			delete(x, k)
		}
		for k := range x {
			x[k] = strip(x[k], keys...)
		}
	case []any:
		for i := range x {
			x[i] = strip(x[i], keys...)
		}
	}
	return v
}

func (c *comparer) alike(what string, ds, gs int, dv, gv any, keys ...string) {
	c.t.Helper()
	if ds != gs {
		c.t.Errorf("%s: status django %d, go %d (%v / %v)", what, ds, gs, short(dv), short(gv))
		return
	}
	if ds == 422 {
		dv, gv = fieldsOnly(dv), fieldsOnly(gv)
	}
	var out []string
	diff("", strip(dv, keys...), strip(gv, keys...), &out)
	if len(out) > 0 {
		c.t.Errorf("%s (%d):\n  %s", what, ds, strings.Join(out, "\n  "))
	}
}

// Service availability → Customers: the live picture, issues, the Live monitor, disconnects and speed tests (staff
// and the customer's own), each write made on both sides and read back.
func compareDevices(t *testing.T, c *comparer, s *Server, db *pgxpool.Pool, isp, tok string) {
	ctx := context.Background()
	start := time.Now()
	var made []int64
	t.Cleanup(func() {
		_, _ = db.Exec(context.Background(), `DELETE FROM devices_speedtest WHERE id = ANY($1) OR created_at >= $2 AND isp_id = $3`, made, start, isp)
	})
	var router, site string
	_ = db.QueryRow(ctx, `SELECT id::text, site FROM routers_router WHERE isp_id = $1 ORDER BY site = '', name LIMIT 1`, isp).Scan(&router, &site)
	// one issue of each kind (the test database has none), open and closed, worded from their evidence
	subRows, _ := db.Query(ctx, `SELECT id::text FROM subscribers_subscriber WHERE isp_id = $1 ORDER BY created_at LIMIT 8`, isp)
	subIDs, _ := pgx.CollectRows(subRows, pgx.RowTo[string])
	seeds := []struct {
		kind, ev string
		anomaly  bool
		ended    bool
	}{{"paid_offline", `{"last_seen": "2026-12-01T18:05:09.123456+00:00"}`, false, false}, {"paid_offline", `{"last_seen": null}`, false, true},
		{"reconnects", `{"times": 4, "device": "Galaxy A14"}`, false, false}, {"weak_signal", `{"signal": -79, "ap": "Roof AP"}`, false, false},
		{"weak_signal", `{"signal": -80, "ap": ""}`, false, true}, {"no_limit", `{"package": "Home 5"}`, true, false},
		{"over_plan", `{"mbps": 12.0, "plan_mbps": 5.5}`, true, false}, {"after_expiry", `{"ended": null}`, true, true},
		{"sharing", `{}`, true, false}}
	var seeded []int64
	for i, x := range seeds {
		if len(subIDs) == 0 {
			break
		}
		var id int64
		ended := any(nil)
		if x.ended {
			ended = time.Now().Add(-time.Hour)
		}
		if err := db.QueryRow(ctx, `INSERT INTO devices_customerissue (isp_id, subscriber_id, router_id, kind, anomaly, started_at, last_seen_at, ended_at, evidence)
			VALUES ($1, $2, $3, $4, $5, now() - interval '2 hours', now(), $6, $7) RETURNING id`, isp, subIDs[i%len(subIDs)], router, x.kind, x.anomaly,
			ended, x.ev).Scan(&id); err != nil {
			t.Log("seed issue:", err) // the one-open-per-kind rule: skip
			continue
		}
		seeded = append(seeded, id)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(context.Background(), `DELETE FROM devices_customerissue WHERE id = ANY($1)`, seeded)
	})
	var withIssue, home string
	_ = db.QueryRow(ctx, `SELECT subscriber_id::text FROM devices_customerissue WHERE isp_id = $1 ORDER BY ended_at IS NULL DESC, id DESC LIMIT 1`, isp).Scan(&withIssue)
	_ = db.QueryRow(ctx, `SELECT id::text FROM subscribers_subscriber WHERE isp_id = $1 AND username <> '' AND package_id IS NOT NULL
		ORDER BY kind DESC, created_at LIMIT 1`, isp).Scan(&home)
	paths := []string{"/analytics/live/issues", "/analytics/live/issues?status=closed", "/analytics/live/issues?group=anomalies",
		"/analytics/live/issues?group=unhealthy&kind=pppoe", "/analytics/live/issues?page=1", "/analytics/live/issues?page=2&limit=5",
		"/analytics/live/issues?status=closed&limit=3&before=999999999", "/analytics/live/issues?limit=500", "/analytics/live/issues?group=bad",
		"/analytics/live/issues?site=" + url.QueryEscape(site), "/analytics/live/issues?router=" + router, "/analytics/live/issues?router=bad",
		"/analytics/live/devices", "/analytics/live/devices?problems=true&q=a", "/analytics/live/devices?page_size=5",
		"/analytics/live/monitor", "/analytics/live/monitor?kind=pppoe", "/analytics/live/monitor?kind=hotspot&status=offline3d",
		"/analytics/live/monitor?status=disabled&q=a", "/analytics/live/monitor?page=2&page_size=10", "/analytics/live/monitor?router=" + router,
		"/analytics/live/monitor?status=bogus", "/analytics/live/monitor?page_size=9", "/analytics/live/monitor?status=unknown",
		"/analytics/live/subscriber/bad", "/analytics/live/subscriber/00000000-0000-0000-0000-000000000000",
		"/analytics/live/speed-tests", "/analytics/live/speed-tests?subscriber=bad", "/analytics/live/speed-tests/999999999",
		"/analytics/live/speed-tests/x"}
	for _, id := range []string{withIssue, home} {
		if id != "" {
			paths = append(paths, "/analytics/live/subscriber/"+id, "/analytics/live/speed-tests?subscriber="+id)
		}
	}
	for _, p := range paths {
		c.same(p, tok, nil)
	}
	for _, p := range []string{"/analytics/live", "/analytics/live?kind=pppoe", "/analytics/live?kind=hotspot", "/analytics/live?router=" + router,
		"/analytics/live?site=" + url.QueryEscape(site), "/analytics/live?kind=bad"} {
		ds, dv, _ := c.get(c.django, p, tok, nil)
		gs, gv, _ := c.get(c.syld, p, tok, nil)
		c.alike(p, ds, gs, dv, gv, "at")
	}
	// keyset: Django's next page, read on both
	if _, page, _ := c.get(c.django, "/analytics/live/issues?status=closed&limit=2", tok, nil); page != nil {
		if next, ok := page.(map[string]any)["next"].(float64); ok {
			c.same(fmt.Sprintf("/analytics/live/issues?status=closed&limit=2&before=%d", int64(next)), tok, nil)
		}
	}

	// writes that are refused the same way
	for _, b := range []any{map[string]any{}, map[string]any{"target": "nope"}, map[string]any{"target": "customer", "subscriber_id": "bad"},
		map[string]any{"target": "customer", "subscriber_id": "00000000-0000-0000-0000-000000000000"},
		map[string]any{"target": "package", "package_id": "00000000-0000-0000-0000-000000000000"},
		map[string]any{"target": "profile"}, map[string]any{"target": "profile", "bandwidth_id": "00000000-0000-0000-0000-000000000000"},
		map[string]any{"target": "profile", "bandwidth_id": "00000000-0000-0000-0000-000000000000", "kind": "dsl"}} {
		c.sameSend("POST", "/analytics/live/speed-tests", tok, nil, b)
	}
	for _, b := range []any{map[string]any{"router_id": router, "kind": "pppoe"}, map[string]any{"router_id": router, "kind": "dsl", "login": "x"},
		map[string]any{"router_id": "00000000-0000-0000-0000-000000000000", "kind": "pppoe", "login": "cmp-nobody"},
		map[string]any{"router_id": router, "kind": "pppoe", "login": "cmp-nobody"}} {
		c.sameSend("POST", "/analytics/live/monitor/disconnect", tok, nil, b)
	}
	_, _ = db.Exec(ctx, `DELETE FROM audit_auditlog WHERE action = 'router.session_cut' AND created_at >= $1`, start)

	// a test started on each side, finished on each side, read back on both
	volatile := []string{"id", "created_at", "finished_at", "router_check"}
	run := func(what string, start func(base string) (int, any), finish func(base string, id int64) (int, any), get func(id int64) string, keys ...string) {
		ds, dv := start(c.django)
		gs, gv := start(c.syld)
		idOf := func(v any) int64 { m, _ := v.(map[string]any); f, _ := m["id"].(float64); return int64(f) }
		did, gid := idOf(dv), idOf(gv)
		c.alike(what+": start", ds, gs, dv, gv, append(volatile, keys...)...)
		if ds != 200 || gs != 200 {
			return
		}
		made = append(made, did, gid)
		if finish != nil {
			ds, dv = finish(c.django, did)
			gs, gv = finish(c.syld, gid)
			c.alike(what+": result", ds, gs, dv, gv, append(volatile, keys...)...)
		}
		for _, id := range []int64{did, gid} { // each side's test, read on both
			if get == nil {
				break
			}
			ds, dv, _ := c.get(c.django, get(id), tok, nil)
			gs, gv, _ := c.get(c.syld, get(id), tok, nil)
			c.alike(what+": read", ds, gs, dv, gv, "router_check")
		}
	}
	result := map[string]any{"down_kbps": 9500, "up_kbps": 4100, "peak_down_kbps": 15000, "peak_up_kbps": 6000, "latency_ms": 12,
		"jitter_ms": 3, "server": "Nairobi (NBO)", "down_samples": []int{1000, 9000, 15000}, "up_samples": []int{4000}}
	staffFinish := func(base string, id int64) (int, any) {
		st, v, _ := c.send(base, "POST", fmt.Sprintf("/analytics/live/speed-tests/%d/result", id), tok, nil, result)
		return st, v
	}
	staffGet := func(id int64) string { return fmt.Sprintf("/analytics/live/speed-tests/%d", id) }
	if home != "" {
		run("customer test", func(base string) (int, any) {
			st, v, _ := c.send(base, "POST", "/analytics/live/speed-tests", tok, nil, map[string]any{"target": "customer", "subscriber_id": home})
			return st, v
		}, staffFinish, staffGet)
	}
	var pkg, bw string
	_ = db.QueryRow(ctx, `SELECT id::text, bandwidth_id::text FROM packages_package WHERE isp_id = $1 AND is_active AND bandwidth_id IS NOT NULL
		ORDER BY kind, price LIMIT 1`, isp).Scan(&pkg, &bw)
	if pkg != "" {
		run("package test", func(base string) (int, any) {
			st, v, _ := c.send(base, "POST", "/analytics/live/speed-tests", tok, nil, map[string]any{"target": "package", "package_id": pkg})
			return st, v
		}, func(base string, id int64) (int, any) { // the tester signed in: watch it, then report
			st, v, _ := c.send(base, "POST", fmt.Sprintf("/analytics/live/speed-tests/%d/run", id), tok, nil, nil)
			if st != 200 {
				return st, v
			}
			return staffFinish(base, id)
		}, staffGet, "login", "password")
		run("profile test", func(base string) (int, any) {
			st, v, _ := c.send(base, "POST", "/analytics/live/speed-tests", tok, nil, map[string]any{"target": "profile", "bandwidth_id": bw})
			return st, v
		}, nil, staffGet, "login", "password")
	}
	c.same("/analytics/live/speed-tests", tok, nil)
	c.sameSend("POST", "/analytics/live/speed-tests/999999999/result", tok, nil, result)
	c.sameSend("POST", "/analytics/live/speed-tests/1/result", tok, nil, map[string]any{"down_kbps": 1.5})
	c.sameSend("POST", "/analytics/live/speed-tests/1/result", tok, nil, map[string]any{"down_kbps": -1})

	// the customer's own test, from their account page
	if home == "" {
		return
	}
	subs, err := s.custSubs(ctx, custByIDs, isp, []string{home})
	if err != nil || len(subs) == 0 {
		t.Fatal("customer", err)
	}
	whole, _ := s.wholeCustomer(ctx, subs[0])
	cust := s.custToken(isp, whole)["token"].(string)
	run("customer's own test", func(base string) (int, any) {
		st, v, _ := c.send(base, "POST", "/customer/me/services/"+home+"/speed-test", cust, nil, nil)
		return st, v
	}, func(base string, id int64) (int, any) {
		st, v, _ := c.send(base, "POST", fmt.Sprintf("/customer/me/speed-tests/%d/result", id), cust, nil, result)
		return st, v
	}, nil)
	for _, p := range []string{"/customer/me/services/" + home + "/speed-tests", "/customer/me/services/00000000-0000-0000-0000-000000000000/speed-tests"} {
		ds, dv, _ := c.get(c.django, p, cust, nil)
		gs, gv, _ := c.get(c.syld, p, cust, nil)
		c.alike(p, ds, gs, dv, gv, volatile...)
	}
	c.sameSend("POST", "/customer/me/speed-tests/999999999/result", cust, nil, result)
	c.sameSend("POST", "/customer/me/services/00000000-0000-0000-0000-000000000000/speed-test", cust, nil, nil)
}

func compareAnalytics(t *testing.T, c *comparer, tok string) {
	// rows that tie (same count or total) come back in any order from Django: sort both sides the same way
	tidy := func(v any) any {
		m, ok := v.(map[string]any)
		if !ok {
			return v
		}
		for _, k := range []string{"packages", "failures", "gateways", "by_area"} {
			if rows, ok := m[k].([]any); ok {
				sort.SliceStable(rows, func(i, j int) bool { return fmt.Sprint(rows[i]) < fmt.Sprint(rows[j]) })
			}
		}
		return v
	}
	for _, page := range []string{"/analytics/payments", "/analytics/customers"} {
		for _, q := range []string{"", "?days=7", "?days=60", "?days=90", "?days=1", "?days=0", "?days=91", "?days=x"} {
			ds, dv, _ := c.get(c.django, page+q, tok, nil)
			gs, gv, _ := c.get(c.syld, page+q, tok, nil)
			c.alike(page+q, ds, gs, tidy(dv), tidy(gv))
		}
	}
}

// Settings → Team and Platform → Staff: invitations, refusals, access changes and fresh links, on both.
func compareTeam(t *testing.T, c *comparer, db *pgxpool.Pool, isp, owner, super, ownerTok, superTok, supportTok string) {
	ctx := context.Background()
	stamp := time.Now().UnixNano()
	var addons []byte
	_ = db.QueryRow(ctx, `SELECT COALESCE(addons, '{}') FROM tenancy_isp WHERE id = $1`, isp).Scan(&addons)
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = db.Exec(ctx, `UPDATE tenancy_isp SET addons = $2 WHERE id = $1`, isp, addons)
		_, _ = db.Exec(ctx, `DELETE FROM audit_auditlog WHERE target_id IN (SELECT id::text FROM accounts_user WHERE email LIKE 'cmp-inv-%')`)
		_, _ = db.Exec(ctx, `DELETE FROM mail_email WHERE "to" LIKE 'cmp-inv-%'`)
		_, _ = db.Exec(ctx, `DELETE FROM tenancy_membership WHERE user_id IN (SELECT id FROM accounts_user WHERE email LIKE 'cmp-inv-%')`)
		_, _ = db.Exec(ctx, `DELETE FROM accounts_user WHERE email LIKE 'cmp-inv-%'`)
	})
	setTeam := func(on bool) {
		_, _ = db.Exec(ctx, `UPDATE tenancy_isp SET addons = COALESCE(addons, '{}') || jsonb_build_object('team', $2::boolean) WHERE id = $1`, isp, on)
	}
	var ownerEmail, superEmail string
	_ = db.QueryRow(ctx, `SELECT email FROM accounts_user WHERE id = $1`, owner).Scan(&ownerEmail)
	_ = db.QueryRow(ctx, `SELECT email FROM accounts_user WHERE id = $1`, super).Scan(&superEmail)
	forget := func(addr string) { // undo Django's invitation so syld makes the same one from the same start
		_, _ = db.Exec(ctx, `DELETE FROM audit_auditlog WHERE target_id IN (SELECT id::text FROM accounts_user WHERE email = $1)`, addr)
		_, _ = db.Exec(ctx, `DELETE FROM mail_email WHERE "to" = $1`, addr)
		_, _ = db.Exec(ctx, `DELETE FROM tenancy_membership WHERE user_id IN (SELECT id FROM accounts_user WHERE email = $1)`, addr)
		_, _ = db.Exec(ctx, `DELETE FROM accounts_user WHERE email = $1`, addr)
	}
	both := func(method, path, tok string, body any, keys ...string) (any, any) {
		ds, dv, _ := c.send(c.django, method, path, tok, nil, body)
		gs, gv, _ := c.send(c.syld, method, path, tok, nil, body)
		c.alike(method+" "+path, ds, gs, dv, gv, keys...)
		return dv, gv
	}
	idOf := func(v any, key string) string {
		m, _ := v.(map[string]any)
		inner, _ := m[key].(map[string]any)
		if inner == nil {
			inner = m
		}
		s, _ := inner["user_id"].(string)
		if s == "" {
			s, _ = inner["id"].(string)
		}
		return s
	}

	// ---- Settings → Team
	setTeam(false)
	c.same("/isp/team", ownerTok, nil)
	member := fmt.Sprintf("cmp-inv-m%d@example.com", stamp)
	good := map[string]any{"email": strings.ToUpper(member[:3]) + member[3:], "full_name": "  Compare   Member ", "role": "support"}
	c.sameSend("POST", "/isp/team", ownerTok, nil, good) // add-on off
	setTeam(true)
	c.same("/isp/team", ownerTok, nil)
	for _, b := range []any{map[string]any{}, map[string]any{"email": "nope", "full_name": "A", "role": "owner"},
		map[string]any{"email": member, "full_name": "Compare", "role": "boss"},
		map[string]any{"email": superEmail, "full_name": "Compare", "role": "support"},
		map[string]any{"email": ownerEmail, "full_name": "Compare", "role": "admin"}} {
		c.sameSend("POST", "/isp/team", ownerTok, nil, b)
	}
	_, _, _ = c.send(c.django, "POST", "/isp/team", ownerTok, nil, good)
	ds, dv, _ := c.get(c.django, "/isp/team", ownerTok, nil)
	forget(member)
	gs, gv, _ := c.get(c.syld, "/isp/team", ownerTok, nil)
	_ = gs
	dsI, dvI, _ := c.send(c.django, "POST", "/isp/team", ownerTok, nil, good)
	dID := idOf(dvI, "member")
	forget(member)
	gsI, gvI, _ := c.send(c.syld, "POST", "/isp/team", ownerTok, nil, good)
	id := idOf(gvI, "member")
	c.alike("POST /isp/team (new person)", dsI, gsI, dvI, gvI, "user_id", "token")
	if id == "" || dID == "" {
		t.Fatalf("invite: django %v, go %v", short(dvI), short(gvI))
	}
	gs, gv, _ = c.get(c.syld, "/isp/team", ownerTok, nil)
	c.alike("GET /isp/team after invite", ds, gs, dv, gv, "user_id")
	var mails int
	_ = db.QueryRow(ctx, `SELECT count(*) FROM mail_email WHERE "to" = $1 AND kind = 'invite'`, member).Scan(&mails)
	if mails != 1 {
		t.Errorf("invite email queued %d times", mails)
	}
	c.sameSend("POST", "/isp/team", ownerTok, nil, good) // already on the team
	for _, x := range []struct {
		path string
		body any
	}{{"/isp/team/" + owner, map[string]any{"role": "admin"}}, {"/isp/team/00000000-0000-0000-0000-000000000000", map[string]any{}},
		{"/isp/team/bad", map[string]any{}}, {"/isp/team/" + id, map[string]any{"role": "owner"}}} {
		c.sameSend("PATCH", x.path, ownerTok, nil, x.body)
	}
	both("PATCH", "/isp/team/"+id, ownerTok, map[string]any{"role": "finance"})
	both("PATCH", "/isp/team/"+id, ownerTok, map[string]any{"is_active": false})
	c.sameSend("POST", "/isp/team/"+id+"/link", ownerTok, nil, nil) // inactive
	setTeam(false)
	c.sameSend("PATCH", "/isp/team/"+id, ownerTok, nil, map[string]any{"is_active": true}) // add-on off
	setTeam(true)
	both("PATCH", "/isp/team/"+id, ownerTok, map[string]any{"is_active": true, "role": "technician"})
	both("POST", "/isp/team/"+id+"/link", ownerTok, nil, "token")
	c.sameSend("POST", "/isp/team/"+owner+"/link", ownerTok, nil, nil)
	c.sameSend("POST", "/isp/team/00000000-0000-0000-0000-000000000000/link", ownerTok, nil, nil)
	_, _ = db.Exec(ctx, `UPDATE accounts_user SET password = 'pbkdf2_sha256$1$x$y' WHERE id = $1`, id)
	c.sameSend("POST", "/isp/team/"+id+"/link", ownerTok, nil, nil) // already joined
	c.same("/isp/team", superTok, map[string]string{"X-Assist-ISP": isp})
	var changed int
	_ = db.QueryRow(ctx, `SELECT count(*) FROM audit_auditlog WHERE action = 'isp.staff_changed' AND target_id = $1`, id).Scan(&changed)
	if changed < 3 {
		t.Errorf("staff_changed recorded %d times", changed)
	}

	// ---- Platform → Staff
	c.same("/platform/staff", superTok, nil)
	c.same("/platform/staff", supportTok, nil)
	staffer := fmt.Sprintf("cmp-inv-s%d@example.com", stamp)
	sgood := map[string]any{"email": staffer, "full_name": "Compare  Staffer", "role": "tech"}
	for _, b := range []any{map[string]any{}, map[string]any{"email": "x@", "full_name": "B", "role": "owner"},
		map[string]any{"email": ownerEmail, "full_name": "Compare", "role": "tech"},
		map[string]any{"email": strings.ToUpper(superEmail), "full_name": "Compare", "role": "tech"}} {
		c.sameSend("POST", "/platform/staff", superTok, nil, b)
	}
	dsI, dvI, _ = c.send(c.django, "POST", "/platform/staff", superTok, nil, sgood)
	forget(staffer)
	gsI, gvI, _ = c.send(c.syld, "POST", "/platform/staff", superTok, nil, sgood)
	sid := idOf(gvI, "staff")
	c.alike("POST /platform/staff", dsI, gsI, dvI, gvI, "id", "token", "date_joined")
	c.sameSend("POST", "/platform/staff", superTok, nil, sgood) // already staff
	for _, x := range []struct {
		path string
		body any
	}{{"/platform/staff/" + super, map[string]any{"is_active": false}}, {"/platform/staff/" + super, map[string]any{"role": "tech"}},
		{"/platform/staff/" + owner, map[string]any{}}, {"/platform/staff/bad", map[string]any{}},
		{"/platform/staff/" + sid, map[string]any{"role": "boss"}}} {
		c.sameSend("PATCH", x.path, superTok, nil, x.body)
	}
	both("PATCH", "/platform/staff/"+sid, superTok, map[string]any{"role": "support"}, "date_joined")
	both("PATCH", "/platform/staff/"+sid, superTok, map[string]any{"is_active": false}, "date_joined")
	c.sameSend("POST", "/platform/staff/"+sid+"/link", superTok, nil, nil) // inactive
	both("PATCH", "/platform/staff/"+sid, superTok, map[string]any{"is_active": true}, "date_joined")
	both("POST", "/platform/staff/"+sid+"/link", superTok, nil, "token", "date_joined")
	c.sameSend("POST", "/platform/staff/"+owner+"/link", superTok, nil, nil)
	c.same("/platform/staff", superTok, nil)
}

// Platform → Security: the schedule, the SMS sign-in switch and the payment mode, read and changed on both;
// the settings row is put back as it was.
func compareSecurity(t *testing.T, c *comparer, db *pgxpool.Pool, superTok, supportTok string) {
	ctx := context.Background()
	var saved []byte // the row as it was (none on a fresh database)
	_ = db.QueryRow(ctx, `SELECT row_to_json(s) FROM security_securitysettings s WHERE id = 1`).Scan(&saved)
	start := time.Now()
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = db.Exec(ctx, `DELETE FROM audit_auditlog WHERE action LIKE 'security.%' AND action <> 'security.key_rotated' AND created_at >= $1`, start)
		_, _ = db.Exec(ctx, `DELETE FROM security_securitysettings`)
		if saved != nil {
			_, _ = db.Exec(ctx, `INSERT INTO security_securitysettings SELECT * FROM json_populate_record(NULL::security_securitysettings, $1)`, saved)
		}
	})
	// the first read makes the row: syld's alone, then Django's, which the rest compares from
	_, _ = db.Exec(ctx, `DELETE FROM security_securitysettings`)
	if st, v, _ := c.get(c.syld, "/platform/security", superTok, nil); st != 200 || v.(map[string]any)["rotation_period"] != "monthly" ||
		v.(map[string]any)["next_rotation_at"] == nil {
		t.Errorf("syld's first read: %d %v", st, short(v))
	}
	_, _ = db.Exec(ctx, `DELETE FROM security_securitysettings`)
	_, _, _ = c.get(c.django, "/platform/security", superTok, nil)
	c.same("/platform/security", superTok, nil)
	c.same("/platform/security", supportTok, nil) // not their section
	c.same("/platform/security/customer-sign-in", superTok, nil)
	c.same("/platform/security/payment-mode", superTok, nil)
	c.same("/platform/security/payment-mode", supportTok, nil)
	for _, b := range []any{map[string]any{}, map[string]any{"rotation_period": "hourly", "rotation_time": "25:00"},
		map[string]any{"rotation_period": "weekly", "rotation_time": "4"}} {
		c.sameSend("PUT", "/platform/security", superTok, nil, b)
	}
	for _, b := range []any{map[string]any{"rotation_period": "weekly", "rotation_time": "04:30:15"},
		map[string]any{"rotation_period": "off", "rotation_time": "02:00"}, map[string]any{"rotation_period": "daily", "rotation_time": "23:59"}} {
		ds, dv, _ := c.send(c.django, "PUT", "/platform/security", superTok, nil, b)
		gs, gv, _ := c.send(c.syld, "PUT", "/platform/security", superTok, nil, b)
		c.alike("PUT /platform/security", ds, gs, dv, gv)
	}
	c.sameSend("PUT", "/platform/security", supportTok, nil, map[string]any{"rotation_period": "daily", "rotation_time": "01:00"})
	for _, b := range []any{map[string]any{}, map[string]any{"sms": true}, map[string]any{"sms": true}, map[string]any{"sms": false}} {
		ds, dv, _ := c.send(c.django, "PUT", "/platform/security/customer-sign-in", superTok, nil, b)
		gs, gv, _ := c.send(c.syld, "PUT", "/platform/security/customer-sign-in", superTok, nil, b)
		c.alike("PUT customer-sign-in", ds, gs, dv, gv)
	}
	var mode string
	_ = db.QueryRow(ctx, `SELECT mode_mpesa FROM security_securitysettings WHERE id = 1`).Scan(&mode)
	other := map[string]string{"dev": "prod", "prod": "dev"}[mode]
	for _, b := range []any{map[string]any{}, map[string]any{"gateway": "airtel", "mode": "test", "test_charge": 0},
		map[string]any{"gateway": "mpesa", "mode": other}, map[string]any{"gateway": "mpesa", "mode": other, "confirm": "yes"},
		map[string]any{"gateway": "kopokopo", "mode": "dev", "test_charge": 101}} {
		c.sameSend("PUT", "/platform/security/payment-mode", superTok, nil, b)
	}
	for _, b := range []any{map[string]any{"gateway": "mpesa", "mode": mode, "test_charge": 5},
		map[string]any{"gateway": "mpesa", "mode": other, "confirm": " " + strings.ToUpper(other) + " "},
		map[string]any{"gateway": "mpesa", "mode": mode, "confirm": mode}} {
		ds, dv, _ := c.send(c.django, "PUT", "/platform/security/payment-mode", superTok, nil, b)
		gs, gv, _ := c.send(c.syld, "PUT", "/platform/security/payment-mode", superTok, nil, b)
		c.alike("PUT payment-mode", ds, gs, dv, gv, "changed_at")
	}
	c.sameSend("PUT", "/platform/security/payment-mode", supportTok, nil, map[string]any{"gateway": "mpesa", "mode": mode})
	c.sameSend("POST", "/platform/security/rotate/bad", superTok, nil, nil)
	c.sameSend("POST", "/platform/security/rotate/00000000-0000-0000-0000-000000000000", superTok, nil, nil)
	c.sameSend("POST", "/platform/security/rotate-now", supportTok, nil, nil)
	c.same("/platform/security", superTok, nil)
}

// The ISP's own business: plans, tariff, the profile (read and changed), setup steps, the listing and QR codes.
func compareISP(t *testing.T, c *comparer, s *Server, db *pgxpool.Pool, isp, ownerTok, superTok string) {
	ctx := context.Background()
	var saved []byte
	_ = db.QueryRow(ctx, `SELECT json_build_object('name', name, 'email', email, 'phone', phone, 'addons', addons, 'wifi_name', wifi_name)
		FROM tenancy_isp WHERE id = $1`, isp).Scan(&saved)
	var staffWas []byte
	_ = db.QueryRow(ctx, `SELECT COALESCE(json_agg(id), '[]') FROM tenancy_membership WHERE isp_id = $1 AND is_active`, isp).Scan(&staffWas)
	start := time.Now()
	restore := func() {
		ctx := context.Background()
		_, _ = db.Exec(ctx, `UPDATE tenancy_isp i SET name = j->>'name', email = j->>'email', phone = j->>'phone', addons = j->'addons',
			wifi_name = j->>'wifi_name' FROM (SELECT $2::jsonb j) x WHERE i.id = $1`, isp, saved)
		_, _ = db.Exec(ctx, `UPDATE tenancy_membership SET is_active = true WHERE id IN (SELECT jsonb_array_elements_text($1::jsonb)::bigint)`, staffWas)
	}
	t.Cleanup(func() {
		restore()
		_, _ = db.Exec(context.Background(), `DELETE FROM audit_auditlog WHERE isp_id = $1 AND action IN ('isp.profile_updated', 'isp.charges_accepted')
			AND created_at >= $2`, isp, start)
	})
	for _, p := range []string{"/tiers", "/tariff"} {
		c.same(p, "", nil)
	}
	for _, p := range []string{"/isp/current", "/isp/setup", "/isp/listing", "/isp/qr?target=nope", "/isp/qr?fmt=gif"} {
		c.same(p, ownerTok, nil)
	}
	c.same("/isp/current", superTok, map[string]string{"X-Assist-ISP": isp})
	c.same("/isp/current", "", nil)
	// pictures: syld's own drawing (not byte for byte Django's), so checked for what they are
	for _, x := range []struct{ q, ctype, start string }{{"", "image/svg+xml", "<svg"}, {"?fmt=png&download=1", "image/png", "\x89PNG"},
		{"?target=wifi", "image/svg+xml", "<svg"}} {
		req, _ := http.NewRequest("GET", c.syld+"/api/v1/isp/qr"+x.q, nil)
		req.Header.Set("Authorization", "Bearer "+ownerTok)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 || res.Header.Get("Content-Type") != x.ctype || !strings.HasPrefix(string(body), x.start) {
			t.Errorf("qr%s: %d %s %.20q", x.q, res.StatusCode, res.Header.Get("Content-Type"), body)
		}
		if strings.Contains(x.q, "download") && !strings.Contains(res.Header.Get("Content-Disposition"), "-packages-qr.png") {
			t.Errorf("qr download: %q", res.Header.Get("Content-Disposition"))
		}
	}

	for _, b := range []any{map[string]any{"name": " a "}, map[string]any{"name": "x", "email": "nope", "phone": "123"},
		map[string]any{"addons": map[string]any{"wifi": true}}, map[string]any{"addons": map[string]any{"sms": "maybe"}},
		map[string]any{"wifi_name": strings.Repeat("w", 65)}, map[string]any{"accept_charges": []string{"vouchers"}},
		map[string]any{"accept_charges": []string{"sms", "team", "sms"}}} {
		c.sameSend("PATCH", "/isp/current", ownerTok, nil, b)
	}
	var on map[string]bool
	_ = json.Unmarshal(func() []byte {
		var a []byte
		_ = db.QueryRow(ctx, `SELECT addons FROM tenancy_isp WHERE id = $1`, isp).Scan(&a)
		return a
	}(), &on)
	for _, b := range []any{map[string]any{}, map[string]any{"name": "  Compare   Networks  ", "phone": "0712 345 678", "email": "Ops@Example.com"},
		map[string]any{"wifi_name": "  Compare\tWi-Fi  " + strings.Repeat("é", 20)}, map[string]any{"wifi_name": "   "},
		map[string]any{"addons": map[string]any{"team": !on["team"], "sms": !on["sms"]}},
		map[string]any{"addons": map[string]any{"team": !on["team"], "sms": !on["sms"]}, "accept_charges": []string{"sms", "team"}},
		map[string]any{"addons": map[string]any{"team": false, "vouchers": !on["vouchers"]}, "name": nil}} {
		restore()
		ds, dv, _ := c.send(c.django, "PATCH", "/isp/current", ownerTok, nil, b)
		restore()
		gs, gv, _ := c.send(c.syld, "PATCH", "/isp/current", ownerTok, nil, b)
		c.alike(fmt.Sprintf("PATCH /isp/current %v", b), ds, gs, dv, gv)
	}
	restore()
	var support string
	_ = db.QueryRow(ctx, `SELECT u.id::text FROM accounts_user u WHERE NOT u.is_platform_admin LIMIT 1`).Scan(&support)
	_ = s
}

// Platform → Overview, Tariff, plans, ISPs and onboarding, and opening an account (sign-up and staff adding one).
// Plans, the tariff and the add-on price are put back; every account made is removed.
func comparePlatform(t *testing.T, c *comparer, db *pgxpool.Pool, isp, superTok, supportTok string) {
	ctx := context.Background()
	stamp := time.Now().UnixNano()
	var tiers, bands, pricing []byte
	_ = db.QueryRow(ctx, `SELECT COALESCE(json_agg(t), '[]') FROM tenancy_tier t`).Scan(&tiers)
	_ = db.QueryRow(ctx, `SELECT COALESCE(json_agg(b), '[]') FROM tenancy_tariffband b`).Scan(&bands)
	_ = db.QueryRow(ctx, `SELECT row_to_json(p) FROM billing_addonpricing p WHERE id = 1`).Scan(&pricing)
	gone := func(email string) {
		ctx := context.Background()
		var ids []string
		rows, _ := db.Query(ctx, `SELECT i.id::text FROM tenancy_isp i JOIN accounts_user u ON u.id = i.owner_id WHERE u.email LIKE $1`, email)
		ids, _ = pgx.CollectRows(rows, pgx.RowTo[string])
		for _, q := range []string{`DELETE FROM audit_auditlog WHERE isp_id = ANY($1::uuid[])`, `DELETE FROM notifications_notification WHERE isp_id = ANY($1::uuid[])`,
			`DELETE FROM support_platformticket WHERE isp_id = ANY($1::uuid[])`, `DELETE FROM mail_email WHERE isp_id = ANY($1::uuid[])`,
			`DELETE FROM tenancy_membership WHERE isp_id = ANY($1::uuid[])`, `DELETE FROM payments_paymentprofile WHERE isp_id = ANY($1::uuid[])`,
			`DELETE FROM tenancy_isp WHERE id = ANY($1::uuid[])`} {
			if _, err := db.Exec(ctx, q, ids); err != nil {
				t.Logf("clean up %q: %v", q, err)
			}
		}
		_, _ = db.Exec(ctx, `DELETE FROM mail_email WHERE "to" LIKE $1`, email)
		_, _ = db.Exec(ctx, `DELETE FROM audit_auditlog WHERE actor_id IN (SELECT id FROM accounts_user WHERE email LIKE $1)`, email)
		if _, err := db.Exec(ctx, `DELETE FROM accounts_user WHERE email LIKE $1`, email); err != nil {
			t.Logf("clean up users: %v", err)
		}
	}
	gone("cmp-isp-%") // anything an interrupted run left
	added := fmt.Sprintf("cmp-isp-a%d@example.com", stamp)
	signed := fmt.Sprintf("cmp-isp-s%d@example.com", stamp)
	t.Cleanup(func() {
		ctx := context.Background()
		gone("cmp-isp-%")
		_, _ = db.Exec(ctx, `DELETE FROM tenancy_tier WHERE code LIKE 'cmp-%'`)
		_, _ = db.Exec(ctx, `UPDATE tenancy_tier t SET name = x.name, is_default_signup = x.is_default_signup, price_monthly = x.price_monthly
			FROM json_populate_recordset(NULL::tenancy_tier, $1) x WHERE x.id = t.id`, tiers)
		_, _ = db.Exec(ctx, `DELETE FROM tenancy_tariffband`)
		_, _ = db.Exec(ctx, `INSERT INTO tenancy_tariffband SELECT * FROM json_populate_recordset(NULL::tenancy_tariffband, $1)`, bands)
		_, _ = db.Exec(ctx, `DELETE FROM billing_addonpricing`)
		if pricing != nil {
			_, _ = db.Exec(ctx, `INSERT INTO billing_addonpricing SELECT * FROM json_populate_record(NULL::billing_addonpricing, $1)`, pricing)
		}
		_, _ = db.Exec(ctx, `DELETE FROM audit_auditlog WHERE action IN ('tariff.updated', 'tier.created', 'tier.updated', 'platform.addon_pricing')
			AND created_at >= now() - interval '1 hour' AND actor_id IN (SELECT id FROM accounts_user WHERE email LIKE 'cmp-%')`)
	})
	tidy := func(v any, keys ...string) any { // ties (same fee, same count) come back in any order
		if m, ok := v.(map[string]any); ok {
			for _, k := range keys {
				if rows, ok := m[k].([]any); ok {
					sort.SliceStable(rows, func(i, j int) bool { return fmt.Sprint(rows[i]) < fmt.Sprint(rows[j]) })
				}
			}
		}
		return v
	}
	both := func(method, path, tok string, body any, keys ...string) (any, any) {
		ds, dv, _ := c.send(c.django, method, path, tok, nil, body)
		gs, gv, _ := c.send(c.syld, method, path, tok, nil, body)
		c.alike(method+" "+path, ds, gs, tidy(dv, "top_isps", "by_tier"), tidy(gv, "top_isps", "by_tier"), keys...)
		return dv, gv
	}
	var county string
	_ = db.QueryRow(ctx, `SELECT county FROM routers_router WHERE county <> '' GROUP BY county ORDER BY count(*) DESC LIMIT 1`).Scan(&county)
	for _, p := range []string{"/platform/stats", "/platform/stats?county=" + url.QueryEscape(county), "/platform/stats?county=Nowhere"} {
		both("GET", p, superTok, nil)
	}
	for _, p := range []string{"/platform/tariff", "/platform/tiers", "/platform/addon-pricing", "/platform/isps", "/platform/isps?page=2&page_size=5",
		"/platform/isps?q=net", "/platform/isps?status=active&tier=" + "starter", "/platform/isps?status=gone", "/platform/isps?page_size=101",
		"/platform/isps/bad/setup", "/platform/isps/" + isp + "/setup"} {
		c.same(p, superTok, nil)
	}
	c.same("/platform/stats", supportTok, nil)
	c.same("/platform/tiers", supportTok, nil)

	// tariff
	for _, b := range []any{map[string]any{}, map[string]any{"kind": "dsl", "bands": []any{}},
		map[string]any{"kind": "pppoe", "bands": []any{map[string]any{"up_to": 0, "monthly_fee": "1.234"}, map[string]any{"per_subscriber": -1}}},
		map[string]any{"kind": "pppoe", "bands": []any{map[string]any{"monthly_fee": 100}, map[string]any{"up_to": 50, "monthly_fee": 200}}},
		map[string]any{"kind": "pppoe", "bands": []any{map[string]any{"up_to": 50, "monthly_fee": 100}, map[string]any{"up_to": 50, "monthly_fee": 200}}}} {
		c.sameSend("PUT", "/platform/tariff", superTok, nil, b)
	}
	for _, b := range []any{map[string]any{"kind": "hotspot", "bands": []any{map[string]any{"up_to": 100, "monthly_fee": "500", "per_subscriber": 2.5},
		map[string]any{"monthly_fee": 1500}}}} {
		both("PUT", "/platform/tariff", superTok, b)
	}
	c.sameSend("PUT", "/platform/tariff", supportTok, nil, map[string]any{"kind": "pppoe", "bands": []any{map[string]any{"monthly_fee": 1}}})

	// plans
	for _, b := range []any{map[string]any{}, map[string]any{"code": "Bad Code", "name": "x", "price_monthly": "-1", "trial_days": 0, "max_staff": 0}} {
		c.sameSend("POST", "/platform/tiers", superTok, nil, b)
	}
	ds, dv, _ := c.send(c.django, "POST", "/platform/tiers", superTok, nil, map[string]any{"code": "cmp-d", "name": "Compare plan", "price_monthly": 999.5,
		"max_routers": 3, "features": map[string]any{"sms": true}, "sort_order": 90})
	gs, gv, _ := c.send(c.syld, "POST", "/platform/tiers", superTok, nil, map[string]any{"code": "cmp-g", "name": "Compare plan", "price_monthly": 999.5,
		"max_routers": 3, "features": map[string]any{"sms": true}, "sort_order": 90})
	gTier := int64(gv.(map[string]any)["id"].(float64))
	dTier := int64(dv.(map[string]any)["id"].(float64))
	c.alike("POST /platform/tiers", ds, gs, dv, gv, "id", "code", "price_monthly") // Django echoes the price as typed; the list below compares it
	if st, v, _ := c.send(c.syld, "POST", "/platform/tiers", superTok, nil, map[string]any{"code": "cmp-g", "name": "Again"}); st != 409 {
		t.Errorf("a code twice: %d %v", st, short(v)) // Django fails with a 500 here
	}
	for _, b := range []any{map[string]any{"name": "y"}, map[string]any{"max_routers": -1}} {
		c.sameSend("PATCH", fmt.Sprintf("/platform/tiers/%d", gTier), superTok, nil, b)
	}
	c.sameSend("PATCH", "/platform/tiers/x", superTok, nil, map[string]any{})
	for _, b := range []any{map[string]any{"name": "Compare plan 2", "price_monthly": "10", "max_routers": nil, "is_public": false},
		map[string]any{"is_default_signup": true}} {
		ds, dv, _ := c.send(c.django, "PATCH", fmt.Sprintf("/platform/tiers/%d", dTier), superTok, nil, b)
		gs, gv, _ := c.send(c.syld, "PATCH", fmt.Sprintf("/platform/tiers/%d", gTier), superTok, nil, b)
		c.alike("PATCH /platform/tiers", ds, gs, dv, gv, "id", "code", "price_monthly")
	}
	c.same("/platform/tiers", superTok, nil)
	_, _ = db.Exec(ctx, `UPDATE tenancy_tier SET is_default_signup = false WHERE code LIKE 'cmp-%'`)
	_, _ = db.Exec(ctx, `UPDATE tenancy_tier t SET is_default_signup = x.is_default_signup FROM json_populate_recordset(NULL::tenancy_tier, $1) x
		WHERE x.id = t.id`, tiers)

	// adding an ISP: Django's, undone, then syld's from the same start
	for _, b := range []any{map[string]any{}, map[string]any{"isp_name": "x", "owner_name": "y", "email": "no", "phone": "12", "addons": []string{"team"},
		"trial_minutes": 0}} {
		c.sameSend("POST", "/platform/isps", superTok, nil, b)
	}
	// Django's "not found" is {"detail": ...}; syld answers in the usual error shape: the status must match
	sameStatus := func(method, path string, body any) {
		ds, dv, _ := c.send(c.django, method, path, superTok, nil, body)
		gs, gv, _ := c.send(c.syld, method, path, superTok, nil, body)
		if ds != gs {
			t.Errorf("%s %s: django %d %v, go %d %v", method, path, ds, short(dv), gs, short(gv))
		}
	}
	sameStatus("POST", "/platform/isps", map[string]any{"isp_name": "Compare Net", "owner_name": "Owner", "email": "cmp-x@example.com",
		"phone": "0712345678", "tier_id": 999999})
	add := map[string]any{"isp_name": "Compare Nét Ltd", "owner_name": " Compare Owner ", "email": strings.ToUpper(added), "phone": "0712 345 678",
		"addons": []string{"vouchers", "sms"}, "trial_minutes": 90}
	ds, dv, _ = c.send(c.django, "POST", "/platform/isps", superTok, nil, add)
	gone(added)
	gs, gv, _ = c.send(c.syld, "POST", "/platform/isps", superTok, nil, add)
	m, _ := gv.(map[string]any)
	row, _ := m["isp"].(map[string]any)
	newISP, _ := row["id"].(string)
	if newISP == "" {
		t.Fatalf("add ISP: %d %v", gs, gv)
	}
	c.alike("POST /platform/isps", ds, gs, dv, gv, "id", "token", "created_at", "trial_ends_at")
	c.sameSend("POST", "/platform/isps", superTok, nil, add) // email taken
	var mails int
	_ = db.QueryRow(ctx, `SELECT count(*) FROM mail_email WHERE "to" = $1 AND kind = 'invite'`, added).Scan(&mails)
	if mails != 1 {
		t.Errorf("owner invitation queued %d times", mails)
	}
	both("POST", "/platform/isps/"+newISP+"/invite", superTok, nil, "token", "created_at", "trial_ends_at")
	c.sameSend("POST", "/platform/isps/"+isp+"/invite", superTok, nil, nil)
	sameStatus("POST", "/platform/isps/00000000-0000-0000-0000-000000000000/invite", nil)
	c.same("/platform/isps/"+newISP+"/setup", superTok, nil)
	both("POST", "/platform/onboarding/"+newISP+"/handover", superTok, map[string]any{"message": " Router is in. "}, "ticket_id")
	c.sameSend("POST", "/platform/onboarding/"+newISP+"/handover", superTok, nil, map[string]any{"message": strings.Repeat("m", 2001)})
	var alerts, tickets int
	_ = db.QueryRow(ctx, `SELECT (SELECT count(*) FROM notifications_notification WHERE isp_id = $1), (SELECT count(*) FROM support_platformticket WHERE isp_id = $1)`,
		newISP).Scan(&alerts, &tickets)
	if alerts != 2 || tickets != 2 {
		t.Errorf("hand-over: %d alerts, %d requests", alerts, tickets)
	}
	for _, b := range []any{map[string]any{"status": "gone", "paid": false, "trial_ends_at": "soon"}, map[string]any{"tier_id": 999999}} {
		sameStatus("PATCH", "/platform/isps/"+newISP, b)
	}
	var reset []byte
	_ = db.QueryRow(ctx, `SELECT row_to_json(i) FROM tenancy_isp i WHERE id = $1`, newISP).Scan(&reset)
	undo := func() {
		_, _ = db.Exec(ctx, `UPDATE tenancy_isp i SET status = x.status, paid_at = x.paid_at, trial_ends_at = x.trial_ends_at, tier_id = x.tier_id,
			tier_expires_at = x.tier_expires_at FROM json_populate_record(NULL::tenancy_isp, $2) x WHERE i.id = $1`, newISP, reset)
	}
	expire := func() {
		undo()
		_, _ = db.Exec(ctx, `UPDATE tenancy_isp SET status = 'expired', trial_ends_at = now() - interval '1 hour' WHERE id = $1`, newISP)
	}
	for _, b := range []any{map[string]any{"status": "suspended"}, map[string]any{"tier_id": dTier, "tier_expires_at": "2027-06-01T00:00:00+03:00"},
		map[string]any{"tier_expires_at": nil}} {
		expire()
		ds, dv, _ := c.send(c.django, "PATCH", "/platform/isps/"+newISP, superTok, nil, b)
		expire()
		gs, gv, _ := c.send(c.syld, "PATCH", "/platform/isps/"+newISP, superTok, nil, b)
		c.alike(fmt.Sprintf("PATCH /platform/isps %v", b), ds, gs, dv, gv, "trial_ends_at") // set by the test just before
	}
	// the trial and "paid": local Django fails telling syld to refresh the public pages (a 500), so syld's alone
	for _, x := range []struct {
		body   any
		status string
		paid   bool
	}{{map[string]any{"trial_ends_at": "2030-01-02T03:04:05Z"}, "active", false}, {map[string]any{"trial_ends_at": "2026-01-02T10:00:00"}, "expired", false},
		{map[string]any{"paid": true}, "active", true}, {map[string]any{"trial_ends_at": "2030-01-02T03:04:05Z", "status": "suspended"}, "suspended", false}} {
		expire()
		gs, gv, _ := c.send(c.syld, "PATCH", "/platform/isps/"+newISP, superTok, nil, x.body)
		m, _ := gv.(map[string]any)
		if gs != 200 || m["status"] != x.status || (m["paid_at"] != nil) != x.paid {
			t.Errorf("PATCH /platform/isps %v: %d %v", x.body, gs, short(gv))
		}
	}
	undo()

	// add-on price
	for _, b := range []any{map[string]any{}, map[string]any{"staff_monthly_fee": "1.001"}, map[string]any{"staff_monthly_fee": 100001}} {
		c.sameSend("PUT", "/platform/addon-pricing", superTok, nil, b)
	}
	// Django echoes the fee as typed ("75.5"); syld answers what is stored ("75.50"), as the GET does
	both("PUT", "/platform/addon-pricing", superTok, map[string]any{"staff_monthly_fee": "75.5"}, "staff_monthly_fee")
	c.same("/platform/addon-pricing", superTok, nil)
	both("PUT", "/platform/addon-pricing", superTok, map[string]any{"staff_monthly_fee": 75.50}, "staff_monthly_fee")
	c.same("/platform/addon-pricing", superTok, nil)

	// public sign-up
	for _, b := range []any{map[string]any{}, map[string]any{"isp_name": "Compare Sign", "owner_name": "Owner", "email": signed, "phone": "0712345678",
		"password": "password"}, map[string]any{"isp_name": "Compare Sign", "owner_name": "Owner", "email": signed, "phone": "0712345678",
		"password": "12345678901"}} {
		c.sameSend("POST", "/auth/register-isp", "", nil, b)
	}
	up := map[string]any{"isp_name": "Compare Sign-up", "owner_name": "Sign Owner", "email": signed, "phone": "+254712345678",
		"password": "Kilimanjaro#2026", "addons": []string{"reports"}}
	ds, dv, _ = c.send(c.django, "POST", "/auth/register-isp", "", nil, up)
	gone(signed)
	gs, gv, _ = c.send(c.syld, "POST", "/auth/register-isp", "", nil, up)
	c.alike("POST /auth/register-isp", ds, gs, dv, gv, "access", "id", "isp_id", "expires_at", "access_expires_at")
	c.sameSend("POST", "/auth/register-isp", "", nil, up) // email taken
}

// bodyAsField: Django files the error on a field named "body" under non_field (its error handler drops "body"
// from every location), so the screens never showed it there; syld names the field.
func bodyAsField(v any) any {
	m, _ := v.(map[string]any)
	e, _ := m["error"].(map[string]any)
	d, _ := e["details"].(map[string]any)
	if f, ok := d["fields"].(map[string]any); ok && f["non_field"] != nil {
		f["body"] = f["non_field"]
		delete(f, "non_field")
	}
	return v
}

// nums: amounts compared as numbers. Django writes a Decimal it computed as it came out ("0", "75.5"); syld
// always writes two places ("0.00"), as stored. The pages read both alike.
func nums(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k := range x {
			x[k] = nums(x[k])
		}
	case []any:
		for i := range x {
			x[i] = nums(x[i])
		}
	case string:
		if f, err := strconv.ParseFloat(x, 64); err == nil && strings.Trim(x, "0123456789.-") == "" {
			return strconv.FormatFloat(f, 'f', 2, 64)
		}
	}
	return v
}

// Billing: the ISP's invoices and paying them, and Platform → Billing: receivables, a status set by hand, payments
// recorded and reversed, and till money put on an invoice. Writes run on a throwaway invoice, reset between sides.
func compareBilling(t *testing.T, c *comparer, db *pgxpool.Pool, isp, ownerTok, superTok, supportTok string) {
	ctx := context.Background()
	start := time.Now()
	stamp := start.UnixNano()
	var paidAt *time.Time
	var status string
	_ = db.QueryRow(ctx, `SELECT paid_at, status FROM tenancy_isp WHERE id = $1`, isp).Scan(&paidAt, &status)
	var inv string
	if err := db.QueryRow(ctx, `INSERT INTO billing_invoice (id, number, isp_id, period_start, period_end, due_date, status, status_reason,
			pppoe_count, pppoe_fee, pppoe_band, hotspot_count, hotspot_fee, hotspot_band, amount, amount_paid, currency, sms_units, sms_rate,
			sms_fee, staff_count, staff_rate, staff_fee, created_at, updated_at)
		VALUES (gen_random_uuid(), $1, $2, '2001-01-01', '2001-01-31', '2001-02-07', 'due', '', 3, 900, '1–50', 2, 100, '1+', 1000, 0, 'KES',
			0, 0, 0, 0, 0, 0, now(), now()) RETURNING id::text`, fmt.Sprintf("CMP-%d", stamp%1e12), isp).Scan(&inv); err != nil {
		t.Fatalf("billing: %v", err)
	}
	var made []string // paybill payments the test adds
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = db.Exec(ctx, `DELETE FROM billing_invoiceentry WHERE invoice_id IN (SELECT id FROM billing_invoice WHERE created_at >= $1 OR id = $2)`, start, inv)
		_, _ = db.Exec(ctx, `DELETE FROM billing_invoice WHERE created_at >= $1 OR id = $2`, start, inv)
		_, _ = db.Exec(ctx, `DELETE FROM payments_mpesatransaction WHERE id = ANY($1::uuid[]) OR (purpose = 'isp_invoice' AND created_at >= $2)`, made, start)
		_, _ = db.Exec(ctx, `UPDATE tenancy_isp SET paid_at = $2, status = $3 WHERE id = $1`, isp, paidAt, status)
		_, _ = db.Exec(ctx, `DELETE FROM notifications_notification WHERE created_at >= $1 AND kind IN ('invoice_paid', 'invoice_due')`, start)
		_, _ = db.Exec(ctx, `DELETE FROM audit_auditlog WHERE created_at >= $1 AND (action LIKE 'invoice.%' OR action = 'isp.marked_paid')`, start)
	})
	reset := func() {
		_, _ = db.Exec(ctx, `DELETE FROM billing_invoiceentry WHERE invoice_id = $1`, inv)
		_, _ = db.Exec(ctx, `UPDATE billing_invoice SET status = 'due', status_reason = '', amount_paid = 0, paid_at = NULL, closed_at = NULL,
			amount = 1000 WHERE id = $1`, inv)
		_, _ = db.Exec(ctx, `UPDATE tenancy_isp SET paid_at = $2, status = $3 WHERE id = $1`, isp, paidAt, status)
	}
	look := func(what string, ds, gs int, dv, gv any, keys ...string) {
		c.alike(what, ds, gs, nums(dv), nums(gv), append(keys, "at", "paid_at")...)
	}
	// each side from the same start
	each := func(method, path, tok string, body any, keys ...string) (any, any) {
		reset()
		ds, dv, _ := c.send(c.django, method, path, tok, nil, body)
		reset()
		gs, gv, _ := c.send(c.syld, method, path, tok, nil, body)
		look(method+" "+path+" "+fmt.Sprint(body), ds, gs, dv, gv, keys...)
		return dv, gv
	}

	// this month's invoice: made by Django, then by syld, alike
	ds, dv, _ := c.get(c.django, "/isp/billing", ownerTok, nil)
	_, _ = db.Exec(ctx, `DELETE FROM billing_invoice WHERE isp_id = $1 AND created_at >= $2 AND id <> $3`, isp, start, inv)
	gs, gv, _ := c.get(c.syld, "/isp/billing", ownerTok, nil)
	look("GET /isp/billing (made)", ds, gs, dv, gv, "id")
	ds, dv, _ = c.get(c.django, "/isp/billing", ownerTok, nil)
	gs, gv, _ = c.get(c.syld, "/isp/billing", ownerTok, nil)
	look("GET /isp/billing", ds, gs, dv, gv)
	var current string
	_ = db.QueryRow(ctx, `SELECT id::text FROM billing_invoice WHERE isp_id = $1 AND created_at >= $2 AND id <> $3`, isp, start, inv).Scan(&current)
	reset()
	for _, p := range []string{"/isp/billing/invoices/" + current, "/isp/billing/invoices/" + inv, "/isp/billing/invoices/bad",
		"/isp/billing/invoices/00000000-0000-0000-0000-000000000000", "/isp/billing/payments/00000000-0000-0000-0000-000000000000",
		"/isp/billing/payments/bad"} {
		ds, dv, _ := c.get(c.django, p, ownerTok, nil)
		gs, gv, _ := c.get(c.syld, p, ownerTok, nil)
		look("GET "+p, ds, gs, dv, gv)
	}
	c.same("/isp/billing", superTok, nil)
	for _, path := range []string{"/isp/billing/invoices/" + inv + "/pay", "/isp/billing/invoices/" + inv + "/pay-direct",
		"/isp/billing/invoices/" + current + "/pay"} {
		for _, b := range []any{map[string]any{}, map[string]any{"phone": "123"}, map[string]any{"phone": strings.Repeat("7", 21)},
			map[string]any{"phone": "0712 345 678"}} {
			each("POST", path, ownerTok, b)
		}
	}
	each("POST", "/isp/billing/invoices/00000000-0000-0000-0000-000000000000/pay", ownerTok, map[string]any{"phone": "0712345678"})

	// receivables
	reset()
	for _, p := range []string{"/platform/billing/invoices", "/platform/billing/invoices?status=due", "/platform/billing/invoices?status=gone",
		"/platform/billing/invoices?overdue=true", "/platform/billing/invoices?q=cmp-", "/platform/billing/invoices?q=%25",
		"/platform/billing/invoices?page=2&page_size=1", "/platform/billing/invoices?page_size=101", "/platform/billing/invoices?page=0",
		"/platform/billing/invoices/" + inv, "/platform/billing/invoices/bad", "/platform/billing/unmatched"} {
		ds, dv, _ := c.get(c.django, p, superTok, nil)
		gs, gv, _ := c.get(c.syld, p, superTok, nil)
		look("GET "+p, ds, gs, dv, gv)
	}
	ds, dv, _ = c.get(c.django, "/platform/billing/invoices", supportTok, nil)
	gs, gv, _ = c.get(c.syld, "/platform/billing/invoices", supportTok, nil)
	look("GET /platform/billing/invoices (support)", ds, gs, dv, gv)
	c.sameSend("POST", "/platform/billing/roll", supportTok, nil, nil)

	// a status by hand
	for _, b := range []any{map[string]any{}, map[string]any{"status": "gone", "reason": "x"}, map[string]any{"status": "paid", "reason": "   "},
		map[string]any{"status": "accruing", "reason": "Back again"}, map[string]any{"status": "failed", "reason": "Card bounced"},
		map[string]any{"status": "paid", "reason": "Settled by cheque"}} {
		each("POST", "/platform/billing/invoices/"+inv+"/status", superTok, b, "id")
	}
	each("POST", "/platform/billing/invoices/00000000-0000-0000-0000-000000000000/status", superTok, map[string]any{"status": "due", "reason": "abc"})
	each("POST", "/platform/billing/invoices/"+inv+"/status", supportTok, map[string]any{"status": "due", "reason": "abc"})

	// payments recorded by staff
	for _, b := range []any{map[string]any{}, map[string]any{"amount": 0, "method": "cash"}, map[string]any{"amount": "1.234", "method": "cheque"},
		map[string]any{"amount": -5, "method": "cash", "reference": strings.Repeat("r", 65)}, map[string]any{"amount": "250", "method": "cash", "reference": "R-1"},
		map[string]any{"amount": 1000, "method": "bank", "reference": "BANK7", "reason": "Paid in full"}} {
		each("POST", "/platform/billing/invoices/"+inv+"/payments", superTok, b, "id")
	}
	// on a paid invoice: refused
	paid := func(base string) (int, any) {
		reset()
		c.send(base, "POST", "/platform/billing/invoices/"+inv+"/payments", superTok, nil, map[string]any{"amount": 1000, "method": "cash"})
		st, v, _ := c.send(base, "POST", "/platform/billing/invoices/"+inv+"/payments", superTok, nil, map[string]any{"amount": 1, "method": "cash"})
		return st, v
	}
	ds, dv = paid(c.django)
	gs, gv = paid(c.syld)
	look("a payment on a paid invoice", ds, gs, dv, gv)

	// reversing: a payment once; not a status entry; not twice
	reverse := func(base string) []any {
		reset()
		c.send(base, "POST", "/platform/billing/invoices/"+inv+"/payments", superTok, nil, map[string]any{"amount": 1000, "method": "cash", "reference": "C1"})
		var entry int64
		_ = db.QueryRow(ctx, `SELECT id FROM billing_invoiceentry WHERE invoice_id = $1 AND kind = 'payment'`, inv).Scan(&entry)
		path := fmt.Sprintf("/platform/billing/entries/%d/reverse", entry)
		var out []any
		for _, b := range []any{map[string]any{}, map[string]any{"reason": "  "}, map[string]any{"reason": "    "},
			map[string]any{"reason": "Cheque bounced"}, map[string]any{"reason": "Cheque bounced"}} {
			st, v, _ := c.send(base, "POST", path, superTok, nil, b)
			out = append(out, st, v)
		}
		_, _ = db.Exec(ctx, `INSERT INTO billing_invoiceentry (invoice_id, kind, amount, method, reference, from_status, to_status, reason, at)
			VALUES ($1, 'note', 0, '', '', '', '', 'A note', now())`, inv)
		var note int64
		_ = db.QueryRow(ctx, `SELECT id FROM billing_invoiceentry WHERE invoice_id = $1 AND kind = 'note'`, inv).Scan(&note)
		st, v, _ := c.send(base, "POST", fmt.Sprintf("/platform/billing/entries/%d/reverse", note), superTok, nil, map[string]any{"reason": "Wrong"})
		out = append(out, st, v)
		for _, p := range []string{"/platform/billing/entries/999999999/reverse", "/platform/billing/entries/x/reverse"} {
			st, v, _ := c.send(base, "POST", p, superTok, nil, map[string]any{"reason": "Wrong"})
			out = append(out, st, v)
		}
		return out
	}
	dr, gr := reverse(c.django), reverse(c.syld)
	for i := 0; i+1 < len(dr) && i+1 < len(gr); i += 2 {
		look(fmt.Sprintf("reverse step %d", i/2), dr[i].(int), gr[i].(int), dr[i+1], gr[i+1], "id", "reference")
	}

	// till money that matched nothing, put on the invoice by staff
	paybill := func(side string) string {
		var id string
		if err := db.QueryRow(ctx, `INSERT INTO payments_mpesatransaction (id, created_at, updated_at, purpose, reference, phone, amount,
				status, callback_token, merchant_request_id, result_code, failure_reason, gateway, test_mode, isp_id, charged_amount,
				fulfil_error, meta, public_token, receipt)
			VALUES (gen_random_uuid(), now(), now(), 'c2b', '', '254700000000', 300, 'paid', $1, '', '0', '', 'mpesa', true, NULL, 300, '',
				'{"needs_invoice": true, "account": "WRONG1", "payer": "Cmp Payer"}', $2, $3) RETURNING id::text`,
			fmt.Sprintf("cmp-cb-%s-%d", side, stamp), fmt.Sprintf("cmp-pt-%s-%d", side, stamp), fmt.Sprintf("CMP%s%d", side, stamp%1e8)).Scan(&id); err != nil {
			t.Errorf("paybill: %v", err)
		}
		made = append(made, id)
		return id
	}
	dtx, gtx := paybill("D"), paybill("G")
	ds, dv, _ = c.get(c.django, "/platform/billing/unmatched", superTok, nil)
	gs, gv, _ = c.get(c.syld, "/platform/billing/unmatched", superTok, nil)
	look("GET /platform/billing/unmatched", ds, gs, dv, gv, "id", "receipt", "created_at")
	assign := func(base, tx string) []any {
		reset()
		var out []any
		for _, b := range []any{map[string]any{}, map[string]any{"invoice_id": "bad"}, map[string]any{"invoice_id": "00000000-0000-0000-0000-000000000000"},
			map[string]any{"invoice_id": inv}, map[string]any{"invoice_id": inv}} {
			st, v, _ := c.send(base, "POST", "/platform/billing/unmatched/"+tx+"/assign", superTok, nil, b)
			out = append(out, st, v)
		}
		return out
	}
	da, ga := assign(c.django, dtx), assign(c.syld, gtx)
	for i := 0; i+1 < len(da) && i+1 < len(ga); i += 2 {
		look(fmt.Sprintf("assign step %d", i/2), da[i].(int), ga[i].(int), da[i+1], ga[i+1], "id", "reference")
	}
	var dm, gm string
	_ = db.QueryRow(ctx, `SELECT (meta - 'invoice_id')::text FROM payments_mpesatransaction WHERE id = $1`, dtx).Scan(&dm)
	_ = db.QueryRow(ctx, `SELECT (meta - 'invoice_id')::text FROM payments_mpesatransaction WHERE id = $1`, gtx).Scan(&gm)
	if dm != gm {
		t.Errorf("assigned payment: django %s, go %s", dm, gm)
	}

	// roll now (syld only: Django would open the same invoices first)
	if st, v, _ := c.send(c.syld, "POST", "/platform/billing/roll", superTok, nil, nil); st != 200 {
		t.Errorf("roll: %d %v", st, v)
	} else if m, _ := v.(map[string]any); m["opened"] == nil || m["closed"] == nil {
		t.Errorf("roll: %v", v)
	}
}

// Site content: the public pages, and the editor's FAQs, guides, provider-search switches and legal pages, each
// write made from the same start on both sides. Every content table is put back as it was.
func compareContent(t *testing.T, c *comparer, db *pgxpool.Pool, superTok, supportTok string) {
	ctx := context.Background()
	start := time.Now()
	stamp := start.UnixNano()
	var faqs, posts, dir, legal []byte
	_ = db.QueryRow(ctx, `SELECT COALESCE(json_agg(f), '[]') FROM content_faq f`).Scan(&faqs)
	_ = db.QueryRow(ctx, `SELECT COALESCE(json_agg(p), '[]') FROM content_post p`).Scan(&posts)
	_ = db.QueryRow(ctx, `SELECT COALESCE(json_agg(d), '[]') FROM content_directory d`).Scan(&dir)
	_ = db.QueryRow(ctx, `SELECT COALESCE(json_agg(l), '[]') FROM content_legalpage l`).Scan(&legal)
	restoreLegal := func() {
		_, _ = db.Exec(ctx, `UPDATE content_legalpage l SET title = x.title, body = x.body, is_published = x.is_published, version = x.version,
			updated_by_id = x.updated_by_id FROM json_populate_recordset(NULL::content_legalpage, $1) x WHERE x.kind = l.kind`, legal)
	}
	restoreDir := func() {
		_, _ = db.Exec(ctx, `DELETE FROM content_directory`)
		_, _ = db.Exec(ctx, `INSERT INTO content_directory SELECT * FROM json_populate_recordset(NULL::content_directory, $1)`, dir)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = db.Exec(ctx, `DELETE FROM content_faq`)
		_, _ = db.Exec(ctx, `INSERT INTO content_faq SELECT * FROM json_populate_recordset(NULL::content_faq, $1)`, faqs)
		_, _ = db.Exec(ctx, `DELETE FROM content_post`)
		_, _ = db.Exec(ctx, `INSERT INTO content_post SELECT * FROM json_populate_recordset(NULL::content_post, $1)`, posts)
		restoreDir()
		restoreLegal()
		_, _ = db.Exec(ctx, `DELETE FROM audit_auditlog WHERE created_at >= $1 AND action LIKE 'content.%'`, start)
	})
	public := func() {
		var slug string
		_ = db.QueryRow(ctx, `SELECT slug FROM content_post WHERE is_published ORDER BY id LIMIT 1`).Scan(&slug)
		for _, p := range []string{"/site/faqs", "/site/posts", "/site/posts/" + slug, "/site/posts/nope", "/site/signup", "/site/legal",
			"/site/legal/privacy", "/site/legal/terms", "/site/legal/other"} {
			c.same(p, "", nil)
		}
	}
	public()
	for _, p := range []string{"/platform/content/faqs", "/platform/content/posts", "/platform/content/directory", "/platform/content/legal",
		"/platform/content/posts/999999", "/platform/content/posts/x"} {
		c.same(p, superTok, nil)
	}
	c.same("/platform/content/faqs", supportTok, nil)

	// FAQs: made on each side, changed, deleted
	for _, b := range []any{map[string]any{}, map[string]any{"question": "Why", "answer": "x", "audience": "all", "position": -1},
		map[string]any{"question": "Why so?", "answer": "Because", "position": 10001, "is_published": "maybe"}} {
		c.sameSend("POST", "/platform/content/faqs", superTok, nil, b)
	}
	faq := map[string]any{"question": fmt.Sprintf("Compare question %d?", stamp), "answer": "An answer.", "audience": "both", "position": 7}
	ds, dv, _ := c.send(c.django, "POST", "/platform/content/faqs", superTok, nil, faq)
	gs, gv, _ := c.send(c.syld, "POST", "/platform/content/faqs", superTok, nil, faq)
	dID, _ := dv.(map[string]any)["id"].(float64)
	gID, _ := gv.(map[string]any)["id"].(float64)
	c.alike("POST /platform/content/faqs", ds, gs, dv, gv, "id", "updated_at")
	change := map[string]any{"question": "Changed question?", "answer": "Changed."} // a PUT: what isn't sent goes back to its default
	ds, dv, _ = c.send(c.django, "PUT", fmt.Sprintf("/platform/content/faqs/%d", int64(dID)), superTok, nil, change)
	gs, gv, _ = c.send(c.syld, "PUT", fmt.Sprintf("/platform/content/faqs/%d", int64(gID)), superTok, nil, change)
	c.alike("PUT /platform/content/faqs", ds, gs, dv, gv, "id", "updated_at")
	c.sameSend("PUT", "/platform/content/faqs/999999", superTok, nil, change)
	c.sameSend("PUT", "/platform/content/faqs/x", superTok, nil, change)
	ds, _, _ = c.send(c.django, "DELETE", fmt.Sprintf("/platform/content/faqs/%d", int64(dID)), superTok, nil, nil)
	gs, _, _ = c.send(c.syld, "DELETE", fmt.Sprintf("/platform/content/faqs/%d", int64(gID)), superTok, nil, nil)
	if ds != 204 || gs != 204 {
		t.Errorf("DELETE faq: django %d, go %d", ds, gs)
	}
	c.sameSend("DELETE", "/platform/content/faqs/999999", superTok, nil, nil)

	bodyField := bodyAsField
	sameBody := func(method, path string, b any) {
		ds, dv, _ := c.send(c.django, method, path, superTok, nil, b)
		gs, gv, _ := c.send(c.syld, method, path, superTok, nil, b)
		c.alike(method+" "+path, ds, gs, bodyField(dv), gv)
	}
	// guides
	words := strings.Repeat("word ", 450)
	for _, b := range []any{map[string]any{}, map[string]any{"title": "Hi", "slug": "Bad Slug", "summary": "short", "body": "tiny", "category": "misc",
		"tags": strings.Repeat("t", 201)}, map[string]any{"title": "A good title", "summary": "A long enough summary", "body": "Long enough body",
		"is_published": 3}} {
		sameBody("POST", "/platform/content/posts", b)
	}
	guide := map[string]any{"title": fmt.Sprintf("Café Wi-Fi guide ✓ %d", stamp), "summary": "How to set up the café's hotspot.",
		"body": words, "category": "howto", "tags": " hotspot, ,café ", "is_published": true}
	ds, dv, _ = c.send(c.django, "POST", "/platform/content/posts", superTok, nil, guide)
	dID, _ = dv.(map[string]any)["id"].(float64)
	_, _ = db.Exec(ctx, `DELETE FROM content_post WHERE id = $1`, int64(dID))
	gs, gv, _ = c.send(c.syld, "POST", "/platform/content/posts", superTok, nil, guide)
	gID, _ = gv.(map[string]any)["id"].(float64)
	c.alike("POST /platform/content/posts", ds, gs, dv, gv, "id", "updated_at", "published_at")
	c.sameSend("POST", "/platform/content/posts", superTok, nil, guide) // the same address twice: 409
	c.same(fmt.Sprintf("/platform/content/posts/%d", int64(gID)), superTok, nil)
	draft := map[string]any{"title": "Back to a draft", "slug": fmt.Sprintf("draft-%d", stamp), "summary": "Not ready to show yet.",
		"body": "Short body text here.", "is_published": false}
	ds, dv, _ = c.send(c.django, "PUT", fmt.Sprintf("/platform/content/posts/%d", int64(gID)), superTok, nil, draft)
	gs, gv, _ = c.send(c.syld, "PUT", fmt.Sprintf("/platform/content/posts/%d", int64(gID)), superTok, nil, draft)
	c.alike("PUT /platform/content/posts", ds, gs, dv, gv, "updated_at")
	c.sameSend("PUT", "/platform/content/posts/999999", superTok, nil, draft)
	sameBody("PUT", "/platform/content/posts/999999", map[string]any{})
	gs, _, _ = c.send(c.syld, "DELETE", fmt.Sprintf("/platform/content/posts/%d", int64(gID)), superTok, nil, nil)
	ds, _, _ = c.send(c.django, "DELETE", fmt.Sprintf("/platform/content/posts/%d", int64(gID)), superTok, nil, nil) // gone: still 204
	if ds != 204 || gs != 204 {
		t.Errorf("DELETE post: django %d, go %d", ds, gs)
	}

	// provider search, sign-up and the trial
	for _, b := range []any{map[string]any{}, map[string]any{"trial_minutes": -1}, map[string]any{"open_signup": "maybe"},
		map[string]any{"trial_minutes": 525601}, map[string]any{"trial_minutes": 7200, "open_signup": nil}, map[string]any{"trial_minutes": 60}} {
		restoreDir()
		ds, dv, _ := c.send(c.django, "PUT", "/platform/content/directory", superTok, nil, b)
		restoreDir()
		gs, gv, _ := c.send(c.syld, "PUT", "/platform/content/directory", superTok, nil, b)
		c.alike(fmt.Sprintf("PUT /platform/content/directory %v", b), ds, gs, dv, gv)
	}
	// who is listed: local Django fails telling syld to drop its map answers (a 500), so syld's alone
	for _, x := range []struct {
		body any
		want map[string]any
	}{{map[string]any{"show_unhealthy": true, "open_signup": nil}, map[string]any{"show_unhealthy": true, "open_signup": true}},
		{map[string]any{"list_without_payments": "yes", "trial_minutes": 60}, map[string]any{"list_without_payments": true, "trial_minutes": float64(60)}},
		{map[string]any{"open_signup": false}, map[string]any{"open_signup": false, "show_unhealthy": false}}} {
		restoreDir()
		gs, gv, _ := c.send(c.syld, "PUT", "/platform/content/directory", superTok, nil, x.body)
		m, _ := gv.(map[string]any)
		for k, v := range x.want {
			if gs != 200 || m[k] != v {
				t.Errorf("PUT /platform/content/directory %v: %d %v", x.body, gs, gv)
				break
			}
		}
	}
	c.same("/site/signup", "", nil)
	restoreDir()
	_, _ = db.Exec(ctx, `DELETE FROM content_directory`) // the row is made on first use
	ds, dv, _ = c.get(c.django, "/platform/content/directory", superTok, nil)
	_, _ = db.Exec(ctx, `DELETE FROM content_directory`)
	gs, gv, _ = c.get(c.syld, "/platform/content/directory", superTok, nil)
	c.alike("GET /platform/content/directory (made)", ds, gs, dv, gv)
	restoreDir()

	// legal pages
	for _, b := range []any{map[string]any{}, map[string]any{"title": "P", "body": strings.Repeat("b", 60001), "is_published": "yes"},
		map[string]any{"title": "Privacy", "body": "Text [DRAFT: fill in]", "is_published": true},
		map[string]any{"title": "Privacy notice", "body": "Our real wording.", "is_published": true},
		map[string]any{"title": "Privacy (draft)", "body": "Work in progress", "is_published": false}} {
		restoreLegal()
		ds, dv, _ := c.send(c.django, "PUT", "/platform/content/legal/privacy", superTok, nil, b)
		restoreLegal()
		gs, gv, _ := c.send(c.syld, "PUT", "/platform/content/legal/privacy", superTok, nil, b)
		c.alike(fmt.Sprintf("PUT /platform/content/legal %v", b), ds, gs, bodyField(dv), gv, "updated_at")
	}
	c.sameSend("PUT", "/platform/content/legal/nope", superTok, nil, map[string]any{"title": "Nope", "body": "", "is_published": false})
	// published twice: the second (same text) changes nothing
	restoreLegal()
	pub := map[string]any{"title": "Terms of use", "body": "The terms.", "is_published": true}
	c.send(c.django, "PUT", "/platform/content/legal/terms", superTok, nil, pub)
	ds, dv, _ = c.send(c.django, "PUT", "/platform/content/legal/terms", superTok, nil, pub)
	restoreLegal()
	c.send(c.syld, "PUT", "/platform/content/legal/terms", superTok, nil, pub)
	gs, gv, _ = c.send(c.syld, "PUT", "/platform/content/legal/terms", superTok, nil, pub)
	c.alike("PUT /platform/content/legal twice", ds, gs, dv, gv, "updated_at")

	// the public pages after the edits: Django's copies were dropped by its last save; syld's by the notice
	c.send(c.django, "PUT", "/platform/content/legal/terms", superTok, nil, pub)
	Forget("site")
	for _, p := range []string{"/site/legal", "/site/legal/terms", "/site/faqs", "/site/posts"} {
		ds, dv, _ := c.get(c.django, p, "", nil)
		gs, gv, _ := c.get(c.syld, p, "", nil)
		c.alike("GET "+p+" (after edits)", ds, gs, dv, gv, "updated_at")
	}
}

// SMS: the ISP's settings, test, wording, sent log, usage and broadcasts; Platform → SMS provider templates,
// curl import, verification and the fee. Sends only through the development "test phone" provider.
func compareSMS(t *testing.T, c *comparer, db *pgxpool.Pool, isp, ownerTok, superTok, supportTok string) {
	ctx := context.Background()
	start := time.Now()
	stamp := start.UnixNano()
	var providers, config, templates, pricing, addons []byte
	_ = db.QueryRow(ctx, `SELECT COALESCE(json_agg(p), '[]') FROM sms_provider p`).Scan(&providers)
	_ = db.QueryRow(ctx, `SELECT COALESCE(json_agg(s), '[]') FROM sms_ispsms s WHERE isp_id = $1`, isp).Scan(&config)
	_ = db.QueryRow(ctx, `SELECT COALESCE(json_agg(x), '[]') FROM sms_template x WHERE isp_id = $1`, isp).Scan(&templates)
	_ = db.QueryRow(ctx, `SELECT COALESCE(json_agg(x), '[]') FROM sms_pricing x`).Scan(&pricing)
	_ = db.QueryRow(ctx, `SELECT COALESCE(addons, '{}') FROM tenancy_isp WHERE id = $1`, isp).Scan(&addons)
	restoreConfig := func() {
		_, _ = db.Exec(ctx, `DELETE FROM sms_ispsms WHERE isp_id = $1`, isp)
		_, _ = db.Exec(ctx, `INSERT INTO sms_ispsms SELECT * FROM json_populate_recordset(NULL::sms_ispsms, $1)`, config)
	}
	restoreProviders := func() {
		_, _ = db.Exec(ctx, `UPDATE sms_provider p SET name = x.name, url = x.url, params = x.params, headers = x.headers, status = x.status,
			version = x.version, verified_at = x.verified_at, verified_by_id = x.verified_by_id, last_test_at = x.last_test_at,
			last_test_ok = x.last_test_ok, last_test_message = x.last_test_message, last_test_version = x.last_test_version
			FROM json_populate_recordset(NULL::sms_provider, $1) x WHERE x.id = p.id`, providers)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = db.Exec(ctx, `DELETE FROM sms_message WHERE isp_id = $1 AND created_at >= $2`, isp, start)
		_, _ = db.Exec(ctx, `DELETE FROM sms_broadcast WHERE isp_id = $1 AND created_at >= $2`, isp, start)
		restoreConfig()
		_, _ = db.Exec(ctx, `DELETE FROM sms_template WHERE isp_id = $1`, isp)
		_, _ = db.Exec(ctx, `INSERT INTO sms_template SELECT * FROM json_populate_recordset(NULL::sms_template, $1)`, templates)
		_, _ = db.Exec(ctx, `DELETE FROM sms_provider WHERE created_at >= $1`, start)
		restoreProviders()
		_, _ = db.Exec(ctx, `DELETE FROM sms_pricing`)
		_, _ = db.Exec(ctx, `INSERT INTO sms_pricing SELECT * FROM json_populate_recordset(NULL::sms_pricing, $1)`, pricing)
		_, _ = db.Exec(ctx, `UPDATE tenancy_isp SET addons = $2 WHERE id = $1`, isp, addons)
		_, _ = db.Exec(ctx, `DELETE FROM audit_auditlog WHERE created_at >= $1 AND action LIKE 'sms.%'`, start)
	})
	var demo string
	_ = db.QueryRow(ctx, `SELECT id::text FROM sms_provider WHERE name = 'Test phone (development)'`).Scan(&demo)
	var lastMsg int64
	_ = db.QueryRow(ctx, `SELECT COALESCE(max(id), 0) FROM sms_message WHERE isp_id = $1`, isp).Scan(&lastMsg)
	for _, p := range []string{"/isp/sms/providers", "/isp/sms/config", "/isp/sms/templates", "/isp/sms/messages", "/isp/sms/messages?limit=5",
		fmt.Sprintf("/isp/sms/messages?before=%d&limit=3", lastMsg), "/isp/sms/messages?purpose=action&status=sent",
		"/isp/sms/messages?purpose=nope&status=nope", "/isp/sms/messages?page=2&limit=10", "/isp/sms/messages?limit=0",
		"/isp/sms/messages?before=x", "/isp/sms/messages?page=10001", "/isp/sms/usage", "/isp/sms/broadcasts", "/isp/sms/broadcasts?limit=2",
		"/isp/sms/broadcasts?limit=51"} {
		ds, dv, _ := c.get(c.django, p, ownerTok, nil)
		gs, gv, _ := c.get(c.syld, p, ownerTok, nil)
		c.alike("GET "+p, ds, gs, nums(dv), nums(gv))
	}
	c.same("/isp/sms/config", superTok, nil)

	// settings, each side from the same start
	each := func(path string, b any, keys ...string) {
		restoreConfig()
		ds, dv, _ := c.send(c.django, "PUT", path, ownerTok, nil, b)
		restoreConfig()
		gs, gv, _ := c.send(c.syld, "PUT", path, ownerTok, nil, b)
		c.alike(fmt.Sprintf("PUT %s %v", path, b), ds, gs, dv, gv, keys...)
	}
	for _, b := range []any{map[string]any{"provider_id": "bad", "secrets": map[string]any{"a": 1}, "sender_id": strings.Repeat("s", 41)},
		map[string]any{"provider_id": "00000000-0000-0000-0000-000000000000"}, map[string]any{"alert_phone": "123"},
		map[string]any{"provider_id": demo, "secrets": map[string]any{"api_key": strings.Repeat("k", 501)}},
		map[string]any{"provider_id": demo, "secrets": map[string]any{"api_key": " abc ", "junk": "x", "blank": " "}, "sender_id": " SYLTECH ",
			"alert_phone": "0712 345 678", "system_alerts": false},
		map[string]any{"enabled": false}} {
		each("/isp/sms/config", b)
	}
	// a test: not ready, then through the test phone (the provider's message ids differ: SIM-<id>)
	restoreConfig()
	_, _ = db.Exec(ctx, `DELETE FROM sms_ispsms WHERE isp_id = $1`, isp)
	c.sameSend("POST", "/isp/sms/config/test", ownerTok, nil, map[string]any{"to": "0712345678"})
	c.sameSend("POST", "/isp/sms/config/test", ownerTok, nil, map[string]any{})
	setUp := map[string]any{"provider_id": demo, "secrets": map[string]any{"api_key": "abc"}, "sender_id": "SYLTECH"}
	for _, base := range []string{c.django, c.syld} {
		c.send(base, "PUT", "/isp/sms/config", ownerTok, nil, setUp)
	}
	ds, dv, _ := c.send(c.django, "POST", "/isp/sms/config/test", ownerTok, nil, map[string]any{"to": "0712345678", "message": "Hello"})
	gs, gv, _ := c.send(c.syld, "POST", "/isp/sms/config/test", ownerTok, nil, map[string]any{"to": "0712345678", "message": "Hello"})
	c.alike("POST /isp/sms/config/test", ds, gs, dv, gv, "message")
	c.sameSend("POST", "/isp/sms/config/test", ownerTok, nil, map[string]any{"to": "12"})
	ds, dv, _ = c.get(c.django, "/isp/sms/config", ownerTok, nil)
	gs, gv, _ = c.get(c.syld, "/isp/sms/config", ownerTok, nil)
	c.alike("GET /isp/sms/config (set up)", ds, gs, dv, gv)

	// wording
	sameBody := func(method, path string, b any) {
		ds, dv, _ := c.send(c.django, method, path, ownerTok, nil, b)
		gs, gv, _ := c.send(c.syld, method, path, ownerTok, nil, b)
		c.alike(fmt.Sprintf("%s %s %v", method, path, b), ds, gs, bodyAsField(dv), gv)
	}
	for _, b := range []any{map[string]any{}, map[string]any{"body": "Hi {{name}} {{bogus}}"}, map[string]any{"body": "   "},
		map[string]any{"body": strings.Repeat("x", 641)}, map[string]any{"body": "Thanks {{name}}, KES {{amount}} received.", "enabled": false}} {
		sameBody("PUT", "/isp/sms/templates/action/payment_received", b)
	}
	c.sameSend("PUT", "/isp/sms/templates/action/nope", ownerTok, nil, map[string]any{"body": "Hello"})
	c.same("/isp/sms/templates", ownerTok, nil)
	for _, b := range []any{map[string]any{}, map[string]any{"name": "x", "body": "Hi"}, map[string]any{"name": "Promo", "body": "{{nope}}"}} {
		sameBody("POST", "/isp/sms/templates/custom", b)
	}
	custom := map[string]any{"name": " Weekend promo ", "body": "Hi {{name}}, double speed this weekend! {{isp}}"}
	ds, dv, _ = c.send(c.django, "POST", "/isp/sms/templates/custom", ownerTok, nil, custom)
	gs, gv, _ = c.send(c.syld, "POST", "/isp/sms/templates/custom", ownerTok, nil, custom)
	dID, _ := dv.(map[string]any)["id"].(float64)
	gID, _ := gv.(map[string]any)["id"].(float64)
	c.alike("POST /isp/sms/templates/custom", ds, gs, dv, gv, "id")
	edit := map[string]any{"name": "Promo", "body": "Changed {{package}}"}
	ds, dv, _ = c.send(c.django, "PUT", fmt.Sprintf("/isp/sms/templates/custom/%d", int64(dID)), ownerTok, nil, edit)
	gs, gv, _ = c.send(c.syld, "PUT", fmt.Sprintf("/isp/sms/templates/custom/%d", int64(gID)), ownerTok, nil, edit)
	c.alike("PUT /isp/sms/templates/custom", ds, gs, dv, gv, "id")
	ds, _, _ = c.send(c.django, "PUT", "/isp/sms/templates/custom/999999", ownerTok, nil, edit)
	gs, _, _ = c.send(c.syld, "PUT", "/isp/sms/templates/custom/999999", ownerTok, nil, edit)
	if ds != gs {
		t.Errorf("PUT a missing custom message: django %d, go %d", ds, gs)
	}
	c.same("/isp/sms/templates", ownerTok, nil)
	c.sameSend("DELETE", fmt.Sprintf("/isp/sms/templates/custom/%d", int64(gID)), ownerTok, nil, nil)
	c.sameSend("DELETE", fmt.Sprintf("/isp/sms/templates/custom/%d", int64(dID)), ownerTok, nil, nil)

	// broadcasts
	for _, b := range []any{map[string]any{}, map[string]any{"audience": "all"}, map[string]any{"audience": map[string]any{"kind": "dsl", "router_id": "x"}},
		map[string]any{"audience": map[string]any{}, "body": "Hi {{name}}, {{package}} ends {{expires}}. Login {{login}}. {{isp}} {{isp_phone}}"},
		map[string]any{"audience": map[string]any{"kind": "pppoe", "state": "all"}, "body": "Hello"},
		map[string]any{"audience": map[string]any{"kind": "hotspot", "state": "expired"}, "body": "Come back"},
		map[string]any{"audience": map[string]any{"state": "expiring", "package_id": "00000000-0000-0000-0000-000000000000"}, "body": "x"}} {
		c.sameSend("POST", "/isp/sms/broadcasts/preview", ownerTok, nil, b)
	}
	send := map[string]any{"audience": map[string]any{"kind": "all", "state": "all"}, "body": "Hi {{name}}, a note from {{isp}}.", "label": "everyone"}
	_, _ = db.Exec(ctx, `UPDATE tenancy_isp SET addons = COALESCE(addons, '{}') || '{"sms": false}' WHERE id = $1`, isp)
	c.sameSend("POST", "/isp/sms/broadcasts", ownerTok, nil, send)
	_, _ = db.Exec(ctx, `UPDATE tenancy_isp SET addons = COALESCE(addons, '{}') || '{"sms": true}' WHERE id = $1`, isp)
	for _, b := range []any{map[string]any{"audience": map[string]any{}}, map[string]any{"audience": map[string]any{}, "body": "{{nope}}"},
		map[string]any{"audience": map[string]any{"package_id": "00000000-0000-0000-0000-000000000000"}, "body": "Hello"}} {
		sameBody("POST", "/isp/sms/broadcasts", b)
	}
	ds, dv, _ = c.send(c.django, "POST", "/isp/sms/broadcasts", ownerTok, nil, send)
	gs, gv, _ = c.send(c.syld, "POST", "/isp/sms/broadcasts", ownerTok, nil, send)
	c.alike("POST /isp/sms/broadcasts", ds, gs, dv, gv, "id", "created_at")
	ds, dv, _ = c.get(c.django, "/isp/sms/broadcasts?limit=1", ownerTok, nil)
	gs, gv, _ = c.get(c.syld, "/isp/sms/broadcasts?limit=1", ownerTok, nil)
	c.alike("GET /isp/sms/broadcasts (sent)", ds, gs, dv, gv)
	var saved []string
	rows, _ := db.Query(ctx, `SELECT audience::text || audience_label || total::text || COALESCE(created_by_id::text, '') FROM sms_broadcast
		WHERE isp_id = $1 AND created_at >= $2 ORDER BY id`, isp, start)
	saved, _ = pgx.CollectRows(rows, pgx.RowTo[string])
	if len(saved) != 2 || saved[0] != saved[1] {
		t.Errorf("broadcasts saved: %v", saved)
	}
	_, _ = db.Exec(ctx, `DELETE FROM sms_broadcast WHERE isp_id = $1 AND created_at >= $2`, isp, start) // nothing is sent from here

	// Platform: provider templates
	for _, p := range []string{"/platform/sms/providers", "/platform/sms/providers/" + demo, "/platform/sms/providers/bad", "/platform/sms/pricing"} {
		c.same(p, superTok, nil)
	}
	c.same("/platform/sms/providers", supportTok, nil)
	ds, _, _ = c.get(c.django, "/platform/sms/providers/00000000-0000-0000-0000-000000000000", superTok, nil)
	gs, _, _ = c.get(c.syld, "/platform/sms/providers/00000000-0000-0000-0000-000000000000", superTok, nil)
	if ds != gs {
		t.Errorf("a missing provider: django %d, go %d", ds, gs)
	}
	good := func(name string) map[string]any {
		return map[string]any{"name": name, "website": "https://sms.example.com", "url": "https://api.example.com/v1/send",
			"headers": map[string]any{"apiKey": "{{secret.api_key}}"}, "params": map[string]any{"to": "{{to}}", "message": "{{message}}",
				"from": "{{sender}}", "flash": false, "nested": map[string]any{"x": "Hi {{sender}}"}},
			"secret_fields": []any{map[string]any{"key": " api_key ", "label": " API key ", "secret": true}}, "phone_format": "+254",
			"success_path": "data.0.status", "success_values": []any{"Success", "200"}, "message_id_path": "data.0.id", "notes": " Notes "}
	}
	with := func(k string, v any) map[string]any { b := good("Cmp bad"); b[k] = v; return b }
	for _, b := range []any{map[string]any{}, map[string]any{"name": "x", "url": strings.Repeat("u", 301), "method": "PUT", "body_format": "xml",
		"headers": map[string]any{"a": 1}, "params": []any{}, "secret_fields": []any{1, 2, 3, 4, 5, 6, 7, 8, 9}, "phone_format": "7",
		"success_values": []any{1}}, good(" africa's talking "), with("url", "http://api.example.com"), with("url", "https://api.example.com/{{to}}"),
		with("url", "https://localhost/send"), with("url", "https://10.0.0.1/send"), with("method", "GET"),
		with("secret_fields", []any{map[string]any{"key": "Bad Key", "label": "x"}}),
		with("secret_fields", []any{map[string]any{"key": "a", "label": "A"}, map[string]any{"key": "a", "label": "B"}}),
		with("headers", map[string]any{"bad header": "x"}), with("params", map[string]any{}),
		with("params", map[string]any{"to": "{{to}}", "message": "{{message}}", "x": "{{secret.nope}}"}),
		with("params", map[string]any{"to": "{{to}}"}), with("success_values", []any{})} {
		c.sameSend("POST", "/platform/sms/providers", superTok, nil, b)
	}
	name := fmt.Sprintf("Cmp SMS %d", stamp)
	ds, dv, _ = c.send(c.django, "POST", "/platform/sms/providers", superTok, nil, good(name))
	dp, _ := dv.(map[string]any)["id"].(string)
	_, _ = db.Exec(ctx, `DELETE FROM audit_auditlog WHERE target_id = $1`, dp)
	_, _ = db.Exec(ctx, `DELETE FROM sms_provider WHERE id = $1`, dp)
	gs, gv, _ = c.send(c.syld, "POST", "/platform/sms/providers", superTok, nil, good(name))
	gp, _ := gv.(map[string]any)["id"].(string)
	c.alike("POST /platform/sms/providers", ds, gs, dv, gv, "id", "version") // Django's first save counted as a change: version 2
	var row []byte
	_ = db.QueryRow(ctx, `SELECT row_to_json(p) FROM sms_provider p WHERE id = $1`, gp).Scan(&row)
	reset := func() {
		_, _ = db.Exec(ctx, `UPDATE sms_provider p SET name = x.name, url = x.url, params = x.params, status = x.status, version = x.version,
			verified_at = x.verified_at, verified_by_id = x.verified_by_id, last_test_at = x.last_test_at, last_test_ok = x.last_test_ok,
			last_test_message = x.last_test_message, last_test_version = x.last_test_version
			FROM json_populate_record(NULL::sms_provider, $1) x WHERE p.id = x.id`, row)
	}
	both := func(method, path string, b any, keys ...string) {
		reset()
		ds, dv, _ := c.send(c.django, method, path, superTok, nil, b)
		reset()
		gs, gv, _ := c.send(c.syld, method, path, superTok, nil, b)
		c.alike(fmt.Sprintf("%s %s %v", method, path, b), ds, gs, dv, gv, keys...)
	}
	changed := good(name)
	changed["url"] = "https://api.example.com/v2/send"
	notes := good(name)
	notes["notes"] = "Only the notes changed"
	both("PUT", "/platform/sms/providers/"+gp, changed, "last_test_at", "verified_at")
	both("PUT", "/platform/sms/providers/"+gp, notes)
	both("PUT", "/platform/sms/providers/"+gp, with("url", "http://x"))
	both("POST", "/platform/sms/providers/"+gp+"/status", map[string]any{"status": "verified"})
	both("POST", "/platform/sms/providers/"+gp+"/status", map[string]any{"status": "gone"})
	both("POST", "/platform/sms/providers/"+gp+"/status", map[string]any{"status": "disabled"})
	// verified after a good test of this version; then a change sends it back to draft
	_, _ = db.Exec(ctx, `UPDATE sms_provider SET last_test_ok = true, last_test_version = version WHERE id = $1`, gp)
	_ = db.QueryRow(ctx, `SELECT row_to_json(p) FROM sms_provider p WHERE id = $1`, gp).Scan(&row)
	both("POST", "/platform/sms/providers/"+gp+"/status", map[string]any{"status": "verified"}, "verified_at")
	_, _ = db.Exec(ctx, `UPDATE sms_provider SET status = 'verified', verified_at = now() WHERE id = $1`, gp)
	_ = db.QueryRow(ctx, `SELECT row_to_json(p) FROM sms_provider p WHERE id = $1`, gp).Scan(&row)
	both("PUT", "/platform/sms/providers/"+gp, changed)
	reset()
	for _, b := range []any{map[string]any{}, map[string]any{"to": "12"}, map[string]any{"to": "0712345678", "secrets": map[string]any{"k": 2}}} {
		c.sameSend("POST", "/platform/sms/providers/"+gp+"/test", superTok, nil, b)
	}
	ds, _, _ = c.send(c.django, "POST", "/platform/sms/providers/00000000-0000-0000-0000-000000000000/test", superTok, nil, map[string]any{"to": "0712345678"})
	gs, _, _ = c.send(c.syld, "POST", "/platform/sms/providers/00000000-0000-0000-0000-000000000000/test", superTok, nil, map[string]any{"to": "0712345678"})
	if ds != gs {
		t.Errorf("testing a missing provider: django %d, go %d", ds, gs)
	}
	restoreProviders()
	ds, dv, _ = c.send(c.django, "POST", "/platform/sms/providers/"+demo+"/test", superTok, nil, map[string]any{"to": "0712345678"})
	restoreProviders()
	gs, gv, _ = c.send(c.syld, "POST", "/platform/sms/providers/"+demo+"/test", superTok, nil, map[string]any{"to": "0712345678"})
	c.alike("POST /platform/sms/providers/<test phone>/test", ds, gs, dv, gv)
	restoreProviders()
	c.sameSend("DELETE", "/platform/sms/providers/"+demo, superTok, nil, nil) // in use by the ISP set up above
	c.sameSend("DELETE", "/platform/sms/providers/bad", superTok, nil, nil)
	gs, gv, _ = c.send(c.syld, "DELETE", "/platform/sms/providers/"+gp, superTok, nil, nil)
	if gs != 200 {
		t.Errorf("DELETE provider: %d %v", gs, gv)
	}

	// curl import
	for _, cmd := range []string{"", "wget x", "curl 'unclosed", "curl -X POST https://api.example.com/send?user=me&key= -H 'apiKey: abc' -H 'Content-Type: application/json' -d '{\"to\": \"254700000000\", \"message\": \"Hi\"}'",
		"curl --get https://api.example.com/sms -d to=254700000000 -d message=Hi%20there -u me:pw",
		"curl -d 'a=1&b=' -H \"Accept: */*\" --url https://api.example.com/x",
		"curl https://api.example.com/q?x=1#frag",
		"curl -X post https://a.example.com \\\n  --json '{\"a\": [1, 2]}'", "curl -H 'X: 1' -d '{bad' https://a.example.com",
		"curl -o out.txt"} {
		c.sameSend("POST", "/platform/sms/parse-curl", superTok, nil, map[string]any{"command": cmd})
	}
	c.sameSend("POST", "/platform/sms/parse-curl", superTok, nil, map[string]any{})

	// the fee per unit
	for _, b := range []any{map[string]any{}, map[string]any{"fee_per_unit": -1}, map[string]any{"fee_per_unit": "100.01"}, map[string]any{"fee_per_unit": "0.555"}} {
		c.sameSend("PUT", "/platform/sms/pricing", superTok, nil, b)
	}
	for _, b := range []any{map[string]any{"fee_per_unit": "1.5"}, map[string]any{"fee_per_unit": 2}} {
		ds, dv, _ := c.send(c.django, "PUT", "/platform/sms/pricing", superTok, nil, b)
		gs, gv, _ := c.send(c.syld, "PUT", "/platform/sms/pricing", superTok, nil, b)
		c.alike(fmt.Sprintf("PUT /platform/sms/pricing %v", b), ds, gs, nums(dv), nums(gv))
	}
	c.same("/platform/sms/pricing", superTok, nil)
	ds, dv, _ = c.get(c.django, "/isp/sms/usage", ownerTok, nil)
	gs, gv, _ = c.get(c.syld, "/isp/sms/usage", ownerTok, nil)
	c.alike("GET /isp/sms/usage (priced)", ds, gs, nums(dv), nums(gv))
}

// Payment settings (the ISP's and Syltech's own): gateway choice, M-Pesa and Kopo Kopo settings, test prompts,
// the payments list, till/paybill payments switched on and tested (the demo ISP registers nothing; the test
// payment is the pretend one), and a paybill payment given to a customer. Nothing contacts a provider.
func comparePaySettings(t *testing.T, c *comparer, db *pgxpool.Pool, isp, ownerTok, superTok, supportTok string) {
	ctx := context.Background()
	start := time.Now()
	tables := []string{"payments_mpesaconfig", "payments_kopokopoconfig", "payments_paymentprofile"}
	saved := map[string][]byte{}
	for _, tb := range tables {
		var b []byte
		_ = db.QueryRow(ctx, `SELECT COALESCE(json_agg(row_to_json(x)), '[]') FROM `+tb+` x WHERE isp_id = $1 OR isp_id IS NULL`, isp).Scan(&b)
		saved[tb] = b
	}
	var sub string
	var credit string
	_ = db.QueryRow(ctx, `SELECT s.id::text, s.credit::text FROM subscribers_subscriber s LEFT JOIN packages_package p ON p.id = s.package_id
		WHERE s.isp_id = $1 AND (p.id IS NULL OR p.price > s.credit + 75.50) ORDER BY s.created_at LIMIT 1`, isp).Scan(&sub, &credit)
	restore := func() {
		_, _ = db.Exec(ctx, `DELETE FROM payments_mpesatransaction WHERE created_at >= $2 AND (isp_id = $1 OR isp_id IS NULL)`, isp, start)
		for _, tb := range tables {
			var cols string
			_ = db.QueryRow(ctx, `SELECT string_agg(quote_ident(column_name), ', ') FROM information_schema.columns
				WHERE table_name = $1 AND column_name <> 'id'`, tb).Scan(&cols)
			if _, err := db.Exec(ctx, `UPDATE `+tb+` t SET (`+cols+`) = (SELECT `+cols+` FROM json_populate_record(NULL::`+tb+`, x.r))
				FROM (SELECT r FROM json_array_elements($1::json) r) x WHERE t.id::text = x.r->>'id'`, saved[tb]); err != nil {
				t.Errorf("restore %s: %v", tb, err)
			}
			if _, err := db.Exec(ctx, `DELETE FROM `+tb+` WHERE (isp_id = $1 OR isp_id IS NULL)
				AND id::text NOT IN (SELECT r->>'id' FROM json_array_elements($2::json) r)`, isp, saved[tb]); err != nil {
				t.Errorf("restore %s: %v", tb, err)
			}
		}
		if sub != "" {
			_, _ = db.Exec(ctx, `UPDATE subscribers_subscriber SET credit = $2::numeric WHERE id = $1`, sub, credit)
		}
	}
	t.Cleanup(func() {
		restore()
		_, _ = db.Exec(context.Background(), `DELETE FROM audit_auditlog WHERE created_at >= $1 AND (action LIKE 'payments.%'
			OR action LIKE 'mpesa.%' OR action LIKE 'kopokopo.%')`, start)
		_, _ = db.Exec(context.Background(), `DELETE FROM sms_message WHERE isp_id = $1 AND created_at >= $2`, isp, start)
	})
	lastAudit := func() any {
		var a []byte
		_ = db.QueryRow(ctx, `SELECT json_build_object('action', action, 'target_type', target_type, 'label', target_label, 'payload', payload)
			FROM audit_auditlog WHERE created_at >= $1 ORDER BY created_at DESC, id DESC LIMIT 1`, start).Scan(&a)
		var v any
		_ = json.Unmarshal(a, &v)
		return v
	}
	each := func(tok, method, path string, b any, keys ...string) {
		restore()
		ds, dv, _ := c.send(c.django, method, path, tok, nil, b)
		da := lastAudit()
		restore()
		gs, gv, _ := c.send(c.syld, method, path, tok, nil, b)
		ga := lastAudit()
		c.alike(fmt.Sprintf("%s %s %v", method, path, b), ds, gs, dv, gv, keys...)
		if ds < 300 {
			c.alike(fmt.Sprintf("audit of %s %s %v", method, path, b), 200, 200, da, ga)
		}
	}
	var someTx string
	_ = db.QueryRow(ctx, `SELECT id::text FROM payments_mpesatransaction WHERE isp_id = $1 AND status = 'paid' ORDER BY created_at DESC LIMIT 1`, isp).Scan(&someTx)
	restore()
	for _, p := range []string{"/isp/payments", "/isp/payments/mpesa", "/isp/payments/kopokopo", "/isp/payments/transactions",
		"/isp/payments/transactions?status=paid&page_size=5", "/isp/payments/transactions?purpose=c2b",
		"/isp/payments/transactions?q=0712", "/isp/payments/transactions?q=a%25b", "/isp/payments/transactions?needs_customer=true",
		"/isp/payments/transactions?page=2&page_size=10", "/isp/payments/transactions?page=9999", "/isp/payments/transactions?page=0&page_size=101",
		"/isp/payments/transactions?status=bogus&purpose=bogus&needs_customer=maybe", "/isp/payments/transactions?q=" + strings.Repeat("q", 41),
		"/isp/payments/transactions/" + someTx, "/isp/payments/transactions/bad", "/isp/payments/safaricom-urls",
		"/platform/payments", "/platform/payments/mpesa", "/platform/payments/kopokopo", "/platform/payments/transactions",
		"/isp/payments/c2b/test", "/isp/payments/c2b/test?since=" + url.QueryEscape(start.UTC().Format(time.RFC3339Nano))} {
		tok := ownerTok
		if strings.HasPrefix(p, "/platform/") {
			tok = superTok
		}
		c.same(p, tok, nil)
	}
	c.same("/platform/payments", supportTok, nil)
	for _, p := range []string{"/isp/payments/transactions/00000000-0000-0000-0000-000000000000", "/isp/payments/c2b/test?since=yesterday"} {
		ds, _, _ := c.get(c.django, p, ownerTok, nil)
		gs, _, _ := c.get(c.syld, p, ownerTok, nil)
		if ds != gs {
			t.Errorf("GET %s: django %d, go %d", p, ds, gs)
		}
	}

	// M-Pesa settings
	keys := map[string]any{"consumer_key": "  abcdefgh  ", "consumer_secret": "secret-123", "passkey": "passkey-123"}
	with := func(base map[string]any, add map[string]any) map[string]any {
		out := map[string]any{}
		for k, v := range base {
			out[k] = v
		}
		for k, v := range add {
			out[k] = v
		}
		return out
	}
	for _, b := range []any{map[string]any{}, map[string]any{"environment": "x", "kind": "y", "shortcode": "12", "use_prompts": "maybe",
		"till_number": "abc", "account_label": "way too long label", "consumer_key": "short", "passkey": strings.Repeat("p", 301)},
		map[string]any{"shortcode": "174379", "account_label": "bad!"}, map[string]any{"kind": "till"},
		map[string]any{"shortcode": "174379", "use_prompts": false, "use_direct": false}, map[string]any{"shortcode": "174379", "consumer_key": 123},
		map[string]any{"shortcode": nil}, map[string]any{"shortcode": "174379", "account_label": "WESTSIDE", "consumer_key": "  "},
		map[string]any{"shortcode": "174379", "environment": "production"},
		with(keys, map[string]any{"shortcode": "600100", "use_direct": "yes", "c2b_shortcode": "600999"}),
		map[string]any{"kind": "till", "till_number": "123456", "use_prompts": false, "use_direct": true},
		with(keys, map[string]any{"kind": "till", "till_number": "123456", "shortcode": "7654321", "environment": "production"})} {
		each(ownerTok, "PUT", "/isp/payments/mpesa", b, "secrets_set_at")
	}
	// Kopo Kopo: a first setup (M-Pesa stays the one used)
	k2 := map[string]any{"till_number": "k123456", "client_id": "client-id-1", "client_secret": "client-secret", "api_key": "api-key-123"}
	for _, b := range []any{map[string]any{}, map[string]any{"till_number": "x1"}, map[string]any{"till_number": "k12345"}, k2,
		with(k2, map[string]any{"environment": "live"})} {
		each(ownerTok, "PUT", "/isp/payments/kopokopo", b, "secrets_set_at")
	}
	// Syltech's own: a first setup becomes the gateway used
	for _, b := range []any{map[string]any{"shortcode": "174379"}, with(keys, map[string]any{"shortcode": "174379"})} {
		each(superTok, "PUT", "/platform/payments/mpesa", b, "secrets_set_at")
	}
	each(superTok, "PUT", "/platform/payments/kopokopo", k2, "secrets_set_at")
	for _, b := range []any{map[string]any{}, map[string]any{"gateway": "x"}, map[string]any{"gateway": "kopokopo"}, map[string]any{"gateway": "mpesa"}} {
		each(ownerTok, "PUT", "/isp/payments/gateway", b)
	}
	each(superTok, "PUT", "/platform/payments/gateway", map[string]any{"gateway": "mpesa"})

	// checks that would reach a provider are only compared where they stop first
	for _, p := range []string{"/isp/payments/bogus/test-connection", "/isp/payments/kopokopo/test-connection", "/platform/payments/mpesa/test-connection"} {
		tok := ownerTok
		if strings.HasPrefix(p, "/platform/") {
			tok = superTok
		}
		each(tok, "POST", p, nil)
	}
	for _, b := range []any{map[string]any{}, map[string]any{"phone": "123"}, map[string]any{"phone": "0712345678", "amount": 0},
		map[string]any{"phone": "0712345678", "amount": 11}, map[string]any{"phone": "0712345678", "amount": "abc"},
		map[string]any{"phone": strings.Repeat("7", 21)}} {
		c.sameSend("POST", "/isp/payments/mpesa/test-payment", ownerTok, nil, b)
	}
	c.sameSend("POST", "/isp/payments/bogus/test-payment", ownerTok, nil, map[string]any{"phone": "0712345678"})
	each(ownerTok, "POST", "/isp/payments/kopokopo/test-payment", map[string]any{"phone": "0712345678"})
	each(ownerTok, "POST", "/isp/payments/mpesa/test-payment", map[string]any{"phone": "+254 712 345 678", "amount": "2"}, "id", "created_at")

	// till/paybill payments: switched on (the demo ISP registers nothing), then the pretend test payment
	each(superTok, "POST", "/platform/payments/c2b", nil)
	each(ownerTok, "POST", "/isp/payments/c2b", nil, "c2b_registered_at")
	each(ownerTok, "POST", "/isp/payments/c2b/test", nil)
	since := url.QueryEscape(time.Now().UTC().Format(time.RFC3339Nano))
	var results [2]any
	var statuses [2]int
	for i, base := range []string{c.django, c.syld} {
		restore()
		_, _ = db.Exec(ctx, `UPDATE payments_mpesaconfig SET c2b_registered_at = now(), c2b_error = 'offline', c2b_token = $2
			WHERE isp_id = $1`, isp, fmt.Sprintf("cmp-c2b-%d", start.UnixNano()))
		ss, sv, _ := c.send(base, "POST", "/isp/payments/c2b/test", ownerTok, nil, nil)
		_, results[i], _ = c.get(base, "/isp/payments/c2b/test?since="+since, ownerTok, nil)
		statuses[i] = ss
		if i == 0 {
			results[0] = []any{sv, results[0]}
		} else {
			results[1] = []any{sv, results[1]}
		}
	}
	c.alike("the till/paybill test payment", statuses[0], statuses[1], results[0], results[1], "started_at", "receipt", "at")

	// a paybill payment nobody matched, given to a customer
	if sub == "" {
		t.Log("no customer without a package: assigning skipped")
		return
	}
	payTx := func() string {
		var id string
		if err := db.QueryRow(ctx, `INSERT INTO payments_mpesatransaction (id, created_at, updated_at, gateway, isp_id, purpose, reference,
				phone, amount, charged_amount, test_mode, status, result_code, receipt, paid_at, raw_callback, callback_token, public_token,
				merchant_request_id, failure_reason, fulfil_error, meta)
			VALUES (gen_random_uuid(), now(), now(), 'mpesa', $1, 'c2b', 'NOBODY1', '254700000001', 75.50, 75.50, false, 'paid', '0', $2,
				now(), '{}', $3, $4, '', '', '', '{"account": "NOBODY1", "payer": "Jane Payer", "needs_customer": true}') RETURNING id::text`,
			isp, fmt.Sprintf("CMP%d", time.Now().UnixNano()%1e9), fmt.Sprintf("cmp-cb-%d", time.Now().UnixNano()),
			fmt.Sprintf("cmp-pt-%d", time.Now().UnixNano())).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	restore()
	shared := payTx()
	for _, p := range []string{"/isp/payments/transactions?needs_customer=true", "/isp/payments/transactions?q=nobody1",
		"/isp/payments/transactions?q=jane%20pay", "/isp/payments/transactions?purpose=c2b&status=paid"} {
		c.same(p, ownerTok, nil)
	}
	for _, b := range []any{map[string]any{}, map[string]any{"subscriber_id": "x"}} {
		c.sameSend("POST", "/isp/payments/transactions/"+shared+"/assign", ownerTok, nil, b)
	}
	c.sameSend("POST", "/isp/payments/transactions/bad/assign", ownerTok, nil, map[string]any{"subscriber_id": sub})
	ds, _, _ := c.send(c.django, "POST", "/isp/payments/transactions/00000000-0000-0000-0000-000000000000/assign", ownerTok, nil, map[string]any{"subscriber_id": sub})
	gs, _, _ := c.send(c.syld, "POST", "/isp/payments/transactions/00000000-0000-0000-0000-000000000000/assign", ownerTok, nil, map[string]any{"subscriber_id": sub})
	if ds != gs {
		t.Errorf("assigning a missing payment: django %d, go %d", ds, gs)
	}
	var out [2][]any
	for i, base := range []string{c.django, c.syld} {
		restore()
		id := payTx()
		s1, v1, _ := c.send(base, "POST", "/isp/payments/transactions/"+id+"/assign", ownerTok, nil, map[string]any{"subscriber_id": sub})
		s2, v2, _ := c.send(base, "POST", "/isp/payments/transactions/"+id+"/assign", ownerTok, nil, map[string]any{"subscriber_id": sub})
		var after []byte
		_ = db.QueryRow(ctx, `SELECT json_build_object('meta', t.meta, 'credit', s.credit::text) FROM payments_mpesatransaction t, subscribers_subscriber s
			WHERE t.id = $1 AND s.id = $2`, id, sub).Scan(&after)
		var a any
		_ = json.Unmarshal(after, &a)
		out[i] = []any{s1, v1, s2, v2, a, lastAudit()}
	}
	c.alike("assigning a paybill payment", 200, 200, out[0], out[1], "id", "created_at", "paid_at", "receipt")
}

// Exports: every table's CSV byte for byte (rows compared as a set: equal sort keys may come in either order),
// the file name and type, the audit record; Excel and PDF files are complete and hold the same rows.
func compareExports(t *testing.T, c *comparer, db *pgxpool.Pool, isp, ownerTok string) {
	ctx := context.Background()
	start := time.Now()
	var addons []byte
	_ = db.QueryRow(ctx, `SELECT COALESCE(addons, '{}') FROM tenancy_isp WHERE id = $1`, isp).Scan(&addons)
	t.Cleanup(func() {
		_, _ = db.Exec(context.Background(), `UPDATE tenancy_isp SET addons = $2 WHERE id = $1`, isp, addons)
		_, _ = db.Exec(context.Background(), `DELETE FROM audit_auditlog WHERE created_at >= $1 AND action = 'isp.export'`, start)
	})
	fetch := func(base, path string) (int, http.Header, []byte) {
		req, _ := http.NewRequest("GET", base+"/api/v1"+path, nil)
		req.Header.Set("Authorization", "Bearer "+ownerTok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header, b
	}
	lastAudit := func() string {
		var a string
		_ = db.QueryRow(ctx, `SELECT action || ' ' || payload::text FROM audit_auditlog WHERE action = 'isp.export' AND created_at >= $1
			ORDER BY created_at DESC, id DESC LIMIT 1`, start).Scan(&a)
		return a
	}
	lines := func(b []byte) (string, []string) {
		all := strings.Split(string(b), "\r\n")
		if len(all) == 0 {
			return "", nil
		}
		rest := append([]string(nil), all[1:]...)
		sort.Strings(rest)
		return all[0], rest
	}
	_, _ = db.Exec(ctx, `UPDATE tenancy_isp SET addons = COALESCE(addons, '{}') || '{"vouchers": true}' WHERE id = $1`, isp)
	paths := []string{"/exports/subscribers", "/exports/subscribers?kind=pppoe&state=active", "/exports/subscribers?state=expired&q=a",
		"/exports/payments", "/exports/payments?status=paid&q=TEST",
		"/exports/payments?needs_customer=true", "/exports/routers", "/exports/packages", "/exports/vouchers", "/exports/tickets",
		"/exports/tickets?status=unresolved", "/exports/outages?days=x", "/exports/customer-issues", "/exports/customer-issues?status=open", "/exports/online-now",
		"/exports/sms", "/exports/invoices", "/exports/team", "/exports/activity", "/exports/activity?category=payments&q=a",
		"/exports/payments?format=csv&q=" + strings.Repeat("x", 130)}
	for _, p := range paths {
		_, _ = db.Exec(ctx, `DELETE FROM audit_auditlog WHERE created_at >= $1 AND action = 'isp.export'`, start)
		ds, dh, db_ := fetch(c.django, p)
		da := lastAudit()
		_, _ = db.Exec(ctx, `DELETE FROM audit_auditlog WHERE created_at >= $1 AND action = 'isp.export'`, start) // the log shows it
		gs, gh, gb := fetch(c.syld, p)
		ga := lastAudit()
		if ds != gs || ds != 200 {
			t.Errorf("GET %s: django %d, go %d: %s", p, ds, gs, cut(string(gb), 200))
			continue
		}
		for _, h := range []string{"Content-Type", "Content-Disposition", "Cache-Control"} {
			if dh.Get(h) != gh.Get(h) {
				t.Errorf("GET %s %s: django %q, go %q", p, h, dh.Get(h), gh.Get(h))
			}
		}
		dHead, dRows := lines(db_)
		gHead, gRows := lines(gb)
		if dHead != gHead || len(dRows) != len(gRows) {
			t.Errorf("GET %s: header or row count differ: %q (%d) / %q (%d)", p, dHead, len(dRows), gHead, len(gRows))
			continue
		}
		for i := range dRows {
			if dRows[i] != gRows[i] {
				t.Errorf("GET %s: rows differ:\n  django %q\n  go     %q", p, cut(dRows[i], 300), cut(gRows[i], 300))
				break
			}
		}
		if da != ga {
			t.Errorf("GET %s audit:\n  django %s\n  go     %s", p, da, ga)
		}
	}
	for _, p := range []string{"/exports/nope", "/exports/payments?format=doc"} {
		ds, _, db_ := fetch(c.django, p)
		gs, _, gb := fetch(c.syld, p)
		var dv, gv any
		_ = json.Unmarshal(db_, &dv)
		_ = json.Unmarshal(gb, &gv)
		c.alike("GET "+p, ds, gs, dv, gv)
	}
	_, _ = db.Exec(ctx, `UPDATE tenancy_isp SET addons = COALESCE(addons, '{}') || '{"vouchers": false}' WHERE id = $1`, isp)
	c.same("/exports/vouchers", ownerTok, nil)
	_, _ = db.Exec(ctx, `UPDATE tenancy_isp SET addons = $2 WHERE id = $1`, isp, addons)

	// Excel and PDF: the same name and type; complete files holding the table
	for _, name := range []string{"payments", "team"} { // within the 30 downloads per 10 minutes
		_, _, csvRaw := fetch(c.syld, "/exports/"+name)
		_, rows := lines(csvRaw)
		want := len(rows) - 1 // the last element is the empty string after the final CRLF
		for _, f := range []string{"xlsx", "pdf"} {
			p := "/exports/" + name + "?format=" + f
			ds, dh, _ := fetch(c.django, p)
			gs, gh, gb := fetch(c.syld, p)
			if ds != gs || dh.Get("Content-Type") != gh.Get("Content-Type") || dh.Get("Content-Disposition") != gh.Get("Content-Disposition") {
				t.Errorf("GET %s: django %d %q %q, go %d %q %q", p, ds, dh.Get("Content-Type"), dh.Get("Content-Disposition"), gs,
					gh.Get("Content-Type"), gh.Get("Content-Disposition"))
			}
			if f == "pdf" {
				if !bytes.HasPrefix(gb, []byte("%PDF-")) || !bytes.HasSuffix(gb, []byte("%%EOF\n")) {
					t.Errorf("GET %s: not a PDF", p)
				}
				continue
			}
			z, err := zip.NewReader(bytes.NewReader(gb), int64(len(gb)))
			if err != nil {
				t.Errorf("GET %s: %v", p, err)
				continue
			}
			for _, zf := range z.File {
				if zf.Name == "xl/worksheets/sheet1.xml" {
					rd, _ := zf.Open()
					x, _ := io.ReadAll(rd)
					if n := strings.Count(string(x), "<row ") - 3; n != want {
						t.Errorf("GET %s: %d rows, the CSV has %d", p, n, want)
					}
				}
			}
		}
	}
}

// Health, and the development stand-ins (the phone, the hotspot, the paybill, the SMS and mail inboxes).
func compareDev(t *testing.T, c *comparer, db *pgxpool.Pool, isp string) {
	ctx := context.Background()
	start := time.Now()
	var slug, mpesaCfg, credit string
	_ = db.QueryRow(ctx, `SELECT slug FROM tenancy_isp WHERE id = $1`, isp).Scan(&slug)
	_ = db.QueryRow(ctx, `SELECT row_to_json(c)::text FROM payments_mpesaconfig c WHERE isp_id = $1`, isp).Scan(&mpesaCfg)
	var sub, login string
	_ = db.QueryRow(ctx, `SELECT id::text, username, credit::text FROM subscribers_subscriber WHERE isp_id = $1 AND kind = 'hotspot'
		AND username <> '' ORDER BY created_at LIMIT 1`, isp).Scan(&sub, &login, &credit)
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = db.Exec(ctx, `DELETE FROM payments_mpesatransaction WHERE isp_id = $1 AND created_at >= $2`, isp, start)
		_, _ = db.Exec(ctx, `UPDATE payments_mpesaconfig c SET c2b_token = x.c2b_token, c2b_registered_at = x.c2b_registered_at
			FROM json_populate_record(NULL::payments_mpesaconfig, $2::json) x WHERE c.isp_id = $1`, isp, mpesaCfg)
		_, _ = db.Exec(ctx, `DELETE FROM sms_message WHERE isp_id = $1 AND created_at >= $2`, isp, start)
	})
	for _, p := range []string{"/health", "/dev/providers", "/dev/phone", "/dev/sms", "/dev/mail", "/dev/hotspot/" + slug,
		"/dev/hotspot/" + slug + "?username=" + url.QueryEscape(login) + "&password=" + url.QueryEscape(login),
		"/dev/hotspot/" + slug + "?username=" + url.QueryEscape(login) + "&password=wrong", "/dev/hotspot/" + slug + "?username=AA:BB:CC:DD:EE:FF"} {
		c.same(p, "", nil)
	}
	ds, _, _ := c.get(c.django, "/dev/hotspot/no-such-isp", "", nil)
	gs, _, _ := c.get(c.syld, "/dev/hotspot/no-such-isp", "", nil)
	if ds != gs {
		t.Errorf("a missing provider: django %d, go %d", ds, gs)
	}
	// a prompt answered on the phone, each side from the same start
	prompt := func() string {
		var id string
		if err := db.QueryRow(ctx, `INSERT INTO payments_mpesatransaction (id, created_at, updated_at, gateway, isp_id, purpose, reference,
				phone, amount, charged_amount, test_mode, status, result_code, callback_token, public_token, merchant_request_id,
				failure_reason, fulfil_error, meta, checkout_request_id)
			VALUES (gen_random_uuid(), now(), now(), 'mpesa', $1, 'test', 'TEST', '254700000002', 5, 1, true, 'prompted', '', $2, $3, '',
				'', '', '{}', $4) RETURNING id::text`, isp, fmt.Sprintf("cmp-cb-%d", time.Now().UnixNano()),
			fmt.Sprintf("cmp-pt-%d", time.Now().UnixNano()), fmt.Sprintf("SIM-cmp-%d", time.Now().UnixNano())).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	for _, answer := range []string{"pay", "cancel", "bogus"} {
		d := prompt()
		ds, dv, _ := c.send(c.django, "POST", "/dev/phone/"+d, "", nil, map[string]any{"answer": answer})
		g := prompt()
		gs, gv, _ := c.send(c.syld, "POST", "/dev/phone/"+g, "", nil, map[string]any{"answer": answer})
		if ds == 400 {
			if gs != 400 {
				t.Errorf("answer %s: django %d, go %d", answer, ds, gs)
			}
			continue
		}
		c.alike("answer "+answer, ds, gs, dv, gv, "id", "created_at")
	}
	c.same("/dev/phone", "", nil)
	// a paybill payment from the phone (the receipts differ)
	for _, b := range []map[string]any{{"slug": slug, "account": "NOBODY9", "amount": 10}, {"slug": slug, "account": login, "amount": 1},
		{"slug": "not-demo", "account": "x", "amount": 10}, {"slug": slug, "account": "x", "amount": 0}} {
		ds, dv, _ := c.send(c.django, "POST", "/dev/paybill", "", nil, b)
		if sub != "" {
			_, _ = db.Exec(ctx, `UPDATE subscribers_subscriber SET credit = $2::numeric WHERE id = $1`, sub, credit)
		}
		gs, gv, _ := c.send(c.syld, "POST", "/dev/paybill", "", nil, b)
		if sub != "" {
			_, _ = db.Exec(ctx, `UPDATE subscribers_subscriber SET credit = $2::numeric WHERE id = $1`, sub, credit)
		}
		if ds == 400 {
			if gs != 400 {
				t.Errorf("paybill %v: django %d, go %d", b, ds, gs)
			}
			continue
		}
		c.alike(fmt.Sprintf("paybill %v", b), ds, gs, dv, gv, "receipt")
	}
}

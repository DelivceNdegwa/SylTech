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
	comparePackages(t, c, db, isp, ownerTok)
	var tech string
	_ = db.QueryRow(ctx, insert, fmt.Sprintf("cmp-tech-%d@example.test", stamp), "Compare Tech", true, "tech").Scan(&tech)
	t.Cleanup(func() { _, _ = db.Exec(context.Background(), `DELETE FROM accounts_user WHERE id = $1`, tech) })
	compareSupport(t, c, db, isp, owner, ownerTok, superTok, supportTok, tok(tech, scopePlatform))
	compareVouchers(t, c, db, isp, ownerTok)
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

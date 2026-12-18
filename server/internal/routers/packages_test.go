package routers

// apps/packages/tests.py (router sync) and apps/subscribers/tests.py (on the router).

import (
	"context"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"syltech/internal/fernet"
	"syltech/internal/keyring"
	ros "syltech/internal/routeros"
	"syltech/internal/routeros/routerostest"
)

func ip(v int) *int { return &v }

func TestRateLimitStrings(t *testing.T) {
	for want, p := range map[string]pkg{
		"2M/5M":                      {down: 5000, up: 2000},
		"256k/512k":                  {down: 512, up: 256},
		"2M/4M 4M/8M 1500k/3M 10/10": {down: 4000, up: 2000, burstDown: ip(8000), burstUp: ip(4000), burstSeconds: ip(10)},
	} {
		if got := p.rateLimit(); got != want {
			t.Errorf("%+v: %q, want %q", p, got, want)
		}
	}
}

func profileRouter() *routerostest.Router {
	return &routerostest.Router{User: "syltech", Password: "router-pw", Menus: map[string][]ros.Row{
		"/ip/hotspot/user/profile/print": {{".id": "*1", "name": "default"}, {".id": "*2", "name": "Taken"}},
		"/ppp/profile/print":             {{".id": "*1", "name": "default"}},
	}}
}

func names(rows []ros.Row) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r["name"])
	}
	return out
}

func find(rows []ros.Row, name string) ros.Row {
	for _, r := range rows {
		if r["name"] == name {
			return r
		}
	}
	return nil
}

func TestSyncReconcilesProfiles(t *testing.T) {
	f := profileRouter()
	c := dial(t, f)
	hs := pkg{id: "h1", kind: "hotspot", name: "1 Hour", down: 5000, up: 2000, shared: 3}
	pp := pkg{id: "p1", kind: "pppoe", name: "Home 5M", down: 5000, up: 2000, pool: "pppoe-pool"}
	managed := map[string]map[string]string{}
	if problems, err := syncProfiles(c, "both", []pkg{hs, pp}, managed); err != nil || len(problems) != 0 {
		t.Fatal(problems, err)
	}
	mine := find(f.Rows("/ip/hotspot/user/profile"), "1 Hour")
	if mine["rate-limit"] != "2M/5M" || mine["shared-users"] != "3" {
		t.Fatalf("hotspot profile: %v", mine)
	}
	if home := find(f.Rows("/ppp/profile"), "Home 5M"); home["remote-address"] != "pppoe-pool" || home["only-one"] != "yes" {
		t.Fatalf("ppp profile: %v", home)
	}
	if !reflect.DeepEqual(managed, map[string]map[string]string{"hotspot": {"h1": "1 Hour"}, "pppoe": {"p1": "Home 5M"}}) {
		t.Fatalf("managed: %v", managed)
	}

	// rename + speed change updates in place; the ISP's own profiles untouched; a deleted package is removed
	hs.name, hs.down = "60 Minutes", 10000
	if problems, err := syncProfiles(c, "both", []pkg{hs}, managed); err != nil || len(problems) != 0 {
		t.Fatal(problems, err)
	}
	if !reflect.DeepEqual(managed, map[string]map[string]string{"hotspot": {"h1": "60 Minutes"}, "pppoe": {}}) {
		t.Fatalf("managed: %v", managed)
	}
	got := f.Rows("/ip/hotspot/user/profile")
	if !reflect.DeepEqual(names(got), []string{"default", "Taken", "60 Minutes"}) || got[2]["rate-limit"] != "2M/10M" {
		t.Fatalf("hotspot profiles: %v", got)
	}
	if !reflect.DeepEqual(names(f.Rows("/ppp/profile")), []string{"default"}) {
		t.Fatalf("ppp profiles: %v", f.Rows("/ppp/profile"))
	}
}

func TestClearingPoolUnsetsItOnTheRouter(t *testing.T) {
	f := profileRouter()
	c := dial(t, f)
	p := pkg{id: "p1", kind: "pppoe", name: "Home", down: 5000, up: 2000, pool: "pool1"}
	managed := map[string]map[string]string{}
	_, _ = syncProfiles(c, "both", []pkg{p}, managed)
	p.pool = ""
	if problems, err := syncProfiles(c, "both", []pkg{p}, managed); err != nil || len(problems) != 0 {
		t.Fatal(problems, err)
	}
	if _, has := find(f.Rows("/ppp/profile"), "Home")["remote-address"]; has {
		t.Fatal("remote-address must be unset")
	}
}

func TestSyncRespectsModeAndConflictsAndRestoresDeletedProfiles(t *testing.T) {
	f := profileRouter()
	c := dial(t, f)
	hourly := pkg{id: "h1", kind: "hotspot", name: "Hourly", down: 5000, up: 2000, shared: 1}
	managed := map[string]map[string]string{}
	if problems, _ := syncProfiles(c, "pppoe", []pkg{hourly}, managed); len(problems) != 0 || len(f.Rows("/ip/hotspot/user/profile")) != 2 {
		t.Fatal("a PPPoE-only router gets no hotspot profiles")
	}
	taken := pkg{id: "h2", kind: "hotspot", name: "Taken", down: 1000, up: 1000, shared: 1}
	problems, _ := syncProfiles(c, "both", []pkg{hourly, taken}, managed)
	if len(problems) != 1 || !strings.Contains(problems[0], "already has its own profile") {
		t.Fatalf("problems: %v", problems)
	}
	if r := f.Rows("/ip/hotspot/user/profile")[1]; !reflect.DeepEqual(r, ros.Row{".id": "*2", "name": "Taken"}) {
		t.Fatalf("the ISP's own profile is untouched: %v", r)
	}
	// a profile Syltech made that someone deleted in WinBox comes back
	_ = c.Remove("/ip/hotspot/user/profile", find(f.Rows("/ip/hotspot/user/profile"), "Hourly")[".id"])
	_, _ = syncProfiles(c, "both", []pkg{hourly, taken}, managed)
	if find(f.Rows("/ip/hotspot/user/profile"), "Hourly") == nil {
		t.Fatal("Hourly must come back")
	}
}

// testISP is a throwaway ISP with a 5M package of each kind, copied from the seeded data.
func testISP(t *testing.T, db *pgxpool.Pool) (isp, bw, home, hour string) {
	t.Helper()
	ctx := context.Background()
	err := db.QueryRow(ctx, `INSERT INTO tenancy_isp SELECT (jsonb_populate_record(NULL::tenancy_isp, to_jsonb(i) ||
			jsonb_build_object('id', gen_random_uuid(), 'slug', 'go-test-' || substr(md5(random()::text), 1, 10), 'name', 'Go test ISP'))).*
		FROM (SELECT * FROM tenancy_isp LIMIT 1) i RETURNING id::text`).Scan(&isp)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, q := range []string{`DELETE FROM subscribers_subscriber WHERE isp_id = $1`,
			`DELETE FROM packages_package_routers WHERE package_id IN (SELECT id FROM packages_package WHERE isp_id = $1)`,
			`DELETE FROM packages_package WHERE isp_id = $1`, `DELETE FROM packages_bandwidth WHERE isp_id = $1`,
			`DELETE FROM security_datakey WHERE isp_id = $1`, `DELETE FROM tenancy_isp WHERE id = $1`} {
			if _, err := db.Exec(ctx, q, isp); err != nil {
				t.Error(q, err)
			}
		}
	})
	err = db.QueryRow(ctx, `INSERT INTO packages_bandwidth SELECT (jsonb_populate_record(NULL::packages_bandwidth, to_jsonb(b) ||
			jsonb_build_object('id', gen_random_uuid(), 'isp_id', $1::uuid, 'name', '5M', 'download_kbps', 5000, 'upload_kbps', 2000,
				'burst_download_kbps', NULL, 'burst_upload_kbps', NULL, 'burst_seconds', NULL))).*
		FROM (SELECT * FROM packages_bandwidth LIMIT 1) b RETURNING id::text`, isp).Scan(&bw)
	if err != nil {
		t.Fatal(err)
	}
	mk := func(kind, name string, data *int) string {
		var id string
		err := db.QueryRow(ctx, `INSERT INTO packages_package SELECT (jsonb_populate_record(NULL::packages_package, to_jsonb(p) ||
				jsonb_build_object('id', gen_random_uuid(), 'isp_id', $1::uuid, 'bandwidth_id', $2::uuid, 'kind', $3::text,
					'name', $4::text, 'description', '', 'all_routers', true, 'address_pool', '', 'shared_users', 1, 'data_limit_mb', $5::int))).*
			FROM (SELECT * FROM packages_package LIMIT 1) p RETURNING id::text`, isp, bw, kind, name, data).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	return isp, bw, mk("pppoe", "Home 5M", nil), mk("hotspot", "1 Hour", ip(1024))
}

func addSubscriber(t *testing.T, db *pgxpool.Pool, isp, kind, username, mac, passwordEnc, pkgID string, expires time.Time) string {
	t.Helper()
	var id string
	err := db.QueryRow(context.Background(), `INSERT INTO subscribers_subscriber
		SELECT (jsonb_populate_record(NULL::subscribers_subscriber, to_jsonb(s) || jsonb_build_object(
			'id', gen_random_uuid(), 'isp_id', $1::uuid, 'kind', $2::text, 'username', $3::text, 'mac_address', $4::text,
			'password_enc', $5::text, 'package_id', $6::uuid, 'expires_at', $7::timestamptz, 'is_disabled', false,
			'router_id', NULL, 'notes', '', 'phone', '', 'name', $3::text))).*
		FROM (SELECT * FROM subscribers_subscriber LIMIT 1) s RETURNING id::text`,
		isp, kind, username, mac, passwordEnc, pkgID, expires).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// ispSecret encrypts the way Django's keyring does: with the ISP's data key, wrapped by the master key.
func ispSecret(t *testing.T, db *pgxpool.Pool, master fernet.Keys, isp, plain string) string {
	t.Helper()
	dk, _ := fernet.Parse("bm90LWEtcmVhbC1rZXktanVzdC1mb3ItdGVzdHMtMDE=")
	raw := "bm90LWEtcmVhbC1rZXktanVzdC1mb3ItdGVzdHMtMDE="
	wrapped, _ := master.Encrypt(raw)
	var kid int64
	if err := db.QueryRow(context.Background(), `INSERT INTO security_datakey (isp_id, status, wrapped, created_at)
		VALUES ($1, 'retired', $2, now()) RETURNING id`, isp, wrapped).Scan(&kid); err != nil {
		t.Fatal(err)
	}
	tok, _ := dk.Encrypt(plain)
	return "k1:" + strconv.FormatInt(kid, 10) + ":" + tok
}

func TestRouterSyncAddsDisablesKicksAndRemoves(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	keys := testKeys(t)
	rs := &Routers{Store: Store{DB: db}, Keys: keys, Ring: &keyring.Ring{DB: db, Master: keys}, Timeout: time.Second, Parallel: 4}
	isp, _, home, hour := testISP(t, db)
	f := profileRouter()
	f.Menus["/ppp/secret/print"] = []ros.Row{{".id": "*9", "name": "isp-own-user"}}
	f.Menus["/ppp/active/print"] = []ros.Row{{".id": "*A1", "name": "jane.w"}}
	id := directRouter(t, db, keys, f.Listen(t), Online, "both")
	if _, err := db.Exec(ctx, `UPDATE routers_router SET isp_id = $2, package_profiles = '{}', packages_synced_at = NULL WHERE id = $1`, id, isp); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	jane := addSubscriber(t, db, isp, "pppoe", "jane.w", "AA:BB:CC:00:00:01", ispSecret(t, db, keys, isp, "pw-123456"), home, now.Add(120*time.Hour))
	addSubscriber(t, db, isp, "hotspot", "K7P2QX", "", "", hour, now.Add(time.Hour))
	addSubscriber(t, db, isp, "pppoe", "isp-own-user", "", ispSecret(t, db, keys, isp, "x"), home, now.Add(120*time.Hour))

	out, err := rs.SyncPackages(ctx, id)
	if err != nil || out != "problems" {
		t.Fatalf("%s %v", out, err)
	}
	var syncErr string
	var synced *time.Time
	_ = db.QueryRow(ctx, `SELECT package_sync_error, packages_synced_at FROM routers_router WHERE id = $1`, id).Scan(&syncErr, &synced)
	if !strings.Contains(syncErr, "isn't managed by Syltech") || synced == nil {
		t.Fatalf("recorded: %q %v", syncErr, synced)
	}
	secret := find(f.Rows("/ppp/secret"), "jane.w")
	if secret["password"] != "pw-123456" || secret["profile"] != "Home 5M" || secret["disabled"] != "no" ||
		secret["caller-id"] != "AA:BB:CC:00:00:01" || secret["comment"] != "syltech:"+jane {
		t.Fatalf("secret: %v", secret)
	}
	user := find(f.Rows("/ip/hotspot/user"), "K7P2QX")
	if user["password"] != "K7P2QX" || user["mac-address"] != "" || user["limit-bytes-total"] != "1073741824" || user["profile"] != "1 Hour" {
		t.Fatalf("login code user: %v", user)
	}

	// expiry: disabled on the router and the live session is cut
	_, _ = db.Exec(ctx, `UPDATE subscribers_subscriber SET expires_at = now() - interval '1 second' WHERE id = $1`, jane)
	if _, err := rs.SyncPackages(ctx, id); err != nil {
		t.Fatal(err)
	}
	if find(f.Rows("/ppp/secret"), "jane.w")["disabled"] != "yes" || len(f.Rows("/ppp/active")) != 0 {
		t.Fatalf("expired: %v %v", find(f.Rows("/ppp/secret"), "jane.w"), f.Rows("/ppp/active"))
	}

	// deleted in Syltech: removed from the router; the ISP's own entries are untouched
	_, _ = db.Exec(ctx, `DELETE FROM subscribers_subscriber WHERE username = 'K7P2QX' AND isp_id = $1`, isp)
	if _, err := rs.SyncPackages(ctx, id); err != nil {
		t.Fatal(err)
	}
	if len(f.Rows("/ip/hotspot/user")) != 0 {
		t.Fatalf("hotspot users: %v", f.Rows("/ip/hotspot/user"))
	}
	if own := find(f.Rows("/ppp/secret"), "isp-own-user"); own == nil || own["comment"] != "" {
		t.Fatalf("the ISP's own secret: %v", own)
	}

	// the loop: in step now, so nothing to do until something changes
	_, _ = db.Exec(ctx, `UPDATE routers_router SET packages_changed_at = now() - interval '1 minute' WHERE id = $1`, id)
	before := len(f.Seen())
	if err := rs.PackageSyncs(ctx); err != nil || len(f.Seen()) != before {
		t.Fatalf("in step, nothing sent: %v", err)
	}
	_, _ = db.Exec(ctx, `UPDATE routers_router SET packages_changed_at = now() WHERE id = $1`, id)
	if err := rs.PackageSyncs(ctx); err != nil || len(f.Seen()) == before {
		t.Fatalf("a change syncs: %v", err)
	}
}

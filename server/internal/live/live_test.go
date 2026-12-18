package live

// apps/devices/tests.py: the rules, issues, device linking and the paid-but-offline sweep.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"syltech/internal/base"
)

func TestParsersAndNames(t *testing.T) {
	if Seconds("1w2d3h4m5s") != 7*86400+2*86400+3*3600+4*60+5 || Seconds("00:12:30") != 750 || Seconds("3h4m") != 11040 {
		t.Fatal("durations")
	}
	if *DBm("-63dBm@6Mbps") != -63 || *DBm("-70,-72") != -70 || DBm("") != nil {
		t.Fatal("dBm")
	}
	if up, down := RatePair("120k/2.4M"); up != 120_000 || down != 2_400_000 {
		t.Fatal("rates", up, down)
	}
	if DeviceName("TECNO-SPARK-10") != "TECNO SPARK 10" || Maker("TECNO-SPARK-10") != "Tecno" || PrivateMAC("00:1A:CC:00:00:01") {
		t.Fatal("names")
	}
	if !PrivateMAC("DA:11:22:33:44:55") || normalizeMAC("aa-bb-cc-dd-ee-ff") != "AA:BB:CC:DD:EE:FF" || normalizeMAC("nope") != "" {
		t.Fatal("MACs")
	}
}

type net struct {
	db         *pgxpool.Pool
	c          *Collector
	isp, jane  string
	router     routerRow
	pkg, bwID  string
	cleanupIDs []string
}

func setup(t *testing.T) *net {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	n := &net{db: db, c: &Collector{DB: db}}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.QueryRow(ctx, `INSERT INTO tenancy_isp SELECT (jsonb_populate_record(NULL::tenancy_isp, to_jsonb(i) ||
			jsonb_build_object('id', gen_random_uuid(), 'slug', 'go-live-' || substr(md5(random()::text), 1, 10)))).*
		FROM (SELECT * FROM tenancy_isp LIMIT 1) i RETURNING id::text`).Scan(&n.isp))
	t.Cleanup(func() {
		for _, q := range []string{`DELETE FROM devices_customerissue WHERE isp_id = $1`, `DELETE FROM audit_auditlog WHERE isp_id = $1`,
			`DELETE FROM subscribers_subscription WHERE isp_id = $1`, `DELETE FROM subscribers_subscriber WHERE isp_id = $1`,
			`DELETE FROM packages_package WHERE isp_id = $1`, `DELETE FROM packages_bandwidth WHERE isp_id = $1`,
			`DELETE FROM routers_router WHERE isp_id = $1`, `DELETE FROM tenancy_isp WHERE id = $1`} {
			if _, err := db.Exec(ctx, q, n.isp); err != nil {
				t.Error(q, err)
			}
		}
		db.Close()
	})
	n.router = n.addRouter(t, "Tower", "both")
	must(db.QueryRow(ctx, `INSERT INTO packages_bandwidth SELECT (jsonb_populate_record(NULL::packages_bandwidth, to_jsonb(b) ||
			jsonb_build_object('id', gen_random_uuid(), 'isp_id', $1::uuid, 'name', '5M', 'download_kbps', 5000, 'upload_kbps', 2000))).*
		FROM (SELECT * FROM packages_bandwidth LIMIT 1) b RETURNING id::text`, n.isp).Scan(&n.bwID))
	must(db.QueryRow(ctx, `INSERT INTO packages_package SELECT (jsonb_populate_record(NULL::packages_package, to_jsonb(p) ||
			jsonb_build_object('id', gen_random_uuid(), 'isp_id', $1::uuid, 'bandwidth_id', $2::uuid, 'kind', 'pppoe', 'name', 'Home 5M'))).*
		FROM (SELECT * FROM packages_package LIMIT 1) p RETURNING id::text`, n.isp, n.bwID).Scan(&n.pkg))
	n.jane = n.addSub(t, "pppoe", "jane", "", &n.pkg, time.Now().Add(20*24*time.Hour), &n.router.id)
	_, err = db.Exec(ctx, `UPDATE subscribers_subscriber SET full_name = 'Jane W', phone = '254712345678' WHERE id = $1`, n.jane)
	must(err)
	_, err = db.Exec(ctx, `INSERT INTO subscribers_subscription SELECT (jsonb_populate_record(NULL::subscribers_subscription, to_jsonb(x) ||
			jsonb_build_object('id', gen_random_uuid(), 'isp_id', $1::uuid, 'subscriber_id', $2::uuid, 'package_id', $3::uuid,
				'starts_at', now() - interval '10 days', 'expires_at', now() + interval '20 days'))).*
		FROM (SELECT * FROM subscribers_subscription LIMIT 1) x`, n.isp, n.jane, n.pkg)
	must(err)
	return n
}

func (n *net) addRouter(t *testing.T, name, mode string) routerRow {
	t.Helper()
	r := routerRow{isp: n.isp, name: name, site: "Kahawa", connection: "direct"}
	err := n.db.QueryRow(context.Background(), `INSERT INTO routers_router SELECT (jsonb_populate_record(NULL::routers_router, to_jsonb(r) ||
			jsonb_build_object('id', gen_random_uuid(), 'isp_id', $1::uuid, 'name', $2::text, 'site', 'Kahawa', 'mode', $3::text,
				'status', 'online', 'connection', 'direct', 'enabled', true, 'vpn_ip', NULL))).*
		FROM (SELECT * FROM routers_router LIMIT 1) r RETURNING id::text`, n.isp, name, mode).Scan(&r.id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (n *net) addSub(t *testing.T, kind, username, mac string, pkg *string, expires time.Time, router *string) string {
	t.Helper()
	var id string
	err := n.db.QueryRow(context.Background(), `INSERT INTO subscribers_subscriber SELECT (jsonb_populate_record(NULL::subscribers_subscriber, to_jsonb(s) ||
			jsonb_build_object('id', gen_random_uuid(), 'isp_id', $1::uuid, 'kind', $2::text, 'username', $3::text, 'mac_address', $4::text,
				'package_id', $5::uuid, 'expires_at', $6::timestamptz, 'router_id', $7::uuid, 'is_disabled', false, 'full_name', '',
				'phone', '', 'notes', '', 'last_seen_at', NULL))).*
		FROM (SELECT * FROM subscribers_subscriber LIMIT 1) s RETURNING id::text`, n.isp, kind, username, mac, pkg, expires, router).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

type opts struct {
	name             string
	uptime, signal   int
	down, limit      int64
	sessions         int
	noQueue, offline bool
}

func reading(o opts) Readings {
	if o.name == "" {
		o.name = "jane"
	}
	if o.uptime == 0 {
		o.uptime = 3600
	}
	if o.signal == 0 {
		o.signal = -60
	}
	if o.down == 0 {
		o.down = 2_000_000
	}
	if o.limit == 0 {
		o.limit = 5_000_000
	}
	if o.sessions == 0 {
		o.sessions = 1
	}
	const mac = "00:1A:CC:00:00:01"
	sig := o.signal
	rd := Readings{Radios: map[string]Radio{mac: {&sig, "wifi1"}}, Leases: map[string]string{mac: "Galaxy-A14"}, Queues: map[string]Queue{}}
	if !o.offline {
		for range o.sessions {
			rd.PPP = append(rd.PPP, PPP{o.name, mac, "10.20.0.5", o.uptime})
		}
	}
	if !o.noQueue {
		rd.Queues[o.name] = Queue{DownBps: o.down, CapBps: o.limit}
	}
	return rd
}

func (n *net) ingest(t *testing.T, rd Readings, at time.Time) {
	t.Helper()
	if _, err := n.c.Ingest(context.Background(), n.router, rd, at); err != nil {
		t.Fatal(err)
	}
}

func (n *net) open(t *testing.T, sub string) []string {
	t.Helper()
	q, err := n.db.Query(context.Background(), `SELECT kind FROM devices_customerissue WHERE subscriber_id = $1 AND ended_at IS NULL`, sub)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	out := []string{}
	for q.Next() {
		var k string
		_ = q.Scan(&k)
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func has(kinds []string, k string) bool {
	for _, x := range kinds {
		if x == k {
			return true
		}
	}
	return false
}

func TestAHealthySessionIsLiveStateOnlyAndServedToTheDashboard(t *testing.T) {
	n := setup(t)
	n.ingest(t, reading(opts{}), time.Now())
	st := n.c.States([]string{n.router.id})[n.router.id]
	if len(st.Rows) != 1 || *st.Rows[0].Sub != n.jane || st.Rows[0].Maker != "Samsung" || *st.Rows[0].Signal != -60 ||
		st.Rows[0].Name != "Jane W" || st.Rows[0].Package != "Home 5M" || *st.Rows[0].PlanKbps != 5000 {
		t.Fatalf("state: %+v", st)
	}
	if len(n.open(t, n.jane)) != 0 {
		t.Fatal("no issues")
	}
	var seen *time.Time
	_ = n.db.QueryRow(context.Background(), `SELECT last_seen_at FROM subscribers_subscriber WHERE id = $1`, n.jane).Scan(&seen)
	if seen == nil {
		t.Fatal("last seen")
	}

	// the dashboard reads it with the token, nobody else
	srv := httptest.NewServer(base.Internal(base.InternalToken("s3cret"), n.c))
	defer srv.Close()
	req, _ := http.NewRequest("GET", srv.URL+"/live?router="+n.router.id, nil)
	if res, _ := http.DefaultClient.Do(req); res.StatusCode != http.StatusForbidden {
		t.Fatal("no token, no data")
	}
	req.Header.Set("X-Syltech-Token", base.InternalToken("s3cret"))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]map[string]any
	_ = json.NewDecoder(res.Body).Decode(&got)
	row := got[n.router.id]["rows"].([]any)[0].(map[string]any)
	if row["sub"] != n.jane || row["kind"] != "pppoe" || got[n.router.id]["router_name"] != "Tower" || row["issues"] == nil {
		t.Fatalf("served: %v", got)
	}
}

func TestWeakSignalOpensAfterThreeReadingsAndClears(t *testing.T) {
	n := setup(t)
	now := time.Now()
	for range 2 {
		n.ingest(t, reading(opts{signal: -80}), now)
	}
	if len(n.open(t, n.jane)) != 0 {
		t.Fatal("not yet")
	}
	n.ingest(t, reading(opts{signal: -80}), now)
	if !reflect.DeepEqual(n.open(t, n.jane), []string{"weak_signal"}) {
		t.Fatal(n.open(t, n.jane))
	}
	var ev []byte
	_ = n.db.QueryRow(context.Background(), `SELECT evidence FROM devices_customerissue WHERE subscriber_id = $1`, n.jane).Scan(&ev)
	var e map[string]any
	_ = json.Unmarshal(ev, &e)
	if e["signal"] != float64(-80) || e["device"] != "Galaxy A14" || e["maker"] != "Samsung" || e["ap"] != "wifi1" {
		t.Fatalf("evidence: %s", ev)
	}
	n.ingest(t, reading(opts{signal: -60}), now)
	if len(n.open(t, n.jane)) != 0 {
		t.Fatal("cleared", n.open(t, n.jane))
	}
}

func TestReconnectsCountedFromUptimeGoingBackwards(t *testing.T) {
	n := setup(t)
	at := time.Now()
	n.ingest(t, reading(opts{uptime: 900}), at)
	for i := 1; i <= 3; i++ {
		n.ingest(t, reading(opts{uptime: 20}), at.Add(time.Duration(i*5)*time.Minute))
		n.ingest(t, reading(opts{uptime: 200}), at.Add(time.Duration(i*5+3)*time.Minute))
	}
	if !has(n.open(t, n.jane), "reconnects") {
		t.Fatal(n.open(t, n.jane))
	}
}

func TestAnomaliesNoLimitOverPlanSharingAndAfterExpiry(t *testing.T) {
	n := setup(t)
	at := time.Now()
	for i := range 3 {
		n.ingest(t, reading(opts{down: 8_000_000, sessions: 2}), at.Add(time.Duration(i)*time.Minute))
	}
	if k := n.open(t, n.jane); !has(k, "over_plan") || !has(k, "sharing") {
		t.Fatal(k)
	}
	for i := range 2 {
		n.ingest(t, reading(opts{noQueue: true}), at.Add(time.Duration(3+i)*time.Minute))
	}
	if k := n.open(t, n.jane); !has(k, "no_limit") || has(k, "over_plan") {
		t.Fatal(k)
	}
	_, _ = n.db.Exec(context.Background(), `UPDATE subscribers_subscriber SET expires_at = now() - interval '1 hour' WHERE id = $1`, n.jane)
	n.ingest(t, reading(opts{}), at.Add(6*time.Minute))
	var anomaly bool
	_ = n.db.QueryRow(context.Background(), `SELECT anomaly FROM devices_customerissue WHERE subscriber_id = $1 AND kind = 'after_expiry'`, n.jane).Scan(&anomaly)
	if !has(n.open(t, n.jane), "after_expiry") || !anomaly {
		t.Fatal(n.open(t, n.jane))
	}
}

func TestPaidOfflineWaitsUntilTheRouterHasBeenWatched(t *testing.T) {
	n := setup(t)
	ctx := context.Background()
	if err := n.c.PaidOffline(ctx); err != nil || len(n.open(t, n.jane)) != 0 {
		t.Fatal("never collected: we don't know yet", err)
	}
	n.c.mu.Lock()
	n.c.init()
	n.c.since[n.router.id] = time.Now().Add(-3 * time.Hour)
	n.c.seen[n.router.id] = time.Now().Add(-time.Minute)
	n.c.mu.Unlock()
	if err := n.c.PaidOffline(ctx); err != nil || !reflect.DeepEqual(n.open(t, n.jane), []string{"paid_offline"}) {
		t.Fatal(n.open(t, n.jane), err)
	}
	n.ingest(t, reading(opts{}), time.Now())
	if err := n.c.PaidOffline(ctx); err != nil || len(n.open(t, n.jane)) != 0 {
		t.Fatal("seen again: closed", n.open(t, n.jane), err)
	}
	if n.c.WatchedSince(n.router.id).After(time.Now().Add(-2 * time.Hour)) {
		t.Fatal("a reading keeps the watch running")
	}
}

func TestIssuesOfOfflineCustomersCloseAfterAWhile(t *testing.T) {
	n := setup(t)
	at := time.Now()
	for i := range 3 {
		n.ingest(t, reading(opts{signal: -82}), at.Add(time.Duration(i)*time.Minute))
	}
	n.ingest(t, reading(opts{offline: true}), at.Add(10*time.Minute))
	if !reflect.DeepEqual(n.open(t, n.jane), []string{"weak_signal"}) {
		t.Fatal("offline: can't tell yet", n.open(t, n.jane))
	}
	n.ingest(t, reading(opts{offline: true}), at.Add(40*time.Minute))
	if len(n.open(t, n.jane)) != 0 {
		t.Fatal(n.open(t, n.jane))
	}
}

func TestAHotspotSessionCountsForItsLoginAndLinksAnUnlinkedPhone(t *testing.T) {
	n := setup(t)
	old := n.addSub(t, "hotspot", "", "66:4C:FE:00:00:01", nil, time.Now().Add(-time.Hour), nil) // bought before, ended
	mwas := n.addSub(t, "hotspot", "Mwas", "", &n.pkg, time.Now().Add(time.Hour), nil)
	n.ingest(t, Readings{Hotspot: []Hotspot{{"Mwas", "66:4C:FE:00:00:01", "10.5.50.9", 60, 0}}}, time.Now())
	if st := n.c.States([]string{n.router.id})[n.router.id]; *st.Rows[0].Sub != mwas {
		t.Fatal("the router's login wins over the phone's older account")
	}
	var m1, m2 string
	_ = n.db.QueryRow(context.Background(), `SELECT (SELECT mac_address FROM subscribers_subscriber WHERE id = $1),
		(SELECT mac_address FROM subscribers_subscriber WHERE id = $2)`, mwas, old).Scan(&m1, &m2)
	if m1 != "66:4C:FE:00:00:01" || m2 != "" {
		t.Fatalf("linked %q, old %q", m1, m2)
	}
	var audits int
	_ = n.db.QueryRow(context.Background(), `SELECT count(*) FROM audit_auditlog WHERE isp_id = $1 AND action LIKE 'subscriber.device_%'`, n.isp).Scan(&audits)
	if audits != 2 {
		t.Fatal("audited:", audits)
	}
}

func TestTheRoutersSignInCookiesLinkAPhoneWhoseSessionAlreadyEnded(t *testing.T) {
	n := setup(t)
	mwas := n.addSub(t, "hotspot", "Mwas", "", &n.pkg, time.Now().Add(time.Hour), nil)
	n.ingest(t, Readings{Cookies: []Cookie{{"Mwas", "66:4C:FE:00:00:02"}}}, time.Now())
	var mac string
	_ = n.db.QueryRow(context.Background(), `SELECT mac_address FROM subscribers_subscriber WHERE id = $1`, mwas).Scan(&mac)
	if mac != "66:4C:FE:00:00:02" {
		t.Fatal(mac)
	}
}

func TestPPPoECustomersRememberWhereTheyWereSeen(t *testing.T) {
	n := setup(t)
	other := n.addRouter(t, "Second", "pppoe")
	if _, err := n.c.Ingest(context.Background(), other, reading(opts{}), time.Now()); err != nil {
		t.Fatal(err)
	}
	var router string
	_ = n.db.QueryRow(context.Background(), `SELECT router_id::text FROM subscribers_subscriber WHERE id = $1`, n.jane).Scan(&router)
	if router != other.id {
		t.Fatal(router)
	}
}

func TestDemoRoutersLookLikeARunningNetwork(t *testing.T) {
	n := setup(t)
	if _, err := n.db.Exec(context.Background(), `UPDATE routers_router SET connection = 'demo' WHERE id = $1`, n.router.id); err != nil {
		t.Fatal(err)
	}
	n.router.connection = "demo"
	if err := n.c.Collect(context.Background(), n.router); err != nil {
		t.Fatal(err)
	}
	a := n.c.States([]string{n.router.id})[n.router.id].Rows
	_ = n.c.Collect(context.Background(), n.router)
	b := n.c.States([]string{n.router.id})[n.router.id].Rows
	if len(a) != len(b) || (len(a) > 0 && a[0].MAC != b[0].MAC) {
		t.Fatal("stable per customer")
	}
	if time.Since(n.c.WatchedSince(n.router.id)) < 2*time.Hour {
		t.Fatal("demo routers look watched for a while")
	}
}

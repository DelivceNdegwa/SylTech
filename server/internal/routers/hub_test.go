package routers

// The same rules as apps/routers/tests.py (handshakes) and test_incidents.py (outages), against a real database
// migrated by Django. Run with TEST_DATABASE_URL set (CI and make go-test do); skipped otherwise.

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"syltech/internal/base"
	"syltech/internal/tunnel"

	"github.com/jackc/pgx/v5/pgxpool"
)

type fakeWG struct{ peers map[string]tunnel.Peer }

func (f *fakeWG) Peers() (map[string]tunnel.Peer, error) { return f.peers, nil }
func (f *fakeWG) Sync(map[string]string) (int, error)    { return 0, nil }
func (f *fakeWG) handshake(key string, at time.Time) {
	f.peers[key] = tunnel.Peer{Endpoint: "102.210.173.186:13231", Handshake: at.Unix()}
}

func testDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	db, err := base.Connect(context.Background(), dsn, 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

var hostNumber = 1000

// newRouter makes a tunnel router by copying one of the demo routers (seed_demo), so every required column is set.
func newRouter(t *testing.T, db *pgxpool.Pool, status string, firstOnline bool) (id, key string) {
	t.Helper()
	hostNumber++
	key = fmt.Sprintf("test%039dA=", hostNumber)
	err := db.QueryRow(context.Background(), `INSERT INTO routers_router
		SELECT (jsonb_populate_record(NULL::routers_router, to_jsonb(r) || jsonb_build_object(
			'id', gen_random_uuid(), 'name', 'go-test-' || $1::int, 'connection', 'vpn', 'tunnel', 'wireguard',
			'status', $2::text, 'vpn_ip', '10.66.' || ($1::int / 250 % 250) || '.' || ($1::int % 250 + 2), 'wg_public_key', $3::text,
			'last_handshake_at', NULL, 'wg_endpoint', '', 'enabled', true,
			'first_online_at', CASE WHEN $4 THEN now() - interval '1 day' END))).*
		FROM (SELECT * FROM routers_router WHERE connection = 'demo' LIMIT 1) r
		RETURNING id::text`, hostNumber, status, key, firstOnline).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanup(db, id) })
	return id, key
}

// cleanup deletes a test router. Django cascades in Python, not in the database, so dependants go first.
func cleanup(db *pgxpool.Pool, id string) {
	ctx := context.Background()
	for _, q := range []string{
		`DELETE FROM routers_routerevent WHERE router_id = $1`,
		`DELETE FROM routers_routerincident WHERE router_id = $1`,
		`DELETE FROM routers_routersample WHERE router_id = $1`,
		`DELETE FROM notifications_notification WHERE link = '/routers/' || $1`,
		`DELETE FROM routers_router WHERE id = $1`,
	} {
		if _, err := db.Exec(ctx, q, id); err != nil {
			panic(err)
		}
	}
}

func status(t *testing.T, db *pgxpool.Pool, id string) string {
	var s string
	if err := db.QueryRow(context.Background(), `SELECT status FROM routers_router WHERE id = $1`, id).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func openOutages(t *testing.T, db *pgxpool.Pool, id string) int {
	var n int
	_ = db.QueryRow(context.Background(), `SELECT count(*) FROM routers_routerincident
		WHERE router_id = $1 AND ended_at IS NULL`, id).Scan(&n)
	return n
}

func TestHandshakeMovesPendingToConnecting(t *testing.T) {
	db := testDB(t)
	id, key := newRouter(t, db, Pending, false)
	wg := &fakeWG{peers: map[string]tunnel.Peer{}}
	var verified []string
	h := &Hub{Store: Store{DB: db}, WG: wg, Up: func(id string) { verified = append(verified, id) }}

	ctx := context.Background()
	if err := h.Tick(ctx); err != nil || status(t, db, id) != Pending {
		t.Fatalf("no handshake yet: want pending, got %s (%v)", status(t, db, id), err)
	}
	wg.handshake(key, time.Now())
	if err := h.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if s := status(t, db, id); s != Connecting || len(verified) != 1 || verified[0] != id {
		t.Fatalf("want connecting + one verify, got %s, %v", s, verified)
	}
	var endpoint string
	_ = db.QueryRow(ctx, `SELECT wg_endpoint FROM routers_router WHERE id = $1`, id).Scan(&endpoint)
	if endpoint != "102.210.173.186:13231" {
		t.Fatalf("endpoint not recorded: %q", endpoint)
	}
	if err := h.Tick(ctx); err != nil || len(verified) != 1 {
		t.Fatalf("the same handshake must not verify again: %v", verified)
	}
}

func TestQuietTunnelMarksOfflineAndOpensOneOutage(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	id, key := newRouter(t, db, Online, true)
	wg := &fakeWG{peers: map[string]tunnel.Peer{}}
	h := &Hub{Store: Store{DB: db}, WG: wg}
	wg.handshake(key, time.Now().Add(-10*time.Minute))
	for range 2 {
		if err := h.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if s := status(t, db, id); s != Offline {
		t.Fatalf("want offline, got %s", s)
	}
	if n := openOutages(t, db, id); n != 1 {
		t.Fatalf("want exactly one open outage, got %d", n)
	}
	var events int
	_ = db.QueryRow(ctx, `SELECT count(*) FROM routers_routerevent WHERE router_id = $1 AND kind = 'offline'`, id).Scan(&events)
	if events != 1 {
		t.Fatalf("want one offline event, got %d", events)
	}
}

func TestOldHandshakeDoesNotReviveOfflineRouter(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	id, key := newRouter(t, db, Online, true)
	wg := &fakeWG{peers: map[string]tunnel.Peer{}}
	h := &Hub{Store: Store{DB: db}, WG: wg}
	old := time.Now().Add(-4 * time.Minute)
	wg.handshake(key, old)
	_ = h.Tick(ctx) // records the handshake, goes offline (stale)
	if s := status(t, db, id); s != Offline {
		t.Fatalf("want offline, got %s", s)
	}
	_ = h.Tick(ctx) // the same old handshake again
	if s := status(t, db, id); s != Offline {
		t.Fatalf("an old handshake revived the router: %s", s)
	}
}

func TestSetupIsNotDowntime(t *testing.T) {
	db := testDB(t)
	id, _ := newRouter(t, db, Connecting, false) // never online
	if _, err := (Store{DB: db}).SetStatus(context.Background(), id, Offline, "Tunnel went quiet."); err != nil {
		t.Fatal(err)
	}
	if n := openOutages(t, db, id); n != 0 {
		t.Fatalf("a router that was never online has no outage, got %d", n)
	}
}

func TestBackOnlineClosesOutageAndTellsIspIfAlerted(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	s := Store{DB: db}
	id, _ := newRouter(t, db, Online, true)
	if _, err := s.SetStatus(ctx, id, Offline, "Tunnel went quiet."); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetStatus(ctx, id, Offline, "Tunnel went quiet."); err != nil || openOutages(t, db, id) != 1 {
		t.Fatalf("still one outage after a repeat, err %v", err)
	}
	_, _ = db.Exec(ctx, `UPDATE routers_routerincident SET notified = 'high', started_at = now() - interval '20 minutes'
		WHERE router_id = $1 AND ended_at IS NULL`, id)
	if _, err := s.SetStatus(ctx, id, Online, "Router is online."); err != nil {
		t.Fatal(err)
	}
	if n := openOutages(t, db, id); n != 0 {
		t.Fatalf("outage still open")
	}
	var title, body string
	err := db.QueryRow(ctx, `SELECT title, body FROM notifications_notification WHERE link = '/routers/' || $1
		AND kind = 'router_up'`, id).Scan(&title, &body)
	if err != nil || body != "It was down for 20 min." {
		t.Fatalf("back-online notice: %q %q %v", title, body, err)
	}
}

func TestHuman(t *testing.T) {
	for d, want := range map[time.Duration]string{
		20 * time.Second: "1 min", 7 * time.Minute: "7 min", 125 * time.Minute: "2 h 5 min", 76 * time.Hour: "3 d 4 h",
	} {
		if got := Human(d); got != want {
			t.Errorf("Human(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestOpenVPNUserMatchesDjango(t *testing.T) {
	// Router.ovpn_username: f"syltech-{str(self.pk).replace('-', '')[:16]}"
	if got := OpenVPNUser("3f2a9c4e-1b7d-4e8a-9c3f-2a1b7d4e8a9c"); got != "syltech-3f2a9c4e1b7d4e8a" {
		t.Fatal(got)
	}
}

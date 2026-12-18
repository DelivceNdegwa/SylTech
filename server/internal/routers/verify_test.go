package routers

// verify_router's cases from apps/routers/tests.py, with a pretend MikroTik on a local port.

import (
	"context"
	"encoding/json"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"syltech/internal/fernet"
	"syltech/internal/routeros"
	"syltech/internal/routeros/routerostest"
)

func testKeys(t *testing.T) fernet.Keys {
	k, err := fernet.Parse("cw_0x689RpI-jtRR7oE8h_eQsKImvJapLeSbXpwF4e4=")
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func fakeMikroTik() *routerostest.Router {
	return &routerostest.Router{User: "syltech", Password: "router-pw",
		Menus: map[string][]routeros.Row{
			"/system/resource/print":    {{"board-name": "hAP ac2", "version": "7.17 (stable)", "uptime": "1d", "cpu-load": "9"}},
			"/system/identity/print":    {{"name": "Baze Router"}},
			"/interface/ethernet/print": {{"name": "ether1", "running": "true"}},
			"/interface/print":          {{"name": "ether1", "type": "ether", "running": "true", "rx-byte": "1000"}},
		},
		Counts: map[string]int{"/ppp/active/print": 2, "/ip/hotspot/active/print": 3},
	}
}

// directRouter points a test router at addr (connection "direct", so no tunnel is involved).
func directRouter(t *testing.T, db *pgxpool.Pool, keys fernet.Keys, addr, status, mode string) string {
	t.Helper()
	id, _ := newRouter(t, db, status, status == Online)
	host, port, _ := net.SplitHostPort(addr)
	enc, _ := keys.Encrypt("router-pw")
	p, _ := strconv.Atoi(port)
	if _, err := db.Exec(context.Background(), `UPDATE routers_router SET connection = 'direct', host = $2, api_port = $3,
		api_username = 'syltech', api_password_enc = $4, mode = $5, hotspot_state = '', pppoe_state = '', stats = '{}'
		WHERE id = $1`, id, host, p, enc, mode); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestVerifyMarksOnlineAndStoresWhatTheRouterReports(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	keys := testKeys(t)
	rs := &Routers{Store: Store{DB: db}, Keys: keys, Timeout: time.Second, Parallel: 4}
	id := directRouter(t, db, keys, fakeMikroTik().Listen(t), Connecting, "both")

	got, err := rs.Verify(ctx, id)
	if err != nil || got != "online" {
		t.Fatalf("verify: %s %v", got, err)
	}
	var identity, hs, pp string
	var stats []byte
	var cpu *int
	_ = db.QueryRow(ctx, `SELECT status, identity, hotspot_state, pppoe_state, stats, cpu_load FROM routers_router
		WHERE id = $1`, id).Scan(new(string), &identity, &hs, &pp, &stats, &cpu)
	if status(t, db, id) != Online || identity != "Baze Router" || cpu == nil || *cpu != 9 {
		t.Fatalf("stored: %s %s %v", status(t, db, id), identity, cpu)
	}
	if hs != "pending" || pp != "pending" {
		t.Fatalf("first time online, mode both: hotspot and PPPoE setup queued, got %q %q", hs, pp)
	}
	var snap routeros.Snapshot
	if err := json.Unmarshal(stats, &snap); err != nil || snap.Clients["total"] != 5 || snap.Clients["pppoe"] != 2 {
		t.Fatalf("snapshot: %+v %v", snap, err)
	}
	var samples int
	_ = db.QueryRow(ctx, `SELECT count(*) FROM routers_routersample WHERE router_id = $1 AND clients = 5`, id).Scan(&samples)
	if samples != 1 {
		t.Fatalf("want one sample, got %d", samples)
	}
	_, _ = db.Exec(ctx, `DELETE FROM routers_routersample WHERE router_id = $1`, id)
}

func TestVerifyLoginRefusedNeedsAttention(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	keys := testKeys(t)
	f := fakeMikroTik()
	f.Password = "changed-on-the-router"
	rs := &Routers{Store: Store{DB: db}, Keys: keys, Timeout: time.Second, Parallel: 4}
	id := directRouter(t, db, keys, f.Listen(t), Connecting, "pppoe")
	if got, _ := rs.Verify(ctx, id); got != "auth_failed" {
		t.Fatalf("got %s", got)
	}
	var lastError string
	_ = db.QueryRow(ctx, `SELECT last_error FROM routers_router WHERE id = $1`, id).Scan(&lastError)
	if status(t, db, id) != Error || lastError != "Login rejected by the router" {
		t.Fatalf("%s %q", status(t, db, id), lastError)
	}
}

func TestVerifyUnreachableOnlineRouterGoesOffline(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	keys := testKeys(t)
	rs := &Routers{Store: Store{DB: db}, Keys: keys, Timeout: 300 * time.Millisecond, Parallel: 4}
	id := directRouter(t, db, keys, "127.0.0.1:1", Online, "pppoe")
	if got, _ := rs.Verify(ctx, id); got != "unreachable" || status(t, db, id) != Offline {
		t.Fatalf("got %s, status %s", got, status(t, db, id))
	}
	if openOutages(t, db, id) != 1 {
		t.Fatal("an online router that stops answering opens an outage")
	}
}

func TestVerifyIsOneAtATimePerRouter(t *testing.T) {
	db := testDB(t)
	keys := testKeys(t)
	rs := &Routers{Store: Store{DB: db}, Keys: keys, Timeout: time.Second, Parallel: 4}
	id := directRouter(t, db, keys, fakeMikroTik().Listen(t), Connecting, "pppoe")
	unlock, _ := rs.lock(id)
	if got, _ := rs.Verify(context.Background(), id); got != "busy" {
		t.Fatalf("got %s", got)
	}
	unlock()
	var wg sync.WaitGroup
	results := make(chan string, 8)
	for range 8 {
		wg.Go(func() { r, _ := rs.Verify(context.Background(), id); results <- r })
	}
	wg.Wait()
	close(results)
	online := 0
	for r := range results {
		if r == "online" {
			online++
		}
	}
	if online < 1 {
		t.Fatal("at least one of the concurrent checks must run")
	}
	_, _ = db.Exec(context.Background(), `DELETE FROM routers_routersample WHERE router_id = $1`, id)
}

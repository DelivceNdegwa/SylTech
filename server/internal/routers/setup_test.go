package routers

import (
	"context"
	"strings"
	"testing"
	"time"

	ros "syltech/internal/routeros"
	"syltech/internal/routeros/routerostest"
)

// a hAP with a free wlan1 and ether2 for modems; ether1 is its internet
func freshHAP() *routerostest.Router {
	f := fakeMikroTik()
	for k, v := range hotspotRouter(nil).Menus {
		f.Menus[k] = v
	}
	f.Menus["/interface/ethernet/print"] = []ros.Row{{"name": "ether1", "running": "true"}, {"name": "ether2"}}
	return f
}

func TestPPPoEGoesOnTheFreePortNotTheInternetOne(t *testing.T) {
	f := freshHAP()
	res, err := SetupPPPoE(dial(t, f))
	if err != nil || res.State != "ready" || !strings.Contains(res.Note, "ether2") {
		t.Fatalf("%+v %v", res, err)
	}
	s := f.Rows("/interface/pppoe-server/server")
	if len(s) != 1 || s[0]["interface"] != "ether2" || s[0]["default-profile"] != "syltech-pppoe" {
		t.Fatalf("server: %v", s)
	}
	for _, r := range f.Rows("/ip/firewall/filter") {
		if r["in-interface"] != "ether1" {
			t.Fatalf("DNS is closed on the internet side only: %v", r)
		}
	}
}

func TestPPPoEUsesTheRoutersOwnServerAndUndoesAFailure(t *testing.T) {
	f := freshHAP()
	f.Menus["/interface/pppoe-server/server/print"] = []ros.Row{{".id": "*5", "service-name": "theirs", "interface": "bridge"}}
	if res, _ := SetupPPPoE(dial(t, f)); res.State != "existing" {
		t.Fatalf("their own server: %+v", res)
	}

	f = freshHAP()
	f.Missing = map[string]bool{"/ip/firewall/nat/add": true}
	res, err := SetupPPPoE(dial(t, f))
	if err != nil || res.State != "failed" || !strings.Contains(res.Note, "nothing was changed") {
		t.Fatalf("%+v %v", res, err)
	}
	for _, m := range []string{"/ip/pool", "/ppp/profile", "/interface/pppoe-server/server"} {
		if left := f.Rows(m); len(left) != 0 {
			t.Errorf("%s left behind: %v", m, left)
		}
	}
}

func TestSetupLoopRunsWhatsPendingAndSavesTheOutcome(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	keys := testKeys(t)
	rs := &Routers{Store: Store{DB: db}, Keys: keys, Timeout: time.Second, Parallel: 4,
		Site: Site{URL: "https://syl.example", WGPublicEndpoint: "54.235.246.94:51820"}}
	f := freshHAP()
	id := directRouter(t, db, keys, f.Listen(t), Online, "both")
	if _, err := db.Exec(ctx, `UPDATE routers_router SET hotspot_state = 'pending', pppoe_state = 'pending',
		wifi_name = 'Baze Wi-Fi' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if err := rs.Setups(ctx); err != nil {
		t.Fatal(err)
	}
	var hs, hsTarget, pp string
	var changed *time.Time
	_ = db.QueryRow(ctx, `SELECT hotspot_state, hotspot_target, pppoe_state, packages_changed_at FROM routers_router
		WHERE id = $1`, id).Scan(&hs, &hsTarget, &pp, &changed)
	if hs != "ready" || len(hsTarget) != 32 || pp != "ready" || changed == nil {
		t.Fatalf("hotspot %q %q, pppoe %q, packages re-synced %v", hs, hsTarget, pp, changed)
	}
	if ssid := f.Rows("/interface/wireless")[0]["ssid"]; ssid != "Baze Wi-Fi" {
		t.Fatalf("ssid %q", ssid)
	}
	var events int
	_ = db.QueryRow(ctx, `SELECT count(*) FROM routers_routerevent WHERE router_id = $1 AND kind IN ('hotspot', 'pppoe')`, id).Scan(&events)
	if events != 2 {
		t.Fatalf("events: %d", events)
	}

	// verify leaves a hotspot that still points here alone, and re-queues it once the server moves
	if _, err := rs.Verify(ctx, id); err != nil {
		t.Fatal(err)
	}
	_ = db.QueryRow(ctx, `SELECT hotspot_state FROM routers_router WHERE id = $1`, id).Scan(&hs)
	if hs != "ready" {
		t.Fatalf("still pointing here, got %q", hs)
	}
	rs.Site.URL = "https://new.example"
	if _, err := rs.Verify(ctx, id); err != nil {
		t.Fatal(err)
	}
	_ = db.QueryRow(ctx, `SELECT hotspot_state FROM routers_router WHERE id = $1`, id).Scan(&hs)
	if hs != "pending" {
		t.Fatalf("moved server: hotspot should be re-pointed, got %q", hs)
	}
}

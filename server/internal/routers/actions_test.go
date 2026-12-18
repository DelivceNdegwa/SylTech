package routers

// apps/routers/test_wifi.py, the Live monitor's Disconnect, and the router side of speed tests.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	ros "syltech/internal/routeros"
	"syltech/internal/routeros/routerostest"
)

func wifiRouter(radios []ros.Row, wifi []ros.Row) *routerostest.Router {
	return &routerostest.Router{User: "syltech", Password: "router-pw", Menus: map[string][]ros.Row{
		"/interface/wireless/print": radios, "/interface/wifi/print": wifi,
	}}
}

func setsOn(f *routerostest.Router, id string) bool {
	for _, cmd := range f.Seen() {
		if strings.HasSuffix(cmd, "/set") && strings.Contains(cmd, "=.id="+id) {
			return true
		}
	}
	return false
}

func TestOnlyAccessPointRadiosAreRenamedAndOnlySwitchedOnWhenAsked(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	keys := testKeys(t)
	rs := &Routers{Store: Store{DB: db}, Keys: keys, Timeout: time.Second, Parallel: 4}
	f := wifiRouter([]ros.Row{{".id": "*1", "name": "wlan1", "ssid": "MikroTik", "mode": "ap-bridge", "disabled": "true"},
		{".id": "*2", "name": "wlan2", "ssid": "HomeUplink", "mode": "station", "disabled": "false", "running": "true"}},
		[]ros.Row{{".id": "*3", "name": "wifi1", "configuration.ssid": "old", "configuration.mode": "ap", "disabled": "false"}})
	id := directRouter(t, db, keys, f.Listen(t), Online, "both")
	_, _ = db.Exec(ctx, `UPDATE routers_router SET wifi_name = 'NeraBand Internet' WHERE id = $1`, id)

	if err := rs.SetWifi(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	wl, wf := f.Rows("/interface/wireless"), f.Rows("/interface/wifi")
	if wl[0]["ssid"] != "NeraBand Internet" || wl[0]["disabled"] != "true" || wf[0]["configuration.ssid"] != "NeraBand Internet" {
		t.Fatalf("renamed, still off: %v %v", wl[0], wf[0])
	}
	if wl[1]["ssid"] != "HomeUplink" || setsOn(f, "*2") {
		t.Fatal("the uplink is never touched")
	}
	if err := rs.SetWifi(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	var wifiErr string
	_ = db.QueryRow(ctx, `SELECT radios, wifi_error FROM routers_router WHERE id = $1`, id).Scan(&raw, &wifiErr)
	var radios []ros.Radio
	_ = json.Unmarshal(raw, &radios)
	if f.Rows("/interface/wireless")[0]["disabled"] != "no" || len(radios) != 3 || wifiErr != "" {
		t.Fatalf("switched on, radios recorded: %s %q", raw, wifiErr)
	}
	var events int
	_ = db.QueryRow(ctx, `SELECT count(*) FROM routers_routerevent WHERE router_id = $1 AND kind = 'wifi'
		AND message LIKE '%and switched on.'`, id).Scan(&events)
	if events != 1 {
		t.Fatal("event:", events)
	}
}

func TestASpareStationRadioBecomesCustomerWifiOnlyWhenSwitchingOn(t *testing.T) {
	db := testDB(t)
	keys := testKeys(t)
	rs := &Routers{Store: Store{DB: db}, Keys: keys, Timeout: time.Second, Parallel: 4}
	f := wifiRouter([]ros.Row{{".id": "*1", "name": "wlan1", "ssid": "MikroTik", "mode": "station", "disabled": "true", "running": "false"}}, nil)
	id := directRouter(t, db, keys, f.Listen(t), Online, "both")
	_ = rs.SetWifi(context.Background(), id, false)
	if setsOn(f, "*1") {
		t.Fatal("just renaming: left alone")
	}
	_ = rs.SetWifi(context.Background(), id, true)
	if w := f.Rows("/interface/wireless")[0]; w["mode"] != "ap-bridge" || w["disabled"] != "no" {
		t.Fatal(w)
	}
}

func TestARouterWithoutAnAccessPointSaysSo(t *testing.T) {
	db := testDB(t)
	keys := testKeys(t)
	rs := &Routers{Store: Store{DB: db}, Keys: keys, Timeout: time.Second, Parallel: 4}
	id := directRouter(t, db, keys, wifiRouter(nil, nil).Listen(t), Online, "pppoe")
	_ = rs.SetWifi(context.Background(), id, false)
	var msg string
	_ = db.QueryRow(context.Background(), `SELECT wifi_error FROM routers_router WHERE id = $1`, id).Scan(&msg)
	if !strings.Contains(msg, "no Wi-Fi radio") {
		t.Fatal(msg)
	}
}

func TestDisconnectCutsOneSession(t *testing.T) {
	db := testDB(t)
	keys := testKeys(t)
	rs := &Routers{Store: Store{DB: db}, Keys: keys, Timeout: time.Second, Parallel: 4}
	f := &routerostest.Router{User: "syltech", Password: "router-pw", Menus: map[string][]ros.Row{
		"/ppp/active/print": {{".id": "*1", "name": "jane"}, {".id": "*2", "name": "otieno"}}}}
	id := directRouter(t, db, keys, f.Listen(t), Online, "pppoe")
	if err := rs.Disconnect(context.Background(), id, "pppoe", "jane"); err != nil {
		t.Fatal(err)
	}
	if left := f.Rows("/ppp/active"); len(left) != 1 || left[0]["name"] != "otieno" {
		t.Fatal(left)
	}
}

func TestPackageSpeedTestLoginIsAddedWatchedAndRemoved(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	keys := testKeys(t)
	rs := &Routers{Store: Store{DB: db}, Keys: keys, Timeout: time.Second, Parallel: 4}
	isp, _, home, _ := testISP(t, db)
	f := &routerostest.Router{User: "syltech", Password: "router-pw", Menus: map[string][]ros.Row{}}
	f.OnAdd = func(f *routerostest.Router, menu string, row ros.Row) {
		if menu == "/ppp/secret" { // the tester signs in and starts downloading
			f.Put("/ppp/active", ros.Row{"name": row["name"]})
			f.Put("/queue/simple", ros.Row{"name": "<pppoe-" + row["name"] + ">", "rate": "300k/4.8M"})
		}
	}
	id := directRouter(t, db, keys, f.Listen(t), Online, "pppoe")
	profiles, _ := json.Marshal(map[string]map[string]string{"pppoe": {home: "Home 5M"}})
	if _, err := db.Exec(ctx, `UPDATE routers_router SET isp_id = $2, package_profiles = $3 WHERE id = $1`, id, isp, profiles); err != nil {
		t.Fatal(err)
	}
	var test int64
	if err := db.QueryRow(ctx, `INSERT INTO devices_speedtest (isp_id, target, source, login, kind, server, router_note, samples,
		status, created_at, package_id, burst_seconds) VALUES ($1, 'package', 'staff', 'speedtest-abc123', 'pppoe', '', '', '{}',
		'ready', now(), $2, 0) RETURNING id`, isp, home).Scan(&test); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.Exec(ctx, `DELETE FROM devices_speedtest WHERE id = $1`, test) })

	if err := rs.AddTestLogin(ctx, test, "12345678"); err != nil {
		t.Fatal(err)
	}
	s := f.Rows("/ppp/secret")
	if len(s) != 1 || s[0]["profile"] != "Home 5M" || s[0]["service"] != "pppoe" || !strings.HasPrefix(s[0]["comment"], "syltech-test:") {
		t.Fatalf("test login: %v", s)
	}

	watchFor = 13 * time.Second // the real one is 45 seconds
	t.Cleanup(func() { watchFor = 45 * time.Second })
	start := time.Now()
	if err := rs.WatchSpeedTest(ctx, test); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) < watchFor-time.Second {
		t.Fatal("watches for the whole test")
	}
	var peak, steady *int
	var router *string
	var raw []byte
	_ = db.QueryRow(ctx, `SELECT router_peak_down_kbps, router_down_kbps, router_id::text, samples FROM devices_speedtest WHERE id = $1`, test).
		Scan(&peak, &steady, &router, &raw)
	if peak == nil || *peak != 4800 || *steady != 4800 || router == nil || *router != id || !strings.Contains(string(raw), `"router_down"`) {
		t.Fatalf("watched: %v %v %v %s", peak, steady, router, raw)
	}

	// 30 minutes on, the login and its session go
	_, _ = db.Exec(ctx, `UPDATE devices_speedtest SET created_at = now() - interval '31 minutes' WHERE id = $1`, test)
	if err := rs.RemoveTestLogins(ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.Rows("/ppp/secret")) != 0 || len(f.Rows("/ppp/active")) != 0 {
		t.Fatal("left behind:", f.Rows("/ppp/secret"), f.Rows("/ppp/active"))
	}
	_ = db.QueryRow(ctx, `SELECT samples FROM devices_speedtest WHERE id = $1`, test).Scan(&raw)
	if !strings.Contains(string(raw), `"cleaned": true`) {
		t.Fatal("marked done:", string(raw))
	}
}

func TestRunnerKnowsDjangosTaskNames(t *testing.T) {
	h := Runner{Routers: &Routers{}}
	for task, args := range map[string]string{
		"apps.routers.apply_wifi":         `["id"]`,
		"apps.routers.verify_router":      `["id"]`,
		"apps.routers.disconnect_session": `["id", "pppoe", "jane"]`,
		"apps.routers.speedtest_watch":    `[7]`,
		"apps.routers.speedtest_login":    `[7, "pw"]`,
	} {
		var a []json.RawMessage
		_ = json.Unmarshal([]byte(args), &a)
		if _, err := h.job(task, a); err != nil {
			t.Error(task, err)
		}
	}
	if _, err := h.job("apps.routers.anything_else", nil); err == nil {
		t.Error("unknown tasks are refused")
	}
	if _, err := h.job("apps.routers.disconnect_session", nil); err == nil {
		t.Error("missing arguments are refused")
	}
}

package routers

// apps/routers/test_hotspot.py: set up on a free wlan1, steps aside when anything is in use, undoes itself on
// failure, re-points Syltech's own hotspot from an earlier server, and the fingerprint matches Django's.

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	ros "syltech/internal/routeros"
	"syltech/internal/routeros/routerostest"
)

const portalURL = "https://syl.example/portal/neraband"

func hotspotRouter(change map[string][]ros.Row) *routerostest.Router {
	menus := map[string][]ros.Row{
		"/interface/wireless": {{".id": "*1", "name": "wlan1", "mode": "station", "ssid": "MikroTik", "disabled": "true", "running": "false"}},
		"/ip/dhcp-client":     {{".id": "*2", "interface": "ether1"}},
		"/ip/dns":             {{}},
		"/file":               {{".id": "*f", "name": "hotspot/login.html", "contents": "x"}},
	}
	for k, v := range change {
		menus[k] = v
	}
	out := map[string][]ros.Row{}
	for k, v := range menus {
		out[k+"/print"] = v
	}
	return &routerostest.Router{User: "syltech", Password: "router-pw", Menus: out}
}

func dial(t *testing.T, f *routerostest.Router) *ros.Client {
	t.Helper()
	c, err := ros.Dial(f.Listen(t), "syltech", "router-pw", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func page() string {
	p, _ := fill(defaultHotspotLogin, map[string]string{"portal_url": portalURL})
	return p
}

func TestFreeWlan1BecomesAnOpenHotspotWithSyltechsSignInPage(t *testing.T) {
	f := hotspotRouter(nil)
	res, err := SetupHotspot(dial(t, f), "NeraBand Internet", page(), "syl.example", "50.16.18.94")
	if err != nil || res.State != "ready" || !strings.Contains(res.Note, "NeraBand Internet") {
		t.Fatalf("%+v %v", res, err)
	}
	w := f.Rows("/interface/wireless")[0]
	if w["mode"] != "ap-bridge" || w["ssid"] != "NeraBand Internet" || w["disabled"] != "no" || w["security-profile"] != "syltech-open" {
		t.Fatalf("wlan1: %v", w)
	}
	if hs := f.Rows("/ip/hotspot"); len(hs) != 1 || hs[0]["interface"] != "wlan1" {
		t.Fatalf("hotspot: %v", hs)
	}
	prof := f.Rows("/ip/hotspot/profile")[0]
	if prof["dns-name"] != "login.wifi" || prof["mac-auth-mode"] != "mac-as-username" {
		t.Fatalf("profile: %v", prof)
	}
	if p := f.Rows("/file")[0]["contents"]; !strings.Contains(p, portalURL+"?mac=$(mac)") || !strings.Contains(p, "$(link-login-only)") {
		t.Fatalf("sign-in page: %s", p)
	}
	drops := map[string]bool{}
	for _, r := range f.Rows("/ip/firewall/filter") {
		if r["dst-port"] == "53" {
			drops[r["in-interface"]+"/"+r["protocol"]] = true
		}
	}
	if !reflect.DeepEqual(drops, map[string]bool{"ether1/udp": true, "ether1/tcp": true}) {
		t.Fatalf("DNS must not be open to the internet side: %v", drops)
	}
	if ip := f.Rows("/ip/hotspot/walled-garden/ip"); len(ip) != 1 || ip[0]["dst-address"] != "50.16.18.94" {
		t.Fatalf("walled garden: %v", ip)
	}
}

func TestStepsAsideWithoutChangingAnything(t *testing.T) {
	for why, menus := range map[string]map[string][]ros.Row{
		"already has a hotspot":    {"/ip/hotspot": {{".id": "*9", "name": "theirs"}}},
		"part of a bridge":         {"/interface/bridge/port": {{".id": "*9", "interface": "wlan1", "bridge": "bridge"}}},
		"already has an address":   {"/ip/address": {{".id": "*9", "interface": "wlan1", "address": "192.168.88.1/24"}}},
		"connects to the internet": {"/ip/dhcp-client": {{".id": "*9", "interface": "wlan1"}}},
		"10.5.50.x":                {"/ip/address": {{".id": "*9", "interface": "ether3", "address": "10.5.50.1/24"}}},
		"no Wi-Fi radio":           {"/interface/wireless": {}},
		"station, running":         {"/interface/wireless": {{".id": "*1", "name": "wlan1", "mode": "station", "disabled": "false", "running": "true"}}},
	} {
		f := hotspotRouter(menus)
		res, err := SetupHotspot(dial(t, f), "NeraBand Internet", page(), "syl.example", "50.16.18.94")
		want := why
		if why == "station, running" {
			want = "connects to the internet"
		}
		if err != nil || res.State != "skipped" || !strings.Contains(res.Note, want) {
			t.Errorf("%s: %+v %v", why, res, err)
		}
		for _, cmd := range f.Seen() {
			if !strings.Contains(cmd, "/print") {
				t.Errorf("%s: changed something: %s", why, cmd)
			}
		}
	}
}

func TestAFailureHalfwayRemovesEverythingItAdded(t *testing.T) {
	f := hotspotRouter(nil)
	f.Missing = map[string]bool{"/ip/hotspot/add": true} // the router refuses the hotspot itself
	res, err := SetupHotspot(dial(t, f), "NeraBand Internet", page(), "syl.example", "50.16.18.94")
	if err != nil || res.State != "failed" || !strings.Contains(res.Note, "nothing was changed") {
		t.Fatalf("%+v %v", res, err)
	}
	w := f.Rows("/interface/wireless")[0]
	if w["mode"] != "station" || w["disabled"] != "true" || w["ssid"] != "MikroTik" {
		t.Fatalf("wlan1 must be as it was: %v", w)
	}
	if len(f.Rows("/interface/wireless/security-profiles")) != 0 {
		t.Fatal("security profile left behind")
	}
	for _, m := range []string{"/ip/address", "/ip/pool", "/ip/dhcp-server", "/ip/dhcp-server/network", "/ip/firewall/nat",
		"/ip/firewall/filter", "/ip/hotspot/profile"} {
		for _, r := range f.Rows(m) {
			if r["comment"] == hsComment || strings.Contains(r["name"], "syltech") {
				t.Errorf("%s left behind: %v", m, r)
			}
		}
	}
}

func TestSyltechsOwnHotspotFromAnEarlierServerIsPointedAtThisOne(t *testing.T) {
	f := hotspotRouter(map[string][]ros.Row{
		"/ip/hotspot": {{".id": "*9", "name": "syltech", "interface": "wlan1"}},
		"/ip/hotspot/walled-garden": {{".id": "*w", "dst-host": "50-16-18-94.sslip.io", "comment": hsComment},
			{".id": "*x", "dst-host": "theirs.example"}},
		"/ip/hotspot/walled-garden/ip": {{".id": "*i", "action": "accept", "dst-address": "50.16.18.94", "comment": hsComment},
			{".id": "*d", "dst-host": "50-16-18-94.sslip.io", "comment": hsComment, "dynamic": "true"}},
		"/file": {{".id": "*f", "name": "hotspot/login.html", "contents": "https://50-16-18-94.sslip.io/portal/x"}},
	})
	newPage, _ := fill(defaultHotspotLogin, map[string]string{"portal_url": "https://new.example/portal/neraband"})
	res, err := SetupHotspot(dial(t, f), "NeraBand Internet", newPage, "new.example", "54.235.246.94")
	if err != nil || res.State != "ready" {
		t.Fatalf("%+v %v", res, err)
	}
	if p := f.Rows("/file")[0]["contents"]; !strings.Contains(p, "https://new.example/portal/neraband") || strings.Contains(p, "50-16-18-94") {
		t.Fatalf("page: %s", p)
	}
	var hosts []string
	for _, r := range f.Rows("/ip/hotspot/walled-garden") {
		hosts = append(hosts, r["dst-host"])
	}
	if !reflect.DeepEqual(hosts, []string{"theirs.example", "new.example"}) {
		t.Fatalf("walled garden: %v", hosts)
	}
	var ips []string
	for _, r := range f.Rows("/ip/hotspot/walled-garden/ip") {
		ips = append(ips, r["dst-address"])
	}
	if !reflect.DeepEqual(ips, []string{"", "54.235.246.94"}) { // the dynamic copy stays, RouterOS removes it itself
		t.Fatalf("walled garden ip: %v", ips)
	}
	if f.Rows("/interface/wireless")[0]["mode"] != "station" {
		t.Fatal("nothing else is touched")
	}
}

func TestFingerprintMatchesDjangoAndChangesWhenTheServerMoves(t *testing.T) {
	templateBodies.m["hotspot_login"] = cachedBody{defaultHotspotLogin, time.Now()} // no database needed
	rs := &Routers{Site: Site{URL: "https://54-235-246-94.sslip.io", WGPublicEndpoint: "54.235.246.94:51820"}}
	_, host, ip, digest, err := rs.hotspotTarget(context.Background(), "neraband-internet")
	if err != nil || host != "54-235-246-94.sslip.io" || ip != "54.235.246.94" {
		t.Fatalf("%s %s %v", host, ip, err)
	}
	// apps.routers.tasks.hotspot_target for the same settings and the default template
	if digest != "729de405b69215d6f8f82200b3c0f518" {
		t.Fatalf("fingerprint differs from Django's: %s", digest)
	}
	rs.Site = Site{URL: "https://50-16-18-94.sslip.io", WGPublicEndpoint: "50.16.18.94:51820"}
	if _, _, _, old, _ := rs.hotspotTarget(context.Background(), "neraband-internet"); old == digest {
		t.Fatal("moving the server must change the fingerprint")
	}
	ForgetTemplate("hotspot_login")
}

func TestWifiName(t *testing.T) {
	for in, want := range map[string]string{
		"  NeraBand   Internet ":                 "NeraBand Internet",
		"":                                       "Wi-Fi",
		"A very long provider name that goes on": "A very long provider name that g",
		"Café Wi-Fi ☕ with a long tail of words": "Café Wi-Fi ☕ with a long tail",
	} {
		if got := WifiName(in); got != want || len(got) > 32 {
			t.Errorf("WifiName(%q) = %q (%d bytes), want %q", in, got, len(got), want)
		}
	}
}

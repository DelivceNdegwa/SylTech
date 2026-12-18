package routeros_test

import (
	"errors"
	"testing"
	"time"

	. "syltech/internal/routeros"
	"syltech/internal/routeros/routerostest"
)

func router7() *routerostest.Router {
	return &routerostest.Router{
		User: "syltech", Password: "pw",
		Menus: map[string][]Row{
			"/system/resource/print": {{"board-name": "hAP ac2", "version": "7.17 (stable)", "architecture-name": "arm",
				"uptime": "3d4h", "cpu-load": "7", "total-memory": "134217728", "free-memory": "67108864"}},
			"/system/identity/print":    {{"name": "Baze Router"}},
			"/system/routerboard/print": {{"model": "RBD52G-5HacD2HnD", "serial-number": "HE1234"}},
			"/interface/ethernet/print": {{"name": "ether1", "running": "true"}, {"name": "ether2", "running": "false"}},
			"/interface/print": {
				{"name": "ether1", "type": "ether", "running": "true", "rx-byte": "1000", "tx-byte": "2000", "rx-error": "1", "tx-drop": "2"},
				{"name": "lo", "type": "loopback", "running": "true"},
				{"name": "syltech-wg", "type": "wg", "running": "true", "rx-byte": "5"},
			},
			"/ip/firewall/connection/tracking/print": {{"total-entries": "120"}},
			"/interface/wireless/print": {{".id": "*1", "name": "wlan1", "ssid": "Neraband WIFI", "mode": "ap-bridge",
				"disabled": "false", "running": "true", "band": "2ghz-b/g/n"}},
		},
		Counts:  map[string]int{"/ppp/active/print": 3, "/ip/hotspot/active/print": 5, "/ip/dhcp-server/lease/print": 2, "/interface/wireless/registration-table/print": 4},
		Missing: map[string]bool{"/interface/wifi/registration-table/print": true, "/interface/wifi/print": true},
	}
}

func TestReadInfoFromARouter(t *testing.T) {
	f := router7()
	c, err := Dial(f.Listen(t), "syltech", "pw", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	info, err := ReadInfo(c)
	if err != nil {
		t.Fatal(err)
	}
	if info.Identity != "Baze Router" || info.Model != "RBD52G-5HacD2HnD" || info.Version != "7.17 (stable)" ||
		*info.CPULoad != 7 || *info.MemoryFree != 67108864 || info.Serial != "HE1234" {
		t.Fatalf("info: %+v", info)
	}
	if len(info.Ports) != 2 || !info.Ports[0].Running || info.Ports[1].Running {
		t.Fatalf("ports: %+v", info.Ports)
	}
	want := Clients{PPPoE: 3, Hotspot: 5, DHCP: 2, Wireless: 4} // wifi menu missing: falls back to wireless
	if info.Counters.Clients != want || info.Counters.Connections != 120 {
		t.Fatalf("counters: %+v", info.Counters)
	}
	if len(info.Counters.Interfaces) != 2 || info.Counters.Interfaces[0].Errors != 1 || info.Counters.Interfaces[0].Drops != 2 {
		t.Fatalf("interfaces (loopback skipped): %+v", info.Counters.Interfaces)
	}
	if len(info.Radios) != 1 || info.Radios[0].SSID != "Neraband WIFI" || info.Radios[0].Menu != "wireless" {
		t.Fatalf("radios: %+v", info.Radios)
	}
}

func TestCHRWithoutRouterboardOrWifi(t *testing.T) {
	f := router7()
	f.Missing["/system/routerboard/print"] = true
	f.Missing["/interface/wireless/print"] = true
	f.Missing["/interface/wireless/registration-table/print"] = true
	c, err := Dial(f.Listen(t), "syltech", "pw", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	info, err := ReadInfo(c)
	if err != nil {
		t.Fatal(err)
	}
	if info.Model != "hAP ac2" || info.Counters.Clients.Wireless != 0 || len(info.Radios) != 0 {
		t.Fatalf("model falls back to board name, no Wi-Fi: %+v", info)
	}
}

func TestLoginErrors(t *testing.T) {
	addr := router7().Listen(t)
	if _, err := Dial(addr, "syltech", "wrong", time.Second); !errors.Is(err, ErrAuth) {
		t.Fatalf("wrong password: %v", err)
	}
	if _, err := Dial("127.0.0.1:1", "syltech", "pw", 300*time.Millisecond); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("nothing listening: %v", err)
	}
}

// --- snapshots: the cases in apps/routers/tests.py ---

func counters(rx, tx, err, wgRx int64) Counters {
	return Counters{Clients: Clients{PPPoE: 3, Hotspot: 5, DHCP: 2, Wireless: 4}, Connections: 120, Interfaces: []Iface{
		{Name: "ether1", Type: "ether", Running: true, RxByte: rx, TxByte: tx, Errors: err},
		{Name: "syltech-wg", Type: "wg", Running: true, RxByte: wgRx},
	}}
}

func at(s int64) time.Time { return time.Unix(s, 0) }

func TestSnapshotRatesErrorsAndTunnelExcluded(t *testing.T) {
	first := BuildSnapshot(counters(1_000, 2_000, 0, 0), nil, at(1000))
	if first.RxBps != 0 || first.Clients["total"] != 14 {
		t.Fatalf("first: %+v", first)
	}
	second := BuildSnapshot(counters(1_000+7_500_000, 2_000+750_000, 3, 9_999_999), &first, at(1060))
	if second.RxBps != 1_000_000 || second.TxBps != 100_000 || second.ErrorsDelta != 3 || second.Connections != 120 {
		t.Fatalf("second: %+v", second)
	}
}

func TestTunnelErrorsDoNotCountAgainstHealth(t *testing.T) {
	withWGErrors := func(n int64) Counters { c := counters(0, 0, 0, 0); c.Interfaces[1].Errors = n; return c }
	first := BuildSnapshot(withWGErrors(500), nil, at(1000))
	second := BuildSnapshot(withWGErrors(504), &first, at(1060))
	if second.ErrorsDelta != 0 || second.ErrorsTotal != 0 || second.TunnelErrorsDelta != 4 {
		t.Fatalf("%+v", second)
	}
}

func TestSnapshotHandlesCounterResetAfterReboot(t *testing.T) {
	first := BuildSnapshot(counters(9_000_000, 9_000_000, 50, 0), nil, at(1000))
	after := BuildSnapshot(counters(10, 10, 0, 0), &first, at(1060))
	if after.RxBps != 0 || after.ErrorsDelta != 0 {
		t.Fatalf("%+v", after)
	}
}

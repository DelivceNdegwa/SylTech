package routeros

import (
	"strconv"
	"time"
)

// Info is what verify records about a router (same fields as apps/routers/routeros.RouterInfo).
type Info struct {
	Identity, BoardName, Model, Serial, Version, Architecture, Uptime string
	CPULoad, MemoryTotal, MemoryFree                                  *int64
	Ports                                                             []Port
	Counters                                                          Counters
	Radios                                                            []Radio
}

type Port struct {
	Name    string `json:"name"`
	Running bool   `json:"running"`
}

type Clients struct {
	PPPoE    int `json:"pppoe"`
	Hotspot  int `json:"hotspot"`
	DHCP     int `json:"dhcp"`
	Wireless int `json:"wireless"`
}

type Iface struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Running bool   `json:"running"`
	RxByte  int64  `json:"rx_byte"`
	TxByte  int64  `json:"tx_byte"`
	Errors  int64  `json:"errors"`
	Drops   int64  `json:"drops"`
}

type Counters struct {
	Clients     Clients
	Connections int
	Interfaces  []Iface
}

// Radio is one Wi-Fi interface, from /interface/wireless (RouterOS 6, older radios on 7) or /interface/wifi.
type Radio struct {
	ID       string `json:"id"`
	Menu     string `json:"menu"`
	Name     string `json:"name"`
	SSID     string `json:"ssid"`
	Mode     string `json:"mode"`
	Disabled bool   `json:"disabled"`
	Running  bool   `json:"running"`
	Band     string `json:"band"`
}

func num(s string) int64 {
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}

func optNum(r Row, k string) *int64 {
	v, ok := r[k]
	if !ok {
		return nil
	}
	n := num(v)
	return &n
}

// ReadInfo reads everything verify needs in one session. Only a failing connection is an error; menus a router
// doesn't have (CHR has no routerboard, no Wi-Fi package, ...) just come back empty.
func ReadInfo(c *Client) (Info, error) {
	res, err := c.First("/system/resource")
	if err != nil {
		return Info{}, err
	}
	ident, err := c.First("/system/identity")
	if err != nil {
		return Info{}, err
	}
	board, err := c.First("/system/routerboard")
	if err != nil && !IsTrap(err) {
		return Info{}, err
	}
	var ports []Port
	eth, err := c.Print("/interface/ethernet")
	if err != nil && !IsTrap(err) {
		return Info{}, err
	}
	for _, e := range eth {
		if len(ports) == 16 {
			break
		}
		ports = append(ports, Port{Name: e["name"], Running: e.Bool("running")})
	}
	counters, err := ReadCounters(c)
	if err != nil {
		return Info{}, err
	}
	radios, err := ReadRadios(c)
	if err != nil {
		return Info{}, err
	}
	model := board["model"]
	if model == "" {
		model = res["board-name"]
	}
	return Info{
		Identity: ident["name"], BoardName: res["board-name"], Model: model, Serial: board["serial-number"],
		Version: res["version"], Architecture: res["architecture-name"], Uptime: res["uptime"],
		CPULoad: optNum(res, "cpu-load"), MemoryTotal: optNum(res, "total-memory"), MemoryFree: optNum(res, "free-memory"),
		Ports: ports, Counters: counters, Radios: radios,
	}, nil
}

// count is Count with a missing menu (package not installed) reported as ok=false.
func count(c *Client, menu string) (n int, ok bool, err error) {
	n, err = c.Count(menu)
	if IsTrap(err) {
		return 0, false, nil
	}
	return n, err == nil, err
}

func ReadCounters(c *Client) (Counters, error) {
	var out Counters
	wifi, ok, err := count(c, "/interface/wifi/registration-table")
	if err != nil {
		return out, err
	}
	if !ok {
		if wifi, _, err = count(c, "/interface/wireless/registration-table"); err != nil {
			return out, err
		}
	}
	out.Clients.Wireless = wifi
	if ct, err := c.First("/ip/firewall/connection/tracking"); err == nil {
		out.Connections = int(num(ct["total-entries"]))
	} else if !IsTrap(err) {
		return out, err
	}
	ifaces, err := c.Print("/interface", "=stats=yes")
	if err != nil && !IsTrap(err) {
		return out, err
	}
	for _, i := range ifaces {
		if i["type"] == "loopback" || i["name"] == "lo" {
			continue
		}
		out.Interfaces = append(out.Interfaces, Iface{
			Name: i["name"], Type: i["type"], Running: i.Bool("running"),
			RxByte: num(i["rx-byte"]), TxByte: num(i["tx-byte"]),
			Errors: num(i["rx-error"]) + num(i["tx-error"]), Drops: num(i["rx-drop"]) + num(i["tx-drop"]),
		})
		if len(out.Interfaces) == 24 {
			break
		}
	}
	for menu, dst := range map[string]*int{"/ppp/active": &out.Clients.PPPoE, "/ip/hotspot/active": &out.Clients.Hotspot,
		"/ip/dhcp-server/lease": &out.Clients.DHCP} {
		if *dst, _, err = count(c, menu); err != nil {
			return out, err
		}
	}
	return out, nil
}

func ReadRadios(c *Client) ([]Radio, error) {
	var out []Radio
	rows, err := c.Print("/interface/wireless")
	if err != nil && !IsTrap(err) {
		return nil, err
	}
	for _, r := range rows {
		out = append(out, Radio{ID: r[".id"], Menu: "wireless", Name: r["name"], SSID: r["ssid"], Mode: r["mode"],
			Disabled: r.Bool("disabled"), Running: r.Bool("running"), Band: r["band"]})
	}
	rows, err = c.Print("/interface/wifi")
	if err != nil && !IsTrap(err) {
		return nil, err
	}
	for _, r := range rows {
		ssid, ok := r["configuration.ssid"]
		if !ok {
			ssid = r["ssid"]
		}
		mode, ok := r["configuration.mode"]
		if !ok {
			if mode, ok = r["mode"]; !ok {
				mode = "ap"
			}
		}
		out = append(out, Radio{ID: r[".id"], Menu: "wifi", Name: r["name"], SSID: ssid, Mode: mode,
			Disabled: r.Bool("disabled"), Running: r.Bool("running"), Band: r["channel.band"]})
	}
	if len(out) > 8 {
		out = out[:8]
	}
	return out, nil
}

// Snapshot is what the dashboard shows for a router: rates and deltas from two readings (apps/routers/stats.py).
type Snapshot struct {
	SampledAt         float64         `json:"sampled_at"`
	Clients           map[string]int  `json:"clients"`
	Connections       int             `json:"connections"`
	RxBps             int64           `json:"rx_bps"`
	TxBps             int64           `json:"tx_bps"`
	ErrorsTotal       int64           `json:"errors_total"`
	ErrorsDelta       int64           `json:"errors_delta"`
	TunnelErrorsDelta int64           `json:"tunnel_errors_delta"`
	Interfaces        []SnapshotIface `json:"interfaces"`
}

type SnapshotIface struct {
	Iface
	RxBps       int64 `json:"rx_bps"`
	TxBps       int64 `json:"tx_bps"`
	ErrorsDelta int64 `json:"errors_delta"`
}

// TunnelIface is Syltech's management tunnel on the router: its harmless tx errors don't count against health.
const TunnelIface = "syltech-wg"

// BuildSnapshot turns raw counters into rates against the previous snapshot (nil, or older than 15 minutes or
// closer than 5 s: no rates this time). Counters reset on reboot, so a drop counts as zero, not as traffic.
func BuildSnapshot(c Counters, prev *Snapshot, now time.Time) Snapshot {
	t := float64(now.UnixNano()) / 1e9
	before := map[string]SnapshotIface{}
	var dt float64
	if prev != nil {
		for _, i := range prev.Interfaces {
			before[i.Name] = i
		}
		dt = t - prev.SampledAt
	}
	rates := prev != nil && dt >= 5 && dt <= 900
	s := Snapshot{SampledAt: t, Connections: c.Connections, Interfaces: []SnapshotIface{}, Clients: map[string]int{
		"pppoe": c.Clients.PPPoE, "hotspot": c.Clients.Hotspot, "dhcp": c.Clients.DHCP, "wireless": c.Clients.Wireless,
		"total": c.Clients.PPPoE + c.Clients.Hotspot + c.Clients.DHCP + c.Clients.Wireless,
	}}
	for _, i := range c.Interfaces {
		si := SnapshotIface{Iface: i}
		if p, ok := before[i.Name]; ok && rates {
			si.RxBps = int64(float64(max(i.RxByte-p.RxByte, 0)) * 8 / dt)
			si.TxBps = int64(float64(max(i.TxByte-p.TxByte, 0)) * 8 / dt)
			si.ErrorsDelta = max((i.Errors+i.Drops)-(p.Errors+p.Drops), 0)
		}
		s.Interfaces = append(s.Interfaces, si)
		if i.Name == TunnelIface {
			s.TunnelErrorsDelta += si.ErrorsDelta
			continue
		}
		s.ErrorsTotal += i.Errors + i.Drops
		s.ErrorsDelta += si.ErrorsDelta
		s.RxBps += si.RxBps
		s.TxBps += si.TxBps
	}
	return s
}

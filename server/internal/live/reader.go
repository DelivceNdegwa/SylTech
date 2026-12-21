// Package live watches who is online on every router (apps/devices): once a minute it reads each router's
// sessions, matches them to customers, applies the rules and opens or closes customer issues. The live picture is
// kept in memory (it's thrown away when the next reading arrives) and served to the dashboard; only issues go to
// the database.
package live

import (
	"regexp"
	"strconv"
	"strings"

	ros "syltech/internal/routeros"
)

// Readings is one router's live picture, the same whether it came from a router or the demo generator.
type Readings struct {
	PPP     []PPP
	Hotspot []Hotspot
	Radios  map[string]Radio  // by MAC
	Leases  map[string]string // MAC -> DHCP host name
	Queues  map[string]Queue  // by login
	Cookies []Cookie
}

type PPP struct {
	Name, MAC, IP string
	Uptime        int
}

type Hotspot struct {
	User, MAC, IP string
	Uptime, Idle  int
}

type Radio struct {
	Signal *int
	AP     string
}

type Queue struct{ DownBps, CapBps, DownBytes, UpBytes, UpBps int64 }

type Cookie struct{ User, MAC string }

var dur = regexp.MustCompile(`(\d+)([wdhms])`)

var unit = map[string]int{"w": 604800, "d": 86400, "h": 3600, "m": 60, "s": 1}

// Seconds reads RouterOS durations: "1w2d3h4m5s", "00:12:30" or "3h4m".
func Seconds(v string) int {
	if strings.Contains(v, ":") && !dur.MatchString(v) {
		parts := strings.Split(v, ":")
		n := make([]int, 0, 3)
		for _, p := range parts {
			x, _ := strconv.Atoi(p)
			n = append(n, x)
		}
		for len(n) < 3 {
			n = append([]int{0}, n...)
		}
		k := len(n)
		return n[k-3]*3600 + n[k-2]*60 + n[k-1]
	}
	total := 0
	for _, m := range dur.FindAllStringSubmatch(v, -1) {
		x, _ := strconv.Atoi(m[1])
		total += x * unit[m[2]]
	}
	return total
}

var number = regexp.MustCompile(`-?\d+`)

// DBm: "-63", "-63dBm@6Mbps" or "-63,-65" (per chain) -> the first number.
func DBm(v string) *int {
	m := number.FindString(v)
	if m == "" {
		return nil
	}
	x, _ := strconv.Atoi(m)
	return &x
}

func bps(v string) int64 {
	v = strings.ToLower(strings.TrimSpace(v))
	mult := 1.0
	if v != "" {
		switch v[len(v)-1] {
		case 'k':
			mult = 1e3
		case 'm':
			mult = 1e6
		case 'g':
			mult = 1e9
		}
	}
	f, err := strconv.ParseFloat(strings.TrimRight(v, "kmg"), 64)
	if err != nil {
		return 0
	}
	return int64(f * mult)
}

// RatePair: a simple queue's "upload/download" in bits/s (customer's side), e.g. "120000/2400000".
func RatePair(v string) (up, down int64) {
	a, b, ok := strings.Cut(v, "/")
	if !ok {
		return 0, 0
	}
	b, _, _ = strings.Cut(b, "/")
	return bps(a), bps(b)
}

func bytePair(v string) (up, down int64) {
	a, b, ok := strings.Cut(v, "/")
	if !ok {
		return 0, 0
	}
	b, _, _ = strings.Cut(b, "/")
	x, e1 := strconv.ParseInt(a, 10, 64)
	y, e2 := strconv.ParseInt(b, 10, 64)
	if e1 != nil || e2 != nil {
		return 0, 0
	}
	return x, y
}

// list reads a menu asking only for the fields used; a menu the router doesn't have yields nothing.
func list(c *ros.Client, menu, props string) ([]ros.Row, error) {
	r, err := c.Print(menu, "=.proplist="+props)
	if ros.IsTrap(err) {
		return nil, nil
	}
	return r, err
}

// Read takes a router's live picture in one session.
func Read(c *ros.Client) (Readings, error) {
	out := Readings{Radios: map[string]Radio{}, Leases: map[string]string{}, Queues: map[string]Queue{}}
	rows, err := list(c, "/ppp/active", "name,caller-id,address,uptime,service")
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		if s := r["service"]; s != "" && s != "pppoe" {
			continue // not VPN logins (the Syltech tunnel, site links)
		}
		out.PPP = append(out.PPP, PPP{r["name"], strings.ToUpper(r["caller-id"]), r["address"], Seconds(r["uptime"])})
	}
	if rows, err = list(c, "/ip/hotspot/active", "user,mac-address,address,uptime,idle-time"); err != nil {
		return out, err
	}
	for _, r := range rows {
		out.Hotspot = append(out.Hotspot, Hotspot{r["user"], strings.ToUpper(r["mac-address"]), r["address"],
			Seconds(r["uptime"]), Seconds(r["idle-time"])})
	}
	if rows, err = list(c, "/interface/wifi/registration-table", "mac-address,interface,signal,uptime"); err != nil {
		return out, err
	}
	if len(rows) == 0 { // RouterOS 6 / older wireless package
		if rows, err = list(c, "/interface/wireless/registration-table", "mac-address,interface,signal-strength,uptime"); err != nil {
			return out, err
		}
	}
	for _, r := range rows {
		sig := r["signal"]
		if sig == "" {
			sig = r["signal-strength"]
		}
		out.Radios[strings.ToUpper(r["mac-address"])] = Radio{DBm(sig), r["interface"]}
	}
	if rows, err = list(c, "/ip/dhcp-server/lease", "mac-address,host-name"); err != nil {
		return out, err
	}
	for _, r := range rows {
		out.Leases[strings.ToUpper(r["mac-address"])] = r["host-name"]
	}
	if rows, err = list(c, "/queue/simple", "name,rate,max-limit,bytes"); err != nil {
		return out, err
	}
	for _, r := range rows {
		name := r["name"]
		if strings.HasPrefix(name, "<") && strings.HasSuffix(name, ">") { // dynamic: <pppoe-USER> or <hotspot-USER>
			name = name[1 : len(name)-1]
			if _, after, ok := strings.Cut(name, "-"); ok {
				name = after
			}
		}
		up, down := RatePair(r["rate"]) // a simple queue's target uploads first: "upload/download"
		_, limit := RatePair(r["max-limit"])
		upB, downB := bytePair(r["bytes"])
		out.Queues[name] = Queue{DownBps: down, CapBps: limit, DownBytes: downB, UpBytes: upB, UpBps: up}
	}
	// who signed in on which phone lately: links a phone to its login even when its session ended between readings
	if rows, err = list(c, "/ip/hotspot/cookie", "user,mac-address"); err != nil {
		return out, err
	}
	for _, r := range rows {
		out.Cookies = append(out.Cookies, Cookie{r["user"], strings.ToUpper(r["mac-address"])})
	}
	return out, nil
}

var makers = []struct {
	re   *regexp.Regexp
	name string
}{ // first match wins
	{regexp.MustCompile(`galaxy|samsung|^sm-`), "Samsung"}, {regexp.MustCompile(`iphone|ipad|macbook|imac|apple`), "Apple"},
	{regexp.MustCompile(`tecno`), "Tecno"}, {regexp.MustCompile(`infinix`), "Infinix"}, {regexp.MustCompile(`itel`), "itel"},
	{regexp.MustCompile(`redmi|xiaomi|poco|^mi-`), "Xiaomi"}, {regexp.MustCompile(`huawei|honor`), "Huawei"},
	{regexp.MustCompile(`oppo`), "Oppo"}, {regexp.MustCompile(`vivo`), "Vivo"}, {regexp.MustCompile(`realme`), "Realme"},
	{regexp.MustCompile(`nokia`), "Nokia"}, {regexp.MustCompile(`pixel`), "Google"}, {regexp.MustCompile(`oneplus`), "OnePlus"},
	{regexp.MustCompile(`motorola|moto`), "Motorola"}, {regexp.MustCompile(`hp-|hewlett`), "HP"},
	{regexp.MustCompile(`lenovo`), "Lenovo"}, {regexp.MustCompile(`dell`), "Dell"},
	{regexp.MustCompile(`desktop-|laptop-|win-`), "Windows PC"}, {regexp.MustCompile(`tv|bravia|roku`), "TV"},
	{regexp.MustCompile(`android`), "Android phone"},
}

var dashes = regexp.MustCompile(`[-_]+`)

// Maker guesses the maker from the host name the device announces (never from a private MAC).
func Maker(hostname string) string {
	h := strings.ToLower(hostname)
	for _, m := range makers {
		if m.re.MatchString(h) {
			return m.name
		}
	}
	return ""
}

// PrivateMAC: locally administered (randomised) MACs have the second bit of the first byte set: x2, x6, xA, xE.
func PrivateMAC(mac string) bool {
	return len(mac) >= 2 && strings.ContainsRune("26AE", rune(strings.ToUpper(mac)[1]))
}

// DeviceName is the host name made readable, at most 40 characters.
func DeviceName(hostname string) string {
	name := strings.TrimSpace(dashes.ReplaceAllString(hostname, " "))
	if r := []rune(name); len(r) > 40 {
		name = string(r[:40])
	}
	return name
}

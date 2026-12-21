package routers

// Hotspot and PPPoE setup on a router, over the RouterOS API (apps/routers/routeros.py). Both check first and
// step aside when something is already in use; on any error they remove what they added.

import (
	"errors"
	"fmt"
	"strings"
	"time"

	ros "syltech/internal/routeros"
)

const (
	hsNet     = "10.5.50"
	hsComment = "Syltech hotspot"

	pppoeComment = "Syltech PPPoE"
	pppoePool    = "syltech-pppoe"
	pppoeLocal   = "10.20.0.1"
	pppoeRange   = "10.20.0.10-10.20.15.254" // about 4,000 home customers per router
	pppoeNet     = "10.20.0.0/20"
)

// Result is what a setup did: state is ready, existing (PPPoE only), skipped or failed.
type Result struct{ State, Note string }

// rows lists a menu, treating a menu the router doesn't have as empty.
func rows(c *ros.Client, menu string) ([]ros.Row, error) {
	r, err := c.Print(menu)
	if ros.IsTrap(err) {
		return nil, nil
	}
	return r, err
}

func any_(rs []ros.Row, f func(ros.Row) bool) bool {
	for _, r := range rs {
		if f(r) {
			return true
		}
	}
	return false
}

// hotspotBlocker says why Syltech shouldn't set up a hotspot here ("" = it can). Nothing is changed.
func hotspotBlocker(c *ros.Client) (string, error) {
	hs, err := rows(c, "/ip/hotspot")
	if err != nil {
		return "", err
	}
	if len(hs) > 0 {
		return "This router already has a hotspot, so Syltech left it as it is.", nil
	}
	radios, err := c.Print("/interface/wireless")
	if err != nil && !ros.IsTrap(err) {
		return "", err
	}
	var wlan ros.Row
	for _, r := range radios {
		if r["name"] == "wlan1" {
			wlan = r
		}
	}
	if wlan == nil {
		newer, err := rows(c, "/interface/wifi")
		if err != nil {
			return "", err
		}
		if len(newer) > 0 {
			return "This router's Wi-Fi uses RouterOS 7's newer Wi-Fi menu, which Syltech can't set up as a hotspot yet.", nil
		}
		return "This router has no Wi-Fi radio (wlan1), so there's no hotspot to set up. Home (PPPoE) customers work as normal.", nil
	}
	ports, err := rows(c, "/interface/bridge/port")
	if err != nil {
		return "", err
	}
	if any_(ports, func(p ros.Row) bool { return p["interface"] == "wlan1" }) {
		return "wlan1 is part of a bridge (your own network), so Syltech didn't turn it into a hotspot.", nil
	}
	addrs, err := rows(c, "/ip/address")
	if err != nil {
		return "", err
	}
	if any_(addrs, func(a ros.Row) bool { return a["interface"] == "wlan1" }) {
		return "wlan1 already has an address (it's in use), so Syltech didn't turn it into a hotspot.", nil
	}
	clients, err := rows(c, "/ip/dhcp-client")
	if err != nil {
		return "", err
	}
	if any_(clients, func(d ros.Row) bool { return d["interface"] == "wlan1" }) || (wlan["mode"] == "station" && wlan.Bool("running")) {
		return "wlan1 is how this router connects to the internet, so Syltech left it alone.", nil
	}
	if any_(addrs, func(a ros.Row) bool { return strings.HasPrefix(a["address"], hsNet+".") }) {
		return "The " + hsNet + ".x network is already used on this router, so Syltech didn't add a hotspot.", nil
	}
	return "", nil
}

// removeHotspot undoes everything the hotspot setup adds (named "syltech…" or commented "Syltech hotspot").
func removeHotspot(c *ros.Client) {
	for _, t := range [][3]string{{"/ip/hotspot", "name", "syltech"}, {"/ip/hotspot/profile", "name", "syltech"},
		{"/ip/dhcp-server", "name", "syltech-hs"}, {"/ip/pool", "name", "syltech-hs"}} {
		rs, _ := rows(c, t[0])
		for _, r := range rs {
			if r[t[1]] == t[2] {
				_ = c.Remove(t[0], r[".id"])
			}
		}
	}
	for _, menu := range []string{"/ip/hotspot/walled-garden", "/ip/hotspot/walled-garden/ip", "/ip/dhcp-server/network",
		"/ip/firewall/nat", "/ip/firewall/filter", "/ip/address"} {
		rs, _ := rows(c, menu)
		for _, r := range rs {
			if r["comment"] == hsComment {
				_ = c.Remove(menu, r[".id"])
			}
		}
	}
}

func loginPage(c *ros.Client) (ros.Row, error) {
	files, err := c.Print("/file")
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if strings.HasSuffix(f["name"], "hotspot/login.html") {
			return f, nil
		}
	}
	return nil, nil
}

// refreshHotspot points a hotspot Syltech built earlier (e.g. from a previous server) at this server: its sign-in
// page and allowed sites. Only touches what Syltech added; customers stay connected.
func refreshHotspot(c *ros.Client, page, siteHost, serverIP string) Result {
	fail := func(err error) Result { return Result{"failed", fmt.Sprintf("Updating the hotspot failed (%v).", err)} }
	for _, w := range []struct{ menu, key, want string }{
		{"/ip/hotspot/walled-garden", "dst-host", siteHost}, {"/ip/hotspot/walled-garden/ip", "dst-address", serverIP},
	} {
		all, err := c.Print(w.menu)
		if err != nil {
			return fail(err)
		}
		var mine []ros.Row // RouterOS lists its own dynamic copies too (same comment, can't be removed): leave them
		for _, r := range all {
			if r["comment"] == hsComment && r["dynamic"] != "true" {
				mine = append(mine, r)
			}
		}
		if w.want != "" && len(mine) == 1 && mine[0][w.key] == w.want {
			continue
		}
		for _, r := range mine {
			if err := c.Remove(w.menu, r[".id"]); err != nil {
				return fail(err)
			}
		}
		if w.want == "" {
			continue
		}
		a := ros.A(w.key, w.want, "comment", hsComment)
		if w.key == "dst-address" {
			a = ros.A("action", "accept", w.key, w.want, "comment", hsComment)
		}
		if _, err := c.Add(w.menu, a); err != nil {
			return fail(err)
		}
	}
	f, err := loginPage(c)
	if err != nil {
		return fail(err)
	}
	if f == nil {
		return Result{"failed", "The hotspot's sign-in page is missing on the router, so it couldn't be pointed at Syltech."}
	}
	if err := c.Set("/file", f[".id"], ros.A("contents", page)); err != nil {
		return fail(err)
	}
	return Result{"ready", "Hotspot ready: this router's existing Syltech hotspot now sends customers to your current sign-in page."}
}

// SetupHotspot turns the router's free wlan1 into an open Wi-Fi called ssid with a hotspot whose sign-in page
// (page) sends customers to the ISP's Syltech page. Connection errors come back as err; everything else is a
// Result.
func SetupHotspot(c *ros.Client, ssid, page, siteHost, serverIP string) (Result, error) {
	hs, err := rows(c, "/ip/hotspot")
	if err != nil {
		return Result{}, err
	}
	if any_(hs, func(h ros.Row) bool { return h["name"] == "syltech" }) {
		return refreshHotspot(c, page, siteHost, serverIP), nil
	}
	blocker, err := hotspotBlocker(c)
	if err != nil || blocker != "" {
		return Result{"skipped", blocker}, err
	}
	wl, err := c.Print("/interface/wireless")
	if err != nil {
		return Result{}, err
	}
	var wlan ros.Row
	for _, r := range wl {
		if r["name"] == "wlan1" {
			wlan = r
		}
	}
	var was ros.Attrs // wlan1 exactly as it was, to put back on failure
	for _, k := range []string{"mode", "ssid", "security-profile", "disabled"} {
		if v, ok := wlan[k]; ok {
			was = append(was, ros.A(k, v)...)
		}
	}
	step := func() error {
		profiles, err := c.Print("/interface/wireless/security-profiles")
		if err != nil {
			return err
		}
		if !any_(profiles, func(p ros.Row) bool { return p["name"] == "syltech-open" }) {
			if _, err := c.Add("/interface/wireless/security-profiles", ros.A("name", "syltech-open", "mode", "none", "comment", hsComment)); err != nil {
				return err
			}
		}
		cm := []string{"comment", hsComment}
		adds := []struct {
			menu string
			a    ros.Attrs
		}{
			{"/ip/address", ros.A(append([]string{"address", hsNet + ".1/24", "interface", "wlan1"}, cm...)...)},
			{"/ip/pool", ros.A(append([]string{"name", "syltech-hs", "ranges", hsNet + ".10-" + hsNet + ".250"}, cm...)...)},
			{"/ip/dhcp-server", ros.A("name", "syltech-hs", "interface", "wlan1", "address-pool", "syltech-hs", "lease-time", "1h", "disabled", "no")},
			{"/ip/dhcp-server/network", ros.A(append([]string{"address", hsNet + ".0/24", "gateway", hsNet + ".1", "dns-server", hsNet + ".1"}, cm...)...)},
		}
		if err := c.Set("/interface/wireless", wlan[".id"], ros.A("mode", "ap-bridge", "ssid", ssid, "security-profile", "syltech-open", "disabled", "no")); err != nil {
			return err
		}
		for _, a := range adds {
			if _, err := c.Add(a.menu, a.a); err != nil {
				return err
			}
		}
		if err := c.Set("/ip/dns", "", ros.A("allow-remote-requests", "yes")); err != nil {
			return err
		}
		// customers need the router's DNS; the internet side must not get it (no open resolver)
		wan, err := rows(c, "/ip/dhcp-client")
		if err != nil {
			return err
		}
		for _, d := range wan {
			for _, proto := range []string{"udp", "tcp"} {
				if _, err := c.Add("/ip/firewall/filter", ros.A(append([]string{"chain", "input", "protocol", proto, "action", "drop",
					"in-interface", d["interface"], "dst-port", "53"}, cm...)...)); err != nil {
					return err
				}
			}
		}
		more := []struct {
			menu string
			a    ros.Attrs
		}{
			{"/ip/firewall/nat", ros.A(append([]string{"chain", "srcnat", "action", "masquerade", "src-address", hsNet + ".0/24"}, cm...)...)},
			{"/ip/hotspot/profile", ros.A("name", "syltech", "hotspot-address", hsNet+".1", "dns-name", "login.wifi",
				"login-by", "mac,http-chap,http-pap,cookie,mac-cookie", "mac-auth-mode", "mac-as-username", "html-directory", "hotspot")},
			{"/ip/hotspot", ros.A("name", "syltech", "interface", "wlan1", "profile", "syltech", "address-pool", "syltech-hs", "disabled", "no")},
		}
		if siteHost != "" {
			more = append(more, struct {
				menu string
				a    ros.Attrs
			}{"/ip/hotspot/walled-garden", ros.A(append([]string{"dst-host", siteHost}, cm...)...)})
		}
		if serverIP != "" {
			more = append(more, struct {
				menu string
				a    ros.Attrs
			}{"/ip/hotspot/walled-garden/ip", ros.A(append([]string{"action", "accept", "dst-address", serverIP}, cm...)...)})
		}
		for _, a := range more {
			if _, err := c.Add(a.menu, a.a); err != nil {
				return err
			}
		}
		// the hotspot writes its pages a moment after it's created; then point the sign-in page at Syltech
		for range 10 {
			f, err := loginPage(c)
			if err != nil {
				return err
			}
			if f != nil {
				return c.Set("/file", f[".id"], ros.A("contents", page))
			}
			time.Sleep(time.Second)
		}
		return fmt.Errorf("the hotspot's sign-in page didn't appear")
	}
	if err := step(); err != nil {
		if errors.Is(err, ros.ErrUnreachable) { // nothing can be undone over a dead connection: say so, try again later
			return Result{"failed", "Syltech couldn't reach the router to finish the hotspot; it tries again when the router is back."}, nil
		}
		removeHotspot(c)
		if len(was) > 0 {
			_ = c.Set("/interface/wireless", wlan[".id"], was)
		}
		profiles, _ := rows(c, "/interface/wireless/security-profiles")
		for _, p := range profiles {
			if p["name"] == "syltech-open" {
				_ = c.Remove("/interface/wireless/security-profiles", p[".id"])
			}
		}
		return Result{"failed", fmt.Sprintf("Setting up the hotspot failed, so nothing was changed (%v).", err)}, nil
	}
	return Result{"ready", "Hotspot ready: customers join the Wi-Fi called \u201c" + ssid + "\u201d and get your sign-in page."}, nil
}

// wanInterfaces: how the router reaches the internet (never offer PPPoE to customers there).
func wanInterfaces(c *ros.Client) (map[string]bool, error) {
	wan := map[string]bool{}
	for _, menu := range []string{"/ip/dhcp-client", "/interface/pppoe-client"} {
		rs, err := rows(c, menu)
		if err != nil {
			return nil, err
		}
		for _, r := range rs {
			wan[r["interface"]] = true
		}
	}
	routes, err := rows(c, "/ip/route")
	if err != nil {
		return nil, err
	}
	for _, r := range routes {
		if r["dst-address"] != "0.0.0.0/0" || r["active"] == "false" {
			continue
		}
		gw := r["immediate-gw"]
		if gw == "" {
			gw = r["gateway-status"]
		}
		if _, iface, ok := strings.Cut(gw, "%"); ok { // RouterOS 7: "10.0.0.1%ether1"
			wan[strings.Fields(iface)[0]] = true
		} else if i := strings.LastIndex(gw, " via "); i >= 0 { // RouterOS 6: "10.0.0.1 reachable via  ether1"
			if f := strings.Fields(gw[i+5:]); len(f) > 0 {
				wan[f[0]] = true
			}
		}
	}
	delete(wan, "")
	return wan, nil
}

// pppoePorts: where customers' modems plug in, the router's LAN bridge, else its free Ethernet ports.
func pppoePorts(c *ros.Client) ([]string, error) {
	wan, err := wanInterfaces(c)
	if err != nil {
		return nil, err
	}
	ports, err := rows(c, "/interface/bridge/port")
	if err != nil {
		return nil, err
	}
	bridged := map[string]bool{}
	for _, p := range ports {
		bridged[p["interface"]] = true
	}
	bridges, err := rows(c, "/interface/bridge")
	if err != nil {
		return nil, err
	}
	for _, b := range bridges {
		name := b["name"]
		onWAN := any_(ports, func(p ros.Row) bool { return p["bridge"] == name && wan[p["interface"]] })
		if name != "" && !wan[name] && !onWAN && strings.HasPrefix(strings.ToLower(name), "bridge") {
			return []string{name}, nil
		}
	}
	eth, err := rows(c, "/interface/ethernet")
	if err != nil {
		return nil, err
	}
	var free []string
	for _, e := range eth {
		if n := e["name"]; n != "" && !wan[n] && !bridged[n] {
			free = append(free, n)
		}
	}
	return free, nil
}

func removePPPoE(c *ros.Client) {
	for _, t := range [][3]string{{"/interface/pppoe-server/server", "service-name", "syltech"},
		{"/ppp/profile", "name", "syltech-pppoe"}, {"/ip/pool", "name", pppoePool}} {
		rs, _ := rows(c, t[0])
		for _, r := range rs {
			if r[t[1]] == t[2] {
				_ = c.Remove(t[0], r[".id"])
			}
		}
	}
	for _, menu := range []string{"/ip/firewall/nat", "/ip/firewall/filter"} {
		rs, _ := rows(c, menu)
		for _, r := range rs {
			if r["comment"] == pppoeComment {
				_ = c.Remove(menu, r[".id"])
			}
		}
	}
}

// SetupPPPoE makes the router a PPPoE server for home customers. A router that already runs one is used as it is.
func SetupPPPoE(c *ros.Client) (Result, error) {
	servers, err := rows(c, "/interface/pppoe-server/server")
	if err != nil {
		return Result{}, err
	}
	if any_(servers, func(s ros.Row) bool { return s["service-name"] == "syltech" }) {
		var on []string
		for _, s := range servers {
			on = append(on, s["interface"])
		}
		return Result{"ready", "PPPoE is set up: home customers' modems connect on " + strings.Join(on, ", ") + "."}, nil
	}
	if len(servers) > 0 {
		return Result{"existing", "This router already runs a PPPoE server, so Syltech uses it as it is: home customers get the addresses its profile gives out."}, nil
	}
	addrs, err := rows(c, "/ip/address")
	if err != nil {
		return Result{}, err
	}
	if any_(addrs, func(a ros.Row) bool { return strings.HasPrefix(a["address"], "10.20.") }) {
		return Result{"skipped", "The 10.20.x network is already used on this router, so Syltech didn't add a PPPoE server. Set one up in WinBox (PPP → PPPoE Servers)."}, nil
	}
	ports, err := pppoePorts(c)
	if err != nil {
		return Result{}, err
	}
	if len(ports) == 0 {
		return Result{"skipped", "This router has no free LAN port for home customers' modems, so Syltech didn't add a PPPoE server. Set one up in WinBox (PPP → PPPoE Servers)."}, nil
	}
	step := func() error {
		if _, err := c.Add("/ip/pool", ros.A("name", pppoePool, "ranges", pppoeRange, "comment", pppoeComment)); err != nil {
			return err
		}
		if _, err := c.Add("/ppp/profile", ros.A("name", "syltech-pppoe", "local-address", pppoeLocal, "remote-address", pppoePool,
			"dns-server", pppoeLocal, "only-one", "yes")); err != nil {
			return err
		}
		for _, port := range ports {
			if _, err := c.Add("/interface/pppoe-server/server", ros.A("service-name", "syltech", "interface", port,
				"default-profile", "syltech-pppoe", "one-session-per-host", "yes", "authentication", "pap,chap,mschap2", "disabled", "no")); err != nil {
				return err
			}
		}
		if _, err := c.Add("/ip/firewall/nat", ros.A("chain", "srcnat", "action", "masquerade", "src-address", pppoeNet, "comment", pppoeComment)); err != nil {
			return err
		}
		if err := c.Set("/ip/dns", "", ros.A("allow-remote-requests", "yes")); err != nil {
			return err
		}
		wan, err := wanInterfaces(c) // customers use the router's DNS; the internet side must not
		if err != nil {
			return err
		}
		for w := range wan {
			for _, proto := range []string{"udp", "tcp"} {
				if _, err := c.Add("/ip/firewall/filter", ros.A("chain", "input", "protocol", proto, "action", "drop",
					"in-interface", w, "dst-port", "53", "comment", pppoeComment)); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := step(); err != nil {
		if errors.Is(err, ros.ErrUnreachable) {
			return Result{"failed", "Syltech couldn't reach the router to finish setting up PPPoE; run it again from the router page."}, nil
		}
		removePPPoE(c)
		return Result{"failed", fmt.Sprintf("Setting up PPPoE failed, so nothing was changed (%v).", err)}, nil
	}
	return Result{"ready", "PPPoE is set up: home customers' modems connect on " + strings.Join(ports, ", ") + "."}, nil
}

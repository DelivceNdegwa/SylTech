package routers

// Packages and subscribers on routers (apps/packages/mikrotik.py, apps/subscribers/mikrotik.py, packages/tasks.py).
//
// Every change in Django bumps routers_router.packages_changed_at, so a router whose packages_synced_at is older
// is out of date: that is the whole queue. A sync records when it started reading, so a change made while it runs
// leaves the router out of date and gets its own sync.
//
// Profiles: hotspot packages become /ip/hotspot/user/profile entries, PPPoE packages /ppp/profile entries.
// RouterOS profiles have no comment, so which ones Syltech made is kept in package_profiles
// ({kind: {package id: profile name}}) and only those are ever touched. Subscribers are marked by their comment
// "syltech:<id>". Expired or switched-off customers stay on the router disabled, and their live session is cut.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"syltech/internal/keyring"
	ros "syltech/internal/routeros"
)

const sample = "SAMPLE (seed_demo)" // apps.core.demo.SAMPLE: demo rows never go to a real router

var profileMenus = []struct{ kind, menu, label string }{
	{"hotspot", "/ip/hotspot/user/profile", "Hotspot"}, {"pppoe", "/ppp/profile", "PPPoE"},
}

type pkg struct {
	id, kind, name, pool             string
	shared                           int
	down, up                         int
	burstDown, burstUp, burstSeconds *int
}

// fmtRate is a RouterOS rate: 5000 -> "5M", 512 -> "512k" (MikroTik uses 1M = 1000k).
func fmtRate(kbps int) string {
	if kbps%1000 == 0 {
		return strconv.Itoa(kbps/1000) + "M"
	}
	return strconv.Itoa(kbps) + "k"
}

// RateLimit is a speed as RouterOS writes it (what the dashboard shows next to a speed profile).
func RateLimit(down, up int, burstDown, burstUp, burstSeconds *int) string {
	return pkg{down: down, up: up, burstDown: burstDown, burstUp: burstUp, burstSeconds: burstSeconds}.rateLimit()
}

// rateLimit: rx/tx from the router's side = upload/download; with burst, the threshold is 3/4 of the normal rate.
func (p pkg) rateLimit() string {
	base := fmtRate(p.up) + "/" + fmtRate(p.down)
	if p.burstDown == nil || p.burstUp == nil || p.burstSeconds == nil || *p.burstDown == 0 || *p.burstUp == 0 || *p.burstSeconds == 0 {
		return base
	}
	s := strconv.Itoa(*p.burstSeconds)
	return base + " " + fmtRate(*p.burstUp) + "/" + fmtRate(*p.burstDown) + " " +
		fmtRate(p.up*3/4) + "/" + fmtRate(p.down*3/4) + " " + s + "/" + s
}

func (p pkg) attrs() [][2]string {
	a := [][2]string{{"name", p.name}, {"rate-limit", p.rateLimit()}}
	if p.kind == "hotspot" {
		devices := strconv.Itoa(p.shared)
		if p.shared <= 0 { // no limit set on the package
			devices = "unlimited"
		}
		// a phone that signed in once is let back in by its MAC for 30 days (written as RouterOS prints it), so
		// turning Wi-Fi off and on, or walking out of range, doesn't send the customer back to the login page
		return append(a, [2]string{"shared-users", devices}, [2]string{"add-mac-cookie", "yes"},
			[2]string{"mac-cookie-timeout", "4w2d"})
	}
	a = append(a, [2]string{"only-one", "yes"}) // one live session per PPPoE login
	if p.pool != "" {
		a = append(a, [2]string{"remote-address", p.pool})
	}
	return a
}

// norm compares the way Django's sync does: RouterOS booleans as yes/no.
func norm(v string) string {
	switch v {
	case "true":
		return "yes"
	case "false":
		return "no"
	}
	return v
}

func flat(a [][2]string) ros.Attrs {
	out := make(ros.Attrs, 0, len(a))
	for _, kv := range a {
		out = append(out, "="+kv[0]+"="+kv[1])
	}
	return out
}

func firstLine(err error, n int) string {
	return truncate(strings.SplitN(strings.TrimPrefix(err.Error(), "router: "), "\n", 2)[0], n)
}

// pppDefaults: the addresses home customers get from this router's PPPoE server (its default profile).
func pppDefaults(c *ros.Client) (map[string]string, error) {
	servers, err := rows(c, "/interface/pppoe-server/server")
	if err != nil {
		return nil, err
	}
	var mine ros.Row
	for _, s := range servers {
		if s.Bool("disabled") {
			continue
		}
		if mine == nil || (s["service-name"] == "syltech" && mine["service-name"] != "syltech") {
			mine = s
		}
	}
	if mine == nil {
		return nil, nil
	}
	name := mine["default-profile"]
	if name == "" {
		name = "default"
	}
	profiles, err := rows(c, "/ppp/profile")
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, p := range profiles {
		if p["name"] == name {
			for _, k := range []string{"local-address", "remote-address", "dns-server"} {
				if p[k] != "" {
					out[k] = p[k]
				}
			}
			break
		}
	}
	return out, nil
}

// macCookieLogin adds "mac-cookie" to how each hotspot on the router lets people in (keeping what is there), so a
// device that signed in before is let back in without the login page. A router without the menu is left alone.
func macCookieLogin(c *ros.Client) error {
	list, err := c.Print("/ip/hotspot/profile")
	if ros.IsTrap(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, r := range list {
		by := r["login-by"]
		if by == "" || slices.Contains(strings.Split(by, ","), "mac-cookie") {
			continue
		}
		if err := c.Set("/ip/hotspot/profile", r[".id"], ros.A("login-by", by+",mac-cookie")); err != nil && !ros.IsTrap(err) {
			return err
		}
	}
	return nil
}

// syncProfiles makes the router's Syltech profiles match pkgs, updating managed as it goes. Problems are
// returned (empty = all good); err means the connection failed.
func syncProfiles(c *ros.Client, mode string, pkgs []pkg, managed map[string]map[string]string) ([]string, error) {
	var problems []string
	if mode == "hotspot" || mode == "both" {
		for _, p := range pkgs {
			if p.kind == "hotspot" {
				if err := macCookieLogin(c); err != nil {
					return problems, err
				}
				break
			}
		}
	}
	for _, m := range profileMenus {
		var wanted []pkg
		for _, p := range pkgs {
			if p.kind == m.kind && (mode == m.kind || mode == "both") {
				wanted = append(wanted, p)
			}
		}
		if managed[m.kind] == nil {
			managed[m.kind] = map[string]string{}
		}
		mine := managed[m.kind]
		list, err := c.Print(m.menu)
		if ros.IsTrap(err) {
			if len(wanted) > 0 {
				problems = append(problems, fmt.Sprintf("%s: this router has no %s menu (%s)", m.label, m.label, firstLine(err, 120)))
			}
			continue
		}
		if err != nil {
			return problems, err
		}
		byName := map[string]ros.Row{}
		for _, r := range list {
			byName[r["name"]] = r
		}
		// PPPoE profiles hand out the router's PPPoE server addresses unless the package names its own pool
		var ppp map[string]string
		if m.kind == "pppoe" && len(wanted) > 0 {
			if ppp, err = pppDefaults(c); err != nil {
				return problems, err
			}
		}
		ours := map[string]ros.Row{}
		for pid, name := range mine {
			if r, ok := byName[name]; ok {
				ours[pid] = r
			} else {
				delete(mine, pid) // someone removed it on the router; re-added below if still wanted
			}
		}
		oursNames := map[string]bool{}
		for _, r := range ours {
			oursNames[r["name"]] = true
		}
		theirs := func(name string) bool { _, ok := byName[name]; return ok && !oursNames[name] }
		for _, p := range wanted {
			attrs := p.attrs()
			if len(ppp) > 0 {
				var base [][2]string
				for _, k := range []string{"local-address", "remote-address", "dns-server"} {
					if v, ok := ppp[k]; ok && (k != "remote-address" || p.pool == "") {
						base = append(base, [2]string{k, v})
					}
				}
				for _, kv := range attrs { // the package's own values win
					replaced := false
					for i := range base {
						if base[i][0] == kv[0] {
							base[i][1], replaced = kv[1], true
						}
					}
					if !replaced {
						base = append(base, kv)
					}
				}
				attrs = base
			}
			row, had := ours[p.id]
			delete(ours, p.id)
			if (!had || row["name"] != p.name) && theirs(p.name) {
				problems = append(problems, fmt.Sprintf("\"%s\": the router already has its own profile with this name. Rename the package or the profile in WinBox.", p.name))
				continue
			}
			var err error
			if !had {
				_, err = c.Add(m.menu, flat(attrs))
			} else {
				same := true
				for _, kv := range attrs {
					if norm(row[kv[0]]) != norm(kv[1]) {
						same = false
					}
				}
				if !same {
					err = c.Set(m.menu, row[".id"], flat(attrs))
				}
				hasPool := false
				for _, kv := range attrs {
					hasPool = hasPool || kv[0] == "remote-address"
				}
				if err == nil && m.kind == "pppoe" && !hasPool && row["remote-address"] != "" { // an empty value is ignored: unset it
					_, err = c.Run(m.menu+"/unset", "=.id="+row[".id"], "=value-name=remote-address")
				}
			}
			if err != nil {
				if !ros.IsTrap(err) {
					return problems, err
				}
				problems = append(problems, fmt.Sprintf("\"%s\": %s", p.name, firstLine(err, 120)))
				continue
			}
			mine[p.id] = p.name
		}
		for pid, row := range ours { // deleted in Syltech, or no longer for this router
			if err := c.Remove(m.menu, row[".id"]); err != nil {
				if !ros.IsTrap(err) {
					return problems, err
				}
				problems = append(problems, fmt.Sprintf("Could not remove old profile \"%s\": %s", row["name"], firstLine(err, 120)))
				continue
			}
			delete(mine, pid)
		}
	}
	return problems, nil
}

type subscriber struct {
	id, kind, username, mac, passwordEnc, pkgID, pkgName string
	allowed                                              bool
	dataMB                                               *int
}

var subMenus = []struct{ kind, menu, active, field string }{
	{"pppoe", "/ppp/secret", "/ppp/active", "name"}, {"hotspot", "/ip/hotspot/user", "/ip/hotspot/active", "user"},
}

const mark = "syltech:"

func (rs *Routers) subscribersFor(ctx context.Context, isp, router, mode string) (map[string][]subscriber, error) {
	out := map[string][]subscriber{}
	// every PPPoE login is on every PPPoE router; hotspot customers on their router, or every hotspot router
	q, err := rs.Store.DB.Query(ctx, `SELECT s.id::text, s.kind, s.username, s.mac_address, s.password_enc,
			s.package_id::text, p.name, NOT s.is_disabled AND s.expires_at IS NOT NULL AND s.expires_at > now(),
			p.data_limit_mb
		FROM subscribers_subscriber s JOIN packages_package p ON p.id = s.package_id
		WHERE s.isp_id = $1 AND s.notes <> $2
			AND ((s.kind = 'pppoe' AND $3 IN ('pppoe', 'both'))
				OR (s.kind = 'hotspot' AND $3 IN ('hotspot', 'both') AND (s.router_id IS NULL OR s.router_id = $4)))`,
		isp, sample, mode, router)
	if err != nil {
		return nil, err
	}
	defer q.Close()
	for q.Next() {
		var s subscriber
		if err := q.Scan(&s.id, &s.kind, &s.username, &s.mac, &s.passwordEnc, &s.pkgID, &s.pkgName, &s.allowed, &s.dataMB); err != nil {
			return nil, err
		}
		out[s.kind] = append(out[s.kind], s)
	}
	return out, q.Err()
}

func (rs *Routers) subAttrs(ctx context.Context, s subscriber, managed map[string]map[string]string) ([][2]string, error) {
	profile := managed[s.kind][s.pkgID]
	if profile == "" {
		profile = s.pkgName
	}
	disabled := "yes"
	if s.allowed {
		disabled = "no"
	}
	name := s.username
	if name == "" {
		name = s.mac
	}
	a := [][2]string{{"name", name}, {"profile", profile}, {"comment", mark + s.id}, {"disabled", disabled}}
	limit := "0"
	if s.dataMB != nil && *s.dataMB > 0 {
		limit = strconv.FormatInt(int64(*s.dataMB)*1024*1024, 10)
	}
	switch {
	case s.kind == "pppoe":
		pw, err := rs.Ring.Decrypt(ctx, s.passwordEnc)
		if err != nil {
			return nil, err
		}
		a = append(a, [2]string{"password", pw}, [2]string{"service", "pppoe"})
		if s.mac != "" {
			a = append(a, [2]string{"caller-id", s.mac})
		}
	case s.username != "": // a login code: the code is the password too, on any device
		a = append(a, [2]string{"password", s.username}, [2]string{"limit-bytes-total", limit})
	default: // made before login codes: locked to the device
		a = append(a, [2]string{"mac-address", s.mac}, [2]string{"limit-bytes-total", limit})
	}
	return a, nil
}

func sameValue(key, have, want string) bool {
	if key == "limit-bytes-total" && (have == "" || have == "0") && (want == "" || want == "0") {
		return true // RouterOS doesn't report a zero (unlimited) cap
	}
	return norm(have) == norm(want)
}

func (rs *Routers) syncSubscribers(ctx context.Context, c *ros.Client, isp, router, mode string, managed map[string]map[string]string) ([]string, error) {
	want, err := rs.subscribersFor(ctx, isp, router, mode)
	if err != nil {
		return nil, err
	}
	var problems []string
	for _, m := range subMenus {
		list, err := c.Print(m.menu)
		if ros.IsTrap(err) {
			if len(want[m.kind]) > 0 {
				problems = append(problems, m.kind+": "+firstLine(err, 100))
			}
			continue
		}
		if err != nil {
			return problems, err
		}
		ours, theirs := map[string]ros.Row{}, map[string]bool{}
		for _, r := range list {
			if id, ok := strings.CutPrefix(r["comment"], mark); ok {
				ours[id] = r
			} else {
				theirs[r["name"]] = true
			}
		}
		var cut []string
		for _, s := range want[m.kind] {
			row, had := ours[s.id]
			delete(ours, s.id)
			a, err := rs.subAttrs(ctx, s, managed)
			if err != nil {
				if !errors.Is(err, keyring.ErrUnavailable) {
					return problems, err
				}
				problems = append(problems, fmt.Sprintf("\"%s\": its password can't be read (%v).", s.username, err))
				continue
			}
			name := a[0][1]
			if !had {
				if theirs[name] {
					problems = append(problems, fmt.Sprintf("\"%s\" already exists on the router and isn't managed by Syltech.", name))
					continue
				}
				if _, err := c.Add(m.menu, flat(a)); err != nil {
					if !ros.IsTrap(err) {
						return problems, err
					}
					problems = append(problems, fmt.Sprintf("\"%s\": %s", name, firstLine(err, 100)))
				}
				continue
			}
			var changed [][2]string
			for _, kv := range a {
				if !sameValue(kv[0], row[kv[0]], kv[1]) {
					changed = append(changed, kv)
				}
			}
			steps := []func() error{}
			if len(changed) > 0 {
				steps = append(steps, func() error { return c.Set(m.menu, row[".id"], flat(changed)) })
			}
			if s.kind == "pppoe" && s.mac == "" && row["caller-id"] != "" {
				steps = append(steps, func() error {
					_, err := c.Run("/ppp/secret/unset", "=.id="+row[".id"], "=value-name=caller-id")
					return err
				})
			}
			if s.kind == "hotspot" && s.username != "" && row["mac-address"] != "" && row["mac-address"] != "00:00:00:00:00:00" {
				steps = append(steps, func() error { // moved to a login code: lift the old MAC lock
					_, err := c.Run("/ip/hotspot/user/unset", "=.id="+row[".id"], "=value-name=mac-address")
					return err
				})
			}
			for _, step := range steps {
				if err := step(); err != nil {
					if !ros.IsTrap(err) {
						return problems, err
					}
					problems = append(problems, fmt.Sprintf("\"%s\": %s", name, firstLine(err, 100)))
					break
				}
			}
			if !s.allowed && norm(row["disabled"]) != "yes" {
				cut = append(cut, name) // just switched off: end the live session too
			}
		}
		for _, row := range ours { // deleted in Syltech, or moved to another router
			if err := c.Remove(m.menu, row[".id"]); err != nil {
				if !ros.IsTrap(err) {
					return problems, err
				}
				problems = append(problems, fmt.Sprintf("Could not remove \"%s\": %s", row["name"], firstLine(err, 100)))
				continue
			}
			cut = append(cut, row["name"])
		}
		if len(cut) > 0 {
			if err := disconnect(c, m.active, m.field, cut); err != nil {
				return problems, err
			}
		}
	}
	return problems, nil
}

// disconnect ends the live sessions of these accounts (a menu the router lacks has nothing to cut).
func disconnect(c *ros.Client, menu, field string, names []string) error {
	active, err := rows(c, menu)
	if err != nil {
		return err
	}
	for _, s := range active {
		for _, n := range names {
			if s[field] == n {
				if err := c.Remove(menu, s[".id"]); err != nil && !ros.IsTrap(err) {
					return err
				}
				break
			}
		}
	}
	return nil
}

// packageRetry: a router that couldn't be reached or refused the login is tried again after this long.
const packageRetry = time.Minute

var (
	retryMu    sync.Mutex
	retryAfter = map[string]time.Time{}
)

// PackageSyncs syncs every online router whose packages or subscribers changed since its last sync.
func (rs *Routers) PackageSyncs(ctx context.Context) error {
	q, err := rs.Store.DB.Query(ctx, `SELECT id::text FROM routers_router
		WHERE status = 'online' AND enabled AND (packages_synced_at IS NULL OR packages_synced_at < packages_changed_at)
		LIMIT 500`)
	if err != nil {
		return err
	}
	var ids []string
	for q.Next() {
		var id string
		if q.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	q.Close()
	now := time.Now()
	var wg sync.WaitGroup
	for _, id := range ids {
		retryMu.Lock()
		wait := now.Before(retryAfter[id])
		retryMu.Unlock()
		if wait {
			continue
		}
		wg.Go(func() {
			out, err := rs.SyncPackages(ctx, id)
			if err != nil && ctx.Err() == nil {
				slog.Warn("package sync failed", "router", id, "err", err)
			}
			retryMu.Lock()
			if out == "unreachable" || out == "auth_failed" || err != nil {
				retryAfter[id] = time.Now().Add(packageRetry)
			} else {
				delete(retryAfter, id)
			}
			retryMu.Unlock()
		})
	}
	wg.Wait()
	return q.Err()
}

// SyncPackages reconciles one router's package profiles and subscribers: synced, problems, demo, skipped, busy,
// unreachable or auth_failed.
func (rs *Routers) SyncPackages(ctx context.Context, id string) (string, error) {
	unlock, ok := rs.lock(id)
	if !ok {
		return "busy", nil // still out of date, so the next round picks it up
	}
	defer unlock()
	release, err := rs.slot(ctx)
	if err != nil {
		return "", err
	}
	defer release()

	var isp, mode, status, connection string
	var profiles []byte
	started := time.Now() // a change after this leaves the router out of date for the next round
	err = rs.Store.DB.QueryRow(ctx, `SELECT isp_id::text, mode, status, connection, package_profiles
		FROM routers_router WHERE id = $1`, id).Scan(&isp, &mode, &status, &connection, &profiles)
	if err != nil {
		return "", err
	}
	if status != Online {
		return "skipped", nil
	}
	if connection == "demo" { // no device: the sync "went through"
		_, err := rs.Store.DB.Exec(ctx, `UPDATE routers_router SET packages_synced_at = $2, package_sync_error = '' WHERE id = $1`, id, started)
		return "demo", err
	}
	managed := map[string]map[string]string{}
	_ = json.Unmarshal(profiles, &managed)
	pkgs, err := rs.packagesFor(ctx, isp, id)
	if err != nil {
		return "", err
	}
	t, err := rs.load(ctx, id)
	if err != nil {
		return "", err
	}
	fail := func(out, msg string) (string, error) {
		_, err := rs.Store.DB.Exec(ctx, `UPDATE routers_router SET package_sync_error = $2 WHERE id = $1`, id, truncate(msg, 255))
		return out, err
	}
	c, err := rs.dial(t)
	if errors.Is(err, ros.ErrAuth) {
		return fail("auth_failed", "The router refused Syltech's login.")
	}
	if err != nil {
		return fail("unreachable", "Router unreachable: "+err.Error())
	}
	defer c.Close()
	saveProfiles := func() error { // what was created is kept even if the router dropped mid-way
		b, _ := json.Marshal(managed)
		_, err := rs.Store.DB.Exec(ctx, `UPDATE routers_router SET package_profiles = $2 WHERE id = $1`, id, b)
		return err
	}
	problems, err := syncProfiles(c, mode, pkgs, managed)
	if serr := saveProfiles(); serr != nil {
		return "", serr
	}
	if err == nil {
		var more []string
		more, err = rs.syncSubscribers(ctx, c, isp, id, mode, managed)
		problems = append(problems, more...)
	}
	if err != nil {
		if errors.Is(err, ros.ErrUnreachable) {
			return fail("unreachable", "Router unreachable: "+err.Error())
		}
		return "", err
	}
	if _, err := rs.Store.DB.Exec(ctx, `UPDATE routers_router SET packages_synced_at = $2, package_sync_error = $3 WHERE id = $1`,
		id, started, truncate(strings.Join(problems, " "), 255)); err != nil {
		return "", err
	}
	if len(problems) > 0 {
		return "problems", nil
	}
	return "synced", nil
}

// packagesFor: every package that belongs on this router.
func (rs *Routers) packagesFor(ctx context.Context, isp, router string) ([]pkg, error) {
	q, err := rs.Store.DB.Query(ctx, `SELECT p.id::text, p.kind, p.name, p.address_pool, p.shared_users,
			b.download_kbps, b.upload_kbps, b.burst_download_kbps, b.burst_upload_kbps, b.burst_seconds
		FROM packages_package p JOIN packages_bandwidth b ON b.id = p.bandwidth_id
		WHERE p.isp_id = $1 AND p.description <> $2
			AND (p.all_routers OR EXISTS (SELECT 1 FROM packages_package_routers pr WHERE pr.package_id = p.id AND pr.router_id = $3))
		ORDER BY p.kind, p.price, p.name`, isp, sample, router)
	if err != nil {
		return nil, err
	}
	defer q.Close()
	var out []pkg
	for q.Next() {
		var p pkg
		if err := q.Scan(&p.id, &p.kind, &p.name, &p.pool, &p.shared, &p.down, &p.up, &p.burstDown, &p.burstUp, &p.burstSeconds); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, q.Err()
}

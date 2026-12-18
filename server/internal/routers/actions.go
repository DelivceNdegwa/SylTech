package routers

// Short jobs the dashboard starts on a router: the Wi-Fi name, cutting a session, and the router side of speed tests
// (apps/routers/routeros.py set_wifi_name, apps/devices/speedtest.py).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	ros "syltech/internal/routeros"
)

// apModes: only radios in access-point mode are renamed or switched on. A radio in station mode is how some routers
// reach the internet, and touching it could cut the router off.
var apModes = map[string]bool{"ap-bridge": true, "bridge": true, "ap": true, "wds-slave": true, "": true}

// spare: a radio that's off and not running can't be the router's internet connection, whatever its mode.
func spare(r ros.Radio) bool { return r.Disabled && !r.Running }

// SetWifi broadcasts the router's Wi-Fi name on its access-point radios (switching them on if asked) and records
// the radios on the router page.
func (rs *Routers) SetWifi(ctx context.Context, id string, switchOn bool) error {
	var name, ispWifi, ispName, connection string
	err := rs.Store.DB.QueryRow(ctx, `SELECT r.wifi_name, i.wifi_name, i.name, r.connection FROM routers_router r
		JOIN tenancy_isp i ON i.id = r.isp_id WHERE r.id = $1`, id).Scan(&name, &ispWifi, &ispName, &connection)
	if errors.Is(err, pgx.ErrNoRows) || connection == "demo" {
		return nil
	}
	if err != nil {
		return err
	}
	for _, n := range []string{ispWifi, ispName} {
		if name == "" {
			name = n
		}
	}
	ssid := WifiName(name)
	var radios []ros.Radio
	err = rs.Session(ctx, id, time.Minute, func(c *ros.Client) error {
		found, err := ros.ReadRadios(c)
		if err != nil {
			return err
		}
		for _, r := range found {
			if !apModes[r.Mode] && !(switchOn && spare(r)) {
				continue // a station radio in use: possibly this router's internet, never touched
			}
			key, modeKey, ap := "ssid", "mode", "ap-bridge"
			if r.Menu == "wifi" {
				key, modeKey, ap = "configuration.ssid", "configuration.mode", "ap"
			}
			a := ros.A(key, ssid)
			if !apModes[r.Mode] { // a spare radio becomes an access point
				a = append(a, ros.A(modeKey, ap)...)
			}
			if switchOn && r.Disabled {
				a = append(a, ros.A("disabled", "no")...)
			}
			if err := c.Set("/interface/"+r.Menu, r.ID, a); err != nil {
				return err
			}
		}
		radios, err = ros.ReadRadios(c)
		return err
	})
	if err != nil { // unreachable, refused, or the router rejected a value: say so on the page
		_, dbErr := rs.Store.DB.Exec(ctx, `UPDATE routers_router SET wifi_error = $2 WHERE id = $1`, id,
			truncate("Couldn't update the Wi-Fi: "+strings.TrimPrefix(err.Error(), "router: "), 255))
		return dbErr
	}
	aps := slices.ContainsFunc(radios, func(r ros.Radio) bool { return apModes[r.Mode] })
	msg := ""
	switch {
	case !aps && len(radios) > 0:
		msg = "This router's Wi-Fi is in use to connect the router itself, so Syltech left it alone."
	case !aps:
		msg = "This router has no Wi-Fi radio."
	}
	b, _ := json.Marshal(nonNil(radios))
	return pgx.BeginFunc(ctx, rs.Store.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE routers_router SET radios = $2, wifi_error = $3 WHERE id = $1`, id, b, msg); err != nil {
			return err
		}
		if !aps {
			return nil
		}
		note := "Wi-Fi name set to \u201c" + ssid + "\u201d."
		if switchOn {
			note = "Wi-Fi name set to \u201c" + ssid + "\u201d and switched on."
		}
		_, err := tx.Exec(ctx, `INSERT INTO routers_routerevent (router_id, kind, message, created_at) VALUES ($1, 'wifi', $2, now())`, id, note)
		return err
	})
}

// active is where a kind's live sessions are, and the field naming the account.
var active = map[string][2]string{"pppoe": {"/ppp/active", "name"}, "hotspot": {"/ip/hotspot/active", "user"}}

var secrets = map[string]string{"pppoe": "/ppp/secret", "hotspot": "/ip/hotspot/user"}

// Disconnect cuts one live session (the Live monitor's Disconnect). The device can sign straight back in.
func (rs *Routers) Disconnect(ctx context.Context, id, kind, login string) error {
	var connection string
	if err := rs.Store.DB.QueryRow(ctx, `SELECT connection FROM routers_router WHERE id = $1`, id).Scan(&connection); err != nil || connection == "demo" {
		return nil
	}
	if _, ok := active[kind]; !ok {
		return nil
	}
	return rs.Session(ctx, id, 30*time.Second, func(c *ros.Client) error {
		return disconnect(c, active[kind][0], active[kind][1], []string{login})
	})
}

// ---- speed tests --------------------------------------------------------------------------------------------

// watchFor is long enough for latency + download + upload in the browser.
var watchFor = 45 * time.Second

const (
	testLoginFor  = 30 * time.Minute
	testMark      = "syltech-test:" // never "syltech:", so the customer sync leaves test logins alone
	maxRouterRuns = 20
)

type speedTest struct {
	id, isp, kind, login string
	router, pkg          *string
	burstSeconds         *int
}

func (rs *Routers) speedTest(ctx context.Context, id int64) (*speedTest, error) {
	t := &speedTest{}
	err := rs.Store.DB.QueryRow(ctx, `SELECT id::text, isp_id::text, kind, login, router_id::text, package_id::text, burst_seconds
		FROM devices_speedtest WHERE id = $1`, id).Scan(&t.id, &t.isp, &t.kind, &t.login, &t.router, &t.pkg, &t.burstSeconds)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return t, err
}

// candidates: online, real routers serving this kind, where the login was last seen first.
func (rs *Routers) candidates(ctx context.Context, t *speedTest) ([]string, map[string]map[string]map[string]string, error) {
	q, err := rs.Store.DB.Query(ctx, `SELECT id::text, package_profiles FROM routers_router WHERE isp_id = $1 AND enabled
		AND status = 'online' AND mode IN ($2, 'both') AND connection <> 'demo' ORDER BY id LIMIT $3`, t.isp, t.kind, maxRouterRuns)
	if err != nil {
		return nil, nil, err
	}
	defer q.Close()
	var ids []string
	profiles := map[string]map[string]map[string]string{}
	for q.Next() {
		var id string
		var raw []byte
		if err := q.Scan(&id, &raw); err != nil {
			return nil, nil, err
		}
		p := map[string]map[string]string{}
		_ = json.Unmarshal(raw, &p)
		ids, profiles[id] = append(ids, id), p
	}
	if t.router != nil {
		sort.SliceStable(ids, func(i, j int) bool { return ids[i] == *t.router && ids[j] != *t.router })
	}
	return ids, profiles, q.Err()
}

func (rs *Routers) note(ctx context.Context, id int64, note string, extra ...Set) error {
	args := []any{id, note}
	sql := `UPDATE devices_speedtest SET router_note = $2`
	for _, s := range extra {
		args = append(args, s.Val)
		sql += fmt.Sprintf(", %s = $%d", s.Col, len(args))
	}
	_, err := rs.Store.DB.Exec(ctx, sql+` WHERE id = $1`, args...)
	return err
}

// queueRate reads one login's queue (filtered on the router: a busy router has thousands of queues).
func queueRate(c *ros.Client, kind, login string) (down, up int64, ok bool, err error) {
	rows, err := c.Print("/queue/simple", "=.proplist=name,rate", "?name=<"+kind+"-"+login+">")
	if ros.IsTrap(err) || len(rows) == 0 {
		return 0, 0, false, nil
	}
	if err != nil {
		return 0, 0, false, err
	}
	u, d, found := strings.Cut(rows[0]["rate"], "/")
	if !found {
		return 0, 0, true, nil
	}
	return parseBps(d), parseBps(u), true, nil
}

func parseBps(v string) int64 {
	v = strings.ToLower(strings.TrimSpace(v))
	mult := int64(1)
	switch {
	case strings.HasSuffix(v, "k"):
		mult, v = 1_000, strings.TrimSuffix(v, "k")
	case strings.HasSuffix(v, "m"):
		mult, v = 1_000_000, strings.TrimSuffix(v, "m")
	case strings.HasSuffix(v, "g"):
		mult, v = 1_000_000_000, strings.TrimSuffix(v, "g")
	}
	var f float64
	if _, err := fmt.Sscan(v, &f); err != nil {
		return 0
	}
	return int64(f * float64(mult))
}

// WatchSpeedTest finds the router the login is on and reads its queue every second while the browser tests.
func (rs *Routers) WatchSpeedTest(ctx context.Context, id int64) error {
	t, err := rs.speedTest(ctx, id)
	if err != nil || t == nil || t.login == "" {
		return err
	}
	deadline := time.Now().Add(watchFor)
	ids, _, err := rs.candidates(ctx, t)
	if err != nil {
		return err
	}
	if len(ids) == 0 { // only demo routers (no device behind them), or none online
		return rs.note(ctx, id, "no_device")
	}
	found := ""
	for found == "" && time.Now().Before(deadline.Add(-10*time.Second)) { // a package tester may still be signing in
		for _, rid := range ids {
			err := rs.Session(ctx, rid, 5*time.Second, func(c *ros.Client) error {
				sessions, err := rows(c, active[t.kind][0])
				if err != nil {
					return err
				}
				for _, s := range sessions {
					if s[active[t.kind][1]] == t.login {
						found = rid
					}
				}
				return nil
			})
			if err == nil && found != "" {
				break
			}
		}
		if found == "" {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(3 * time.Second):
			}
		}
	}
	if found == "" {
		return rs.note(ctx, id, "not_connected")
	}
	var down, up []int64
	_ = rs.Session(ctx, found, 5*time.Second, func(c *ros.Client) error {
		for time.Now().Before(deadline) {
			t0 := time.Now()
			d, u, ok, err := queueRate(c, t.kind, t.login)
			if err != nil || !ok {
				return err
			}
			down, up = append(down, d/1000), append(up, u/1000)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second - time.Since(t0)):
			}
		}
		return nil
	})
	if len(down) > 90 {
		down, up = down[:90], up[:90]
	}
	return pgx.BeginFunc(ctx, rs.Store.DB, func(tx pgx.Tx) error {
		var raw []byte
		if err := tx.QueryRow(ctx, `SELECT samples FROM devices_speedtest WHERE id = $1 FOR UPDATE`, id).Scan(&raw); err != nil {
			return err
		}
		samples := map[string]any{}
		_ = json.Unmarshal(raw, &samples)
		samples["router_down"], samples["router_up"] = nonNil(down), nonNil(up)
		b, _ := json.Marshal(samples)
		note := ""
		if len(down) == 0 {
			note = "no_queue"
		}
		var peak, steady *int64
		if len(down) > 0 && slices.Max(down) > 0 {
			p := slices.Max(down)
			var busy []int64 // the seconds the download ran
			for _, v := range down {
				if float64(v) >= float64(p)*0.25 {
					busy = append(busy, v)
				}
			}
			skip := 0
			if t.burstSeconds != nil {
				skip = *t.burstSeconds
			}
			rest := busy
			if skip < len(busy) {
				rest = busy[skip:]
			}
			m := median(rest)
			peak, steady = &p, &m
		}
		_, err := tx.Exec(ctx, `UPDATE devices_speedtest SET router_id = $2, samples = $3, router_note = $4,
			router_peak_down_kbps = COALESCE($5, router_peak_down_kbps), router_down_kbps = COALESCE($6, router_down_kbps)
			WHERE id = $1`, id, found, b, note, peak, steady)
		return err
	})
}

// median as Python's statistics.median (the mean of the middle two for an even count), as a whole number.
func median(v []int64) int64 {
	s := slices.Clone(v)
	slices.Sort(s)
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return int64(float64(s[n/2-1]+s[n/2]) / 2)
}

// AddTestLogin puts a package speed test's login on every online router that has the package's profile.
func (rs *Routers) AddTestLogin(ctx context.Context, id int64, password string) error {
	t, err := rs.speedTest(ctx, id)
	if err != nil || t == nil || t.pkg == nil {
		return err
	}
	ids, profiles, err := rs.candidates(ctx, t)
	if err != nil {
		return err
	}
	added := 0
	for _, rid := range ids {
		profile := profiles[rid][t.kind][*t.pkg]
		if profile == "" {
			continue
		}
		a := ros.A("name", t.login, "password", password, "profile", profile, "comment", testMark+t.id)
		if t.kind == "hotspot" {
			a = append(a, ros.A("limit-uptime", fmt.Sprintf("%dm", int(testLoginFor.Minutes())))...)
		} else {
			a = append(a, ros.A("service", "pppoe")...)
		}
		if rs.Session(ctx, rid, 10*time.Second, func(c *ros.Client) error {
			_, err := c.Add(secrets[t.kind], a)
			return err
		}) == nil {
			added++
		}
	}
	if added == 0 {
		_, err := rs.Store.DB.Exec(ctx, `UPDATE devices_speedtest SET status = 'failed', router_note = 'no_router' WHERE id = $1`, id)
		return err
	}
	return nil // removed after 30 minutes by RemoveTestLogins
}

// RemoveTestLogins removes package test logins (and their sessions) 30 minutes after the test began. The database
// says which are due (samples.cleaned marks the done ones), so a restart never leaves one behind.
func (rs *Routers) RemoveTestLogins(ctx context.Context) error {
	q, err := rs.Store.DB.Query(ctx, `SELECT id FROM devices_speedtest WHERE target = 'package' AND login <> ''
		AND created_at < now() - $1::interval AND created_at > now() - interval '7 days' AND NOT (samples ? 'cleaned')
		ORDER BY id LIMIT 50`, fmt.Sprintf("%d seconds", int(testLoginFor.Seconds())))
	if err != nil {
		return err
	}
	var due []int64
	for q.Next() {
		var id int64
		if q.Scan(&id) == nil {
			due = append(due, id)
		}
	}
	q.Close()
	for _, id := range due {
		if err := rs.removeTestLogin(ctx, id); err != nil {
			slog.Warn("couldn't remove a speed test login", "test", id, "err", err)
		}
	}
	return q.Err()
}

func (rs *Routers) removeTestLogin(ctx context.Context, id int64) error {
	t, err := rs.speedTest(ctx, id)
	if err != nil || t == nil {
		return err
	}
	q, err := rs.Store.DB.Query(ctx, `SELECT id::text FROM routers_router WHERE isp_id = $1 AND enabled AND status = 'online'
		AND connection <> 'demo' ORDER BY id LIMIT 50`, t.isp)
	if err != nil {
		return err
	}
	var ids []string
	for q.Next() {
		var rid string
		if q.Scan(&rid) == nil {
			ids = append(ids, rid)
		}
	}
	q.Close()
	mark := testMark + t.id
	for _, rid := range ids { // an unreachable router is skipped, as before; the login's uptime limit still ends it
		_ = rs.Session(ctx, rid, 10*time.Second, func(c *ros.Client) error {
			list, err := rows(c, secrets[t.kind])
			if err != nil {
				return err
			}
			for _, r := range list {
				if r["comment"] == mark {
					if err := c.Remove(secrets[t.kind], r[".id"]); err != nil && !ros.IsTrap(err) {
						return err
					}
				}
			}
			return disconnect(c, active[t.kind][0], active[t.kind][1], []string{t.login})
		})
	}
	_, err = rs.Store.DB.Exec(ctx, `UPDATE devices_speedtest SET samples = samples || '{"cleaned": true}' WHERE id = $1`, id)
	return err
}

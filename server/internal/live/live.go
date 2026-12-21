package live

// Rules (apps/devices/live.py; plain words are in apps/devices/api.py):
//   weak_signal   Wi-Fi signal below -75 dBm on 3 readings in a row
//   reconnects    a home (PPPoE) session restarted 3+ times within an hour
//   no_limit      online with a package but no speed limit (queue) on the router, 2 readings in a row
//   over_plan     getting more than 125% of the plan's speed, 3 readings in a row
//   after_expiry  still online 5+ minutes after the package ended (or while switched off)
//   sharing       the same home login online from two places at once
//   paid_offline  (ISP-wide, PaidOffline) paying home customer not seen for 2 hours

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"syltech/internal/routeros"
	"syltech/internal/routers"
)

const (
	weakDBm      = -75
	stateFor     = 5 * time.Minute // a picture older than this isn't shown
	memoryFor    = 3700 * time.Second
	unseenClose  = 30 * time.Minute
	offlineAfter = 2 * time.Hour
	watchReset   = 24 * time.Hour // a gap this long starts the "watched since" clock again
)

var anomalies = map[string]bool{"no_limit": true, "over_plan": true, "after_expiry": true, "sharing": true}

// Row is one live session as the dashboard reads it (the same keys Django's collector stored).
type Row struct {
	Kind       string   `json:"kind"`
	Login      string   `json:"login"`
	MAC        string   `json:"mac"`
	IP         string   `json:"ip"`
	Uptime     int      `json:"uptime"`
	Signal     *int     `json:"signal"`
	AP         string   `json:"ap"`
	DownBps    int64    `json:"down_bps"`
	UpBps      int64    `json:"up_bps"`
	CapBps     int64    `json:"cap_bps"`
	PlanKbps   *int     `json:"plan_kbps"`
	DownBytes  int64    `json:"down_bytes"`
	UpBytes    int64    `json:"up_bytes"`
	Device     string   `json:"device"`
	Maker      string   `json:"maker"`
	PrivateMAC bool     `json:"private_mac"`
	Sub        *string  `json:"sub"`
	Name       string   `json:"name"`
	Package    string   `json:"package"`
	Issues     []string `json:"issues"`
}

// State is one router's latest picture.
type State struct {
	At         float64 `json:"at"`
	Router     string  `json:"router"`
	RouterName string  `json:"router_name"`
	Site       string  `json:"site"`
	Rows       []Row   `json:"rows"`
}

// memory is what the rules remember between readings, per session key ("pppoe:jane").
type memory struct {
	at      time.Time
	up      map[string][2]float64 // uptime, when
	rc      map[string][]float64  // reconnect times
	weak    map[string]int
	over    map[string]int
	noLimit map[string]int
}

func newMemory() *memory {
	return &memory{up: map[string][2]float64{}, rc: map[string][]float64{}, weak: map[string]int{},
		over: map[string]int{}, noLimit: map[string]int{}}
}

type Collector struct {
	DB      *pgxpool.Pool
	Routers *routers.Routers

	mu    sync.RWMutex
	state map[string]State
	mem   map[string]*memory
	since map[string]time.Time // when the collector started seeing each router
	seen  map[string]time.Time // its last reading
}

func (c *Collector) init() {
	if c.state == nil {
		c.state, c.mem, c.since, c.seen = map[string]State{}, map[string]*memory{}, map[string]time.Time{}, map[string]time.Time{}
	}
}

// States returns the fresh pictures of these routers.
func (c *Collector) States(ids []string) map[string]State {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := map[string]State{}
	cutoff := float64(time.Now().Add(-stateFor).UnixNano()) / 1e9
	for _, id := range ids {
		if s, ok := c.state[id]; ok && s.At >= cutoff {
			out[id] = s
		}
	}
	return out
}

// WatchedSince: when the collector started seeing a router (zero = not watching).
func (c *Collector) WatchedSince(id string) time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.since[id]
}

type routerRow struct{ id, isp, name, site, connection string }

// CollectAll reads every online router once (run every minute).
func (c *Collector) CollectAll(ctx context.Context) error {
	q, err := c.DB.Query(ctx, `SELECT id::text, isp_id::text, name, site, connection FROM routers_router
		WHERE status = 'online' AND enabled`)
	if err != nil {
		return err
	}
	var rs []routerRow
	for q.Next() {
		var r routerRow
		if err := q.Scan(&r.id, &r.isp, &r.name, &r.site, &r.connection); err != nil {
			q.Close()
			return err
		}
		rs = append(rs, r)
	}
	q.Close()
	var wg sync.WaitGroup
	for _, r := range rs {
		wg.Go(func() {
			if err := c.Collect(ctx, r); err != nil && ctx.Err() == nil {
				slog.Debug("live reading skipped", "router", r.id, "err", err)
			}
		})
	}
	wg.Wait()
	return q.Err()
}

// CollectOne reads one router now, if it's online: used when a router's tunnel comes back (after a restart), so its
// customers show again straight away instead of at the next minute's round.
func (c *Collector) CollectOne(ctx context.Context, id string) error {
	var r routerRow
	err := c.DB.QueryRow(ctx, `SELECT id::text, isp_id::text, name, site, connection FROM routers_router
		WHERE id = $1 AND status = 'online' AND enabled`, id).Scan(&r.id, &r.isp, &r.name, &r.site, &r.connection)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return c.Collect(ctx, r)
}

// Collect reads one router and takes in what it shows.
func (c *Collector) Collect(ctx context.Context, r routerRow) error {
	var rd Readings
	if r.connection == "demo" {
		c.mu.Lock()
		c.init()
		if _, ok := c.since[r.id]; !ok { // looks like a network that's been running a while
			c.since[r.id] = time.Now().Add(-3 * time.Hour)
		}
		c.mu.Unlock()
		var err error
		if rd, err = c.demo(ctx, r); err != nil {
			return err
		}
	} else {
		// a sync or health check may have the router: wait a little, or a router that syncs every minute would
		// never be read and everyone on it would look offline
		err := c.Routers.Session(ctx, r.id, 30*time.Second, func(rc *routeros.Client) error {
			var err error
			rd, err = Read(rc)
			return err
		})
		if err != nil {
			return err // unreachable or busy: the health check decides whether it's offline
		}
	}
	_, err := c.Ingest(ctx, r, rd, time.Now())
	return err
}

type sub struct {
	id, isp, kind, fullName, username, mac, phone string
	router, pkgID, pkgName                        *string
	expires                                       *time.Time
	disabled                                      bool
	planKbps                                      *int
}

func (s *sub) label() string {
	for _, v := range []string{s.fullName, s.username, s.phone, s.mac} {
		if strings.TrimSpace(v) != "" {
			return truncate(strings.TrimSpace(v), 120)
		}
	}
	return ""
}

func (s *sub) allowed(now time.Time) bool {
	return !s.disabled && s.expires != nil && s.expires.After(now)
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// Ingest matches readings to customers, applies the rules, keeps the live picture and opens or closes issues.
func (c *Collector) Ingest(ctx context.Context, r routerRow, rd Readings, now time.Time) (int, error) {
	ts := float64(now.UnixNano()) / 1e9
	c.mu.Lock()
	c.init()
	mem := c.mem[r.id]
	if mem == nil || now.Sub(mem.at) > memoryFor {
		mem = newMemory()
	}
	c.mu.Unlock()

	var names, macs, users []string
	for _, p := range rd.PPP {
		if p.Name != "" {
			names = append(names, p.Name)
		}
	}
	for _, h := range rd.Hotspot {
		if h.MAC != "" {
			macs = append(macs, h.MAC)
		}
		if h.User != "" {
			users = append(users, h.User)
		}
	}
	var cookies []Cookie
	for _, ck := range rd.Cookies {
		if ck.User != "" && ck.MAC != "" {
			cookies = append(cookies, ck)
			users = append(users, ck.User)
		}
	}
	subs := map[[2]string]*sub{}
	present := map[string]bool{}
	if len(names)+len(macs)+len(users) > 0 {
		q, err := c.DB.Query(ctx, `SELECT s.id::text, s.isp_id::text, s.kind, s.full_name, s.username, s.mac_address, s.phone,
				s.router_id::text, s.package_id::text, p.name, s.expires_at, s.is_disabled, b.download_kbps
			FROM subscribers_subscriber s
				LEFT JOIN packages_package p ON p.id = s.package_id LEFT JOIN packages_bandwidth b ON b.id = p.bandwidth_id
			WHERE s.isp_id = $1 AND ((s.kind = 'pppoe' AND s.username = ANY($2))
				OR (s.kind = 'hotspot' AND (s.mac_address = ANY($3) OR s.username = ANY($4))))`, r.isp, names, macs, users)
		if err != nil {
			return 0, err
		}
		for q.Next() {
			s := &sub{}
			if err := q.Scan(&s.id, &s.isp, &s.kind, &s.fullName, &s.username, &s.mac, &s.phone, &s.router, &s.pkgID,
				&s.pkgName, &s.expires, &s.disabled, &s.planKbps); err != nil {
				q.Close()
				return 0, err
			}
			present[s.id] = true
			if s.kind == "pppoe" {
				subs[[2]string{"pppoe", s.username}] = s
				continue
			}
			if s.mac != "" {
				subs[[2]string{"hotspot", s.mac}] = s
			}
			if s.username != "" {
				subs[[2]string{"hotspot-user", s.username}] = s
			}
		}
		q.Close()
		if err := q.Err(); err != nil {
			return 0, err
		}
	}
	// signed in by name on a phone not yet linked: link it, so rejoining signs straight back in
	for _, ck := range cookies {
		if s := subs[[2]string{"hotspot-user", ck.User}]; s != nil && s.mac == "" {
			c.linkDevice(ctx, s, ck.MAC, now)
		}
	}

	pppCount := map[string]int{}
	for _, p := range rd.PPP {
		pppCount[p.Name]++
	}
	type session struct {
		kind, login, user, mac, ip string
		uptime                     int
	}
	var sessions []session
	for _, p := range rd.PPP {
		sessions = append(sessions, session{"pppoe", p.Name, "", p.MAC, p.IP, p.Uptime})
	}
	for _, h := range rd.Hotspot {
		sessions = append(sessions, session{"hotspot", h.MAC, h.User, h.MAC, h.IP, h.Uptime})
	}
	next := newMemory()
	next.at = now
	found := map[string]map[string]map[string]any{} // sub id -> kind -> evidence
	rows := make([]Row, 0, len(sessions))
	for _, s := range sessions {
		// hotspot: the login the router signed the session in with wins over the device's MAC
		var su *sub
		if s.kind == "hotspot" {
			su = subs[[2]string{"hotspot-user", s.user}]
		}
		if su == nil {
			su = subs[[2]string{s.kind, s.login}]
		}
		if s.kind == "pppoe" && su != nil && (su.router == nil || *su.router != r.id) {
			// PPPoE logins are on every PPPoE router: remember the one they actually connect through
			if _, err := c.DB.Exec(ctx, `UPDATE subscribers_subscriber SET router_id = $2 WHERE id = $1`, su.id, r.id); err != nil {
				return 0, err
			}
			id := r.id
			su.router = &id
		}
		if s.kind == "hotspot" && su != nil && su.mac == "" && s.mac != "" && su.username == s.user {
			c.linkDevice(ctx, su, s.mac, now)
		}
		radio := rd.Radios[s.mac]
		host := rd.Leases[s.mac]
		qname := s.login
		if s.user != "" {
			qname = s.user
		}
		queue, hasQueue := rd.Queues[qname]
		row := Row{Kind: s.kind, Login: s.login, MAC: s.mac, IP: s.ip, Uptime: s.uptime, Signal: radio.Signal, AP: radio.AP,
			DownBps: queue.DownBps, UpBps: queue.UpBps, CapBps: queue.CapBps, DownBytes: queue.DownBytes, UpBytes: queue.UpBytes,
			Device: DeviceName(host), Maker: Maker(host), PrivateMAC: PrivateMAC(s.mac), Issues: []string{}}
		if su != nil {
			id := su.id
			row.Sub, row.PlanKbps = &id, su.planKbps
			for _, v := range []string{su.fullName, su.username, su.phone} {
				if v != "" {
					row.Name = v
					break
				}
			}
			if su.pkgName != nil {
				row.Package = *su.pkgName
			}
		}
		key := s.kind + ":" + s.login
		issues := map[string]map[string]any{}

		// reconnects (home customers): the session's uptime went backwards since the last reading
		var hits []float64
		for _, t := range mem.rc[key] {
			if ts-t < 3600 {
				hits = append(hits, t)
			}
		}
		if prev, ok := mem.up[key]; s.kind == "pppoe" && ok && float64(row.Uptime)+30 < prev[0]+(ts-prev[1]) {
			hits = append(hits, ts)
		}
		next.up[key] = [2]float64{float64(row.Uptime), ts}
		if len(hits) > 0 {
			next.rc[key] = hits
		}
		if len(hits) >= 3 {
			issues["reconnects"] = map[string]any{"times": len(hits)}
		}
		// weak Wi-Fi
		if row.Signal != nil && *row.Signal < weakDBm {
			next.weak[key] = mem.weak[key] + 1
			if next.weak[key] >= 3 {
				issues["weak_signal"] = map[string]any{"signal": *row.Signal, "ap": row.AP}
			}
		}
		if su != nil {
			// no speed limit on the router
			if su.pkgID != nil && (!hasQueue || queue.CapBps == 0) {
				next.noLimit[key] = mem.noLimit[key] + 1
				if next.noLimit[key] >= 2 {
					issues["no_limit"] = map[string]any{"package": row.Package}
				}
			}
			// more than the plan
			if su.planKbps != nil && *su.planKbps > 0 && float64(row.DownBps) > float64(*su.planKbps)*1000*1.25 {
				next.over[key] = mem.over[key] + 1
				if next.over[key] >= 3 {
					issues["over_plan"] = map[string]any{"mbps": round1(float64(row.DownBps) / 1e6), "plan_mbps": round1(float64(*su.planKbps) / 1000)}
				}
			}
			// online after expiry / while switched off
			ended := su.expires != nil && su.expires.Before(now.Add(-5*time.Minute))
			if su.disabled || ended || su.pkgID == nil {
				var e any
				if su.expires != nil {
					e = su.expires.UTC().Format("2006-01-02T15:04:05.999999-07:00")
				}
				issues["after_expiry"] = map[string]any{"ended": e}
			}
			if s.kind == "pppoe" && pppCount[s.login] > 1 {
				issues["sharing"] = map[string]any{"sessions": pppCount[s.login]}
			}
			device := map[string]any{}
			if row.Device != "" {
				device["device"] = row.Device
			}
			if row.Maker != "" {
				device["maker"] = row.Maker
			}
			if row.Signal != nil && *row.Signal != 0 {
				device["signal"] = *row.Signal
			}
			if found[su.id] == nil {
				found[su.id] = map[string]map[string]any{}
			}
			for k, ev := range issues {
				merged := map[string]any{}
				for a, b := range ev {
					merged[a] = b
				}
				for a, b := range device {
					merged[a] = b
				}
				found[su.id][k] = merged
			}
		}
		for k := range issues {
			row.Issues = append(row.Issues, k)
		}
		sort.Strings(row.Issues)
		rows = append(rows, row)
	}

	c.mu.Lock()
	c.mem[r.id] = next
	last, seen := c.seen[r.id]
	if _, ok := c.since[r.id]; !ok || (seen && now.Sub(last) > watchReset) {
		c.since[r.id] = now // a gap of over a day starts the clock again
	}
	c.seen[r.id] = now
	c.state[r.id] = State{At: ts, Router: r.id, RouterName: r.name, Site: r.site, Rows: rows}
	c.mu.Unlock()

	if err := c.reconcile(ctx, r, found, present, now); err != nil {
		return 0, err
	}
	ids := make([]string, 0, len(present))
	for id := range present {
		ids = append(ids, id)
	}
	if len(ids) > 0 { // when each customer was last online (written at most every 5 minutes per customer)
		if _, err := c.DB.Exec(ctx, `UPDATE subscribers_subscriber SET last_seen_at = $2 WHERE id = ANY($1::uuid[])
			AND (last_seen_at IS NULL OR last_seen_at < $2::timestamptz - interval '5 minutes')`, ids, now); err != nil {
			return 0, err
		}
	}
	return len(rows), nil
}

func round1(x float64) float64 { return math.Round(x*10) / 10 }

// reconcile opens new issues, keeps ongoing ones fresh and closes the ones that cleared.
func (c *Collector) reconcile(ctx context.Context, r routerRow, found map[string]map[string]map[string]any, present map[string]bool, now time.Time) error {
	q, err := c.DB.Query(ctx, `SELECT id, subscriber_id::text, kind, last_seen_at FROM devices_customerissue
		WHERE router_id = $1 AND ended_at IS NULL AND kind <> 'paid_offline'`, r.id)
	if err != nil {
		return err
	}
	type open struct {
		id       int64
		lastSeen time.Time
	}
	opened := map[[2]string]open{}
	for q.Next() {
		var o open
		var sid, kind string
		if err := q.Scan(&o.id, &sid, &kind, &o.lastSeen); err != nil {
			q.Close()
			return err
		}
		opened[[2]string{sid, kind}] = o
	}
	q.Close()
	if err := q.Err(); err != nil {
		return err
	}
	b := &pgx.Batch{}
	for sid, kinds := range found {
		for kind, ev := range kinds {
			if _, ok := opened[[2]string{sid, kind}]; ok {
				continue
			}
			evidence, _ := json.Marshal(ev)
			// the customer moved here from another router with the issue open: keep that one
			b.Queue(`INSERT INTO devices_customerissue (isp_id, subscriber_id, router_id, kind, anomaly, started_at, last_seen_at, evidence)
				VALUES ($1, $2, $3, $4, $5, $6, $6, $7) ON CONFLICT (subscriber_id, kind) WHERE ended_at IS NULL DO NOTHING`,
				r.isp, sid, r.id, kind, anomalies[kind], now, evidence)
		}
	}
	var ongoing, cleared, stale []int64
	for key, o := range opened {
		switch {
		case found[key[0]][key[1]] != nil:
			ongoing = append(ongoing, o.id)
		case present[key[0]]: // online now and the problem is gone
			cleared = append(cleared, o.id)
		case o.lastSeen.Before(now.Add(-unseenClose)): // offline a while: we can't tell any more
			stale = append(stale, o.id)
		}
	}
	if len(ongoing) > 0 {
		b.Queue(`UPDATE devices_customerissue SET last_seen_at = $2 WHERE id = ANY($1)`, ongoing, now)
	}
	if len(cleared) > 0 {
		b.Queue(`UPDATE devices_customerissue SET ended_at = $2 WHERE id = ANY($1)`, cleared, now)
	}
	if len(stale) > 0 { // closed at the last sighting
		b.Queue(`UPDATE devices_customerissue SET ended_at = last_seen_at WHERE id = ANY($1)`, stale)
	}
	if b.Len() == 0 {
		return nil
	}
	return c.DB.SendBatch(ctx, b).Close()
}

// linkDevice: a customer staff added without their device's MAC gets the first device they sign in on, so the
// Wi-Fi knows it next time. The device moves over from an older account only when that account's package isn't
// running; never from a live one (apps.subscribers.services.link_device).
func (c *Collector) linkDevice(ctx context.Context, s *sub, mac string, now time.Time) {
	m := normalizeMAC(mac)
	if s.mac != "" || m == "" {
		return
	}
	err := pgx.BeginFunc(ctx, c.DB, func(tx pgx.Tx) error {
		holder := &sub{}
		err := tx.QueryRow(ctx, `SELECT id::text, full_name, username, phone, mac_address, expires_at, is_disabled
			FROM subscribers_subscriber WHERE isp_id = $1 AND kind = 'hotspot' AND mac_address = $2 AND id <> $3 LIMIT 1`,
			s.isp, m, s.id).Scan(&holder.id, &holder.fullName, &holder.username, &holder.phone, &holder.mac, &holder.expires, &holder.disabled)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			holder = nil
		case err != nil:
			return err
		case holder.allowed(now):
			return errSkip
		}
		if holder != nil {
			if _, err := tx.Exec(ctx, `UPDATE subscribers_subscriber SET mac_address = '' WHERE id = $1 AND mac_address = $2`, holder.id, m); err != nil {
				return err
			}
			if err := audit(ctx, tx, s.isp, "subscriber.device_moved", holder, map[string]any{"mac": m, "to": s.id}); err != nil {
				return err
			}
		}
		tag, err := tx.Exec(ctx, `UPDATE subscribers_subscriber SET mac_address = $2 WHERE id = $1 AND mac_address = ''`, s.id, m)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		s.mac = m
		return audit(ctx, tx, s.isp, "subscriber.device_linked", s, map[string]any{"mac": m})
	})
	var pgErr *pgconn.PgError
	if err != nil && !errors.Is(err, errSkip) && !(errors.As(err, &pgErr) && pgErr.Code == "23505") { // 23505: the same device signing in to two names at once
		slog.Warn("couldn't link device", "subscriber", s.id, "err", err)
	}
}

var errSkip = errors.New("skip")

func audit(ctx context.Context, tx pgx.Tx, isp, action string, target *sub, payload map[string]any) error {
	p, _ := json.Marshal(payload)
	_, err := tx.Exec(ctx, `INSERT INTO audit_auditlog (action, isp_id, target_type, target_id, target_label, payload, created_at)
		VALUES ($1, $2, 'Subscriber', $3, $4, $5, now())`, action, isp, target.id, target.label(), p)
	return err
}

// normalizeMAC: aa-bb-cc-dd-ee-ff / aabbccddeeff / AA:BB:... -> AA:BB:CC:DD:EE:FF ("" when it isn't one).
func normalizeMAC(raw string) string {
	hex := strings.Map(func(r rune) rune {
		switch {
		case r >= '0' && r <= '9', r >= 'A' && r <= 'F':
			return r
		case r == ':' || r == '-' || r == '.':
			return -1
		}
		return '!'
	}, strings.ToUpper(strings.TrimSpace(raw)))
	if len(hex) != 12 || strings.Contains(hex, "!") {
		return ""
	}
	parts := make([]string, 6)
	for i := range parts {
		parts[i] = hex[i*2 : i*2+2]
	}
	return strings.Join(parts, ":")
}

// PaidOffline opens an issue for paying home customers whose router is up but who haven't been online for 2 hours,
// and closes it once they're seen again or stop paying (run every 5 minutes).
func (c *Collector) PaidOffline(ctx context.Context) error {
	now := time.Now()
	cutoff := now.Add(-offlineAfter)
	const due = `SELECT s.id, s.isp_id, s.router_id, s.last_seen_at FROM subscribers_subscriber s
		JOIN routers_router r ON r.id = s.router_id
		WHERE s.kind = 'pppoe' AND NOT s.is_disabled AND s.package_id IS NOT NULL AND s.expires_at > $1
			AND r.enabled AND r.status = 'online' AND (s.last_seen_at IS NULL OR s.last_seen_at < $2)
			AND (SELECT max(starts_at) FROM subscribers_subscription x WHERE x.subscriber_id = s.id) < $2`
	q, err := c.DB.Query(ctx, due+` LIMIT 5000`, now, cutoff)
	if err != nil {
		return err
	}
	type cand struct {
		id, isp, router string
		seen            *time.Time
	}
	var missing []cand
	for q.Next() {
		var x cand
		if err := q.Scan(&x.id, &x.isp, &x.router, &x.seen); err != nil {
			q.Close()
			return err
		}
		// only routers watched for 2 hours: "not seen" must mean "not online", not "not looked yet"
		if w := c.WatchedSince(x.router); !w.IsZero() && w.Before(cutoff) {
			missing = append(missing, x)
		}
	}
	q.Close()
	if err := q.Err(); err != nil {
		return err
	}
	b := &pgx.Batch{}
	ids := make([]string, 0, len(missing))
	for _, x := range missing {
		var seen any
		if x.seen != nil {
			seen = x.seen.UTC().Format("2006-01-02T15:04:05.999999-07:00")
		}
		ev, _ := json.Marshal(map[string]any{"last_seen": seen})
		b.Queue(`INSERT INTO devices_customerissue (isp_id, subscriber_id, router_id, kind, anomaly, started_at, last_seen_at, evidence)
			VALUES ($1, $2, $3, 'paid_offline', false, $4, $4, $5) ON CONFLICT (subscriber_id, kind) WHERE ended_at IS NULL DO NOTHING`,
			x.isp, x.id, x.router, now, ev)
		ids = append(ids, x.id)
	}
	b.Queue(`UPDATE devices_customerissue SET last_seen_at = $2 WHERE kind = 'paid_offline' AND ended_at IS NULL
		AND subscriber_id = ANY($1::uuid[])`, ids, now)
	// seen again, or no longer paying
	b.Queue(`UPDATE devices_customerissue SET ended_at = $1 WHERE kind = 'paid_offline' AND ended_at IS NULL
		AND subscriber_id NOT IN (SELECT id FROM (`+due+`) d)`, now, cutoff)
	return c.DB.SendBatch(ctx, b).Close()
}

// Prune: closed issues older than six months go; open ones stay however old they are (run daily).
func (c *Collector) Prune(ctx context.Context) error {
	for {
		tag, err := c.DB.Exec(ctx, `DELETE FROM devices_customerissue WHERE id IN (SELECT id FROM devices_customerissue
			WHERE ended_at < now() - interval '180 days' LIMIT 5000)`)
		if err != nil || tag.RowsAffected() < 5000 {
			return err
		}
	}
}

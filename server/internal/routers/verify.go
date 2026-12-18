package routers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"syltech/internal/fernet"
	"syltech/internal/keyring"
	"syltech/internal/routeros"
)

// Routers does the RouterOS API work. At most one job per router at a time (an in-memory lock: one process),
// and at most Parallel routers at once overall.
type Routers struct {
	Store    Store
	Keys     fernet.Keys
	Timeout  time.Duration // per command; also the connect timeout
	Parallel int
	Site     Site
	Ring     *keyring.Ring // per-ISP secrets (subscriber passwords)

	locks sync.Map // router id -> *sync.Mutex
	slots chan struct{}
	once  sync.Once
}

func (rs *Routers) lock(id string) (unlock func(), ok bool) {
	m, _ := rs.locks.LoadOrStore(id, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	if !mu.TryLock() {
		return nil, false
	}
	return mu.Unlock, true
}

// slot waits for a free place among the routers being worked on.
func (rs *Routers) slot(ctx context.Context) (release func(), err error) {
	rs.once.Do(func() { rs.slots = make(chan struct{}, max(rs.Parallel, 1)) })
	select {
	case rs.slots <- struct{}{}:
		return func() { <-rs.slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// target is a router's API address and login.
type target struct {
	id, isp, slug, name, status, connection, mode, addr, user, password string
	hotspotState, hotspotNote, hotspotTarget, pppoeState                string
	prev                                                                *routeros.Snapshot
}

func (rs *Routers) load(ctx context.Context, id string) (target, error) {
	var t target
	var host, vpnIP, enc string
	var port int
	var stats []byte
	err := rs.Store.DB.QueryRow(ctx, `SELECT r.id::text, r.isp_id::text, i.slug, r.name, r.status, r.connection, r.mode,
			r.host, COALESCE(host(r.vpn_ip), ''), r.api_port, r.api_username, r.api_password_enc, r.stats, r.hotspot_state,
			r.hotspot_note, r.hotspot_target, r.pppoe_state
		FROM routers_router r JOIN tenancy_isp i ON i.id = r.isp_id WHERE r.id = $1`, id).Scan(&t.id, &t.isp, &t.slug, &t.name, &t.status, &t.connection, &t.mode, &host,
		&vpnIP, &port, &t.user, &enc, &stats, &t.hotspotState, &t.hotspotNote, &t.hotspotTarget, &t.pppoeState)
	if err != nil {
		return t, err
	}
	h := host
	if t.connection == "vpn" {
		h = vpnIP
	}
	t.addr = net.JoinHostPort(h, strconv.Itoa(port))
	if t.connection != "demo" {
		if t.password, err = rs.Keys.Decrypt(enc); err != nil {
			return t, fmt.Errorf("can't read the router's API password: %w", err)
		}
	}
	var prev routeros.Snapshot
	if json.Unmarshal(stats, &prev) == nil && prev.SampledAt > 0 {
		t.prev = &prev
	}
	return t, nil
}

func (rs *Routers) dial(t target) (*routeros.Client, error) {
	return routeros.Dial(t.addr, t.user, t.password, rs.Timeout)
}

// Verify logs in, records what the router reports and marks it online (apps.routers.tasks.verify_router).
// Returns a one-word outcome like the Django task: online, auth_failed, unreachable, busy, gone, demo.
func (rs *Routers) Verify(ctx context.Context, id string) (string, error) {
	unlock, ok := rs.lock(id)
	if !ok {
		return "busy", nil
	}
	defer unlock()
	release, err := rs.slot(ctx)
	if err != nil {
		return "", err
	}
	defer release()

	t, err := rs.load(ctx, id)
	if err != nil {
		return "gone", err
	}
	if t.connection == "demo" { // no device behind it: stays as seeded
		return "demo", nil
	}
	c, err := rs.dial(t)
	var info routeros.Info
	if err == nil {
		info, err = routeros.ReadInfo(c)
		c.Close()
	}
	switch {
	case errors.Is(err, routeros.ErrAuth):
		_, err := rs.Store.SetStatus(ctx, id, Error, "The router refused Syltech's login. Paste the latest setup script again.",
			Set{"last_error", "Login rejected by the router"})
		return "auth_failed", err
	case err != nil:
		status := t.status
		if status == Online {
			status = Offline
		}
		_, err := rs.Store.SetStatus(ctx, id, status, "Syltech could not reach the router's API.",
			Set{"last_error", truncate("API unreachable: "+err.Error(), 255)})
		return "unreachable", err
	}

	snap := routeros.BuildSnapshot(info.Counters, t.prev, time.Now())
	ports, _ := json.Marshal(nonNil(info.Ports))
	radios, _ := json.Marshal(nonNil(info.Radios))
	stats, _ := json.Marshal(snap)
	cameOnline := t.status != Online
	if _, err := rs.Store.SetStatus(ctx, id, Online, "Router is online and managed by Syltech.",
		Set{"identity", truncate(info.Identity, 120)}, Set{"board_name", truncate(info.BoardName, 120)},
		Set{"model", truncate(info.Model, 120)}, Set{"serial", truncate(info.Serial, 60)},
		Set{"ros_version", truncate(info.Version, 60)}, Set{"architecture", truncate(info.Architecture, 30)},
		Set{"uptime", truncate(info.Uptime, 40)}, Set{"cpu_load", info.CPULoad}, Set{"memory_total", info.MemoryTotal},
		Set{"memory_free", info.MemoryFree}, Set{"ports", ports}, Set{"radios", radios}, Set{"stats", stats},
	); err != nil {
		return "", err
	}
	if err := rs.followUps(ctx, t, cameOnline); err != nil {
		slog.Warn("couldn't queue router setup", "router", id, "err", err)
	}
	cl := snap.Clients
	_, err = rs.Store.DB.Exec(ctx, `INSERT INTO routers_routersample (router_id, at, clients, pppoe, hotspot, dhcp,
			wireless, connections, rx_bps, tx_bps, errors_delta, cpu_load)
		VALUES ($1, now(), $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`, id, cl["total"], cl["pppoe"], cl["hotspot"],
		cl["dhcp"], cl["wireless"], snap.Connections, snap.RxBps, snap.TxBps, snap.ErrorsDelta, info.CPULoad)
	return "online", err
}

// followUps marks the setup work a router needs once it's reachable. The setup loop (setup.go) picks up anything
// marked pending, so nothing is lost if syld restarts in between. Package sync is already driven by
// packages_changed_at, so nothing is needed for it here.
func (rs *Routers) followUps(ctx context.Context, t target, cameOnline bool) error {
	hotspotMode := t.mode == "hotspot" || t.mode == "both"
	pppoeMode := t.mode == "pppoe" || t.mode == "both"
	hotspot := false
	switch {
	case cameOnline && t.hotspotState == "" && hotspotMode:
		hotspot = true // one paste is all the ISP does: the hotspot is set up from here, the first time it's online
	case hotspotMode && cameOnline && ((t.hotspotState == "skipped" && strings.Contains(t.hotspotNote, "already has a hotspot")) ||
		(t.hotspotState == "failed" && strings.Contains(t.hotspotNote, "couldn't reach"))):
		hotspot = true // Syltech's own hotspot from an earlier server, or one it couldn't reach: try again
	case hotspotMode && t.hotspotState == "ready":
		// the server's address, the ISP's link or the sign-in page changed since it was written: point it here again
		_, _, _, digest, err := rs.hotspotTarget(ctx, t.slug)
		if err != nil {
			return err
		}
		hotspot = digest != t.hotspotTarget
	}
	if hotspot {
		if _, err := rs.Store.DB.Exec(ctx, `UPDATE routers_router SET hotspot_state = 'pending' WHERE id = $1`, t.id); err != nil {
			return err
		}
	}
	if cameOnline && t.pppoeState == "" && pppoeMode {
		_, err := rs.Store.DB.Exec(ctx, `UPDATE routers_router SET pppoe_state = 'pending' WHERE id = $1`, t.id)
		return err
	}
	return nil
}

// Health re-verifies every router that is up, once a minute (apps.routers.tasks.refresh_health): each in its own
// goroutine, at most Parallel at once.
func (rs *Routers) Health(ctx context.Context) error {
	rows, err := rs.Store.DB.Query(ctx, `SELECT id::text FROM routers_router
		WHERE status IN ('online', 'connecting') AND enabled AND connection <> 'demo'`)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Go(func() {
			if _, err := rs.Verify(ctx, id); err != nil && ctx.Err() == nil {
				slog.Warn("router check failed", "router", id, "err", err)
			}
		})
	}
	wg.Wait()
	return rows.Err()
}

// PruneSamples drops samples older than 48 hours, in small batches (no long locks).
func (rs *Routers) PruneSamples(ctx context.Context) error {
	for {
		tag, err := rs.Store.DB.Exec(ctx, `DELETE FROM routers_routersample WHERE id IN (
			SELECT id FROM routers_routersample WHERE at < now() - interval '48 hours' LIMIT 5000)`)
		if err != nil || tag.RowsAffected() < 5000 {
			return err
		}
	}
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// ErrBusy: another job had the router for the whole wait.
var ErrBusy = errors.New("router busy")

// Session runs fn on a connection to the router, holding its lock (one job per router at a time). It waits up to
// wait for a job already talking to the router to finish.
func (rs *Routers) Session(ctx context.Context, id string, wait time.Duration, fn func(*routeros.Client) error) error {
	deadline := time.Now().Add(wait)
	for {
		unlock, ok := rs.lock(id)
		if ok {
			defer unlock()
			break
		}
		if time.Now().After(deadline) {
			return ErrBusy
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	release, err := rs.slot(ctx)
	if err != nil {
		return err
	}
	defer release()
	t, err := rs.load(ctx, id)
	if err != nil {
		return err
	}
	c, err := rs.dial(t)
	if err != nil {
		return err
	}
	defer c.Close()
	return fn(c)
}

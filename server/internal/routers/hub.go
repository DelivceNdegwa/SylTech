package routers

import (
	"context"
	"log/slog"
	"maps"
	"strings"
	"time"

	"syltech/internal/fernet"
	"syltech/internal/tunnel"
)

// A WireGuard router re-handshakes about every 2 minutes while its keepalive runs; 3 minutes without one is quiet.
const HandshakeStale = 3 * time.Minute

// Hub keeps both tunnel hubs matching the database and turns handshakes into router status. One loop, every few
// seconds: it replaces the Django tasks add_peer, replace_peer, remove_peer, sync_peers, sync_openvpn and
// poll_handshakes (a changed router is picked up on the next tick, no queue needed).
type Hub struct {
	Store Store
	WG    WireGuardHub    // nil if wg0 isn't available
	OVPN  *tunnel.OpenVPN // nil if the OpenVPN hub isn't running
	Keys  fernet.Keys     // to read RouterOS 6 routers' OpenVPN passwords
	Up    func(id string) // a tunnel came up on a router that wasn't online: check it (verify)

	wgApplied  map[string]string
	wgSyncedAt time.Time
	ovApplied  map[string]tunnel.Login
	plain      map[string]string // encrypted OpenVPN password -> plain, so each is decrypted once
}

// WireGuardHub is wg0 (tunnel.WireGuard); tests use a fake.
type WireGuardHub interface {
	Peers() (map[string]tunnel.Peer, error)
	Sync(want map[string]string) (removed int, err error)
}

type tunnelRow struct {
	id, status, key, endpoint, tunnel, ip, ovpnEnc string
	enabled                                        bool
	lastHandshake                                  *time.Time
}

// OpenVPNUser is the login a RouterOS 6 router uses on the hub (same rule as Router.ovpn_username in Django).
func OpenVPNUser(id string) string {
	return "syltech-" + strings.ReplaceAll(id, "-", "")[:16]
}

func (h *Hub) Tick(ctx context.Context) error {
	rows, err := h.Store.DB.Query(ctx, `SELECT id::text, status, wg_public_key, wg_endpoint, tunnel,
			COALESCE(host(vpn_ip), ''), ovpn_password_enc, enabled, last_handshake_at
		FROM routers_router WHERE connection = 'vpn'`)
	if err != nil {
		return err
	}
	var all []tunnelRow
	for rows.Next() {
		var r tunnelRow
		if err := rows.Scan(&r.id, &r.status, &r.key, &r.endpoint, &r.tunnel, &r.ip, &r.ovpnEnc, &r.enabled,
			&r.lastHandshake); err != nil {
			rows.Close()
			return err
		}
		all = append(all, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	h.syncWireGuard(all)
	h.syncOpenVPN(all)

	var peers map[string]tunnel.Peer
	if h.WG != nil {
		if peers, err = h.WG.Peers(); err != nil {
			slog.Warn("reading wg0 failed", "err", err)
		}
	}
	var sessions map[string]string
	if h.OVPN != nil {
		sessions = h.OVPN.Connected()
	}
	now := time.Now()
	for _, r := range all {
		if !r.enabled {
			continue
		}
		var seen *time.Time
		endpoint := ""
		if r.tunnel == "openvpn" {
			// A TCP session has no handshake clock: connected right now counts as "just seen".
			if real, ok := sessions[OpenVPNUser(r.id)]; ok {
				seen, endpoint = &now, real
			} else {
				seen = r.lastHandshake
			}
		} else if p, ok := peers[r.key]; ok && p.Handshake > 0 {
			t := time.Unix(p.Handshake, 0)
			seen, endpoint = &t, p.Endpoint
		}
		if err := h.observe(ctx, r, seen, endpoint, now); err != nil {
			slog.Warn("router status update failed", "router", r.id, "err", err)
		}
	}
	return nil
}

func (h *Hub) observe(ctx context.Context, r tunnelRow, seen *time.Time, endpoint string, now time.Time) error {
	fresh := seen != nil && now.Sub(*seen) < HandshakeStale
	// Only a NEW handshake means the router came back; one that is merely still recent must not undo an offline
	// verdict.
	advanced := seen != nil && (r.lastHandshake == nil || seen.After(*r.lastHandshake))
	if advanced || (endpoint != "" && endpoint != r.endpoint) {
		ep := r.endpoint
		if endpoint != "" {
			ep = endpoint
		}
		if _, err := h.Store.DB.Exec(ctx, `UPDATE routers_router SET last_handshake_at = COALESCE($2, last_handshake_at),
				wg_endpoint = left($3, 64) WHERE id = $1`, r.id, seen, ep); err != nil {
			return err
		}
	}
	switch {
	case fresh && advanced && (r.status == Pending || r.status == Offline || r.status == Error):
		changed, err := h.Store.SetStatus(ctx, r.id, Connecting, "Secure tunnel is up. Checking the router.")
		if err == nil && changed && h.Up != nil {
			h.Up(r.id)
		}
		return err
	case !fresh && seen != nil && (r.status == Online || r.status == Connecting):
		_, err := h.Store.SetStatus(ctx, r.id, Offline, "Tunnel went quiet. The router may be off or offline.")
		return err
	}
	return nil
}

// syncWireGuard applies wg0's peer list when the database changed, and every 5 minutes anyway (repairs anything
// changed by hand).
func (h *Hub) syncWireGuard(all []tunnelRow) {
	if h.WG == nil {
		return
	}
	want := map[string]string{}
	for _, r := range all {
		if r.tunnel != "openvpn" && r.key != "" && r.ip != "" {
			want[r.key] = r.ip
		}
	}
	if maps.Equal(want, h.wgApplied) && time.Since(h.wgSyncedAt) < 5*time.Minute {
		return
	}
	removed, err := h.WG.Sync(want)
	if err != nil {
		slog.Warn("wg0 peer sync failed", "err", err)
		return
	}
	if !maps.Equal(want, h.wgApplied) {
		slog.Info("wg0 peers synced", "peers", len(want), "removed", removed)
	}
	h.wgApplied, h.wgSyncedAt = want, time.Now()
}

func (h *Hub) syncOpenVPN(all []tunnelRow) {
	if h.OVPN == nil {
		return
	}
	if h.plain == nil {
		h.plain = map[string]string{}
	}
	want := map[string]tunnel.Login{}
	for _, r := range all {
		if r.tunnel != "openvpn" || r.ovpnEnc == "" || r.ip == "" {
			continue
		}
		pw, ok := h.plain[r.ovpnEnc]
		if !ok {
			var err error
			if pw, err = h.Keys.Decrypt(r.ovpnEnc); err != nil {
				slog.Warn("can't read a router's OpenVPN password", "router", r.id)
			}
			h.plain[r.ovpnEnc] = pw // also remembers failures, so a bad one is logged once
		}
		if pw != "" {
			want[OpenVPNUser(r.id)] = tunnel.Login{Password: pw, Address: r.ip}
		}
	}
	if !maps.Equal(want, h.ovApplied) {
		h.OVPN.SetLogins(want)
		h.ovApplied = want
		slog.Info("OpenVPN logins synced", "routers", len(want))
	}
}

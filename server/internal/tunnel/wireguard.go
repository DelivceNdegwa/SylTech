// Package tunnel runs the two hubs routers dial into: WireGuard (wg0, RouterOS 7) and OpenVPN (RouterOS 6).
package tunnel

import (
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strings"

	"golang.zx2c4.com/wireguard/wgctrl"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

const WGInterface = "wg0"

// Peer is what the hub knows about one router's tunnel.
type Peer struct {
	Endpoint  string // "ip:port", "" if it never connected
	Handshake int64  // unix seconds, 0 = never
}

type WireGuard struct {
	c *wgctrl.Client
}

func OpenWireGuard() (*WireGuard, error) {
	c, err := wgctrl.New()
	if err != nil {
		return nil, err
	}
	return &WireGuard{c: c}, nil
}

func (w *WireGuard) Available() bool {
	_, err := os.Stat("/sys/class/net/" + WGInterface)
	return err == nil
}

// HubAddress is the first address of the tunnel network (10.66.0.1 for 10.66.0.0/16).
func HubAddress(subnet string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(subnet)
	if err != nil {
		return netip.Prefix{}, err
	}
	return netip.PrefixFrom(p.Masked().Addr().Next(), p.Bits()), nil
}

// Up creates wg0 if needed, sets the hub's key and port, and gives it its address. Safe to repeat.
func (w *WireGuard) Up(privateKey, subnet string, port int) (netip.Prefix, error) {
	hub, err := HubAddress(subnet)
	if err != nil {
		return hub, err
	}
	key, err := wgtypes.ParseKey(strings.TrimSpace(privateKey))
	if err != nil {
		return hub, fmt.Errorf("WG_SERVER_PRIVATE_KEY: %w", err)
	}
	if !w.Available() {
		if err := ip("link", "add", WGInterface, "type", "wireguard"); err != nil {
			return hub, err
		}
	}
	if err := w.c.ConfigureDevice(WGInterface, wgtypes.Config{PrivateKey: &key, ListenPort: &port}); err != nil {
		return hub, err
	}
	if err := ip("address", "replace", hub.String(), "dev", WGInterface); err != nil {
		return hub, err
	}
	return hub, ip("link", "set", WGInterface, "up")
}

func (w *WireGuard) Peers() (map[string]Peer, error) {
	d, err := w.c.Device(WGInterface)
	if err != nil {
		return nil, err
	}
	out := make(map[string]Peer, len(d.Peers))
	for _, p := range d.Peers {
		var peer Peer
		if p.Endpoint != nil {
			peer.Endpoint = p.Endpoint.String()
		}
		if !p.LastHandshakeTime.IsZero() {
			peer.Handshake = p.LastHandshakeTime.Unix()
		}
		out[p.PublicKey.String()] = peer
	}
	return out, nil
}

// Sync makes the hub's peers exactly `want` (public key -> tunnel IP) in one call. The hub never dials
// routers (no endpoint): they dial in every 25 s, and a hub that dials first after a restart can leave a stale
// port mapping on the host (seen after deploys).
func (w *WireGuard) Sync(want map[string]string) (removed int, err error) {
	present, err := w.Peers()
	if err != nil {
		return 0, err
	}
	var cfg []wgtypes.PeerConfig
	for key := range present {
		if _, ok := want[key]; !ok {
			pk, err := wgtypes.ParseKey(key)
			if err != nil {
				continue
			}
			cfg = append(cfg, wgtypes.PeerConfig{PublicKey: pk, Remove: true})
			removed++
		}
	}
	for key, addr := range want {
		pc, err := peerConfig(key, addr)
		if err != nil {
			continue // a malformed row must not stop every other router
		}
		cfg = append(cfg, pc)
	}
	return removed, w.c.ConfigureDevice(WGInterface, wgtypes.Config{Peers: cfg})
}

func (w *WireGuard) SetPeer(key, addr string) error {
	pc, err := peerConfig(key, addr)
	if err != nil {
		return err
	}
	return w.c.ConfigureDevice(WGInterface, wgtypes.Config{Peers: []wgtypes.PeerConfig{pc}})
}

func (w *WireGuard) RemovePeer(key string) error {
	pk, err := wgtypes.ParseKey(key)
	if err != nil {
		return err
	}
	return w.c.ConfigureDevice(WGInterface, wgtypes.Config{Peers: []wgtypes.PeerConfig{{PublicKey: pk, Remove: true}}})
}

func peerConfig(key, addr string) (wgtypes.PeerConfig, error) {
	pk, err := wgtypes.ParseKey(key)
	if err != nil {
		return wgtypes.PeerConfig{}, err
	}
	a := net.ParseIP(addr).To4()
	if a == nil {
		return wgtypes.PeerConfig{}, fmt.Errorf("bad tunnel address %q", addr)
	}
	return wgtypes.PeerConfig{PublicKey: pk, ReplaceAllowedIPs: true,
		AllowedIPs: []net.IPNet{{IP: a, Mask: net.CIDRMask(32, 32)}}}, nil
}

func ip(args ...string) error {
	out, err := exec.Command("ip", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("ip %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

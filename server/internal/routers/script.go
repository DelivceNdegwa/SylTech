package routers

// The onboarding scripts an ISP pastes into their router's terminal (same as apps/routers/script.py):
// Starter is one line for any router: it asks the router its RouterOS version and downloads the matching setup
// from a private, expiring link. RouterOS 7 gets WireGuard, RouterOS 6 OpenVPN (TCP). The scripts touch only what
// they own, are safe to paste twice, and let the API user log in only from the hub address through the tunnel.

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// PingTarget: the self-check pings a public address (Syltech's server doesn't answer pings).
const PingTarget = "1.1.1.1"

var (
	safeUsername = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	unplain      = regexp.MustCompile(`[^A-Za-z0-9 _.,()&'-]`)
)

// plain keeps only harmless characters of a router name, so it can never break out of the script's comment line.
func plain(name string) string {
	s := unplain.ReplaceAllString(name, "")
	if r := []rune(s); len(r) > 80 {
		s = string(r[:80])
	}
	return s
}

// Scripts is what the scripts need from the server's settings.
type Scripts struct {
	Endpoint     string // WG_PUBLIC_ENDPOINT, host:port
	WGSubnet     string
	HubPublicKey string
	OVPNSubnet   string
	OVPNPort     int
}

// ScriptRouter is one router's part of a script.
type ScriptRouter struct {
	ID, Name, VPNIP, APIUser, APIPassword string
	APIPort                               int
	WGPrivateKey, OVPNPassword            string
}

type querier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (c Scripts) hostPort() (string, string) {
	i := strings.LastIndexByte(c.Endpoint, ':')
	if i < 0 {
		return "", c.Endpoint
	}
	return c.Endpoint[:i], c.Endpoint[i+1:]
}

// RouterOS7 renders the WireGuard setup.
func (c Scripts) RouterOS7(ctx context.Context, q querier, r ScriptRouter) (string, error) {
	if !safeUsername.MatchString(r.APIUser) {
		return "", errors.New("unsafe API username")
	}
	net, err := netip.ParsePrefix(c.WGSubnet)
	if err != nil {
		return "", err
	}
	host, port := c.hostPort()
	return Render(ctx, q, "routeros7", map[string]string{
		"router_name": plain(r.Name), "wg_private_key": r.WGPrivateKey, "hub_public_key": c.HubPublicKey,
		"endpoint_host": host, "endpoint_port": port, "tunnel_network": net.Masked().String(),
		"tunnel_address": fmt.Sprintf("%s/%d", r.VPNIP, net.Bits()), "hub_ip": net.Masked().Addr().Next().String(),
		"api_port": strconv.Itoa(r.APIPort), "api_user": r.APIUser, "api_password": r.APIPassword, "ping_target": PingTarget,
	})
}

// RouterOS6 renders the OpenVPN setup (the router must already be on the OpenVPN tunnel).
func (c Scripts) RouterOS6(ctx context.Context, q querier, r ScriptRouter) (string, error) {
	if !safeUsername.MatchString(r.APIUser) {
		return "", errors.New("unsafe API username")
	}
	net, err := netip.ParsePrefix(c.OVPNSubnet)
	if err != nil {
		return "", err
	}
	host, _ := c.hostPort()
	return Render(ctx, q, "routeros6", map[string]string{
		"router_name": plain(r.Name), "ovpn_host": host, "ovpn_port": strconv.Itoa(c.OVPNPort),
		"ovpn_user": OpenVPNUser(r.ID), "ovpn_password": r.OVPNPassword, "hub_ip": net.Masked().Addr().Next().String(),
		"api_port": strconv.Itoa(r.APIPort), "api_user": r.APIUser, "api_password": r.APIPassword, "ping_target": PingTarget,
	})
}

// Starter renders the one paste for RouterOS 6 and 7; downloadURL ends with "/" (the major version and .rsc follow).
func Starter(ctx context.Context, q querier, name, downloadURL string) (string, error) {
	return Render(ctx, q, "starter", map[string]string{"router_name": plain(name), "download_url": downloadURL})
}

// CheckCommand is the read-only report an ISP pastes when a RouterOS 7 router won't connect.
func CheckCommand() string {
	return strings.Join([]string{
		`:put "--- Syltech check ---"`,
		`:put ("RouterOS: " . [/system resource get version] . " on " . [/system resource get board-name])`,
		`:do { :put ("Internet (ping ` + PingTarget + `): " . [/ping ` + PingTarget + ` count=3] . " of 3 replies") } on-error={ :put "Internet: ping failed" }`,
		`:put ("Default routes: " . [:len [/ip route find dst-address=0.0.0.0/0]])`,
		`:do { :put ("DNS works: " . [:resolve "one.one.one.one"]) } on-error={ :put "DNS works: no" }`,
		`:put ("Syltech tunnel: " . [:len [/interface wireguard find name=syltech-wg]] . " interface(s)")`,
		`:do { :put ("Last handshake: " . [/interface wireguard peers get [find comment="Syltech Telecom"] last-handshake]) } on-error={ :put "Last handshake: no Syltech peer (paste the setup script again)" }`,
		`:put ("API service turned off: " . [/ip service get api disabled])`,
		`:put "--- end ---"`,
	}, " ; ") + "\n"
}

// CheckCommandV6 is the same for RouterOS 6 (OpenVPN).
func CheckCommandV6() string {
	return strings.Join([]string{
		`:put "--- Syltech check ---"`,
		`:put ("RouterOS: " . [/system resource get version] . " on " . [/system resource get board-name])`,
		`:do { :put ("Internet (ping ` + PingTarget + `): " . [/ping ` + PingTarget + ` count=3] . " of 3 replies") } on-error={ :put "Internet: ping failed" }`,
		`:put ("Default routes: " . [:len [/ip route find dst-address=0.0.0.0/0]])`,
		`:do { :put ("DNS works: " . [:resolve "one.one.one.one"]) } on-error={ :put "DNS works: no" }`,
		`:do { :put ("Syltech tunnel running: " . [/interface ovpn-client get syltech-ovpn running]) } on-error={ :put "Syltech tunnel: missing (paste the setup again)" }`,
		`:put ("API service turned off: " . [/ip service get api disabled])`,
		`:put "--- end ---"`,
	}, " ; ") + "\n"
}

// AddressOn is the router's address on a tunnel network, keeping its host number (10.66.x.y <-> 10.67.x.y), so
// moving between WireGuard and OpenVPN never renumbers anything else.
func AddressOn(subnet, otherSubnet, ip string) (string, error) {
	to, err := netip.ParsePrefix(subnet)
	if err != nil {
		return "", err
	}
	from, err := netip.ParsePrefix(otherSubnet)
	if err != nil {
		return "", err
	}
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return "", err
	}
	for _, n := range []netip.Prefix{to.Masked(), from.Masked()} {
		if n.Contains(a) {
			return HostAddress(to, hostIndex(n, a))
		}
	}
	return "", fmt.Errorf("%s is in neither tunnel network", ip)
}

func hostIndex(n netip.Prefix, a netip.Addr) uint32 {
	b, base := a.As4(), n.Addr().As4()
	return (uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])) -
		(uint32(base[0])<<24 | uint32(base[1])<<16 | uint32(base[2])<<8 | uint32(base[3]))
}

// HostAddress is host number n on a network (2 and up: 1 is the hub).
func HostAddress(p netip.Prefix, n uint32) (string, error) {
	p = p.Masked()
	size := uint32(1) << (32 - p.Bits())
	if n < 2 || n >= size-1 {
		return "", errors.New("VPN address pool exhausted")
	}
	b := p.Addr().As4()
	v := (uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])) + n
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}).String(), nil
}

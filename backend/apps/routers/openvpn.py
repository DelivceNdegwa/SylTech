"""OpenVPN hub for RouterOS 6 routers (they can't run WireGuard).

How it fits with WireGuard (wireguard.py):
* Same address plan on a sister network: a router's host number n is 10.66.x.y on WireGuard and 10.67.x.y on
  OpenVPN, so switching tunnels (e.g. after upgrading to RouterOS 7) never renumbers anything else.
* The OpenVPN server runs in the `router-gateway` container next to wg0 (scripts/gateway-entrypoint.sh). Routers
  dial it over TCP (RouterOS 6's OpenVPN client is TCP only). Each router logs in with its own username and
  password; the server gives it a fixed address from a per-router file (client-config-dir, ccd-exclusive), so an
  unknown login gets nowhere.
* RouterOS 6 can't check the server's certificate against a CA; the router's own password and the API user
  (allowed only from the hub address, through the tunnel) are what protect it.

Gateway-side state lives in RUN_DIR and is rewritten from the database by sync_peers / add_peer:
  users      one line per router: "<username> <salt> <sha256(salt+password)>" (read by scripts/ovpn_auth.py)
  ccd/<user> "ifconfig-push <ip> <netmask>"
"""
from __future__ import annotations

import hashlib
import ipaddress
import os
import secrets
import socket
from pathlib import Path

from django.conf import settings

from .models import Router

RUN_DIR = Path(os.environ.get("OVPN_RUN_DIR", "/run/syltech-ovpn"))
STATUS_FILE = RUN_DIR / "status.log"
MGMT_SOCKET = RUN_DIR / "mgmt.sock"


def network() -> ipaddress.IPv4Network:
    return ipaddress.ip_network(settings.OVPN_SUBNET)


def hub_address() -> ipaddress.IPv4Address:
    return network().network_address + 1


def _host_number(ip: str) -> int:
    """The router's host number, whichever tunnel network its address is on."""
    from . import wireguard

    addr = ipaddress.ip_address(ip)
    for net in (wireguard.vpn_network(), network()):
        if addr in net:
            return int(addr) - int(net.network_address)
    raise ValueError(f"{ip} is in neither tunnel network")


def address_on(tunnel: str, ip: str) -> str:
    from . import wireguard

    net = network() if tunnel == Router.Tunnel.OPENVPN else wireguard.vpn_network()
    return str(net.network_address + _host_number(ip))


def switch_tunnel(router: Router, tunnel: str) -> bool:
    """Move a router to WireGuard or OpenVPN (keeping its host number). Returns True if anything changed."""
    if router.tunnel == tunnel and router.vpn_ip and (tunnel != Router.Tunnel.OPENVPN or router.ovpn_password_enc):
        return False
    router.tunnel = tunnel
    router.vpn_ip = address_on(tunnel, router.vpn_ip)
    fields = ["tunnel", "vpn_ip", "updated_at"]
    if tunnel == Router.Tunnel.OPENVPN and not router.ovpn_password_enc:
        router.ovpn_password = secrets.token_urlsafe(18).replace("-", "x").replace("_", "y")
        fields.append("ovpn_password_enc")
    router.save(update_fields=fields)
    return True


# ---- gateway side -------------------------------------------------------------------------------------------

def hub_available() -> bool:
    return (RUN_DIR / "server.conf").exists()


def _line(router: Router) -> str:
    salt = secrets.token_hex(8)
    digest = hashlib.sha256((salt + router.ovpn_password).encode()).hexdigest()
    return f"{router.ovpn_username} {salt} {digest}"


def write_state(routers) -> int:
    """Rewrite the users file and per-router address files from the database (atomic renames)."""
    ccd = RUN_DIR / "ccd"
    ccd.mkdir(parents=True, exist_ok=True)
    mask = str(network().netmask)
    lines, wanted = [], set()
    for r in routers:
        if not r.ovpn_password_enc or not r.vpn_ip:
            continue
        lines.append(_line(r))
        wanted.add(r.ovpn_username)
        tmp = ccd / f".{r.ovpn_username}.tmp"
        tmp.write_text(f"ifconfig-push {r.vpn_ip} {mask}\n")
        tmp.replace(ccd / r.ovpn_username)
    for f in ccd.iterdir():
        if not f.name.startswith(".") and f.name not in wanted:
            f.unlink(missing_ok=True)
            kick(f.name)
    tmp = RUN_DIR / ".users.tmp"
    tmp.write_text("\n".join(lines) + ("\n" if lines else ""))
    os.chmod(tmp, 0o600)
    tmp.replace(RUN_DIR / "users")
    return len(lines)


def connected() -> dict[str, str]:
    """username -> real address (ip:port) of every router connected right now (status file, every 10 s)."""
    out: dict[str, str] = {}
    try:
        text = STATUS_FILE.read_text()
    except OSError:
        return out
    for line in text.splitlines():
        cols = line.split(",")
        if cols[0] == "CLIENT_LIST" and len(cols) > 2:
            out[cols[1]] = cols[2]
    return out


def kick(username: str) -> None:
    """Drop a router's session at once (removed, or credentials replaced). Best effort."""
    try:
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as s:
            s.settimeout(2)
            s.connect(str(MGMT_SOCKET))
            s.recv(256)
            s.sendall(f"kill {username}\nquit\n".encode())
            s.recv(256)
    except OSError:
        pass

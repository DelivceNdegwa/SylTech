"""The RouterOS (v7) onboarding script an ISP pastes into their router's terminal.

Rules it follows:
* Safe to paste more than once (finds and updates instead of failing on "already exists").
* One command per line, so pasting into Winbox / WebFig terminals works line by line.
* Touches only objects it owns (named or commented "syltech"); never changes WAN, LAN or other users.
* The API user may only log in from the Syltech hub address, through the tunnel.
"""

import re

from django.conf import settings

from . import wireguard
from .models import Router

COMMENT = "Syltech Telecom"
SAFE_USERNAME = re.compile(r"^[A-Za-z0-9_.-]{1,64}$")


def _plain(text: str) -> str:
    """Router names are typed by ISP staff: keep only harmless characters so a name can never
    break out of the script's comment line and inject RouterOS commands."""
    return re.sub(r"[^A-Za-z0-9 _.,()&'-]", "", text)[:80]


def render(router: Router) -> str:
    if router.connection != Router.Connection.VPN:
        raise ValueError("Only tunnel routers have a setup script")
    net = wireguard.vpn_network()
    prefix = net.prefixlen
    hub_ip = wireguard.hub_address()
    endpoint_host, _, endpoint_port = settings.WG_PUBLIC_ENDPOINT.rpartition(":")
    priv = router.wg_private_key
    pw = router.api_password
    user = router.api_username
    if not SAFE_USERNAME.match(user):
        raise ValueError("Unsafe API username")
    q = '"'

    lines = [
        f"# Syltech Telecom setup for {_plain(router.name)}. Paste everything into New Terminal.",
        # 1. WireGuard interface + hub peer
        f':if ([:len [/interface wireguard find name=syltech-wg]] = 0) do={{ /interface wireguard add name=syltech-wg listen-port=13231 private-key={q}{priv}{q} comment={q}{COMMENT}{q} }} else={{ /interface wireguard set [find name=syltech-wg] private-key={q}{priv}{q} }}',
        "/interface wireguard peers remove [find interface=syltech-wg]",
        f'/interface wireguard peers add interface=syltech-wg public-key={q}{wireguard.hub_public_key()}{q} endpoint-address={endpoint_host} endpoint-port={endpoint_port} allowed-address={net} persistent-keepalive=25s comment={q}{COMMENT}{q}',
        # 2. Tunnel address
        "/ip address remove [find interface=syltech-wg]",
        f'/ip address add address={router.vpn_ip}/{prefix} interface=syltech-wg comment={q}{COMMENT}{q}',
        # 3. Let the hub reach the API through the tunnel only
        "/ip firewall filter remove [find comment~\"Syltech Telecom\"]",
        f':if ([:len [/ip firewall filter find]] > 0) do={{ /ip firewall filter add chain=input in-interface=syltech-wg src-address={hub_ip} protocol=tcp dst-port={router.api_port} action=accept comment={q}{COMMENT} API{q} place-before=0 }} else={{ /ip firewall filter add chain=input in-interface=syltech-wg src-address={hub_ip} protocol=tcp dst-port={router.api_port} action=accept comment={q}{COMMENT} API{q} }}',
        # 4. Restricted API user
        f':if ([:len [/user group find name=syltech]] = 0) do={{ /user group add name=syltech policy=read,write,api,test,policy,sensitive comment={q}{COMMENT}{q} }}',
        f':if ([:len [/user find name={user}]] = 0) do={{ /user add name={user} group=syltech password={q}{pw}{q} address={hub_ip}/32 comment={q}{COMMENT}{q} }} else={{ /user set [find name={user}] group=syltech password={q}{pw}{q} address={hub_ip}/32 }}',
        # 5. API service on
        "/ip service set api disabled=no",
        ':put "Syltech: setup finished. Return to the Syltech dashboard."',
    ]
    return "\n".join(lines) + "\n"

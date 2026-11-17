"""The onboarding scripts an ISP pastes into their router's terminal.

* starter(): one line for any router. It asks the router its RouterOS version, downloads the matching setup over
  HTTPS from a private, expiring link (api.setup_download) and runs it. ISPs never need to know their version.
* render(): RouterOS 7, WireGuard tunnel.   render_v6(): RouterOS 6, OpenVPN tunnel (TCP).

Rules it follows:
* Safe to paste more than once (finds and updates instead of failing on "already exists").
* One command per line, so pasting into Winbox / WebFig terminals works line by line.
* Touches only objects it owns (named or commented "syltech"); never changes WAN, LAN or other users.
* The API user may only log in from the Syltech hub address, through the tunnel.
"""

import re

from django.conf import settings
from django.core import signing

from . import openvpn, setup_templates, wireguard
from .models import Router

SETUP_SALT = "syltech.router-setup"
SETUP_MAX_AGE = 7 * 24 * 3600  # the starter's download link works for a week (and only until credentials change)

COMMENT = "Syltech Telecom"
SAFE_USERNAME = re.compile(r"^[A-Za-z0-9_.-]{1,64}$")


def _plain(text: str) -> str:
    """Router names are typed by ISP staff: keep only harmless characters so a name can never
    break out of the script's comment line and inject RouterOS commands."""
    return re.sub(r"[^A-Za-z0-9 _.,()&'-]", "", text)[:80]


def render(router: Router) -> str:
    """RouterOS 7 setup (WireGuard), from the editable template (setup_templates.py)."""
    if router.connection != Router.Connection.VPN:
        raise ValueError("Only tunnel routers have a setup script")
    net = wireguard.vpn_network()
    endpoint_host, _, endpoint_port = settings.WG_PUBLIC_ENDPOINT.rpartition(":")
    if not SAFE_USERNAME.match(router.api_username):
        raise ValueError("Unsafe API username")
    return setup_templates.render("routeros7", {
        "router_name": _plain(router.name), "wg_private_key": router.wg_private_key,
        "hub_public_key": wireguard.hub_public_key(), "endpoint_host": endpoint_host, "endpoint_port": endpoint_port,
        "tunnel_network": str(net), "tunnel_address": f"{router.vpn_ip}/{net.prefixlen}",
        "hub_ip": str(wireguard.hub_address()), "api_port": str(router.api_port), "api_user": router.api_username,
        "api_password": router.api_password, "ping_target": endpoint_host if _is_ip(endpoint_host) else "1.1.1.1",
    })


def _is_ip(host: str) -> bool:
    return bool(re.fullmatch(r"\d{1,3}(\.\d{1,3}){3}", host))


def check_command(router: Router) -> str:
    """A read-only command the ISP pastes when a router won't connect: prints a short report they can send to
    support. Each part is guarded, so one missing piece doesn't stop the rest."""
    endpoint_host, _, _ = settings.WG_PUBLIC_ENDPOINT.rpartition(":")
    target = endpoint_host if _is_ip(endpoint_host) else "1.1.1.1"
    parts = [
        ':put "--- Syltech check ---"',
        ':put ("RouterOS: " . [/system resource get version] . " on " . [/system resource get board-name])',
        f':do {{ :put ("Internet (ping {target}): " . [/ping {target} count=3] . " of 3 replies") }} on-error={{ :put "Internet: ping failed" }}',
        ':put ("Default routes: " . [:len [/ip route find dst-address=0.0.0.0/0]])',
        ':do { :put ("DNS works: " . [:resolve "one.one.one.one"]) } on-error={ :put "DNS works: no" }',
        ':put ("Syltech tunnel: " . [:len [/interface wireguard find name=syltech-wg]] . " interface(s)")',
        ':do { :put ("Last handshake: " . [/interface wireguard peers get [find comment="Syltech Telecom"] last-handshake]) } on-error={ :put "Last handshake: no Syltech peer (paste the setup script again)" }',
        ':put ("API service turned off: " . [/ip service get api disabled])',
        ':put "--- end ---"',
    ]
    return " ; ".join(parts) + "\n"


# ---- RouterOS 6: OpenVPN ------------------------------------------------------------------------------------

def render_v6(router: Router) -> str:
    """RouterOS 6 setup (OpenVPN over TCP), from the editable template. The router must already be on the OpenVPN
    tunnel (openvpn.switch_tunnel), which gives it its login and 10.67.x.y address."""
    if router.connection != Router.Connection.VPN or router.tunnel != Router.Tunnel.OPENVPN:
        raise ValueError("Only OpenVPN tunnel routers have a RouterOS 6 script")
    host, _, _ = settings.WG_PUBLIC_ENDPOINT.rpartition(":")
    if not SAFE_USERNAME.match(router.api_username):
        raise ValueError("Unsafe API username")
    return setup_templates.render("routeros6", {
        "router_name": _plain(router.name), "ovpn_host": host, "ovpn_port": str(settings.OVPN_PORT),
        "ovpn_user": router.ovpn_username, "ovpn_password": router.ovpn_password, "hub_ip": str(openvpn.hub_address()),
        "api_port": str(router.api_port), "api_user": router.api_username, "api_password": router.api_password,
        "ping_target": host if _is_ip(host) else "1.1.1.1",
    })


def check_command_v6(router: Router) -> str:
    host, _, _ = settings.WG_PUBLIC_ENDPOINT.rpartition(":")
    target = host if _is_ip(host) else "1.1.1.1"
    parts = [
        ':put "--- Syltech check ---"',
        ':put ("RouterOS: " . [/system resource get version] . " on " . [/system resource get board-name])',
        f':do {{ :put ("Internet (ping {target}): " . [/ping {target} count=3] . " of 3 replies") }} on-error={{ :put "Internet: ping failed" }}',
        ':put ("Default routes: " . [:len [/ip route find dst-address=0.0.0.0/0]])',
        ':do { :put ("DNS works: " . [:resolve "one.one.one.one"]) } on-error={ :put "DNS works: no" }',
        ':do { :put ("Syltech tunnel running: " . [/interface ovpn-client get syltech-ovpn running]) } on-error={ :put "Syltech tunnel: missing (paste the setup again)" }',
        ':put ("API service turned off: " . [/ip service get api disabled])',
        ':put "--- end ---"',
    ]
    return " ; ".join(parts) + "\n"


# ---- the one-paste starter (any version) --------------------------------------------------------------------

def _fingerprint(router: Router) -> str:
    import hashlib

    return hashlib.sha256((router.api_password_enc or "").encode()).hexdigest()[:12]


def setup_token(router: Router) -> str:
    """Private link token: names the router and stops working after a week or once credentials are replaced."""
    return signing.TimestampSigner(salt=SETUP_SALT).sign(f"{router.pk}.{_fingerprint(router)}")


def router_for_token(token: str) -> Router | None:
    try:
        value = signing.TimestampSigner(salt=SETUP_SALT).unsign(token, max_age=SETUP_MAX_AGE)
    except signing.BadSignature:
        return None
    rid, _, fp = value.partition(".")
    router = Router.objects.filter(pk=rid, connection=Router.Connection.VPN).first()
    return router if router is not None and _fingerprint(router) == fp else None


def starter(router: Router) -> str:
    """One paste for RouterOS 6 and 7: finds the version, downloads the matching setup and runs it."""
    base = (settings.SETUP_BASE_URL or settings.PUBLIC_BASE_URL).rstrip("/")
    return setup_templates.render("starter", {
        "router_name": _plain(router.name), "download_url": f"{base}/api/v1/routers/setup/{setup_token(router)}/"})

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

from . import openvpn, wireguard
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
        # 0. Upgraded from RouterOS 6? Drop the old OpenVPN tunnel to Syltech.
        "/interface ovpn-client remove [find name=syltech-ovpn]",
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
        # 6. Self-check: the most common reason a router never connects is that it isn't online itself.
        f':if ([/ping {endpoint_host if _is_ip(endpoint_host) else "1.1.1.1"} count=3] = 0) do={{ :put "Syltech: setup saved, but this router has NO INTERNET yet. Connect your internet cable to ether1 and run: /ip dhcp-client add interface=ether1 disabled=no  -- it connects to Syltech by itself once online." }} else={{ :put "Syltech: setup finished. Return to the Syltech dashboard; it connects within a minute." }}',
    ]
    return "\n".join(lines) + "\n"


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
    """RouterOS 6 setup (OpenVPN over TCP). The router must already be on the OpenVPN tunnel
    (openvpn.switch_tunnel), which gives it its login and 10.67.x.y address."""
    if router.connection != Router.Connection.VPN or router.tunnel != Router.Tunnel.OPENVPN:
        raise ValueError("Only OpenVPN tunnel routers have a RouterOS 6 script")
    host, _, _ = settings.WG_PUBLIC_ENDPOINT.rpartition(":")
    hub_ip = openvpn.hub_address()
    user, pw = router.api_username, router.api_password
    if not SAFE_USERNAME.match(user):
        raise ValueError("Unsafe API username")
    q = '"'
    target = host if _is_ip(host) else "1.1.1.1"
    lines = [
        f"# Syltech Telecom setup for {_plain(router.name)} (RouterOS 6). Paste everything into New Terminal.",
        # 1. OpenVPN client to the hub (RouterOS 6 OpenVPN is TCP only; fixed cipher, no client certificate)
        "/interface ovpn-client remove [find name=syltech-ovpn]",
        f'/interface ovpn-client add name=syltech-ovpn connect-to={host} port={settings.OVPN_PORT} mode=ip '
        f'user={router.ovpn_username} password={q}{router.ovpn_password}{q} cipher=aes256 auth=sha1 '
        f'add-default-route=no comment={q}{COMMENT}{q}',
        # 2. Let the hub reach the API through the tunnel only
        "/ip firewall filter remove [find comment~\"Syltech Telecom\"]",
        f':if ([:len [/ip firewall filter find]] > 0) do={{ /ip firewall filter add chain=input in-interface=syltech-ovpn src-address={hub_ip} protocol=tcp dst-port={router.api_port} action=accept comment={q}{COMMENT} API{q} place-before=0 }} else={{ /ip firewall filter add chain=input in-interface=syltech-ovpn src-address={hub_ip} protocol=tcp dst-port={router.api_port} action=accept comment={q}{COMMENT} API{q} }}',
        # 3. Restricted API user
        f':if ([:len [/user group find name=syltech]] = 0) do={{ /user group add name=syltech policy=read,write,api,test,policy,sensitive comment={q}{COMMENT}{q} }}',
        f':if ([:len [/user find name={user}]] = 0) do={{ /user add name={user} group=syltech password={q}{pw}{q} address={hub_ip}/32 comment={q}{COMMENT}{q} }} else={{ /user set [find name={user}] group=syltech password={q}{pw}{q} address={hub_ip}/32 }}',
        "/ip service set api disabled=no",
        f':if ([/ping {target} count=3] = 0) do={{ :put "Syltech: setup saved, but this router has NO INTERNET yet. Connect your internet cable to ether1 and run: /ip dhcp-client add interface=ether1 disabled=no  -- it connects to Syltech by itself once online." }} else={{ :put "Syltech: setup finished. Return to the Syltech dashboard; it connects within a minute." }}',
    ]
    return "\n".join(lines) + "\n"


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
    url = f"{base}/api/v1/routers/setup/{setup_token(router)}/"
    nonet = ('Syltech: could not download the setup. This router has no internet (or no DNS) yet. Connect ether1 '
             'to your internet and run /ip dhcp-client add interface=ether1 disabled=no , then paste this again.')
    body = (
        ':local v [/system resource get version]; :local m [:pick $v 0 1]; '
        ':put ("Syltech: RouterOS " . $v . " found. Downloading its setup..."); '
        ':do { /tool fetch url=("' + url + '" . $m . ".rsc") dst-path="syltech-setup.rsc" check-certificate=no } '
        'on-error={ :put "' + nonet + '" }; :delay 2s; '
        ':if ([:len [/file find name="syltech-setup.rsc"]] > 0) do={ /import file-name="syltech-setup.rsc"; '
        '/file remove [find name="syltech-setup.rsc"] }'
    )
    return (f"# Syltech Telecom setup for {_plain(router.name)}. Works on RouterOS 6 and 7: paste into New Terminal.\n"
            "{ " + body + " }\n")

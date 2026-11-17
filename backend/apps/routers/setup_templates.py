# ruff: noqa: E501  (the templates are RouterOS scripts: their lines are long by nature)
"""Router setup templates, editable under Platform → Settings → Router setup.

The scripts ISPs paste (and the hotspot sign-in page Syltech puts on routers) are templates with {{placeholders}}.
Syltech fills the placeholders per router; super admins / tech can change the rest without a code change (e.g.
when a RouterOS update needs a tweak). Safety:
* placeholders are replaced literally (no template language), and values are cleaned where they come from people;
* a template can't be saved without its required placeholders, or with unknown ones;
* every save is kept (SetupTemplateVersion), and "Reset to default" goes back to the defaults below.
"""
from __future__ import annotations

import re

from django.core.cache import cache

PLACEHOLDER = re.compile(r"\{\{\s*([a-z0-9_]+)\s*\}\}")
CACHE_KEY = "router-setup-template:{}"
MAX_LENGTH = 20_000

_C = '"Syltech Telecom"'

ROUTEROS7 = f"""# Syltech Telecom setup for {{{{router_name}}}}. Paste everything into New Terminal.
/interface ovpn-client remove [find name=syltech-ovpn]
:if ([:len [/interface wireguard find name=syltech-wg]] = 0) do={{ /interface wireguard add name=syltech-wg listen-port=13231 private-key="{{{{wg_private_key}}}}" comment={_C} }} else={{ /interface wireguard set [find name=syltech-wg] private-key="{{{{wg_private_key}}}}" }}
/interface wireguard peers remove [find interface=syltech-wg]
/interface wireguard peers add interface=syltech-wg public-key="{{{{hub_public_key}}}}" endpoint-address={{{{endpoint_host}}}} endpoint-port={{{{endpoint_port}}}} allowed-address={{{{tunnel_network}}}} persistent-keepalive=25s comment={_C}
/ip address remove [find interface=syltech-wg]
/ip address add address={{{{tunnel_address}}}} interface=syltech-wg comment={_C}
/ip firewall filter remove [find comment~"Syltech Telecom"]
:if ([:len [/ip firewall filter find]] > 0) do={{ /ip firewall filter add chain=input in-interface=syltech-wg src-address={{{{hub_ip}}}} protocol=tcp dst-port={{{{api_port}}}} action=accept comment="Syltech Telecom API" place-before=0 }} else={{ /ip firewall filter add chain=input in-interface=syltech-wg src-address={{{{hub_ip}}}} protocol=tcp dst-port={{{{api_port}}}} action=accept comment="Syltech Telecom API" }}
:if ([:len [/user group find name=syltech]] = 0) do={{ /user group add name=syltech policy=read,write,api,test,policy,sensitive comment={_C} }}
:if ([:len [/user find name={{{{api_user}}}}]] = 0) do={{ /user add name={{{{api_user}}}} group=syltech password="{{{{api_password}}}}" address={{{{hub_ip}}}}/32 comment={_C} }} else={{ /user set [find name={{{{api_user}}}}] group=syltech password="{{{{api_password}}}}" address={{{{hub_ip}}}}/32 }}
/ip service set api disabled=no
:if ([/ping {{{{ping_target}}}} count=3] = 0) do={{ :put "Syltech: setup saved, but this router has NO INTERNET yet. Connect your internet cable to ether1 and run: /ip dhcp-client add interface=ether1 disabled=no  -- it connects to Syltech by itself once online." }} else={{ :put "Syltech: setup finished. Return to the Syltech dashboard; it connects within a minute." }}
"""

ROUTEROS6 = f"""# Syltech Telecom setup for {{{{router_name}}}} (RouterOS 6). Paste everything into New Terminal.
/interface ovpn-client remove [find name=syltech-ovpn]
/interface ovpn-client add name=syltech-ovpn connect-to={{{{ovpn_host}}}} port={{{{ovpn_port}}}} mode=ip user={{{{ovpn_user}}}} password="{{{{ovpn_password}}}}" cipher=aes256 auth=sha1 add-default-route=no comment={_C}
/ip firewall filter remove [find comment~"Syltech Telecom"]
:if ([:len [/ip firewall filter find]] > 0) do={{ /ip firewall filter add chain=input in-interface=syltech-ovpn src-address={{{{hub_ip}}}} protocol=tcp dst-port={{{{api_port}}}} action=accept comment="Syltech Telecom API" place-before=0 }} else={{ /ip firewall filter add chain=input in-interface=syltech-ovpn src-address={{{{hub_ip}}}} protocol=tcp dst-port={{{{api_port}}}} action=accept comment="Syltech Telecom API" }}
:if ([:len [/user group find name=syltech]] = 0) do={{ /user group add name=syltech policy=read,write,api,test,policy,sensitive comment={_C} }}
:if ([:len [/user find name={{{{api_user}}}}]] = 0) do={{ /user add name={{{{api_user}}}} group=syltech password="{{{{api_password}}}}" address={{{{hub_ip}}}}/32 comment={_C} }} else={{ /user set [find name={{{{api_user}}}}] group=syltech password="{{{{api_password}}}}" address={{{{hub_ip}}}}/32 }}
/ip service set api disabled=no
:if ([/ping {{{{ping_target}}}} count=3] = 0) do={{ :put "Syltech: setup saved, but this router has NO INTERNET yet. Connect your internet cable to ether1 and run: /ip dhcp-client add interface=ether1 disabled=no  -- it connects to Syltech by itself once online." }} else={{ :put "Syltech: setup finished. Return to the Syltech dashboard; it connects within a minute." }}
"""

STARTER = """# Syltech Telecom setup for {{router_name}}. Works on RouterOS 6 and 7: paste into New Terminal.
{ :local v [/system resource get version]; :local m [:pick $v 0 1]; :put ("Syltech: RouterOS " . $v . " found. Downloading its setup..."); :do { /tool fetch url=("{{download_url}}" . $m . ".rsc") dst-path="syltech-setup.rsc" check-certificate=no } on-error={ :put "Syltech: could not download the setup. This router has no internet (or no DNS) yet. Connect ether1 to your internet and run /ip dhcp-client add interface=ether1 disabled=no , then paste this again." }; :delay 2s; :if ([:len [/file find name="syltech-setup.rsc"]] > 0) do={ /import file-name="syltech-setup.rsc"; /file remove [find name="syltech-setup.rsc"] } }
"""

HOTSPOT_LOGIN = """<html><head><meta http-equiv="refresh" content="0; url={{portal_url}}?mac=$(mac)&ip=$(ip)&login=$(link-login-only)&dst=$(link-orig-esc)"></head><body><a href="{{portal_url}}?mac=$(mac)&ip=$(ip)&login=$(link-login-only)&dst=$(link-orig-esc)">Continue</a></body></html>"""

TEMPLATES: dict[str, dict] = {
    "routeros7": {
        "title": "Setup script: RouterOS 7 (WireGuard)",
        "help": "What a RouterOS 7 router runs: the secure tunnel to Syltech, the restricted API user, then a self-check.",
        "default": ROUTEROS7,
        "placeholders": {
            "router_name": "The router's name (cleaned; for the comment line only)",
            "wg_private_key": "This router's WireGuard private key (secret)",
            "hub_public_key": "Syltech's WireGuard public key",
            "endpoint_host": "Address routers dial (the server's IP)", "endpoint_port": "WireGuard port (51820)",
            "tunnel_network": "The tunnel network, e.g. 10.66.0.0/16", "tunnel_address": "This router's tunnel address/prefix",
            "hub_ip": "Syltech's address inside the tunnel (the only place the API user may log in from)",
            "api_port": "RouterOS API port", "api_user": "Syltech's API username on the router",
            "api_password": "That user's password (secret)", "ping_target": "What the self-check pings",
        },
        "required": ["wg_private_key", "hub_public_key", "endpoint_host", "endpoint_port", "tunnel_address", "hub_ip",
                     "api_user", "api_password"],
    },
    "routeros6": {
        "title": "Setup script: RouterOS 6 (OpenVPN)",
        "help": "What a RouterOS 6 router runs: the OpenVPN tunnel to Syltech (TCP), the restricted API user, a self-check.",
        "default": ROUTEROS6,
        "placeholders": {
            "router_name": "The router's name (cleaned; for the comment line only)",
            "ovpn_host": "Address routers dial (the server's IP)", "ovpn_port": "OpenVPN port (1194)",
            "ovpn_user": "This router's OpenVPN username", "ovpn_password": "Its OpenVPN password (secret)",
            "hub_ip": "Syltech's address inside the tunnel", "api_port": "RouterOS API port",
            "api_user": "Syltech's API username on the router", "api_password": "That user's password (secret)",
            "ping_target": "What the self-check pings",
        },
        "required": ["ovpn_host", "ovpn_port", "ovpn_user", "ovpn_password", "hub_ip", "api_user", "api_password"],
    },
    "starter": {
        "title": "One-paste starter (RouterOS 6 and 7)",
        "help": "What ISPs copy from the router page. It checks the RouterOS version and downloads the matching setup.",
        "default": STARTER,
        "placeholders": {"router_name": "The router's name (cleaned)",
                         "download_url": "The private, expiring download link (ends with /; the version and .rsc follow)"},
        "required": ["download_url"],
    },
    "hotspot_login": {
        "title": "Hotspot sign-in page (login.html)",
        "help": "The page Syltech puts on a router's hotspot: it sends the customer to the ISP's Syltech page. "
                "$(mac), $(ip), $(link-login-only) and $(link-orig-esc) are filled in by the router itself.",
        "default": HOTSPOT_LOGIN,
        "placeholders": {"portal_url": "The ISP's Syltech sign-in page, e.g. https://…/portal/neraband-internet"},
        "required": ["portal_url"],
    },
}


class TemplateError(ValueError):
    pass


def used(body: str) -> set[str]:
    return set(PLACEHOLDER.findall(body))


def validate(key: str, body: str) -> None:
    spec = TEMPLATES[key]
    if not body.strip():
        raise TemplateError("The template is empty.")
    if len(body) > MAX_LENGTH:
        raise TemplateError(f"The template is longer than {MAX_LENGTH:,} characters.")
    names = used(body)
    unknown = sorted(names - spec["placeholders"].keys())
    if unknown:
        raise TemplateError("Unknown placeholder(s): " + ", ".join("{{" + u + "}}" for u in unknown) + ".")
    missing = [r for r in spec["required"] if r not in names]
    if missing:
        raise TemplateError("Missing required placeholder(s): " + ", ".join("{{" + m + "}}" for m in missing)
                            + ". Without them the router can't connect.")


def body_of(key: str) -> str:
    """The template in use: the saved one, or the default. Cached; cleared on save."""
    cached = cache.get(CACHE_KEY.format(key))
    if cached is not None:
        return cached
    from .models import SetupTemplate

    row = SetupTemplate.objects.filter(key=key).only("body").first()
    body = row.body if row else TEMPLATES[key]["default"]
    cache.set(CACHE_KEY.format(key), body, 3600)
    return body


def forget(key: str) -> None:
    cache.delete(CACHE_KEY.format(key))


def fill(body: str, values: dict[str, str]) -> str:
    """Replace each {{name}} with its value, literally. A placeholder with no value is a bug, not a blank."""
    def sub(m: re.Match) -> str:
        name = m.group(1)
        if name not in values:
            raise TemplateError(f"No value for {{{{{name}}}}}.")
        return str(values[name])
    return PLACEHOLDER.sub(sub, body)


def render(key: str, values: dict[str, str]) -> str:
    return fill(body_of(key), values)


SAMPLE = {  # preview values: never real keys or passwords
    "router_name": "Kawangware tower", "wg_private_key": "SAMPLE-PRIVATE-KEY=", "hub_public_key": "SAMPLE-HUB-KEY=",
    "endpoint_host": "203.0.113.10", "endpoint_port": "51820", "tunnel_network": "10.66.0.0/16",
    "tunnel_address": "10.66.0.7/16", "hub_ip": "10.66.0.1", "api_port": "8728", "api_user": "syltech-api",
    "api_password": "SAMPLE-PASSWORD", "ping_target": "203.0.113.10", "ovpn_host": "203.0.113.10", "ovpn_port": "1194",
    "ovpn_user": "syltech-0123456789abcdef", "ovpn_password": "SAMPLE-PASSWORD",
    "download_url": "https://syltech.example/api/v1/routers/setup/SAMPLE-TOKEN/",
    "portal_url": "https://syltech.example/portal/kawangware-net",
}

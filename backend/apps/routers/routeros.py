"""Thin RouterOS API client. Always called from Celery tasks, never from a web request."""

from contextlib import contextmanager
from dataclasses import dataclass, field

from django.conf import settings
from librouteros import connect
from librouteros.exceptions import LibRouterosError, MultiTrapError, TrapError


class RouterUnreachable(Exception):
    """Network-level failure: timeout, refused, tunnel down."""


class RouterAuthFailed(Exception):
    """The router answered but rejected our credentials."""


@contextmanager
def session(router):
    try:
        api = connect(host=router.api_host, port=router.api_port, username=router.api_username,
                      password=router.api_password, timeout=settings.ROUTER_CONNECT_TIMEOUT)
    except (TrapError, MultiTrapError) as exc:  # RouterOS answered "no" to our login
        raise RouterAuthFailed(str(exc)) from exc
    except OSError as exc:  # socket.timeout, ConnectionRefused, unreachable…
        raise RouterUnreachable(str(exc) or type(exc).__name__) from exc
    try:
        yield api
    finally:
        try:
            api.close()
        except Exception:
            pass


@dataclass
class RouterInfo:
    identity: str
    board_name: str
    model: str
    serial: str
    ros_version: str
    architecture: str
    uptime: str
    cpu_load: int | None
    memory_total: int | None
    memory_free: int | None
    ports: list
    counters: dict  # raw counters; tasks turn them into rates (see stats.py)
    radios: list = field(default_factory=list)


def _first(api, *path) -> dict:
    return next(iter(api.path(*path)), {})


def read_info(router) -> RouterInfo:
    with session(router) as api:
        try:
            res = _first(api, "system", "resource")
            ident = _first(api, "system", "identity")
        except OSError as exc:
            raise RouterUnreachable(str(exc) or type(exc).__name__) from exc
        try:
            board = _first(api, "system", "routerboard")
        except LibRouterosError:  # CHR / x86 have no routerboard menu (MultiTrapError)
            board = {}
        try:
            ports = [{"name": e.get("name", ""), "running": bool(e.get("running", False))}
                     for e in api.path("interface", "ethernet")][:16]
        except LibRouterosError:
            ports = []
        counters = read_counters(api)
        radios = read_radios(api)
    return RouterInfo(
        radios=radios,
        identity=ident.get("name", ""),
        board_name=res.get("board-name", ""),
        model=board.get("model", "") or res.get("board-name", ""),
        serial=board.get("serial-number", ""),
        ros_version=res.get("version", ""),
        architecture=res.get("architecture-name", ""),
        uptime=res.get("uptime", ""),
        cpu_load=int(res["cpu-load"]) if "cpu-load" in res else None,
        memory_total=int(res["total-memory"]) if "total-memory" in res else None,
        memory_free=int(res["free-memory"]) if "free-memory" in res else None,
        ports=ports,
        counters=counters,
    )


def _count(api, cmd: str) -> int | None:
    """`print count-only`: the router counts, we receive one number (cheap even with 10k rows)."""
    try:
        rows = list(api(cmd, **{"count-only": True}))
        return int(rows[0].get("ret", 0)) if rows else 0
    except LibRouterosError:  # package/menu not present on this router
        return None


def read_counters(api) -> dict:
    wifi = _count(api, "/interface/wifi/registration-table/print")
    if wifi is None:
        wifi = _count(api, "/interface/wireless/registration-table/print")
    try:
        ct = _first(api, "ip", "firewall", "connection", "tracking")
        connections = int(ct.get("total-entries", 0))
    except (LibRouterosError, ValueError):
        connections = 0
    interfaces = []
    try:
        for i in api("/interface/print", stats=True):
            if i.get("type") == "loopback" or i.get("name") == "lo":
                continue
            interfaces.append({
                "name": i.get("name", ""), "type": i.get("type", ""), "running": bool(i.get("running")),
                "rx_byte": int(i.get("rx-byte", 0)), "tx_byte": int(i.get("tx-byte", 0)),
                "errors": int(i.get("rx-error", 0)) + int(i.get("tx-error", 0)),
                "drops": int(i.get("rx-drop", 0)) + int(i.get("tx-drop", 0)),
            })
            if len(interfaces) >= 24:
                break
    except LibRouterosError:
        pass
    return {
        "clients": {"pppoe": _count(api, "/ppp/active/print") or 0,
                    "hotspot": _count(api, "/ip/hotspot/active/print") or 0,
                    "dhcp": _count(api, "/ip/dhcp-server/lease/print") or 0,
                    "wireless": wifi or 0},
        "connections": connections,
        "interfaces": interfaces,
    }


# ---- Wi-Fi -----------------------------------------------------------------------------------------------------
# Two menus exist: /interface/wireless (RouterOS 6, and 7 on older radios like the RB951) and /interface/wifi
# (RouterOS 7's newer driver). Only radios in access-point mode are ever renamed or switched on: a radio in
# station mode is how some routers reach the internet, and touching it could cut the router off.
AP_MODES = {"ap-bridge", "bridge", "ap", "wds-slave", ""}


def is_spare(r: dict) -> bool:
    """A radio that's off and not running can't be the router's internet connection, whatever its mode (new
    MikroTiks often ship wlan1 switched off in station mode). It may become customer Wi-Fi when asked."""
    return r["disabled"] and not r["running"]


def usable(r: dict, switch_on: bool) -> bool:
    return r["mode"] in AP_MODES or (switch_on and is_spare(r))


def read_radios(api) -> list[dict]:
    out = []
    try:
        for r in api.path("interface", "wireless"):
            out.append({"id": r.get(".id"), "menu": "wireless", "name": r.get("name", ""),
                        "ssid": r.get("ssid", ""), "mode": r.get("mode", ""), "disabled": bool(r.get("disabled")),
                        "running": bool(r.get("running")), "band": r.get("band", "")})
    except LibRouterosError:
        pass
    try:
        for r in api.path("interface", "wifi"):
            out.append({"id": r.get(".id"), "menu": "wifi", "name": r.get("name", ""),
                        "ssid": r.get("configuration.ssid", r.get("ssid", "")),
                        "mode": r.get("configuration.mode", r.get("mode", "ap")), "disabled": bool(r.get("disabled")),
                        "running": bool(r.get("running")), "band": r.get("channel.band", "")})
    except LibRouterosError:
        pass
    return out[:8]


def set_wifi_name(router, ssid: str, switch_on: bool = False) -> list[dict]:
    """Broadcast `ssid` on every access-point radio (optionally switching them on). Returns the radios after."""
    with session(router) as api:
        for r in read_radios(api):
            if not usable(r, switch_on):
                continue  # a station radio in use: possibly this router's internet, never touched
            path = api.path("interface", r["menu"])
            key = "ssid" if r["menu"] == "wireless" else "configuration.ssid"
            changes = {key: ssid}
            if r["mode"] not in AP_MODES:  # a spare radio becomes an access point
                changes["mode" if r["menu"] == "wireless" else "configuration.mode"] = (
                    "ap-bridge" if r["menu"] == "wireless" else "ap")
            if switch_on and r["disabled"]:
                changes["disabled"] = False
            path.update(**{".id": r["id"]}, **changes)
        return read_radios(api)


# ---- hotspot (Syltech sets it up after the router connects; nothing for the ISP to paste) -------------------
HS_NET = "10.5.50"
HS_COMMENT = "Syltech hotspot"


@dataclass
class HotspotResult:
    state: str  # ready | skipped | failed
    note: str


def _login_html(portal: str) -> str:
    """The hotspot's sign-in page: sends the customer to the ISP's Syltech page (editable template)."""
    from . import setup_templates

    return setup_templates.render("hotspot_login", {"portal_url": portal})


def _hotspot_blocker(api) -> str:
    """Why Syltech shouldn't set up a hotspot on this router (empty = it can). Checked before changing anything."""
    def rows(*p):
        try:
            return list(api.path(*p))
        except LibRouterosError:
            return None

    if rows("ip", "hotspot"):
        return "This router already has a hotspot, so Syltech left it as it is."
    radios = rows("interface", "wireless")
    if radios is None or not any(r.get("name") == "wlan1" for r in radios):
        newer = rows("interface", "wifi")
        return ("This router's Wi-Fi uses RouterOS 7's newer Wi-Fi menu, which Syltech can't set up as a hotspot yet."
                if newer else "This router has no Wi-Fi radio (wlan1), so there's no hotspot to set up. "
                "Home (PPPoE) customers work as normal.")
    wlan = next(r for r in radios if r.get("name") == "wlan1")
    if any(p.get("interface") == "wlan1" for p in rows("interface", "bridge", "port") or []):
        return "wlan1 is part of a bridge (your own network), so Syltech didn't turn it into a hotspot."
    if any(a.get("interface") == "wlan1" for a in rows("ip", "address") or []):
        return "wlan1 already has an address (it's in use), so Syltech didn't turn it into a hotspot."
    if any(c.get("interface") == "wlan1" for c in rows("ip", "dhcp-client") or []) or (
            wlan.get("mode") == "station" and wlan.get("running")):
        return "wlan1 is how this router connects to the internet, so Syltech left it alone."
    if any(str(a.get("address", "")).startswith(HS_NET + ".") for a in rows("ip", "address") or []):
        return f"The {HS_NET}.x network is already used on this router, so Syltech didn't add a hotspot."
    return ""


def _remove_hotspot(api) -> None:
    """Undo everything Syltech's hotspot setup adds (named "syltech…" or commented "Syltech hotspot")."""
    targets = [(("ip", "hotspot"), "name", "syltech"), (("ip", "hotspot", "profile"), "name", "syltech"),
               (("ip", "dhcp-server"), "name", "syltech-hs"), (("ip", "pool"), "name", "syltech-hs")]
    for path, key, value in targets:
        try:
            p = api.path(*path)
            for r in list(p):
                if r.get(key) == value:
                    p.remove(r[".id"])
        except LibRouterosError:
            pass
    for path in (("ip", "hotspot", "walled-garden"), ("ip", "hotspot", "walled-garden", "ip"),
                 ("ip", "dhcp-server", "network"), ("ip", "firewall", "nat"), ("ip", "firewall", "filter"),
                 ("ip", "address")):
        try:
            p = api.path(*path)
            for r in list(p):
                if r.get("comment") == HS_COMMENT:
                    p.remove(r[".id"])
        except LibRouterosError:
            pass


def _refresh_hotspot(api, portal: str, site_host: str, server_ip: str) -> HotspotResult:
    """The router already runs the hotspot Syltech built (e.g. set up from an earlier server): point its sign-in
    page and allowed sites at this server. Only touches what Syltech added; customers stay connected."""
    c = {"comment": HS_COMMENT}
    try:
        for path, key, want in ((("ip", "hotspot", "walled-garden"), "dst-host", site_host),
                                (("ip", "hotspot", "walled-garden", "ip"), "dst-address", server_ip)):
            p = api.path(*path)
            # RouterOS lists its own dynamic copies too (same comment, can't be removed): leave those to it
            mine = [r for r in p if r.get("comment") == HS_COMMENT and str(r.get("dynamic")).lower() != "true"]
            if want and any(r.get(key) == want for r in mine) and len(mine) == 1:
                continue
            for r in mine:
                p.remove(r[".id"])
            if want and key == "dst-host":
                p.add(**{"dst-host": want}, **c)
            elif want:
                p.add(action="accept", **{"dst-address": want}, **c)
        files = api.path("file")
        page = next((f for f in files if str(f.get("name", "")).endswith("hotspot/login.html")), None)
        if page is None:
            return HotspotResult("failed", "The hotspot's sign-in page is missing on the router, so it couldn't be "
                                           "pointed at Syltech.")
        files.update(**{".id": page[".id"], "contents": _login_html(portal)})
    except LibRouterosError as exc:
        return HotspotResult("failed", f"Updating the hotspot failed ({exc}).")
    return HotspotResult("ready", "Hotspot ready: this router's existing Syltech hotspot now sends customers to "
                                  "your current sign-in page.")


def setup_hotspot(router, ssid: str, portal: str, site_host: str, server_ip: str) -> HotspotResult:
    """Turn the router's free wlan1 into an open Wi-Fi called `ssid` with a hotspot whose sign-in page is the
    ISP's Syltech page. Checks first and steps aside when anything is already in use; on any error, removes
    what it added, so the router is left as it was."""
    import time

    with session(router) as api:
        if any(h.get("name") == "syltech" for h in _rows(api, "ip", "hotspot")):
            return _refresh_hotspot(api, portal, site_host, server_ip)
        blocker = _hotspot_blocker(api)
        if blocker:
            return HotspotResult("skipped", blocker)
        c = {"comment": HS_COMMENT}
        try:
            profiles = api.path("interface", "wireless", "security-profiles")
            if not any(p.get("name") == "syltech-open" for p in profiles):
                profiles.add(name="syltech-open", mode="none", **c)
            wl = api.path("interface", "wireless")
            wlan = next(r for r in wl if r.get("name") == "wlan1")
            was = {k: wlan.get(k) for k in ("mode", "ssid", "security-profile", "disabled") if k in wlan}
            wl.update(**{".id": wlan[".id"], "mode": "ap-bridge", "ssid": ssid, "security-profile": "syltech-open",
                         "disabled": False})
            api.path("ip", "address").add(address=f"{HS_NET}.1/24", interface="wlan1", **c)
            api.path("ip", "pool").add(name="syltech-hs", ranges=f"{HS_NET}.10-{HS_NET}.250", **c)
            api.path("ip", "dhcp-server").add(name="syltech-hs", interface="wlan1",
                                              **{"address-pool": "syltech-hs", "lease-time": "1h", "disabled": False})
            api.path("ip", "dhcp-server", "network").add(address=f"{HS_NET}.0/24", gateway=f"{HS_NET}.1",
                                                          **{"dns-server": f"{HS_NET}.1"}, **c)
            dns = api.path("ip", "dns")
            dns.update(**{"allow-remote-requests": True})
            # customers need the router's DNS; the internet side must not get it (no open resolver)
            filt = api.path("ip", "firewall", "filter")
            for dc in api.path("ip", "dhcp-client"):
                for proto in ("udp", "tcp"):
                    filt.add(chain="input", protocol=proto, action="drop", **{"in-interface": dc.get("interface"),
                                                                                "dst-port": "53"}, **c)
            api.path("ip", "firewall", "nat").add(chain="srcnat", action="masquerade",
                                                   **{"src-address": f"{HS_NET}.0/24"}, **c)
            api.path("ip", "hotspot", "profile").add(
                name="syltech", **{"hotspot-address": f"{HS_NET}.1", "dns-name": "login.wifi",
                                   "login-by": "mac,http-chap,http-pap,cookie", "mac-auth-mode": "mac-as-username",
                                   "html-directory": "hotspot"})
            api.path("ip", "hotspot").add(name="syltech", interface="wlan1", profile="syltech",
                                          **{"address-pool": "syltech-hs", "disabled": False})
            if site_host:
                api.path("ip", "hotspot", "walled-garden").add(**{"dst-host": site_host}, **c)
            if server_ip:
                api.path("ip", "hotspot", "walled-garden", "ip").add(action="accept", **{"dst-address": server_ip}, **c)
            # the hotspot writes its pages a moment after it's created; then point the sign-in page at Syltech
            files = api.path("file")
            for _ in range(10):
                page = next((f for f in files if str(f.get("name", "")).endswith("hotspot/login.html")), None)
                if page:
                    files.update(**{".id": page[".id"], "contents": _login_html(portal)})
                    break
                time.sleep(1)
            else:
                raise RuntimeError("the hotspot's sign-in page didn't appear")
        except (LibRouterosError, RuntimeError, StopIteration) as exc:
            _remove_hotspot(api)
            try:  # wlan1 back exactly as it was
                if "wlan" in locals() and was:
                    api.path("interface", "wireless").update(**{".id": wlan[".id"]}, **was)
                prof = api.path("interface", "wireless", "security-profiles")
                for p in list(prof):
                    if p.get("name") == "syltech-open":
                        prof.remove(p[".id"])
            except LibRouterosError:
                pass
            return HotspotResult("failed", f"Setting up the hotspot failed, so nothing was changed ({exc}).")
    return HotspotResult("ready", f"Hotspot ready: customers join the Wi-Fi called “{ssid}” and get your sign-in page.")


# ---- PPPoE server --------------------------------------------------------------------------------------------

PPPOE_COMMENT = "Syltech PPPoE"
PPPOE_POOL = "syltech-pppoe"
PPPOE_LOCAL = "10.20.0.1"
PPPOE_RANGE = "10.20.0.10-10.20.15.254"  # about 4,000 home customers per router
PPPOE_NET = "10.20.0.0/20"


def _rows(api, *path) -> list[dict]:
    try:
        return list(api.path(*path))
    except LibRouterosError:
        return []


def _wan_interfaces(api) -> set[str]:
    """How the router reaches the internet: never offer PPPoE to customers there."""
    wan = {r.get("interface", "") for r in _rows(api, "ip", "dhcp-client")}
    wan |= {r.get("interface", "") for r in _rows(api, "interface", "pppoe-client")}
    for r in _rows(api, "ip", "route"):
        if r.get("dst-address") == "0.0.0.0/0" and r.get("active", True):
            gw = str(r.get("immediate-gw") or r.get("gateway-status") or "")
            if "%" in gw:  # RouterOS 7: "10.0.0.1%ether1"
                wan.add(gw.split("%", 1)[1].split()[0])
            elif " via " in gw:  # RouterOS 6: "10.0.0.1 reachable via  ether1"
                wan.add(gw.rsplit(" via ", 1)[1].split()[0])
    return {w for w in wan if w}


def pppoe_ports(api) -> list[str]:
    """Where customers' modems plug in: the router's LAN bridge, else its free Ethernet ports."""
    wan = _wan_interfaces(api)
    ports = _rows(api, "interface", "bridge", "port")
    bridged = {p.get("interface", "") for p in ports}
    for b in _rows(api, "interface", "bridge"):
        name = b.get("name", "")
        members = {p.get("interface") for p in ports if p.get("bridge") == name}
        if name and name not in wan and not (members & wan) and name.lower().startswith("bridge"):
            return [name]
    return [e.get("name", "") for e in _rows(api, "interface", "ethernet")
            if e.get("name") and e.get("name") not in wan and e.get("name") not in bridged]


def _remove_pppoe(api) -> None:
    for path, key, value in [(("interface", "pppoe-server", "server"), "service-name", "syltech"),
                             (("ppp", "profile"), "name", "syltech-pppoe"), (("ip", "pool"), "name", PPPOE_POOL)]:
        for r in _rows(api, *path):
            if r.get(key) == value:
                try:
                    api.path(*path).remove(r[".id"])
                except LibRouterosError:
                    pass
    for path in (("ip", "firewall", "nat"), ("ip", "firewall", "filter")):
        for r in _rows(api, *path):
            if r.get("comment") == PPPOE_COMMENT:
                try:
                    api.path(*path).remove(r[".id"])
                except LibRouterosError:
                    pass


def setup_pppoe(router) -> HotspotResult:
    """Make the router a PPPoE server for home customers: an address pool, a server on its LAN and internet
    sharing for the pool. A router that already runs a PPPoE server is used as it is (packages take its
    addresses). On any error, removes what it added."""
    with session(router) as api:
        servers = _rows(api, "interface", "pppoe-server", "server")
        if any(s.get("service-name") == "syltech" for s in servers):
            return HotspotResult("ready", "PPPoE is set up: home customers' modems connect on "
                                 + ", ".join(s.get("interface", "") for s in servers) + ".")
        if servers:
            return HotspotResult("existing", "This router already runs a PPPoE server, so Syltech uses it as it is: "
                                 "home customers get the addresses its profile gives out.")
        if any(str(a.get("address", "")).startswith("10.20.") for a in _rows(api, "ip", "address")):
            return HotspotResult("skipped", "The 10.20.x network is already used on this router, so Syltech didn't "
                                 "add a PPPoE server. Set one up in WinBox (PPP → PPPoE Servers).")
        ports = pppoe_ports(api)
        if not ports:
            return HotspotResult("skipped", "This router has no free LAN port for home customers' modems, so Syltech "
                                 "didn't add a PPPoE server. Set one up in WinBox (PPP → PPPoE Servers).")
        c = {"comment": PPPOE_COMMENT}
        try:
            api.path("ip", "pool").add(name=PPPOE_POOL, ranges=PPPOE_RANGE, **c)
            api.path("ppp", "profile").add(name="syltech-pppoe", **{"local-address": PPPOE_LOCAL,
                                                                    "remote-address": PPPOE_POOL,
                                                                    "dns-server": PPPOE_LOCAL, "only-one": "yes"})
            for port in ports:
                api.path("interface", "pppoe-server", "server").add(**{
                    "service-name": "syltech", "interface": port, "default-profile": "syltech-pppoe",
                    "one-session-per-host": "yes", "authentication": "pap,chap,mschap2", "disabled": "no"})
            api.path("ip", "firewall", "nat").add(chain="srcnat", action="masquerade",
                                                   **{"src-address": PPPOE_NET}, **c)
            api.path("ip", "dns").update(**{"allow-remote-requests": True})
            filt = api.path("ip", "firewall", "filter")
            for wan in _wan_interfaces(api):  # customers use the router's DNS; the internet side must not
                for proto in ("udp", "tcp"):
                    filt.add(chain="input", protocol=proto, action="drop",
                             **{"in-interface": wan, "dst-port": "53"}, **c)
        except LibRouterosError as exc:
            _remove_pppoe(api)
            return HotspotResult("failed", f"Setting up PPPoE failed, so nothing was changed ({exc}).")
    return HotspotResult("ready", "PPPoE is set up: home customers' modems connect on " + ", ".join(ports) + ".")


def ppp_defaults(api) -> dict:
    """The addresses home customers get on this router (local, remote/pool, DNS), from its PPPoE server's default
    profile, so the speed profiles Syltech adds for packages hand out working addresses too."""
    servers = [s for s in _rows(api, "interface", "pppoe-server", "server") if s.get("disabled") not in (True, "true")]
    if not servers:
        return {}
    mine = next((s for s in servers if s.get("service-name") == "syltech"), servers[0])
    name = mine.get("default-profile") or "default"
    row = next((p for p in _rows(api, "ppp", "profile") if p.get("name") == name), None) or {}
    return {k: str(row[k]) for k in ("local-address", "remote-address", "dns-server") if row.get(k)}

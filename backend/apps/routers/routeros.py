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

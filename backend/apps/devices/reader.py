"""Read who is online from a router, in one API session, asking only for the fields we use (.proplist).

Returns plain dicts so the rules don't care whether the readings came from a real router or the demo
generator. Everything here is best effort: a menu that doesn't exist on this router (no hotspot, no Wi-Fi)
just yields nothing.
"""

import re

from librouteros.exceptions import LibRouterosError

_DUR = re.compile(r"(\d+)([wdhms])")
_SECS = {"w": 604800, "d": 86400, "h": 3600, "m": 60, "s": 1}


def seconds(v) -> int:
    """RouterOS durations: '1w2d3h4m5s', '00:12:30' or '3h4m'."""
    v = str(v or "")
    if ":" in v and not _DUR.search(v):
        parts = [int(p or 0) for p in v.split(":")]
        while len(parts) < 3:
            parts.insert(0, 0)
        return parts[-3] * 3600 + parts[-2] * 60 + parts[-1]
    return sum(int(n) * _SECS[u] for n, u in _DUR.findall(v))


def dbm(v) -> int | None:
    """'-63', '-63dBm@6Mbps' or '-63,-65' (per chain): the first number."""
    m = re.search(r"-?\d+", str(v or ""))
    return int(m.group()) if m else None


def rate_pair(v) -> tuple[int, int]:
    """Simple-queue 'upload/download' in bits/s (from the customer's side), e.g. '120000/2400000'."""
    try:
        up, down = str(v or "0/0").split("/")[:2]
        return _bps(up), _bps(down)
    except ValueError:
        return 0, 0


def _byte_pair(v) -> tuple[int, int]:
    """Simple-queue 'bytes' = 'upload/download' since the session's queue appeared (resets on reconnect)."""
    try:
        up, down = str(v or "0/0").split("/")[:2]
        return int(up), int(down)
    except ValueError:
        return 0, 0


def _bps(v: str) -> int:
    v = v.strip().lower()
    mult = {"k": 1_000, "m": 1_000_000, "g": 1_000_000_000}.get(v[-1:], 1)
    try:
        return int(float(v.rstrip("kmg") or 0) * mult)
    except ValueError:
        return 0


def _rows(api, cmd: str, props: str) -> list[dict]:
    try:
        return list(api(cmd, **{".proplist": props}))
    except LibRouterosError:
        return []


def read_live(api) -> dict:
    ppp = [{"name": r.get("name", ""), "mac": str(r.get("caller-id", "")).upper(), "ip": r.get("address", ""),
            "uptime": seconds(r.get("uptime"))}
           for r in _rows(api, "/ppp/active/print", "name,caller-id,address,uptime,service")
           if r.get("service", "pppoe") == "pppoe"]  # not VPN logins (the Syltech tunnel, site links)
    hotspot = [{"user": r.get("user", ""), "mac": str(r.get("mac-address", "")).upper(), "ip": r.get("address", ""),
                "uptime": seconds(r.get("uptime")), "idle": seconds(r.get("idle-time"))}
               for r in _rows(api, "/ip/hotspot/active/print", "user,mac-address,address,uptime,idle-time")]
    wifi = _rows(api, "/interface/wifi/registration-table/print", "mac-address,interface,signal,uptime")
    if not wifi:  # RouterOS 6 / older wireless package
        wifi = _rows(api, "/interface/wireless/registration-table/print",
                     "mac-address,interface,signal-strength,uptime")
    radios = {str(r.get("mac-address", "")).upper(): {"signal": dbm(r.get("signal", r.get("signal-strength"))),
                                                       "ap": r.get("interface", "")} for r in wifi}
    leases = {str(r.get("mac-address", "")).upper(): r.get("host-name", "")
              for r in _rows(api, "/ip/dhcp-server/lease/print", "mac-address,host-name")}
    queues = {}
    for r in _rows(api, "/queue/simple/print", "name,rate,max-limit,bytes"):
        name = str(r.get("name", ""))
        if name.startswith("<") and name.endswith(">"):  # dynamic: <pppoe-USER> or <hotspot-USER>
            name = name[1:-1].split("-", 1)[-1]
        _, down = rate_pair(r.get("rate"))
        _, cap = rate_pair(r.get("max-limit"))
        up_b, down_b = _byte_pair(r.get("bytes"))
        queues[name] = {"down_bps": down, "cap_bps": cap, "down_bytes": down_b, "up_bytes": up_b}
    # Who signed in on which phone lately (the router's sign-in cookies): links a phone to its login even when its
    # session ended between two readings.
    cookies = [{"user": r.get("user", ""), "mac": str(r.get("mac-address", "")).upper()}
               for r in _rows(api, "/ip/hotspot/cookie/print", "user,mac-address")]
    return {"ppp": ppp, "hotspot": hotspot, "radios": radios, "leases": leases, "queues": queues, "cookies": cookies}

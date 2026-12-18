"""Speed tests. The browser measures against Cloudflare's nearest server, like fast.com, so the result matches what
the customer sees. Meanwhile Syltech reads the login's speed queue on the router every second, to check that the
device tested really is on that connection and that the router gives the package its speed.

Two kinds of target:
- a customer: their own login is watched (they test from their dashboard, or a technician on their connection);
- a package (or a speed profile, through a package that uses it): a short-lived test login with the package's
  router profile is added to the routers, the tester signs in with it, and it is removed after 30 minutes. It is
  not a customer, so it never shows in lists, billing or analytics.
"""

import secrets
import statistics
import time

from celery import shared_task
from django.utils import timezone
from librouteros.exceptions import LibRouterosError
from librouteros.query import Key

from apps.routers import routeros
from apps.routers.models import Router

from .models import SpeedTest

WATCH_SECONDS = 45  # long enough for latency + download + upload in the browser
TEST_LOGIN_MINUTES = 30
TEST_MARK = "syltech-test:"  # never "syltech:", so the customer sync leaves test logins alone
MENUS = {"pppoe": ("ppp", "secret"), "hotspot": ("ip", "hotspot", "user")}
ACTIVE = {"pppoe": (("ppp", "active"), "name"), "hotspot": (("ip", "hotspot", "active"), "user")}


def plan_of(test: SpeedTest, package) -> None:
    bw = package.bandwidth if package is not None else None
    if bw is None:
        return
    test.plan_down_kbps, test.plan_up_kbps = bw.download_kbps, bw.upload_kbps
    test.burst_down_kbps = bw.burst_download_kbps or None
    test.burst_up_kbps = bw.burst_upload_kbps or None
    test.burst_seconds = bw.burst_seconds or None


def network_check(test: SpeedTest, request) -> None:
    """Is the device being tested on this ISP's network? Its public IP (as it reaches Syltech) should be one of the
    routers' public IPs (as their tunnels reach Syltech): customers on the Wi-Fi or a PPPoE line share their router's
    internet address. None when it can't tell (no tunnel addresses known yet, or the device came over IPv6)."""
    from apps.core.ratelimit import client_ip

    ip = client_ip(request)
    routers = {e.rpartition(":")[0] for e in Router.objects.filter(isp_id=test.isp_id, enabled=True)
               .exclude(wg_endpoint="").exclude(connection=Router.Connection.DEMO)
               .values_list("wg_endpoint", flat=True)[:500]}
    on = None if not routers or ":" in ip or not ip.replace(".", "").isdigit() else ip in routers
    test.samples = {**(test.samples or {}), "net": {"device_ip": ip, "on": on}}
    SpeedTest.objects.filter(pk=test.pk).update(samples=test.samples)


def candidate_routers(test: SpeedTest) -> list[Router]:
    qs = Router.objects.filter(isp_id=test.isp_id, enabled=True, status=Router.Status.ONLINE,
                               mode__in=[test.kind, Router.Mode.BOTH]).exclude(connection=Router.Connection.DEMO)
    routers = list(qs[:20])
    if test.router_id:  # where they were last seen first
        routers.sort(key=lambda r: r.pk != test.router_id)
    return routers


def new_test_login() -> tuple[str, str]:
    return "speedtest-" + secrets.token_hex(3), str(secrets.randbelow(10**8)).zfill(8)


# ---- router side (router-gateway queue: names under apps.routers.*) ------------------------------------------

def _queue_rate(api, kind: str, login: str) -> tuple[int, int] | None:
    from .reader import rate_pair

    name = f"<{kind}-{login}>"
    try:  # filtered on the router: a busy router has thousands of queues
        for r in api.path("queue", "simple").select(Key("name"), Key("rate")).where(Key("name") == name):
            up, down = rate_pair(r.get("rate"))
            return down or 0, up or 0
    except LibRouterosError:
        return None
    return None


def _is_active(api, kind: str, login: str) -> bool:
    menu, field = ACTIVE[kind]
    try:
        return any(s.get(field) == login for s in api.path(*menu))
    except LibRouterosError:
        return False


@shared_task(name="apps.routers.speedtest_watch", soft_time_limit=WATCH_SECONDS + 40, time_limit=WATCH_SECONDS + 50)
def watch(test_id: int) -> str:
    """Find the router the login is on and read its queue every second while the browser tests."""
    test = SpeedTest.objects.filter(pk=test_id).first()
    if test is None or not test.login:
        return "skipped"
    if not candidate_routers(test):  # only demo routers (no device behind them), or none online
        SpeedTest.objects.filter(pk=test_id).update(router_note="no_device")
        return "no device"
    deadline = time.monotonic() + WATCH_SECONDS
    found = None
    while found is None and time.monotonic() < deadline - 10:  # a package tester may still be signing in
        for r in candidate_routers(test):
            try:
                with routeros.session(r) as api:
                    if _is_active(api, test.kind, test.login):
                        found = r
                        break
            except (routeros.RouterUnreachable, routeros.RouterAuthFailed):
                continue
        if found is None:
            time.sleep(3)
    if found is None:
        SpeedTest.objects.filter(pk=test_id).update(router_note="not_connected")
        return "not connected"
    down, up = [], []
    try:
        with routeros.session(found) as api:
            while time.monotonic() < deadline:
                t0 = time.monotonic()
                rate = _queue_rate(api, test.kind, test.login)
                if rate is None:
                    break
                down.append(rate[0] // 1000)
                up.append(rate[1] // 1000)
                time.sleep(max(0.0, 1 - (time.monotonic() - t0)))
    except (routeros.RouterUnreachable, routeros.RouterAuthFailed):
        pass
    samples = dict(SpeedTest.objects.filter(pk=test_id).values_list("samples", flat=True).first() or {})
    samples["router_down"], samples["router_up"] = down[:90], up[:90]
    fields = {"router": found, "samples": samples, "router_note": "no_queue" if not down else ""}
    if down and max(down) > 0:
        peak = max(down)
        busy = [i for i, v in enumerate(down) if v >= peak * 0.25]  # the seconds the download ran
        skip = test.burst_seconds or 0
        steady = [down[i] for i in busy[skip:]] or [down[i] for i in busy]
        fields.update(router_peak_down_kbps=peak, router_down_kbps=int(statistics.median(steady)))
    SpeedTest.objects.filter(pk=test_id).update(**fields)
    return "ok"


@shared_task(name="apps.routers.speedtest_login")
def add_test_login(test_id: int, password: str) -> str:
    """Put the package's test login on every online router that has the package's profile."""
    test = SpeedTest.objects.filter(pk=test_id).select_related("package").first()
    if test is None or test.package is None:
        return "skipped"
    added = 0
    for r in candidate_routers(test):
        profile = (r.package_profiles or {}).get(test.kind, {}).get(str(test.package_id))
        if not profile:
            continue
        attrs = {"name": test.login, "password": password, "profile": profile, "comment": f"{TEST_MARK}{test.pk}"}
        if test.kind == "hotspot":
            attrs["limit-uptime"] = f"{TEST_LOGIN_MINUTES}m"
        else:
            attrs["service"] = "pppoe"
        try:
            with routeros.session(r) as api:
                api.path(*MENUS[test.kind]).add(**attrs)
                added += 1
        except (routeros.RouterUnreachable, routeros.RouterAuthFailed, LibRouterosError):
            continue
    if not added:
        SpeedTest.objects.filter(pk=test_id).update(status="failed", router_note="no_router")
    remove_test_login.apply_async((test_id,), countdown=TEST_LOGIN_MINUTES * 60)
    return f"added on {added}"


@shared_task(name="apps.routers.speedtest_cleanup")
def remove_test_login(test_id: int) -> int:
    """Remove a package test login (and its session) from every router."""
    test = SpeedTest.objects.filter(pk=test_id).first()
    if test is None or not test.login:
        return 0
    removed = 0
    mark = f"{TEST_MARK}{test.pk}"
    for r in Router.objects.filter(isp_id=test.isp_id, enabled=True, status=Router.Status.ONLINE).exclude(
            connection=Router.Connection.DEMO)[:50]:
        try:
            with routeros.session(r) as api:
                menu = api.path(*MENUS[test.kind])
                for row in list(menu):
                    if row.get("comment") == mark:
                        menu.remove(row[".id"])
                        removed += 1
                amenu, field = ACTIVE[test.kind]
                active = api.path(*amenu)
                for s in list(active):
                    if s.get(field) == test.login:
                        active.remove(s[".id"])
        except (routeros.RouterUnreachable, routeros.RouterAuthFailed, LibRouterosError):
            continue
    return removed


@shared_task(name="apps.routers.disconnect_session")
def disconnect(router_id: str, kind: str, login: str) -> str:
    """Cut one live session (the Live monitor's Disconnect). The device can sign straight back in."""
    r = Router.objects.filter(pk=router_id).first()
    if r is None or r.connection == Router.Connection.DEMO or kind not in ACTIVE:
        return "skipped"
    menu, field = ACTIVE[kind]
    with routeros.session(r) as api:
        active = api.path(*menu)
        for s in list(active):
            if s.get(field) == login:
                active.remove(s[".id"])
                return "cut"
    return "not found"


# ---- results ----------------------------------------------------------------------------------------------

def finish(test: SpeedTest, data) -> SpeedTest:
    for f in ("down_kbps", "up_kbps", "peak_down_kbps", "peak_up_kbps", "latency_ms", "jitter_ms", "server"):
        setattr(test, f, getattr(data, f))
    fresh = dict(SpeedTest.objects.filter(pk=test.pk).values_list("samples", flat=True).first() or {})
    fresh.update({"down": [int(x) for x in data.down_samples[:60]], "up": [int(x) for x in data.up_samples[:60]]})
    test.samples = fresh
    test.status, test.finished_at = "done", timezone.now()
    test.save(update_fields=["down_kbps", "up_kbps", "peak_down_kbps", "peak_up_kbps", "latency_ms", "jitter_ms",
                             "server", "samples", "status", "finished_at"])
    return test


def router_check(t: SpeedTest) -> str:
    """One sentence on what the router saw, comparing it with the browser's numbers."""
    if ((t.samples or {}).get("net") or {}).get("on") is False and t.router_note != "no_device":
        return ("This device wasn't on your network during the test (its internet came from another connection), so "
                "the numbers are its own internet, not this package. Connect it to your Wi-Fi or line and test again.")
    if t.router_note == "not_connected":
        return (f"{t.login} wasn't connected on any router during the test, so the device tested wasn't on this "
                "connection.")
    if t.router_note == "no_device":
        return ("No real router serves this login (only demo routers, or none online), so there was nothing to check "
                "on a router: the numbers above are this device's own internet.")
    if t.router_note == "no_router":
        return "The package isn't on any online router yet, so the test login couldn't be added."
    if t.router_peak_down_kbps is None:
        return "The router check is still running." if t.status == "running" or (
            t.finished_at and (timezone.now() - t.finished_at).total_seconds() < 30) else \
            "Syltech couldn't read this login's speed queue on the router."
    if t.peak_down_kbps and t.router_peak_down_kbps < t.peak_down_kbps * 0.3:
        return ("The router saw little traffic for this login during the test, so the device tested may not be on "
                "this connection.")
    return f"The router saw up to {t.router_peak_down_kbps / 1000:.1f} Mbps for {t.login} during the test."


def out(t: SpeedTest) -> dict:
    return {
        "id": t.id, "target": t.target, "source": t.source, "kind": t.kind, "login": t.login, "status": t.status,
        "subscriber": ({"id": str(t.subscriber_id), "name": t.subscriber.full_name or t.subscriber.username}
                       if t.subscriber_id else None),
        "package": {"id": str(t.package_id), "name": t.package.name} if t.package_id else None,
        "router": t.router.name if t.router_id else "",
        "plan": {"down_kbps": t.plan_down_kbps, "up_kbps": t.plan_up_kbps, "burst_down_kbps": t.burst_down_kbps,
                 "burst_up_kbps": t.burst_up_kbps, "burst_seconds": t.burst_seconds},
        "down_kbps": t.down_kbps, "up_kbps": t.up_kbps, "peak_down_kbps": t.peak_down_kbps,
        "peak_up_kbps": t.peak_up_kbps, "latency_ms": t.latency_ms, "jitter_ms": t.jitter_ms, "server": t.server,
        "router_peak_down_kbps": t.router_peak_down_kbps, "router_down_kbps": t.router_down_kbps,
        "router_check": router_check(t), "samples": t.samples or {}, "created_at": t.created_at,
        "network": (t.samples or {}).get("net"),
        "finished_at": t.finished_at,
    }

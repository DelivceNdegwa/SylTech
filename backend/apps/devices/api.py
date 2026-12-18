"""Service availability → Customers: who's online, how healthy, what needs attention.

Live state comes from Redis (one multi-get for the ISP's routers); issues from Postgres with keyset pages.
The summary is cached for 20 seconds per ISP and filter.
"""

from datetime import datetime, timedelta
from typing import Literal
from uuid import UUID

from django.core.cache import cache
from django.db.models import Count, Q
from django.utils import timezone
from ninja import Field, Query, Schema
from ninja import Router as NinjaRouter

from apps.accounts.auth import get_tenant, jwt_auth
from apps.core.errors import NotFound
from apps.routers.models import Router

from .live import state_key
from .models import CustomerIssue

router = NinjaRouter(tags=["live"], auth=jwt_auth)
K = CustomerIssue.Kind
KindT = Literal["all", "pppoe", "hotspot"]


def words(kind: str, ev: dict) -> str:
    """The problem in plain words, as an ISP would say it on the phone."""
    if kind == K.PAID_OFFLINE:
        seen = ev.get("last_seen")
        if seen:
            when = timezone.localtime(datetime.fromisoformat(seen))
            return f"Paid, but not connected since {when:%a %d %b, %H:%M}"
        return "Paid, but hasn't connected yet"
    if kind == K.RECONNECTS:
        return f"Reconnected {ev.get('times', 3)} times in the last hour"
    if kind == K.WEAK_SIGNAL:
        ap = f" on {ev['ap']}" if ev.get("ap") else ""
        return f"Weak Wi-Fi signal ({ev.get('signal')} dBm){ap}"
    if kind == K.NO_LIMIT:
        return "Online with no speed limit on the router"
    if kind == K.OVER_PLAN:
        return f"Getting {ev.get('mbps')} Mbps on a {ev.get('plan_mbps')} Mbps plan"
    if kind == K.AFTER_EXPIRY:
        return "Still online after their package ended"
    if kind == K.SHARING:
        return f"Logged in from {ev.get('sessions', 2)} places at once"
    return CustomerIssue.Kind(kind).label


def _live_rows(isp_id, kind: str = "all", site: str = "", router_id: UUID | None = None):
    """Every live session on this ISP's online routers (Redis), filtered."""
    qs = Router.objects.filter(isp_id=isp_id, enabled=True, status=Router.Status.ONLINE)
    if router_id:
        qs = qs.filter(pk=router_id)
    if site:
        qs = qs.filter(site=site)
    ids = list(qs.values_list("id", flat=True)[:500])
    states = cache.get_many([state_key(i) for i in ids]) if ids else {}
    rows, fresh = [], 0
    for st in states.values():
        fresh += 1
        for r in st["rows"]:
            if kind == "all" or r["kind"] == kind:
                rows.append({**r, "router_id": st["router"], "router": st["router_name"], "site": st["site"]})
    return rows, fresh, len(ids)


class SummaryQ(Schema):
    kind: KindT = "all"
    site: str = Field("", max_length=120)
    router: UUID | None = None


@router.get("")
def summary(request, q: Query[SummaryQ]):
    ctx = get_tenant(request)
    key = f"live:sum:{ctx.isp.pk}:{q.kind}:{q.site}:{q.router}"
    out = cache.get(key)
    if out is not None:
        return out
    from apps.subscribers.models import Subscriber

    rows, fresh, routers = _live_rows(ctx.isp.pk, q.kind, q.site, q.router)
    now = timezone.now()
    issues = CustomerIssue.objects.filter(isp=ctx.isp, ended_at__isnull=True)
    homes = Subscriber.objects.filter(isp=ctx.isp, kind="pppoe", package__isnull=False, expires_at__gt=now,
                                      is_disabled=False)
    if q.kind == "hotspot":
        issues = issues.filter(subscriber__kind="hotspot")
    elif q.kind == "pppoe":
        issues = issues.filter(subscriber__kind="pppoe")
    if q.router:
        issues, homes = issues.filter(router_id=q.router), homes.filter(router_id=q.router)
    elif q.site:
        issues, homes = issues.filter(router__site=q.site), homes.filter(router__site=q.site)
    counts = issues.aggregate(unhealthy=Count("subscriber", distinct=True, filter=Q(anomaly=False)),
                              anomalies=Count("id", filter=Q(anomaly=True)))
    by_kind = dict(issues.values_list("kind").annotate(n=Count("id")))
    hotspot_paying = sum(1 for r in rows if r["kind"] == "hotspot" and r["sub"])
    paying = (homes.count() if q.kind != "hotspot" else 0) + (hotspot_paying if q.kind != "pppoe" else 0)
    health = round(100 * (1 - counts["unhealthy"] / paying), 1) if paying else None
    makers: dict[str, int] = {}
    signal = {"good": 0, "fair": 0, "weak": 0}
    sites: dict[str, dict] = {}
    for r in rows:
        if r.get("maker"):
            makers[r["maker"]] = makers.get(r["maker"], 0) + 1
        s = r.get("signal")
        if s is not None:
            signal["good" if s >= -65 else "fair" if s >= -75 else "weak"] += 1
        e = sites.setdefault(r["site"] or r["router"], {"name": r["site"] or r["router"], "online": 0, "problems": 0})
        e["online"] += 1
        e["problems"] += 1 if r["issues"] else 0
    out = {
        "at": now.isoformat(), "routers_reporting": fresh, "routers": routers,
        "online": len(rows), "online_pppoe": sum(1 for r in rows if r["kind"] == "pppoe"),
        "online_hotspot": sum(1 for r in rows if r["kind"] == "hotspot"),
        "not_in_syltech": sum(1 for r in rows if not r["sub"]),
        "paying": paying, "health": health, "unhealthy": counts["unhealthy"], "anomalies": counts["anomalies"],
        "by_kind": {k: by_kind.get(k, 0) for k in K.values},
        "makers": sorted(({"name": k, "n": v} for k, v in makers.items()), key=lambda x: -x["n"])[:8],
        "signal": signal,
        "by_site": sorted(sites.values(), key=lambda x: -x["online"])[:12],
    }
    cache.set(key, out, 20)
    return out


class IssueOut(Schema):
    id: int
    kind: str
    anomaly: bool
    text: str
    started_at: datetime
    ended_at: datetime | None
    subscriber_id: UUID
    customer: str
    customer_kind: str
    phone: str
    router: str
    evidence: dict


class IssuesQ(Schema):
    kind: KindT = "all"
    group: Literal["unhealthy", "anomalies", "all"] = "all"
    status: Literal["open", "closed"] = "open"
    site: str = Field("", max_length=120)
    router: UUID | None = None
    before: int | None = None
    page: int | None = Field(None, ge=1, le=10000)
    limit: int = Field(25, ge=1, le=100)


@router.get("/issues")
def issues(request, q: Query[IssuesQ]):
    ctx = get_tenant(request)
    qs = CustomerIssue.objects.filter(isp=ctx.isp, ended_at__isnull=q.status == "open")
    if q.group != "all":
        qs = qs.filter(anomaly=q.group == "anomalies")
    if q.kind != "all":
        qs = qs.filter(subscriber__kind=q.kind)
    if q.router:
        qs = qs.filter(router_id=q.router)
    elif q.site:
        qs = qs.filter(router__site=q.site)
    total = None
    if q.page:
        total = qs.count()
        start = (q.page - 1) * q.limit
        page = list(qs.select_related("subscriber", "router").order_by("-id")[start:start + q.limit])
        more = False
    else:
        if q.before:
            qs = qs.filter(id__lt=q.before)
        page = list(qs.select_related("subscriber", "router").order_by("-id")[: q.limit + 1])
        more = len(page) > q.limit
        page = page[: q.limit]
    items = [{
        "id": i.id, "kind": i.kind, "anomaly": i.anomaly, "text": words(i.kind, i.evidence),
        "started_at": i.started_at, "ended_at": i.ended_at, "subscriber_id": i.subscriber_id,
        "customer": i.subscriber.full_name or i.subscriber.username or i.subscriber.phone or i.subscriber.mac_address,
        "customer_kind": i.subscriber.kind, "phone": i.subscriber.phone,
        "router": i.router.name if i.router else "", "evidence": i.evidence,
    } for i in page]
    return {"items": items, "next": page[-1].id if more and page else None, "total": total, "page": q.page}


class DevicesQ(Schema):
    kind: KindT = "all"
    site: str = Field("", max_length=120)
    router: UUID | None = None
    q: str = Field("", max_length=60)
    problems: bool = False
    page: int = Field(1, ge=1, le=1000)
    page_size: int = Field(50, ge=10, le=100)


@router.get("/devices")
def devices(request, q: Query[DevicesQ]):
    """Everyone online right now, people with a problem first."""
    ctx = get_tenant(request)
    rows, _, _ = _live_rows(ctx.isp.pk, q.kind, q.site, q.router)
    term = q.q.strip().lower()
    if term:
        rows = [r for r in rows if term in " ".join(str(r.get(k) or "") for k in
                                                     ("name", "login", "mac", "ip", "device", "maker")).lower()]
    if q.problems:
        rows = [r for r in rows if r["issues"]]
    rows.sort(key=lambda r: (not r["issues"], r["sub"] is None, (r["name"] or r["login"]).lower()))
    start = (q.page - 1) * q.page_size
    return {"items": rows[start:start + q.page_size], "total": len(rows), "page": q.page, "page_size": q.page_size}


@router.get("/subscriber/{sub_id}")
def subscriber_live(request, sub_id: UUID):
    """One customer right now: online or not, their device, and open problems."""
    from apps.subscribers.models import Subscriber

    ctx = get_tenant(request)
    sub = Subscriber.objects.filter(isp=ctx.isp, pk=sub_id).only("id", "router_id", "last_seen_at").first()
    if sub is None:
        raise NotFound("No such subscriber.")
    rows, _, _ = _live_rows(ctx.isp.pk, router_id=sub.router_id) if sub.router_id else _live_rows(ctx.isp.pk)
    mine = [r for r in rows if r["sub"] == str(sub.pk)]
    open_ = [{"id": i.id, "kind": i.kind, "anomaly": i.anomaly, "text": words(i.kind, i.evidence),
              "started_at": i.started_at}
             for i in CustomerIssue.objects.filter(subscriber=sub, ended_at__isnull=True).order_by("-id")[:10]]
    return {"online": bool(mine), "sessions": mine[:5], "last_seen_at": sub.last_seen_at, "issues": open_}


# ---- Live monitor: every account of one kind, online or not --------------------------------------------------

class MonitorQ(Schema):
    kind: Literal["all", "pppoe", "hotspot"] = "all"
    router: UUID | None = None
    status: Literal["all", "online", "offline", "offline3d", "near", "disabled", "unknown"] = "all"
    q: str = Field("", max_length=60)
    page: int = Field(1, ge=1, le=1000)
    page_size: int = Field(50, ge=10, le=5000)


MONITOR_CAP = 20000  # accounts read for one view; far beyond a small ISP


def _monitor_rows(isp_id, kind: str, router_id: UUID | None, now):
    from apps.subscribers.models import Subscriber

    live, fresh, total = _live_rows(isp_id, kind, router_id=router_id)
    by_sub = {}
    for r in live:
        if r["sub"]:
            by_sub.setdefault(r["sub"], []).append(r)
    qs = Subscriber.objects.filter(isp_id=isp_id)
    if kind != "all":
        qs = qs.filter(kind=kind)
    if router_id:  # accounts seen on this router, and whoever is online there now
        qs = qs.filter(Q(router_id=router_id) | Q(pk__in=list(by_sub)))
    subs = (qs.select_related("package__bandwidth")
            .only("id", "full_name", "username", "mac_address", "phone", "expires_at", "is_disabled", "kind",
                  "last_seen_at", "package__name", "package__bandwidth__download_kbps",
                  "package__bandwidth__upload_kbps", "router__name")
            .order_by("username")[:MONITOR_CAP])
    stale = now - timedelta(days=3)
    rows = []
    for s in subs:
        sess = by_sub.get(str(s.pk), [])
        first = sess[0] if sess else {}
        plan = s.package.bandwidth.download_kbps if s.package_id and s.package.bandwidth_id else None
        state = s.state(now)
        online = bool(sess)
        down_bps = sum(x.get("down_bps") or 0 for x in sess)
        rows.append({
            "sub": str(s.pk), "kind": s.kind, "name": s.full_name, "login": s.username or s.mac_address,
            "phone": s.phone,
            "ip": first.get("ip", ""), "mac": first.get("mac", "") or s.mac_address,
            "device": first.get("device") or first.get("maker", ""), "uptime": first.get("uptime"),
            "router": first.get("router", ""), "router_id": first.get("router_id"),
            "down_bytes": sum(x.get("down_bytes") or 0 for x in sess),
            "up_bytes": sum(x.get("up_bytes") or 0 for x in sess),
            "down_bps": down_bps, "plan_kbps": plan, "package": s.package.name if s.package_id else "",
            "plan_up_kbps": s.package.bandwidth.upload_kbps if plan else None,
            "sessions": len(sess), "state": state, "online": online, "expires_at": s.expires_at,
            "last_seen_at": now if online else s.last_seen_at,
            "issues": sum(len(x.get("issues") or []) for x in sess),
            "near": bool(online and plan and down_bps >= plan * 1000 * 0.9),
            "offline3d": not online and (s.last_seen_at is None or s.last_seen_at < stale),
        })
    for r in live:  # on the router but not a Syltech customer (added by hand, or an old account)
        if not r["sub"]:
            rows.append({"sub": None, "kind": r.get("kind", ""), "name": "", "login": r.get("login", ""),
                         "phone": "", "ip": r.get("ip", ""),
                         "mac": r.get("mac", ""), "device": r.get("device") or r.get("maker", ""),
                         "uptime": r.get("uptime"), "router": r.get("router", ""), "router_id": r.get("router_id"),
                         "down_bytes": r.get("down_bytes") or 0, "up_bytes": r.get("up_bytes") or 0,
                         "down_bps": r.get("down_bps") or 0, "plan_kbps": r.get("plan_kbps"), "package": "",
                         "plan_up_kbps": None, "sessions": 1, "state": "unknown", "online": True,
                         "expires_at": None, "last_seen_at": now, "issues": len(r.get("issues") or []),
                         "near": False, "offline3d": False})
    return rows, fresh, total


def _monitor_filter(rows, status: str, term: str):
    pick = {"online": lambda r: r["online"], "offline": lambda r: not r["online"],
            "offline3d": lambda r: r["offline3d"], "near": lambda r: r["near"],
            "disabled": lambda r: r["state"] in ("disabled", "expired"), "unknown": lambda r: r["sub"] is None}
    if status in pick:
        rows = [r for r in rows if pick[status](r)]
    term = term.strip().lower()
    if term:
        rows = [r for r in rows if term in " ".join(str(r.get(k) or "") for k in
                                                     ("name", "login", "phone", "mac", "ip", "package")).lower()]
    return rows


@router.get("/monitor")
def monitor(request, q: Query[MonitorQ]):
    """The Live monitor: every account (or only PPPoE / hotspot) with its live session if it has one, online
    first."""
    ctx = get_tenant(request)
    now = timezone.now()
    rows, fresh, total = _monitor_rows(ctx.isp.pk, q.kind, q.router, now)
    online = [r for r in rows if r["online"]]
    summary = {
        "accounts": sum(1 for r in rows if r["sub"]), "online": len(online),
        "offline": sum(1 for r in rows if not r["online"]), "offline3d": sum(1 for r in rows if r["offline3d"]),
        "near": sum(1 for r in rows if r["near"]), "unknown": sum(1 for r in rows if r["sub"] is None),
        "disabled": sum(1 for r in rows if r["state"] in ("disabled", "expired")),
        "down_bps": sum(r["down_bps"] for r in online),
        "traffic_bytes": sum(r["down_bytes"] + r["up_bytes"] for r in online),
        "sessions": sum(r["sessions"] for r in online),
    }
    rq = Router.objects.filter(isp_id=ctx.isp.pk, enabled=True)
    if q.kind != "all":
        rq = rq.filter(mode__in=[q.kind, Router.Mode.BOTH])
    routers = list(rq.order_by("name").values("id", "name", "status", "site")[:100])
    rows = _monitor_filter(rows, q.status, q.q)
    rows.sort(key=lambda r: (not r["online"], -(r["down_bps"] or 0), (r["name"] or r["login"]).lower()))
    start = (q.page - 1) * q.page_size
    return {"summary": summary, "routers": routers, "watched": fresh, "router_count": total,
            "items": rows[start:start + q.page_size], "total": len(rows), "page": q.page, "page_size": q.page_size}


class DisconnectIn(Schema):
    router_id: UUID
    kind: Literal["pppoe", "hotspot"]
    login: str = Field(min_length=1, max_length=64)


@router.post("/monitor/disconnect")
def disconnect(request, data: DisconnectIn):
    """Cut one live session. The device usually reconnects straight away; this clears a stuck session."""
    from apps.audit import services as audit

    from . import speedtest

    ctx = get_tenant(request, roles=("owner", "admin", "technician", "support"))
    r = Router.objects.filter(isp=ctx.isp, pk=data.router_id).first()
    if r is None:
        raise NotFound("No such router.")
    speedtest.disconnect.delay(str(r.pk), data.kind, data.login)
    audit.record("router.session_cut", request=request, isp=ctx.isp, target=r, payload={"login": data.login})
    return {"ok": True}


# ---- Speed tests (staff) ------------------------------------------------------------------------------------

class SpeedStartIn(Schema):
    target: Literal["customer", "package", "profile"]
    subscriber_id: UUID | None = None
    package_id: UUID | None = None
    bandwidth_id: UUID | None = None
    kind: Literal["pppoe", "hotspot"] | None = None  # for a speed profile used by both kinds of package


class SpeedResultIn(Schema):
    down_kbps: int = Field(ge=0, le=10_000_000)
    up_kbps: int = Field(ge=0, le=10_000_000)
    peak_down_kbps: int = Field(ge=0, le=10_000_000)
    peak_up_kbps: int = Field(ge=0, le=10_000_000)
    latency_ms: int = Field(ge=0, le=60_000)
    jitter_ms: int = Field(ge=0, le=60_000)
    server: str = Field("", max_length=60)
    down_samples: list[int] = Field(default_factory=list, max_length=120)
    up_samples: list[int] = Field(default_factory=list, max_length=120)


def _speed_qs(isp):
    from .models import SpeedTest

    return SpeedTest.objects.filter(isp=isp).select_related("subscriber", "package", "router")


@router.post("/speed-tests")
def speed_start(request, data: SpeedStartIn):
    """Start a test. A customer's own login is watched on the router straight away; a package (or speed profile)
    gets a test login to sign in with first."""
    from apps.core.errors import ApiError
    from apps.core.ratelimit import check_rate_limit
    from apps.packages.models import Package
    from apps.subscribers.models import Subscriber

    from . import speedtest
    from .models import SpeedTest

    ctx = get_tenant(request, roles=("owner", "admin", "technician", "support"))
    check_rate_limit("speedtest", str(ctx.isp.pk), limit=30, window_seconds=600)
    t = SpeedTest(isp=ctx.isp, started_by=request.auth, source=SpeedTest.Source.STAFF)
    password = ""
    if data.target == "customer":
        sub = (Subscriber.objects.filter(isp=ctx.isp, pk=data.subscriber_id)
               .select_related("package__bandwidth").first())
        if sub is None:
            raise NotFound("No such customer.")
        if not sub.username and not sub.mac_address:
            raise ApiError("This customer has no login on the router yet.", code="no_login")
        t.target, t.subscriber, t.kind = SpeedTest.Target.CUSTOMER, sub, sub.kind
        t.login, t.router_id, t.package = sub.login_name, sub.router_id, sub.package
        speedtest.plan_of(t, sub.package)
    else:
        pkgs = Package.objects.filter(isp=ctx.isp).select_related("bandwidth")
        if data.target == "package":
            pkg = pkgs.filter(pk=data.package_id).first()
        else:
            pkgs = pkgs.filter(bandwidth_id=data.bandwidth_id, is_active=True)
            if data.kind:
                pkgs = pkgs.filter(kind=data.kind)
            pkg = pkgs.order_by("kind", "price").first()
            if pkg is None and data.bandwidth_id:
                raise ApiError("No package uses this speed profile yet, so there's nothing on the routers to test. "
                               "Add a package with it first.", code="no_package")
        if pkg is None:
            raise NotFound("No such package.")
        t.target, t.package, t.kind = SpeedTest.Target.PACKAGE, pkg, pkg.kind
        t.login, password = speedtest.new_test_login()
        if pkg.kind == "hotspot":
            password = t.login  # signs in like any hotspot customer: name = password
        speedtest.plan_of(t, pkg)
    t.save()
    if t.target == SpeedTest.Target.CUSTOMER:
        speedtest.network_check(t, request)
        speedtest.watch.delay(t.pk)
    else:
        t.status = "ready"
        t.save(update_fields=["status"])
        speedtest.add_test_login.delay(t.pk, password)
    return {**speedtest.out(t), "password": password,
            "valid_minutes": speedtest.TEST_LOGIN_MINUTES if password else None}


@router.post("/speed-tests/{test_id}/run")
def speed_run(request, test_id: int):
    """A package tester has signed in with the test login: watch it on the router while the browser tests."""
    from . import speedtest

    ctx = get_tenant(request, roles=("owner", "admin", "technician", "support"))
    t = _speed_qs(ctx.isp).filter(pk=test_id).first()
    if t is None:
        raise NotFound("No such test.")
    t.status, t.router_note = "running", ""
    t.save(update_fields=["status", "router_note"])
    speedtest.network_check(t, request)
    speedtest.watch.delay(t.pk)
    return speedtest.out(t)


@router.post("/speed-tests/{test_id}/result")
def speed_result(request, test_id: int, data: SpeedResultIn):
    from . import speedtest

    ctx = get_tenant(request, roles=("owner", "admin", "technician", "support"))
    t = _speed_qs(ctx.isp).filter(pk=test_id).first()
    if t is None:
        raise NotFound("No such test.")
    return speedtest.out(speedtest.finish(t, data))


class SpeedListQ(Schema):
    subscriber: UUID | None = None
    package: UUID | None = None


@router.get("/speed-tests")
def speed_list(request, q: Query[SpeedListQ]):
    from . import speedtest

    ctx = get_tenant(request)
    qs = _speed_qs(ctx.isp).exclude(status="ready")
    if q.subscriber:
        qs = qs.filter(subscriber_id=q.subscriber)
    if q.package:
        qs = qs.filter(package_id=q.package)
    return {"items": [speedtest.out(t) for t in qs.order_by("-created_at")[:50]]}


@router.get("/speed-tests/{test_id}")
def speed_get(request, test_id: int):
    from . import speedtest

    ctx = get_tenant(request)
    t = _speed_qs(ctx.isp).filter(pk=test_id).first()
    if t is None:
        raise NotFound("No such test.")
    return speedtest.out(t)

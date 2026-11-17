"""Service availability → Customers: who's online, how healthy, what needs attention.

Live state comes from Redis (one multi-get for the ISP's routers); issues from Postgres with keyset pages.
The summary is cached for 20 seconds per ISP and filter.
"""

from datetime import datetime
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

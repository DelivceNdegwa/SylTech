"""Service availability for an ISP's routers, built from the compact outage log (incidents.py).

Every endpoint here is bounded: one grouped query for the numbers, keyset pages for lists, and results
cached for a minute per ISP (dropped as soon as an outage opens or closes).
"""

from datetime import UTC, datetime, timedelta
from typing import Literal
from uuid import UUID
from zoneinfo import ZoneInfo

from django.conf import settings
from django.core.cache import cache
from django.db.models import Q
from django.utils import timezone
from ninja import Field, Query, Schema
from ninja import Router as NinjaRouter

from apps.accounts.auth import get_tenant, jwt_auth

from . import incidents
from .models import Router, RouterIncident

router = NinjaRouter(tags=["analytics"], auth=jwt_auth)
TZ = ZoneInfo(settings.TIME_ZONE)
CACHE_TTL = 60
PERIODS = (7, 30, 90)


def _secs(d) -> int:
    return int(d.total_seconds()) if d else 0


def _stats(rows: list[dict]) -> dict:
    """Totals for a group of router rows (the fleet, one site, one model)."""
    down = sum(r["down_s"] for r in rows)
    watched = sum(r["watched_s"] for r in rows)
    outages = sum(r["outages"] for r in rows)
    return {"routers": len(rows), "outages": outages, "down_s": down,
            "availability": incidents.pct(timedelta(seconds=down), timedelta(seconds=watched)),
            "mttr_s": down // outages if outages else 0}


def availability_for(isp_id, days: int, now=None) -> dict:
    now = now or timezone.now()
    start = now - timedelta(days=days)
    routers = list(Router.objects.filter(isp_id=isp_id, enabled=True)
                   .values("id", "name", "site", "board_name", "status", "first_online_at"))
    down = incidents.downtime_by_router(isp_id, start, now, [r["id"] for r in routers])
    rows = []
    for r in routers:
        d = down.get(r["id"], {})
        watched = incidents.monitored(r["first_online_at"], start, now)
        rows.append({"id": r["id"], "name": r["name"], "site": r["site"] or "No site",
                     "model": r["board_name"] or "Unknown",
                     "status": r["status"], "outages": d.get("outages", 0), "down_s": _secs(d.get("down")),
                     "longest_s": _secs(d.get("longest")), "watched_s": _secs(watched),
                     "availability": incidents.pct(d.get("down") or timedelta(0), watched)})
    rows.sort(key=lambda x: (x["availability"] is None, x["availability"] if x["availability"] is not None else 0))

    def group(key):
        out: dict[str, list] = {}
        for r in rows:
            out.setdefault(r[key], []).append(r)
        return sorted(({"name": k, **_stats(v)} for k, v in out.items()),
                      key=lambda g: (g["availability"] is None, g["availability"] or 0))

    spans = list(RouterIncident.objects.filter(isp_id=isp_id, router__enabled=True, started_at__lt=now)
                 .exclude(ended_at__lte=start).values_list("started_at", "ended_at")[:5000])
    return {"days": days, "summary": _stats(rows), "routers": rows, "by_site": group("site"),
            "by_model": group("model"), "daily": incidents.daily(spans, start, now, TZ),
            "hours": _by_hour(spans)}


def _by_hour(spans) -> list[int]:
    """When outages start, by local hour of day: shows patterns like evening power cuts."""
    hours = [0] * 24
    for s, _ in spans:
        hours[timezone.localtime(s, TZ).hour] += 1
    return hours


class AvailQuery(Schema):
    days: int = Field(default=30, ge=1, le=90)


@router.get("/availability")
def availability(request, q: Query[AvailQuery]):
    ctx = get_tenant(request)
    days = min(PERIODS, key=lambda d: abs(d - q.days))  # a few fixed periods keep the cache small
    key = f"avail:{ctx.isp.pk}:{incidents.version(ctx.isp.pk)}:{days}"
    data = cache.get(key)
    if data is None:
        data = availability_for(ctx.isp.pk, days)
        cache.set(key, data, CACHE_TTL)
    return data


class IncidentOut(Schema):
    id: int
    router_id: UUID
    router: str
    site: str
    started_at: datetime
    ended_at: datetime | None
    duration_s: int
    cause: str
    customers: int
    severity: str


def _incident(i: RouterIncident, now) -> dict:
    end = i.ended_at or now
    level = i.severity if i.ended_at else max(i.severity, incidents.severity_of(end - i.started_at, i.customers),
                                               key=incidents.LEVELS.index)
    return {"id": i.id, "router_id": i.router_id, "router": i.router.name, "site": i.router.site,
            "started_at": i.started_at, "ended_at": i.ended_at, "duration_s": _secs(end - i.started_at),
            "cause": i.cause, "customers": i.customers, "severity": level}


class IncidentQuery(Schema):
    state: Literal["open", "closed", "all"] = "all"
    router_id: UUID | None = None
    severity: Literal["low", "high", "critical"] | None = None
    before: str | None = Field(default=None, max_length=64, description="Cursor from the previous page's `next`.")
    page: int | None = Field(default=None, ge=1, le=10000, description="Numbered pages (with a total) instead.")
    limit: int = Field(default=25, ge=1, le=100)


class IncidentPage(Schema):
    items: list[IncidentOut]
    next: str | None = None
    total: int | None = None
    page: int | None = None


@router.get("/incidents", response=IncidentPage)
def incident_log(request, q: Query[IncidentQuery]):
    """The downtime log, newest first, keyset-paginated."""
    ctx = get_tenant(request)
    qs = RouterIncident.objects.filter(isp=ctx.isp).select_related("router").only(
        "id", "router_id", "router__name", "router__site", "started_at", "ended_at", "cause", "customers", "severity")
    if q.state == "open":
        qs = qs.filter(ended_at__isnull=True, router__enabled=True)
    elif q.state == "closed":
        qs = qs.filter(ended_at__isnull=False)
    if q.router_id:
        qs = qs.filter(router_id=q.router_id)
    if q.severity:
        qs = qs.filter(severity=q.severity)
    if q.page:  # numbered pages for the table
        total = qs.count()
        start = (q.page - 1) * q.limit
        now = timezone.now()
        return {"items": [_incident(i, now) for i in qs.order_by("-started_at", "-id")[start:start + q.limit]],
                "total": total, "page": q.page}
    if q.before:  # keyset on (started_at, id): newest outage first, stable at any depth
        try:
            ts, last_id = q.before.rsplit("_", 1)
            at = datetime.fromtimestamp(float(ts), tz=UTC)
            qs = qs.filter(Q(started_at__lt=at) | Q(started_at=at, id__lt=int(last_id)))
        except ValueError:
            pass
    items = list(qs.order_by("-started_at", "-id")[:q.limit + 1])
    now = timezone.now()
    last = items[q.limit - 1] if len(items) > q.limit else None
    return {"items": [_incident(i, now) for i in items[:q.limit]],
            "next": f"{last.started_at.timestamp()}_{last.id}" if last else None}


@router.get("/down-now", response=list[IncidentOut])
def down_now(request):
    """Routers down right now, most urgent first: for the top of the dashboard."""
    ctx = get_tenant(request)
    now = timezone.now()
    open_ = RouterIncident.objects.filter(isp=ctx.isp, ended_at__isnull=True, router__enabled=True).select_related(
        "router").only("id", "router_id", "router__name", "router__site", "started_at", "ended_at", "cause",
                       "customers", "severity")[:50]
    out = [_incident(i, now) for i in open_]
    out.sort(key=lambda x: (-incidents.LEVELS.index(x["severity"]), -x["customers"], x["started_at"]))
    return out


def reliability_for(router: Router, days: int) -> dict:
    now = timezone.now()
    start = now - timedelta(days=days)
    d = incidents.downtime_by_router(router.isp_id, start, now, [router.pk]).get(router.pk, {})
    watched = incidents.monitored(router.first_online_at, start, now)
    spans = list(RouterIncident.objects.filter(router=router, started_at__lt=now).exclude(ended_at__lte=start)
                 .values_list("started_at", "ended_at")[:2000])
    outages = d.get("outages", 0)
    return {"days": days, "availability": incidents.pct(d.get("down") or timedelta(0), watched),
            "outages": outages, "down_s": _secs(d.get("down")), "longest_s": _secs(d.get("longest")),
            "mttr_s": _secs(d.get("down")) // outages if outages else 0,
            "daily": incidents.daily(spans, start, now, TZ), "hours": _by_hour(spans)}

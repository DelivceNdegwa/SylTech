"""Platform → Network: every ISP's routers in one place, the ones down first.

Counts are one grouped query (cached 30 s); the list is paged and uses the open-incident index for
"down since". Read-only: ISPs manage their own routers.
"""

from typing import Literal

from django.core.cache import cache
from django.db.models import Count, OuterRef, Q, Subquery
from ninja import Field, Query, Schema
from ninja import Router as NinjaRouter

from apps.accounts.auth import platform_auth

from .models import Router, RouterIncident

router = NinjaRouter(tags=["platform network"], auth=platform_auth)


class NetQ(Schema):
    status: Literal["all", "down", "online", "setup", "off"] = "all"
    q: str = Field("", max_length=80)
    page: int = Field(1, ge=1, le=10000)
    page_size: int = Field(50, ge=10, le=100)


DOWN = (Router.Status.OFFLINE, Router.Status.ERROR)
SETUP = (Router.Status.PENDING, Router.Status.CONNECTING)


@router.get("")
def network(request, q: Query[NetQ]):
    counts = cache.get("platform:net:counts")
    if counts is None:
        counts = Router.objects.exclude(connection=Router.Connection.DEMO).aggregate(
            total=Count("id"), off=Count("id", filter=Q(enabled=False)),
            online=Count("id", filter=Q(enabled=True, status=Router.Status.ONLINE)),
            down=Count("id", filter=Q(enabled=True, status__in=DOWN)),
            setup=Count("id", filter=Q(enabled=True, status__in=SETUP)),
            isps_down=Count("isp", distinct=True, filter=Q(enabled=True, status__in=DOWN)))
        cache.set("platform:net:counts", counts, 30)
    qs = Router.objects.exclude(connection=Router.Connection.DEMO)
    if q.status == "down":
        qs = qs.filter(enabled=True, status__in=DOWN)
    elif q.status == "online":
        qs = qs.filter(enabled=True, status=Router.Status.ONLINE)
    elif q.status == "setup":
        qs = qs.filter(enabled=True, status__in=SETUP)
    elif q.status == "off":
        qs = qs.filter(enabled=False)
    term = q.q.strip()
    if term:
        qs = qs.filter(Q(name__icontains=term) | Q(site__icontains=term) | Q(isp__name__icontains=term))
    since = RouterIncident.objects.filter(router=OuterRef("pk"), ended_at__isnull=True).values("started_at")[:1]
    total = qs.count()
    start = (q.page - 1) * q.page_size
    rows = (qs.annotate(down_since=Subquery(since))
            .order_by("down_since", "isp__name", "name")  # NULLs last in Postgres ascending order
            .values("id", "name", "site", "status", "enabled", "model", "ros_version", "last_seen_at", "down_since",
                    "isp__name", "isp__slug")[start:start + q.page_size])
    return {"counts": counts, "total": total, "page": q.page, "page_size": q.page_size,
            "items": [{**r, "isp": r.pop("isp__name"), "isp_slug": r.pop("isp__slug")} for r in rows]}

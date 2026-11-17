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
    county: str = Field("", max_length=40)
    ward: str = Field("", max_length=60)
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
    if q.county:
        qs = qs.filter(county=q.county)
    if q.ward:
        qs = qs.filter(ward=q.ward)
    term = q.q.strip()
    if term:
        qs = qs.filter(Q(name__icontains=term) | Q(site__icontains=term) | Q(isp__name__icontains=term))
    since = RouterIncident.objects.filter(router=OuterRef("pk"), ended_at__isnull=True).values("started_at")[:1]
    total = qs.count()
    start = (q.page - 1) * q.page_size
    rows = (qs.annotate(down_since=Subquery(since))
            .order_by("down_since", "isp__name", "name")  # NULLs last in Postgres ascending order
            .values("id", "name", "site", "county", "ward", "status", "enabled", "model", "ros_version",
                    "last_seen_at", "down_since", "isp__name", "isp__slug")[start:start + q.page_size])
    return {"counts": counts, "total": total, "page": q.page, "page_size": q.page_size,
            "items": [{**r, "isp": r.pop("isp__name"), "isp_slug": r.pop("isp__slug")} for r in rows]}


class MapQ(Schema):
    county: str = Field("", max_length=40)


@router.get("/map")
def network_map(request, q: Query[MapQ]):
    """For the map: per-county (or, inside a county, per-ward) totals, and each located router as a pin."""
    return cached_map(f"platform:{q.county}",
                      lambda: area_map(Router.objects.exclude(connection=Router.Connection.DEMO), q.county,
                                       with_isp=True))


def cached_map(scope: str, build) -> dict:
    """Map answers come from Redis (30 s). Adding, moving, removing a router or a status change clears them
    at once (routers.services -> forget_near bumps the version in the key)."""
    from apps.subscribers.portal_api import near_version

    key = f"map:{near_version()}:{scope}"
    data = cache.get(key)
    if data is None:
        data = build()
        cache.set(key, data, 30)
    return data


def area_map(routers, county: str = "", *, with_isp: bool = False, customers=None) -> dict:
    """Shared by the platform and ISP maps. `routers`/`customers` are already scoped querysets."""
    level = "ward" if county else "county"
    scoped = routers.filter(county=county) if county else routers
    on = Q(enabled=True)
    groups = (scoped.exclude(**{level: ""}).values(level).annotate(
        routers=Count("id", filter=on), online=Count("id", filter=on & Q(status=Router.Status.ONLINE)),
        down=Count("id", filter=on & Q(status__in=DOWN)), setup=Count("id", filter=on & Q(status__in=SETUP)),
        isps=Count("isp", distinct=True)).order_by("-routers"))
    areas = {g[level]: {"name": g[level], "routers": g["routers"], "online": g["online"], "down": g["down"],
                        "setup": g["setup"], "isps": g["isps"], "customers": 0} for g in groups}
    if customers is not None:
        c_scoped = customers.filter(county=county) if county else customers
        for row in c_scoped.exclude(**{level: ""}).values(level).annotate(n=Count("id")):
            areas.setdefault(row[level], {"name": row[level], "routers": 0, "online": 0, "down": 0, "setup": 0,
                                          "isps": 0, "customers": 0})["customers"] = row["n"]
    fields = ["id", "name", "site", "county", "ward", "status", "enabled", "latitude", "longitude", "reach_km"]
    if with_isp:
        fields += ["isp__name"]
    pins = []
    for r in scoped.filter(latitude__isnull=False).values(*fields)[:5000]:
        r["latitude"], r["longitude"], r["reach_km"] = float(r["latitude"]), float(r["longitude"]), float(r["reach_km"])
        r["state"] = ("off" if not r.pop("enabled") else "online" if r["status"] == Router.Status.ONLINE
                      else "down" if r["status"] in DOWN else "setup")
        if with_isp:
            r["isp"] = r.pop("isp__name")
        pins.append(r)
    homes = []
    if customers is not None:
        located = (customers.filter(county=county) if county else customers).filter(latitude__isnull=False)
        homes = [{"id": c["id"], "name": c["full_name"] or c["username"], "ward": c["ward"],
                  "latitude": float(c["latitude"]), "longitude": float(c["longitude"])}
                 for c in located.values("id", "full_name", "username", "ward", "latitude", "longitude")[:3000]]
    return {"level": level, "county": county, "areas": list(areas.values()), "routers": pins, "customers": homes,
            "unlocated_routers": scoped.filter(latitude__isnull=True).count()}

from datetime import datetime, timedelta
from uuid import UUID

from django.conf import settings
from django.db.models import Count, Q
from django.utils import timezone
from ninja import Field, Query, Schema
from ninja import Router as NinjaRouter

from apps.accounts.auth import get_tenant, jwt_auth
from apps.core.errors import NotFound

from . import script, services, tasks
from .models import Router, RouterEvent, RouterSample

router = NinjaRouter(tags=["routers"], auth=jwt_auth)

WRITE_ROLES = ("owner", "admin", "technician")
MAX_PAGE_SIZE = 100


class RouterIn(Schema):
    name: str = Field(min_length=2, max_length=80)
    site: str = Field(default="", max_length=120)
    mode: Router.Mode = Router.Mode.BOTH
    connection: Router.Connection = Router.Connection.VPN
    # Direct (development) only
    host: str = Field(default="", max_length=255)
    api_port: int = Field(default=8728, ge=1, le=65535)
    api_username: str = Field(default="", max_length=64, pattern=r"^[A-Za-z0-9_.-]*$")
    api_password: str = Field(default="", max_length=128)


class RouterPatch(Schema):
    name: str | None = Field(default=None, min_length=2, max_length=80)
    site: str | None = Field(default=None, max_length=120)
    mode: Router.Mode | None = None
    latitude: float | None = Field(default=None, ge=-5.5, le=5.5)    # Kenya and a margin
    longitude: float | None = Field(default=None, ge=33.5, le=42.5)
    reach_km: float | None = Field(default=None, ge=0.2, le=30)


class RouterOut(Schema):
    id: UUID
    name: str
    site: str
    latitude: float | None
    longitude: float | None
    reach_km: float
    mode: str
    status: str
    connection: str
    vpn_ip: str | None
    host: str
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
    ports: list[dict]
    stats: dict
    last_handshake_at: datetime | None
    last_seen_at: datetime | None
    first_online_at: datetime | None
    last_error: str
    created_at: datetime


class EventOut(Schema):
    kind: str
    message: str
    created_at: datetime


class RouterDetailOut(RouterOut):
    events: list[EventOut]


class RouterListQuery(Schema):
    status: Router.Status | None = None
    q: str | None = None
    page: int = Field(default=1, ge=1)
    page_size: int = Field(default=50, ge=1, le=MAX_PAGE_SIZE)


class RouterPageOut(Schema):
    items: list[RouterOut]
    total: int
    page: int
    page_size: int
    counts: dict[str, int]


class ScriptOut(Schema):
    script: str
    endpoint: str
    vpn_ip: str


class OkOut(Schema):
    ok: bool = True
    queued: bool = False


def _get(request, router_id: UUID, roles=None) -> Router:
    ctx = get_tenant(request, roles=roles)
    obj = Router.objects.filter(isp=ctx.isp, pk=router_id).first()
    if obj is None:
        raise NotFound("Router not found.")
    return obj


@router.get("", response=RouterPageOut)
def list_routers(request, filters: Query[RouterListQuery]):
    ctx = get_tenant(request)
    base = Router.objects.filter(isp=ctx.isp)
    counts = base.aggregate(
        total=Count("id"),
        **{s: Count("id", filter=Q(status=s)) for s in Router.Status.values},
    )
    qs = base
    if filters.status:
        qs = qs.filter(status=filters.status)
    if filters.q:
        qs = qs.filter(Q(name__icontains=filters.q) | Q(site__icontains=filters.q)
                       | Q(identity__icontains=filters.q))
    total = qs.count()
    start = (filters.page - 1) * filters.page_size
    return {"items": list(qs.order_by("name")[start:start + filters.page_size]), "total": total,
            "page": filters.page, "page_size": filters.page_size, "counts": counts}


@router.post("", response={201: RouterDetailOut})
def create_router(request, data: RouterIn):
    ctx = get_tenant(request, roles=WRITE_ROLES)
    obj = services.create_router(isp=ctx.isp, name=data.name, site=data.site, mode=data.mode,
                                 connection_type=data.connection, host=data.host,
                                 api_port=data.api_port, api_username=data.api_username,
                                 api_password=data.api_password, request=request)
    return 201, _detail(obj)


def _detail(obj: Router) -> dict:
    data = RouterOut.from_orm(obj).dict()
    data["events"] = list(RouterEvent.objects.filter(router=obj).order_by("-created_at")[:20])
    return data


@router.get("/{router_id}", response=RouterDetailOut)
def get_router(request, router_id: UUID):
    return _detail(_get(request, router_id))


@router.patch("/{router_id}", response=RouterDetailOut)
def update_router(request, router_id: UUID, data: RouterPatch):
    obj = _get(request, router_id, roles=WRITE_ROLES)
    changes = data.dict(exclude_unset=True)
    for field, value in changes.items():
        setattr(obj, field, value.strip() if isinstance(value, str) else value)
    obj.save()
    if changes.keys() & {"latitude", "longitude", "reach_km"}:
        from apps.subscribers.portal_api import forget_near

        forget_near()  # "internet near you" answers change with the map
    return _detail(obj)


@router.delete("/{router_id}", response=OkOut)
def delete_router(request, router_id: UUID):
    obj = _get(request, router_id, roles=("owner", "admin"))
    services.delete_router(obj, request=request)
    return {"ok": True}


@router.get("/{router_id}/setup-script", response=ScriptOut)
def setup_script(request, router_id: UUID):
    obj = _get(request, router_id, roles=WRITE_ROLES)
    if obj.connection != Router.Connection.VPN:
        raise NotFound("Direct routers don't use a setup script.")
    return {"script": script.render(obj), "endpoint": settings.WG_PUBLIC_ENDPOINT, "vpn_ip": obj.vpn_ip}


@router.post("/{router_id}/check", response=OkOut)
def check_router(request, router_id: UUID):
    obj = _get(request, router_id)
    tasks.verify_router.delay(str(obj.pk))
    return {"ok": True, "queued": True}


@router.post("/{router_id}/rotate-credentials", response=RouterDetailOut)
def rotate(request, router_id: UUID):
    obj = _get(request, router_id, roles=("owner", "admin"))
    return _detail(services.rotate_credentials(obj, request=request))


class SampleOut(Schema):
    at: datetime
    clients: int
    pppoe: int
    hotspot: int
    dhcp: int
    wireless: int
    connections: int
    rx_bps: int
    tx_bps: int
    errors_delta: int
    cpu_load: int | None


MAX_POINTS = 180


@router.get("/{router_id}/samples", response=list[SampleOut])
def samples(request, router_id: UUID, hours: int = Query(6, ge=1, le=48)):
    """Trend data for the router's charts, oldest first, at most 180 points (evenly thinned)."""
    obj = _get(request, router_id)
    since = timezone.now() - timedelta(hours=hours)
    rows = list(RouterSample.objects.filter(router=obj, at__gte=since).order_by("at")
                .values("at", "clients", "pppoe", "hotspot", "dhcp", "wireless", "connections",
                        "rx_bps", "tx_bps", "errors_delta", "cpu_load")[: 60 * 48 + 60])
    if len(rows) > MAX_POINTS:
        step = len(rows) / MAX_POINTS
        rows = [rows[int(i * step)] for i in range(MAX_POINTS - 1)] + [rows[-1]]
    return rows

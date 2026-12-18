from datetime import datetime, timedelta
from typing import Literal
from uuid import UUID

from django.conf import settings
from django.db.models import Count, OuterRef, Q, Subquery
from django.utils import timezone
from ninja import Field, Query, Schema
from ninja import Router as NinjaRouter

from apps.accounts.auth import get_tenant, jwt_auth
from apps.core import syld
from apps.core.errors import NotFound
from apps.geo import places

from . import script, services, tasks
from .models import Router, RouterEvent, RouterIncident, RouterSample

router = NinjaRouter(tags=["routers"], auth=jwt_auth)

WRITE_ROLES = ("owner", "admin", "technician")
MAX_PAGE_SIZE = 100


class RouterIn(Schema):
    name: str = Field(min_length=2, max_length=80)
    site: str = Field(default="", max_length=120)
    latitude: float | None = Field(default=None, ge=-5.5, le=5.5)
    longitude: float | None = Field(default=None, ge=33.5, le=42.5)
    reach_km: float | None = Field(default=None, ge=0.2, le=30)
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
    enabled: bool | None = None


class RouterOut(Schema):
    id: UUID
    name: str
    site: str
    latitude: float | None
    longitude: float | None
    county: str = ""
    subcounty: str = ""
    ward: str = ""
    tunnel: str = "wireguard"
    wifi_name: str = ""
    wifi_default: str = ""
    radios: list = []
    wifi_error: str = ""
    hotspot_state: str = ""
    hotspot_note: str = ""
    pppoe_state: str = ""
    pppoe_note: str = ""
    reach_km: float
    mode: str
    status: str
    connection: str
    enabled: bool
    down_since: datetime | None = None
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
    enabled: bool | None = None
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
    check: str = ""  # read-only troubleshooting command (routers/script.py: check_command)
    version: str = "auto"  # auto = the one-paste starter for RouterOS 6 and 7; "7" / "6" = paste-it-all scripts
    tunnel: str = ""
    check_v6: str = ""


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
    on = Q(enabled=True)
    counts = base.aggregate(
        total=Count("id", filter=on),
        disabled=Count("id", filter=Q(enabled=False)),
        **{s: Count("id", filter=on & Q(status=s)) for s in Router.Status.values},
    )
    qs = base.annotate(down_since=Subquery(RouterIncident.objects.filter(router=OuterRef("pk"), ended_at__isnull=True)
                                           .values("started_at")[:1]))
    if filters.enabled is not None:
        qs = qs.filter(enabled=filters.enabled)
    if filters.status:
        qs = qs.filter(status=filters.status)
    if filters.q:
        qs = qs.filter(Q(name__icontains=filters.q) | Q(site__icontains=filters.q)
                       | Q(identity__icontains=filters.q))
    total = qs.count()
    start = (filters.page - 1) * filters.page_size
    return {"items": list(qs.order_by("name")[start:start + filters.page_size]), "total": total,
            "page": filters.page, "page_size": filters.page_size, "counts": counts}


class WifiIn(Schema):
    name: str = Field("", max_length=64)  # "" = use the ISP's Wi-Fi name
    switch_on: bool = False


@router.post("/{router_id}/wifi", response=RouterDetailOut)
def set_wifi(request, router_id: UUID, data: WifiIn):
    """Name this router's Wi-Fi (blank = the ISP's Wi-Fi name) and push it to the router's access-point radios,
    switching them on if asked. Never touches a radio that's in station mode (some routers' internet uplink)."""
    from apps.audit import services as audit

    from .models import wifi_name_or_default

    obj = _get(request, router_id, roles=WRITE_ROLES)
    name = wifi_name_or_default(data.name) if data.name.strip() else ""
    Router.objects.filter(pk=obj.pk).update(wifi_name=name, wifi_error="")
    obj.wifi_name = name
    from . import tasks

    syld.start(tasks.apply_wifi, str(obj.pk), data.switch_on)
    audit.record("router.wifi_changed", request=request, isp=obj.isp, target=obj,
                 payload={"wifi_name": obj.effective_wifi_name, "switch_on": data.switch_on})
    return _detail(obj)


@router.post("/wifi/apply-all", response=OkOut)
def apply_wifi_everywhere(request):
    """After changing the business Wi-Fi name: push it to every router that uses it (not those with their own)."""
    from apps.audit import services as audit

    from . import tasks

    ctx = get_tenant(request, roles=WRITE_ROLES)
    ids = list(Router.objects.filter(isp=ctx.isp, enabled=True, wifi_name="").exclude(
        connection=Router.Connection.DEMO).values_list("id", flat=True)[:500])
    for rid in ids:
        syld.start(tasks.apply_wifi, str(rid))
    audit.record("router.wifi_changed", request=request, isp=ctx.isp, target=ctx.isp,
                 payload={"routers": len(ids), "wifi_name": ctx.isp.wifi_name or ctx.isp.name})
    return {"ok": True}


@router.post("/{router_id}/hotspot", response=RouterDetailOut)
def retry_hotspot(request, router_id: UUID):
    """Set up (or retry) the Syltech hotspot on this router. Safe: it steps aside if wlan1 or a hotspot is in use."""
    from apps.audit import services as audit

    from . import tasks

    obj = _get(request, router_id, roles=WRITE_ROLES)
    Router.objects.filter(pk=obj.pk).update(hotspot_state="pending", hotspot_note="")
    obj.hotspot_state, obj.hotspot_note = "pending", ""
    syld.start(tasks.setup_hotspot, str(obj.pk))
    audit.record("router.hotspot_setup", request=request, isp=obj.isp, target=obj)
    return _detail(obj)


@router.post("/{router_id}/pppoe", response=RouterDetailOut)
def retry_pppoe(request, router_id: UUID):
    """Set up (or retry) the PPPoE server home customers connect to. Safe: a router's own PPPoE server is used as
    it is, and nothing is added where the LAN or the 10.20.x network is already taken."""
    from apps.audit import services as audit

    from . import tasks

    obj = _get(request, router_id, roles=WRITE_ROLES)
    Router.objects.filter(pk=obj.pk).update(pppoe_state="pending", pppoe_note="")
    obj.pppoe_state, obj.pppoe_note = "pending", ""
    syld.start(tasks.setup_pppoe, str(obj.pk))
    audit.record("router.pppoe_setup", request=request, isp=obj.isp, target=obj)
    return _detail(obj)


class MapQ(Schema):
    county: str = Field("", max_length=40)


@router.get("/map")
def routers_map(request, q: Query[MapQ]):
    """Your routers and located customers on a map: counties, then wards inside one, then the exact pins."""
    from apps.subscribers.models import Subscriber

    from .platform_api import area_map, cached_map

    ctx = get_tenant(request)
    return cached_map(f"isp:{ctx.isp.pk}:{q.county}", lambda: area_map(
        Router.objects.filter(isp=ctx.isp), q.county, customers=Subscriber.objects.filter(isp=ctx.isp)))


@router.post("", response={201: RouterDetailOut})
def create_router(request, data: RouterIn):
    ctx = get_tenant(request, roles=WRITE_ROLES)
    obj = services.create_router(isp=ctx.isp, name=data.name, site=data.site, mode=data.mode,
                                 connection_type=data.connection, host=data.host,
                                 api_port=data.api_port, api_username=data.api_username,
                                 api_password=data.api_password, request=request)
    if data.latitude is not None and data.longitude is not None:
        obj.latitude, obj.longitude = round(data.latitude, 5), round(data.longitude, 5)
        fields = ["latitude", "longitude", *places.fill(obj)]
        if data.reach_km is not None:
            obj.reach_km = round(data.reach_km, 1)
            fields.append("reach_km")
        obj.save(update_fields=fields)
    return 201, _detail(obj)


def _detail(obj: Router) -> dict:
    from .models import wifi_name_or_default

    obj.wifi_default = wifi_name_or_default(obj.isp.wifi_name or obj.isp.name)  # what a blank name means
    obj.down_since = (RouterIncident.objects.filter(router=obj, ended_at__isnull=True)
                      .values_list("started_at", flat=True).first())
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
    if "enabled" in changes:
        enabled = changes.pop("enabled")
        if enabled is not None:
            services.set_enabled(obj, enabled, request=request)
    for field, value in changes.items():
        setattr(obj, field, value.strip() if isinstance(value, str) else value)
    if changes.keys() & {"latitude", "longitude"}:
        changes.update(dict.fromkeys(places.fill(obj)))
    if changes:
        obj.save(update_fields=[*changes.keys(), "updated_at"])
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
def setup_script(request, router_id: UUID, version: Literal["auto", "7", "6"] = "auto"):
    """The script to paste. `auto` (default) works on any RouterOS; asking for 7 or 6 explicitly also moves the
    router to that version's tunnel (WireGuard / OpenVPN)."""
    obj = _get(request, router_id, roles=WRITE_ROLES)
    if obj.connection != Router.Connection.VPN:
        raise NotFound("Direct routers don't use a setup script.")
    if version == "auto":
        text = script.starter(obj)
    else:
        _use_tunnel(obj, Router.Tunnel.OPENVPN if version == "6" else Router.Tunnel.WIREGUARD)
        text = script.render_v6(obj) if version == "6" else script.render(obj)
    return {"script": text, "endpoint": settings.WG_PUBLIC_ENDPOINT, "vpn_ip": obj.vpn_ip, "version": version,
            "tunnel": obj.tunnel, "check": script.check_command(obj), "check_v6": script.check_command_v6(obj)}


def _use_tunnel(obj: Router, tunnel: str) -> None:
    """Switch the router's tunnel if needed and tell the gateway (WireGuard peers / OpenVPN logins)."""
    from . import openvpn, tasks

    if openvpn.switch_tunnel(obj, tunnel):
        services.event(obj, "tunnel", f"Using {obj.get_tunnel_display()}.")
        syld.start(tasks.sync_peers)


@router.get("/setup/{token}/{major}.rsc", auth=None)
def setup_download(request, token: str, major: str):
    """What the one-paste starter downloads: the setup for the router's RouterOS major version. The private link
    names the router and expires (script.setup_token); it is rate-limited and every download is audited."""
    from django.http import HttpResponse

    from apps.audit import services as audit
    from apps.core.ratelimit import check_rate_limit, client_ip

    check_rate_limit("router-setup", client_ip(request), limit=20, window_seconds=600)
    obj = script.router_for_token(token)
    if obj is None or not major.isdigit():
        body = ':put "Syltech: this setup link has expired. Copy the script again from the router page."\n'
        return HttpResponse(body, content_type="text/plain; charset=utf-8", status=404)
    six = int(major) <= 6
    _use_tunnel(obj, Router.Tunnel.OPENVPN if six else Router.Tunnel.WIREGUARD)
    text = script.render_v6(obj) if six else script.render(obj)
    audit.record("router.setup_downloaded", request=request, isp=obj.isp, target=obj,
                 payload={"routeros": major, "tunnel": obj.tunnel})
    return HttpResponse(text, content_type="text/plain; charset=utf-8", headers={"Cache-Control": "no-store"})


@router.post("/{router_id}/check", response=OkOut)
def check_router(request, router_id: UUID):
    obj = _get(request, router_id)
    syld.start(tasks.verify_router, str(obj.pk))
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


@router.get("/{router_id}/reliability")
def reliability(request, router_id: UUID, days: int = Query(30, ge=1, le=90)):
    """Availability, outages and when they happen, for one router (cached a minute; see analytics_api)."""
    from django.core.cache import cache

    from . import incidents
    from .analytics_api import reliability_for

    obj = _get(request, router_id)
    days = min((7, 30, 90), key=lambda d: abs(d - days))
    key = f"avail:r:{obj.pk}:{incidents.version(obj.isp_id)}:{days}"
    data = cache.get(key)
    if data is None:
        data = reliability_for(obj, days)
        cache.set(key, data, 60)
    return data

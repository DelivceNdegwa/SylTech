from datetime import datetime
from decimal import Decimal
from typing import Literal
from uuid import UUID

from django.db import IntegrityError, transaction
from django.db.models import Count, Q
from django.utils import timezone
from ninja import Field, Query, Schema
from ninja import Router as NinjaRouter
from pydantic import model_validator

from apps.accounts.auth import get_tenant, jwt_auth
from apps.audit import services as audit
from apps.core.errors import ApiError, Conflict, NotFound
from apps.routers.models import Router

from . import services
from .models import Bandwidth, Package

router = NinjaRouter(tags=["packages"], auth=jwt_auth)

WRITE_ROLES = ("owner", "admin")
# Names show up in WinBox as profile names: keep them plain.
NAME = r"^[A-Za-z0-9][A-Za-z0-9 _.,+()&@:/-]*$"
MAX_KBPS = 10_000_000  # 10 Gb/s


# ---- bandwidth ----------------------------------------------------------------------------------

class BandwidthIn(Schema):
    name: str = Field(min_length=2, max_length=60, pattern=NAME)
    download_kbps: int = Field(ge=8, le=MAX_KBPS)
    upload_kbps: int = Field(ge=8, le=MAX_KBPS)
    burst_download_kbps: int | None = Field(default=None, ge=8, le=MAX_KBPS)
    burst_upload_kbps: int | None = Field(default=None, ge=8, le=MAX_KBPS)
    burst_seconds: int | None = Field(default=None, ge=1, le=3600)

    @model_validator(mode="after")
    def _burst(self):
        parts = (self.burst_download_kbps, self.burst_upload_kbps, self.burst_seconds)
        if any(p is not None for p in parts):
            if any(p is None for p in parts):
                raise ValueError("Burst needs a download speed, an upload speed and a time.")
            if self.burst_download_kbps <= self.download_kbps or self.burst_upload_kbps <= self.upload_kbps:
                raise ValueError("Burst speeds must be faster than the normal speeds.")
        return self


class BandwidthOut(Schema):
    id: UUID
    name: str
    download_kbps: int
    upload_kbps: int
    burst_download_kbps: int | None
    burst_upload_kbps: int | None
    burst_seconds: int | None
    rate_limit: str
    packages: int = 0

    @staticmethod
    def resolve_rate_limit(obj) -> str:
        return obj.rate_limit()

    @staticmethod
    def resolve_packages(obj) -> int:
        return getattr(obj, "package_count", 0)


def _bandwidth(ctx, bandwidth_id: UUID) -> Bandwidth:
    obj = Bandwidth.objects.filter(isp=ctx.isp, pk=bandwidth_id).first()
    if obj is None:
        raise NotFound("Bandwidth profile not found.")
    return obj


def _name_taken(what: str):
    return Conflict(f"You already have a {what} with this name.", code="name_taken",
                    details={"field": "name"})


@router.get("/bandwidths", response=list[BandwidthOut])
def list_bandwidths(request):
    ctx = get_tenant(request)
    return list(Bandwidth.objects.filter(isp=ctx.isp).annotate(package_count=Count("packages"))[:500])


@router.post("/bandwidths", response={201: BandwidthOut})
def create_bandwidth(request, data: BandwidthIn):
    ctx = get_tenant(request, roles=WRITE_ROLES)
    try:
        with transaction.atomic():
            obj = Bandwidth.objects.create(isp=ctx.isp, **data.dict())
            audit.record("bandwidth.created", request=request, isp=ctx.isp, target=obj,
                         payload={"name": obj.name, "rate": obj.rate_limit()})
    except IntegrityError:
        raise _name_taken("bandwidth profile") from None
    return 201, obj


@router.put("/bandwidths/{bandwidth_id}", response=BandwidthOut)
def update_bandwidth(request, bandwidth_id: UUID, data: BandwidthIn):
    ctx = get_tenant(request, roles=WRITE_ROLES)
    obj = _bandwidth(ctx, bandwidth_id)
    try:
        with transaction.atomic():
            for k, v in data.dict().items():
                setattr(obj, k, v)
            obj.save()
            audit.record("bandwidth.updated", request=request, isp=ctx.isp, target=obj,
                         payload={"name": obj.name, "rate": obj.rate_limit()})
            if obj.packages.exists():
                services.packages_changed(ctx.isp.pk)  # new speed must reach the routers
    except IntegrityError:
        raise _name_taken("bandwidth profile") from None
    obj.package_count = obj.packages.count()
    return obj


@router.delete("/bandwidths/{bandwidth_id}", response={204: None})
def delete_bandwidth(request, bandwidth_id: UUID):
    ctx = get_tenant(request, roles=WRITE_ROLES)
    obj = _bandwidth(ctx, bandwidth_id)
    n = obj.packages.count()
    if n:
        raise Conflict(f"{n} package{'s' if n != 1 else ''} use{'s' if n == 1 else ''} this speed. "
                       "Move them to another speed first.", code="bandwidth_in_use")
    audit.record("bandwidth.deleted", request=request, isp=ctx.isp, target=obj, payload={"name": obj.name})
    obj.delete()
    return 204, None


# ---- packages -----------------------------------------------------------------------------------

class PackageIn(Schema):
    kind: Package.Kind
    name: str = Field(min_length=2, max_length=60, pattern=NAME)
    description: str = Field(default="", max_length=160)
    bandwidth_id: UUID
    price: Decimal = Field(ge=0, le=1_000_000, max_digits=10, decimal_places=2)
    validity_value: int = Field(ge=1, le=100_000)
    validity_unit: Package.Unit
    shared_users: int = Field(default=1, ge=1, le=100)
    data_limit_mb: int | None = Field(default=None, ge=1, le=100_000_000)
    address_pool: str = Field(default="", max_length=40, pattern=r"^[A-Za-z0-9_.-]*$")
    is_active: bool = True
    all_routers: bool = True
    allow_broadcasts: bool = True
    router_ids: list[UUID] = Field(default_factory=list, max_length=500)

    @model_validator(mode="after")
    def _shape(self):
        if not self.all_routers and not self.router_ids:
            raise ValueError("Choose at least one router, or offer the package on all routers.")
        if self.kind == Package.Kind.PPPOE:  # hotspot-only settings
            self.shared_users, self.data_limit_mb = 1, None
        else:
            self.address_pool = ""
        return self


class PackageOut(Schema):
    id: UUID
    kind: str
    name: str
    description: str
    bandwidth: BandwidthOut
    price: Decimal
    currency: str = "KES"
    validity_value: int
    validity_unit: str
    shared_users: int
    data_limit_mb: int | None
    address_pool: str
    is_active: bool
    all_routers: bool
    allow_broadcasts: bool
    router_ids: list[UUID]
    created_at: datetime

    @staticmethod
    def resolve_router_ids(obj) -> list:
        return [r.pk for r in obj.routers.all()]  # prefetched


class PackageQuery(Schema):
    kind: Package.Kind | None = None
    q: str | None = Field(default=None, max_length=60)
    active: bool | None = None


class PackageListOut(Schema):
    items: list[PackageOut]
    counts: dict[str, int]


MAX_PACKAGES = 500  # an ISP sells tens of packages; this is a safety cap, not pagination


def _qs(ctx):
    return Package.objects.filter(isp=ctx.isp).select_related("bandwidth").prefetch_related("routers")


def _package(ctx, package_id: UUID) -> Package:
    obj = _qs(ctx).filter(pk=package_id).first()
    if obj is None:
        raise NotFound("Package not found.")
    return obj


@router.get("/packages", response=PackageListOut)
def list_packages(request, filters: Query[PackageQuery]):
    ctx = get_tenant(request)
    base = Package.objects.filter(isp=ctx.isp)
    counts = base.aggregate(total=Count("id"), hotspot=Count("id", filter=Q(kind="hotspot")),
                            pppoe=Count("id", filter=Q(kind="pppoe")),
                            inactive=Count("id", filter=Q(is_active=False)))
    qs = _qs(ctx)
    if filters.kind:
        qs = qs.filter(kind=filters.kind)
    if filters.active is not None:
        qs = qs.filter(is_active=filters.active)
    if filters.q:
        qs = qs.filter(name__icontains=filters.q)
    return {"items": list(qs[:MAX_PACKAGES]), "counts": counts}


def _apply(ctx, obj: Package, data: PackageIn) -> list[Router]:
    bw = Bandwidth.objects.filter(isp=ctx.isp, pk=data.bandwidth_id).first()
    if bw is None:
        raise ApiError("Choose one of your bandwidth profiles.", code="validation_error",
                       details={"field": "bandwidth_id"})
    routers: list[Router] = []
    if not data.all_routers:
        routers = list(Router.objects.filter(isp=ctx.isp, pk__in=data.router_ids))
        if len(routers) != len(set(data.router_ids)):
            raise ApiError("One of the chosen routers doesn't exist.", code="validation_error",
                           details={"field": "router_ids"})
        if not any(r.mode in (data.kind, Router.Mode.BOTH) for r in routers):
            raise ApiError(f"None of the chosen routers serve {Package.Kind(data.kind).label} customers.",
                           code="validation_error", details={"field": "router_ids"})
    fields = data.dict(exclude={"bandwidth_id", "router_ids"})
    for k, v in fields.items():
        setattr(obj, k, v.strip() if isinstance(v, str) else v)
    obj.bandwidth = bw
    return routers


@router.post("/packages", response={201: PackageOut})
def create_package(request, data: PackageIn):
    ctx = get_tenant(request, roles=WRITE_ROLES)
    obj = Package(isp=ctx.isp)
    routers = _apply(ctx, obj, data)
    try:
        with transaction.atomic():
            obj.save()
            obj.routers.set(routers)
            audit.record("package.created", request=request, isp=ctx.isp, target=obj,
                         payload={"name": obj.name, "kind": obj.kind, "price": str(obj.price)})
            services.packages_changed(ctx.isp.pk)
    except IntegrityError:
        raise _name_taken(f"{Package.Kind(data.kind).label} package") from None
    return 201, _package(ctx, obj.pk)


@router.get("/packages/{package_id}", response=PackageOut)
def get_package(request, package_id: UUID):
    return _package(get_tenant(request), package_id)


@router.put("/packages/{package_id}", response=PackageOut)
def update_package(request, package_id: UUID, data: PackageIn):
    ctx = get_tenant(request, roles=WRITE_ROLES)
    obj = _package(ctx, package_id)
    if data.kind != obj.kind:
        raise ApiError("A package can't switch between hotspot and PPPoE. Create a new one instead.",
                       code="validation_error", details={"field": "kind"})
    routers = _apply(ctx, obj, data)
    try:
        with transaction.atomic():
            obj.save()
            obj.routers.set(routers)
            audit.record("package.updated", request=request, isp=ctx.isp, target=obj,
                         payload={"name": obj.name, "price": str(obj.price)})
            services.packages_changed(ctx.isp.pk)
    except IntegrityError:
        raise _name_taken(f"{Package.Kind(data.kind).label} package") from None
    return _package(ctx, obj.pk)


class ActiveIn(Schema):
    is_active: bool


@router.patch("/packages/{package_id}", response=PackageOut)
def set_active(request, package_id: UUID, data: ActiveIn):
    """Stop or resume selling a package. Existing customers keep it, so routers are not touched."""
    ctx = get_tenant(request, roles=WRITE_ROLES)
    obj = _package(ctx, package_id)
    obj.is_active = data.is_active
    obj.save(update_fields=["is_active", "updated_at"])
    audit.record("package.activated" if data.is_active else "package.deactivated", request=request,
                 isp=ctx.isp, target=obj, payload={"name": obj.name})
    from apps.subscribers.portal_api import forget as forget_portal

    forget_portal(ctx.isp.slug)  # the hotspot page stops (or starts) offering it at once
    return obj


@router.delete("/packages/{package_id}", response={204: None})
def delete_package(request, package_id: UUID):
    from apps.subscribers.models import Subscriber, Voucher

    ctx = get_tenant(request, roles=WRITE_ROLES)
    obj = _package(ctx, package_id)
    using = Subscriber.objects.filter(isp=ctx.isp, package=obj, expires_at__gt=timezone.now()).count()
    if using:
        raise Conflict(f"{using} customer{'s are' if using != 1 else ' is'} using this package right now, so it "
                       "can't be deleted. Pause it to stop new sales; delete it once they've expired.",
                       code="package_in_use")
    if Voucher.objects.filter(package=obj).exists():
        raise Conflict("Vouchers were made for this package, so it's kept for their records. Pause it to stop "
                       "new sales.", code="package_has_vouchers")
    with transaction.atomic():
        audit.record("package.deleted", request=request, isp=ctx.isp, target=obj,
                     payload={"name": obj.name, "kind": obj.kind})
        obj.delete()
        services.packages_changed(ctx.isp.pk)
    return 204, None


# ---- router sync --------------------------------------------------------------------------------

class SyncOut(Schema):
    router_id: UUID
    name: str
    status: str
    mode: str
    state: Literal["pending", "synced", "error"]
    error: str
    synced_at: datetime | None


def _sync_row(r: Router) -> dict:
    return {"router_id": r.pk, "name": r.name, "status": r.status, "mode": r.mode,
            "state": r.package_sync_state, "error": r.package_sync_error, "synced_at": r.packages_synced_at}


@router.get("/package-sync", response=list[SyncOut])
def sync_status(request):
    """Where each router stands with its package profiles."""
    ctx = get_tenant(request)
    rows = Router.objects.filter(isp=ctx.isp).only(
        "id", "name", "status", "mode", "packages_changed_at", "packages_synced_at", "package_sync_error")
    return [_sync_row(r) for r in rows[:500]]


@router.post("/package-sync/{router_id}", response=SyncOut)
def sync_now(request, router_id: UUID):
    ctx = get_tenant(request, roles=WRITE_ROLES + ("technician",))
    r = Router.objects.filter(isp=ctx.isp, pk=router_id).first()
    if r is None:
        raise NotFound("Router not found.")
    if r.status != Router.Status.ONLINE:
        raise ApiError("The router is not online. Packages are sent automatically once it is.",
                       code="router_offline")
    r.packages_changed_at = timezone.now()  # force a full re-check even if it looked in sync
    Router.objects.filter(pk=r.pk).update(packages_changed_at=r.packages_changed_at)
    services.queue_sync([r.pk])
    return _sync_row(r)

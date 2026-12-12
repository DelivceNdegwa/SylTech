import re
from datetime import datetime, timedelta
from decimal import Decimal
from uuid import UUID

from django.db.models import Count, OuterRef, Q, Subquery
from django.utils import timezone
from ninja import Field, Query, Schema
from ninja import Router as NinjaRouter
from pydantic import field_validator

from apps.accounts.auth import get_tenant, jwt_auth
from apps.audit import services as audit
from apps.core.errors import ApiError, Conflict, NotFound
from apps.core.ratelimit import check_rate_limit
from apps.geo import places
from apps.packages.models import Package
from apps.payments.models import normalize_phone
from apps.routers.models import Router

from . import services
from .models import EXPIRING_WITHIN, Subscriber, normalize_mac
from .models import new_login_code as new_login_code_for

router = NinjaRouter(tags=["subscribers"], auth=jwt_auth)

WRITE_ROLES = ("owner", "admin", "support")
DELETE_ROLES = ("owner", "admin")
USERNAME = r"^[A-Za-z0-9._@-]{3,64}$"
STATES = ("active", "expiring", "expired", "never", "disabled")


def _phone(v):
    if v in (None, ""):
        return v
    p = normalize_phone(v)
    if not p:
        raise ValueError("Enter a Safaricom number, e.g. 0712 345 678.")
    return p


def _mac(v):
    if v in (None, ""):
        return v
    m = normalize_mac(v)
    if not m:
        raise ValueError("Enter the device's MAC address, e.g. AA:BB:CC:DD:EE:FF.")
    return m


class SubscriberIn(Schema):
    kind: Subscriber.Kind
    full_name: str = Field(default="", max_length=120)
    phone: str = Field(default="", max_length=20)
    email: str = Field(default="", max_length=254)
    location: str = Field(default="", max_length=160)
    latitude: float | None = Field(default=None, ge=-5.5, le=5.5)
    longitude: float | None = Field(default=None, ge=33.5, le=42.5)
    router_id: UUID | None = None
    username: str = Field(default="", max_length=64)
    password: str = Field(default="", max_length=64)
    mac_address: str = Field(default="", max_length=20)
    notes: str = Field(default="", max_length=255)
    package_id: UUID | None = None
    same_customer_as: UUID | None = None  # another service for the customer who owns this subscriber

    _p = field_validator("phone")(classmethod(lambda cls, v: _phone(v)))
    _m = field_validator("mac_address")(classmethod(lambda cls, v: _mac(v)))


class SubscriberPatch(Schema):
    full_name: str | None = Field(default=None, max_length=120)
    phone: str | None = Field(default=None, max_length=20)
    email: str | None = Field(default=None, max_length=254)
    location: str | None = Field(default=None, max_length=160)
    router_id: UUID | None = None
    username: str | None = Field(default=None, max_length=64)
    mac_address: str | None = Field(default=None, max_length=20)
    notes: str | None = Field(default=None, max_length=255)

    _p = field_validator("phone")(classmethod(lambda cls, v: _phone(v)))
    _m = field_validator("mac_address")(classmethod(lambda cls, v: _mac(v)))


class Ref(Schema):
    id: UUID
    name: str


class PackageRef(Ref):
    price: Decimal
    kind: str


class SubscriberOut(Schema):
    id: UUID
    kind: str
    full_name: str
    phone: str
    email: str
    location: str
    latitude: float | None = None
    longitude: float | None = None
    county: str = ""
    subcounty: str = ""
    ward: str = ""
    located_at: datetime | None = None
    router: Ref | None
    username: str
    mac_address: str
    notes: str
    package: PackageRef | None
    expires_at: datetime | None
    state: str
    is_disabled: bool
    created_at: datetime
    services: int = 1  # how many services this customer has (more than 1 once grouped)

    @staticmethod
    def resolve_services(obj) -> int:
        v = obj.get("services") if isinstance(obj, dict) else getattr(obj, "n_services", None)
        return v or 1

    @staticmethod
    def resolve_state(obj) -> str:
        # A model computes it; an already-built dict (detail view) carries it.
        value = obj.get("state") if isinstance(obj, dict) else getattr(obj, "state", None)
        return value() if callable(value) else value


class PeriodOut(Schema):
    package_name: str
    price: Decimal
    starts_at: datetime
    expires_at: datetime
    source: str
    created_by: str

    @staticmethod
    def resolve_created_by(obj) -> str:
        u = obj.created_by
        return (u.full_name or u.email) if u else ""


class SubscriberDetailOut(SubscriberOut):
    history: list[PeriodOut]
    sync_state: str
    sync_error: str
    credit: Decimal = Decimal(0)
    paybill: dict | None = None  # {"number": "123456", "kind": "paybill", "account": "jane.w"} once paybill is on
    account: dict | None = None  # {"id", "name"} when this service belongs to a customer with several
    siblings: list[dict] = []  # the customer's other services: {"id", "kind", "login", "package", "state"}


class ListQuery(Schema):
    kind: Subscriber.Kind | None = None
    state: str | None = Field(default=None, pattern="^(active|expiring|expired|never|disabled|today)$")
    q: str | None = Field(default=None, max_length=64)
    router_id: UUID | None = None
    page: int = Field(default=1, ge=1)
    page_size: int = Field(default=50, ge=1, le=100)


class PageOut(Schema):
    items: list[SubscriberOut]
    total: int
    page: int
    page_size: int
    counts: dict[str, int]


def _today(now):
    """Today in the ISP's time (Africa/Nairobi): midnight to midnight."""
    start = timezone.localtime(now).replace(hour=0, minute=0, second=0, microsecond=0)
    return start, start + timedelta(days=1)


def _state_q(state: str, now) -> Q:
    soon = now + EXPIRING_WITHIN
    live = Q(is_disabled=False)
    if state == "today":  # PPPoE packages ending today, whether earlier today or later (not a state of its own)
        start, end = _today(now)
        return live & Q(kind="pppoe", expires_at__gte=start, expires_at__lt=end)
    return {
        "disabled": Q(is_disabled=True),
        "never": live & Q(expires_at__isnull=True),
        "expired": live & Q(expires_at__lte=now),
        "expiring": live & Q(kind="pppoe", expires_at__gt=now, expires_at__lte=soon),
        "active": live & Q(expires_at__gt=now) & ~Q(kind="pppoe", expires_at__lte=soon),
    }[state]


def _check_username(v: str | None, isp_id=None, exclude=None) -> str:
    """A name for the router: letters, numbers and . _ @ - and, within the ISP, not another customer's in any case
    (the Wi-Fi page and the customer sign-in match it ignoring case)."""
    v = (v or "").strip()
    if not re.match(USERNAME, v):
        raise ApiError("Names use letters, numbers and . _ @ - with no spaces (3 to 64 characters).",
                       code="validation_error", details={"field": "username"})
    if isp_id is not None:
        taken = Subscriber.objects.filter(isp_id=isp_id, username__iexact=v)
        if exclude is not None:
            taken = taken.exclude(pk=exclude)
        if taken.exists():
            raise Conflict("Another customer already uses this name. Add a number or their surname.",
                           code="username_taken", details={"field": "username"})
    return v


def _free_username(isp_id, name: str) -> str:
    """The name if no one at this ISP has it (any case), else the first free john1, john2, ..."""
    base = _check_username(name)
    taken = {u.lower() for u in Subscriber.objects.filter(isp_id=isp_id, username__istartswith=base)
             .values_list("username", flat=True)}
    if base.lower() not in taken:
        return base
    n = 1
    while f"{base}{n}".lower() in taken:
        n += 1
    return _check_username(f"{base[:64 - len(str(n))]}{n}")


def _get(ctx, sub_id: UUID) -> Subscriber:
    sub = Subscriber.objects.select_related("router", "package").filter(isp=ctx.isp, pk=sub_id).first()
    if sub is None:
        raise NotFound("Customer not found.")
    return sub


def _router(ctx, router_id, kind) -> Router | None:
    if router_id is None:
        return None
    r = Router.objects.filter(isp=ctx.isp, pk=router_id).first()
    if r is None:
        raise ApiError("Choose one of your routers.", code="validation_error", details={"field": "router_id"})
    if r.mode not in (kind, Router.Mode.BOTH):
        raise ApiError(f"{r.name} doesn't serve {Subscriber.Kind(kind).label} customers.", code="validation_error",
                       details={"field": "router_id"})
    return r


def _detail(sub: Subscriber) -> dict:
    data = SubscriberOut.from_orm(sub).dict()
    data["state"] = sub.state()
    data["history"] = list(sub.subscriptions.select_related("created_by")[:20])
    r = sub.router
    if r is None and sub.kind == Subscriber.Kind.HOTSPOT:
        states = [x.package_sync_state for x in Router.objects.filter(pk__in=services.routers_for(sub))]
        data["sync_state"] = "error" if "error" in states else "pending" if "pending" in states else "synced"
        data["sync_error"] = ""
    else:
        data["sync_state"] = r.package_sync_state if r else "n/a"
        data["sync_error"] = r.package_sync_error if r else ""
    data["credit"] = sub.credit
    if sub.account_id:
        others = list(Subscriber.objects.filter(account_id=sub.account_id).exclude(pk=sub.pk)
                      .select_related("package").order_by("created_at")[:20])
        data["account"] = {"id": sub.account_id, "name": sub.account.name}
        data["siblings"] = [{"id": o.pk, "kind": o.kind, "login": o.username if o.kind == Subscriber.Kind.PPPOE
                             else " · ".join(filter(None, [o.username, o.mac_address])),
                             "package": o.package.name if o.package else "", "state": o.state(),
                             "expires_at": o.expires_at} for o in others]
        data["services"] = len(others) + 1
    from apps.payments import services as payments

    cfg = payments.active_config(sub.isp)
    if getattr(cfg, "c2b_registered_at", None) and sub.username:
        data["paybill"] = {"number": cfg.menu_number, "kind": cfg.kind, "account": sub.username}
    return data


@router.get("", response=PageOut)
def list_subscribers(request, f: Query[ListQuery]):
    ctx = get_tenant(request)
    now = timezone.now()
    base = Subscriber.objects.filter(isp=ctx.isp)
    if f.kind:
        base = base.filter(kind=f.kind)
    counts = base.aggregate(total=Count("id"), **{s: Count("id", filter=_state_q(s, now)) for s in (*STATES, "today")})
    qs = base
    if f.state:
        qs = qs.filter(_state_q(f.state, now))
    if f.router_id:
        qs = qs.filter(router_id=f.router_id)
    if f.q:
        term = f.q.strip()
        cond = Q(full_name__icontains=term) | Q(username__icontains=term)
        if p := normalize_phone(term):
            cond |= Q(phone=p)
        if m := normalize_mac(term):
            cond |= Q(mac_address=m)
        qs = qs.filter(cond)
    total = qs.count() if (f.state or f.q or f.router_id) else counts["total"]
    start = (f.page - 1) * f.page_size
    services = (Subscriber.objects.filter(account_id=OuterRef("account_id")).order_by().values("account_id")
                .annotate(n=Count("id")).values("n"))
    items = list(qs.select_related("router", "package").annotate(n_services=Subquery(services))
                 .order_by("-created_at")[start:start + f.page_size])
    return {"items": items, "total": total, "page": f.page, "page_size": f.page_size, "counts": counts}


@router.post("", response={201: SubscriberDetailOut})
def create_subscriber(request, data: SubscriberIn):
    ctx = get_tenant(request, roles=WRITE_ROLES)
    # PPPoE logins go on every PPPoE router; the router they connect through is recorded when they're seen online.
    r = _router(ctx, data.router_id, data.kind) if data.kind == Subscriber.Kind.HOTSPOT else None
    sub = Subscriber(isp=ctx.isp, kind=data.kind, full_name=data.full_name.strip(), phone=data.phone or "",
                     email=data.email.strip(), location=data.location.strip(), router=r,
                     notes=data.notes.strip(), mac_address=data.mac_address or "")
    if data.latitude is not None and data.longitude is not None:
        sub.latitude, sub.longitude, sub.located_at = round(data.latitude, 5), round(data.longitude, 5), timezone.now()
        places.fill(sub)
    if data.same_customer_as:
        sub.account = _account_for(_get(ctx, data.same_customer_as))
    password = None
    # The name staff give is their username on the router. Hotspot: the password is the same value, and the
    # device's MAC is filled in by their first sign-in on the Wi-Fi page.
    sub.username = _free_username(ctx.isp.pk, data.username)  # taken: john1, john2, ...
    if data.kind == Subscriber.Kind.PPPOE:
        password = data.password.strip() or services.new_password()
    package = None
    if data.package_id:
        package = Package.objects.filter(isp=ctx.isp, pk=data.package_id).first()
        if package is None:
            raise ApiError("Choose one of your packages.", code="validation_error", details={"field": "package_id"})
    services.save(sub, password=password, request=request, creating=True)
    if package:
        services.assign_package(sub, package, user=request.auth, request=request)
    return 201, _detail(_get(ctx, sub.pk))


def _account_for(owner: Subscriber):
    """The customer account `owner` belongs to, created from their details the first time."""
    from .models import CustomerAccount

    if owner.account_id is None:
        owner.account = CustomerAccount.objects.create(isp_id=owner.isp_id, name=owner.full_name, phone=owner.phone,
                                                       email=owner.email)
        Subscriber.objects.filter(pk=owner.pk).update(account=owner.account)
    return owner.account


@router.post("/{sub_id}/separate", response=SubscriberDetailOut)
def separate(request, sub_id: UUID):
    """Take this service out of the customer's group (e.g. it was linked to the wrong person)."""
    from .models import CustomerAccount

    ctx = get_tenant(request, roles=WRITE_ROLES)
    sub = _get(ctx, sub_id)
    account_id = sub.account_id
    if account_id:
        Subscriber.objects.filter(pk=sub.pk).update(account=None)
        left = Subscriber.objects.filter(account_id=account_id)
        if left.count() <= 1:  # a group of one is no group
            left.update(account=None)
            CustomerAccount.objects.filter(pk=account_id).delete()
    return _detail(_get(ctx, sub.pk))


@router.get("/{sub_id}", response=SubscriberDetailOut)
def get_subscriber(request, sub_id: UUID):
    return _detail(_get(get_tenant(request), sub_id))


@router.patch("/{sub_id}", response=SubscriberDetailOut)
def update_subscriber(request, sub_id: UUID, data: SubscriberPatch):
    ctx = get_tenant(request, roles=WRITE_ROLES)
    sub = _get(ctx, sub_id)
    previous_router = sub.router_id
    fields = data.dict(exclude_unset=True)
    if "router_id" in fields:
        rid = fields.pop("router_id")
        if sub.kind == Subscriber.Kind.HOTSPOT:  # PPPoE: set by where they're seen online, not by staff
            sub.router = _router(ctx, rid, sub.kind)
    if "username" in fields:
        fields["username"] = _check_username(fields["username"], ctx.isp.pk, exclude=sub.pk)
    for k, v in fields.items():
        setattr(sub, k, (v or "").strip() if isinstance(v, str) or v is None else v)
    services.save(sub, request=request, previous_router_id=previous_router)
    return _detail(_get(ctx, sub.pk))


LOCATE_ROLES = (*WRITE_ROLES, "technician")  # the installer sets it on site


class LocationIn(Schema):
    """The customer's exact spot (both null clears it) and, optionally, the written address."""
    latitude: float | None = Field(default=None, ge=-5.5, le=5.5)
    longitude: float | None = Field(default=None, ge=33.5, le=42.5)
    location: str | None = Field(default=None, max_length=160)


@router.put("/{sub_id}/location", response=SubscriberDetailOut)
def set_location(request, sub_id: UUID, data: LocationIn):
    """Pin where the customer is: at sign-up, or later on site (e.g. the installer's phone GPS). Doesn't touch the
    router, so it's safe at any time."""
    ctx = get_tenant(request, roles=LOCATE_ROLES)
    sub = _get(ctx, sub_id)
    if (data.latitude is None) != (data.longitude is None):
        raise ApiError("Send both latitude and longitude.", code="validation_error")
    before = (sub.latitude, sub.longitude)
    if data.latitude is None:
        sub.latitude = sub.longitude = sub.located_at = None
    else:
        sub.latitude, sub.longitude, sub.located_at = (round(data.latitude, 5), round(data.longitude, 5),
                                                       timezone.now())
    fields = ["latitude", "longitude", "located_at", *places.fill(sub)]
    if data.location is not None:
        sub.location = data.location.strip()
        fields.append("location")
    Subscriber.objects.filter(pk=sub.pk).update(**{f: getattr(sub, f) for f in fields})
    from .portal_api import forget_near

    forget_near()  # the ISP's map shows pinned customers
    audit.record("subscriber.located", request=request, isp=ctx.isp, target=sub,
                 payload={"moved": bool(before[0]), "place": sub.location, "ward": sub.ward, "county": sub.county})
    return _detail(_get(ctx, sub.pk))


class ExpiryIn(Schema):
    expires_at: datetime
    reason: str = Field("", max_length=200)


@router.put("/{sub_id}/expiry", response=SubscriberDetailOut)
def set_expiry(request, sub_id: UUID, data: ExpiryIn):
    """Set exactly when this customer's service ends. Owner and admins only: it can give free time."""
    ctx = get_tenant(request, roles=("owner", "admin"))
    sub = _get(ctx, sub_id)
    services.set_expiry(sub, data.expires_at, reason=data.reason.strip(), user=request.auth, request=request)
    return _detail(_get(ctx, sub.pk))


class AssignIn(Schema):
    package_id: UUID
    price: Decimal | None = Field(default=None, ge=0, le=1_000_000)


@router.post("/{sub_id}/package", response=SubscriberDetailOut)
def assign(request, sub_id: UUID, data: AssignIn):
    """Give or renew a package (e.g. paid in cash). Renewing early adds time after the current period."""
    ctx = get_tenant(request, roles=WRITE_ROLES)
    sub = _get(ctx, sub_id)
    package = Package.objects.filter(isp=ctx.isp, pk=data.package_id).first()
    if package is None:
        raise ApiError("Choose one of your packages.", code="validation_error", details={"field": "package_id"})
    services.assign_package(sub, package, price=data.price, user=request.auth, request=request)
    return _detail(_get(ctx, sub.pk))


class DisabledIn(Schema):
    disabled: bool


@router.post("/{sub_id}/disabled", response=SubscriberDetailOut)
def set_disabled(request, sub_id: UUID, data: DisabledIn):
    ctx = get_tenant(request, roles=WRITE_ROLES)
    services.set_disabled(_get(ctx, sub_id), data.disabled, request=request)
    return _detail(_get(ctx, sub_id))


class PasswordOut(Schema):
    username: str
    password: str


@router.post("/{sub_id}/password", response=PasswordOut)
def reveal_password(request, sub_id: UUID, reset: bool = False):
    """Show (or reset) a PPPoE password so staff can give it to the customer. Every view is audited."""
    ctx = get_tenant(request, roles=WRITE_ROLES)
    check_rate_limit("pppoe-pw", str(request.auth.pk), limit=30, window_seconds=600)
    sub = _get(ctx, sub_id)
    if sub.kind != Subscriber.Kind.PPPOE:
        raise ApiError("Hotspot customers sign in with their username, which is also the password.",
                       code="not_pppoe")
    if reset:
        services.save(sub, password=services.new_password(), request=request)
        sub.refresh_from_db()
    audit.record("subscriber.password_reset" if reset else "subscriber.password_viewed", request=request,
                 isp=ctx.isp, target=sub, payload={"username": sub.username})
    return {"username": sub.username, "password": sub.password}


@router.post("/{sub_id}/new-code", response=SubscriberDetailOut)
def new_login_code(request, sub_id: UUID):
    """Give a hotspot customer a fresh login code (the old one got shared, or they want a new one). Devices
    signed in with the old code drop off the next time the router syncs."""
    ctx = get_tenant(request, roles=WRITE_ROLES)
    sub = _get(ctx, sub_id)
    if sub.kind != Subscriber.Kind.HOTSPOT:
        raise ApiError("Only hotspot customers have a login code.", code="not_hotspot")
    old = sub.username
    sub.username = new_login_code_for(sub.isp_id)
    services.save(sub, request=request)
    audit.record("subscriber.login_code_changed", request=request, isp=ctx.isp, target=sub,
                 payload={"old": old, "new": sub.username})
    return _detail(_get(ctx, sub.pk))


@router.delete("/{sub_id}", response={204: None})
def delete_subscriber(request, sub_id: UUID):
    ctx = get_tenant(request, roles=DELETE_ROLES)
    services.delete(_get(ctx, sub_id), request=request)
    return 204, None


class PayIn(Schema):
    package_id: UUID
    phone: str = Field(default="", max_length=20)

    _p = field_validator("phone")(classmethod(lambda cls, v: _phone(v)))


class PayOut(Schema):
    id: UUID
    status: str
    amount: Decimal
    charged_amount: Decimal | None
    test_mode: bool


@router.post("/{sub_id}/pay", response={202: PayOut})
def send_payment_prompt(request, sub_id: UUID, data: PayIn):
    """Send the customer an M-Pesa prompt for a package; when they pay, it's activated automatically."""
    from apps.payments import services as payments

    ctx = get_tenant(request, roles=WRITE_ROLES)
    check_rate_limit("sub-pay", str(request.auth.pk), limit=30, window_seconds=600)
    sub = _get(ctx, sub_id)
    package = Package.objects.filter(isp=ctx.isp, pk=data.package_id, kind=sub.kind).first()
    if package is None:
        raise ApiError("Choose one of this customer's packages.", code="validation_error",
                       details={"field": "package_id"})
    phone = data.phone or sub.phone
    if not phone:
        raise ApiError("Add the customer's phone number first.", code="validation_error", details={"field": "phone"})
    tx = payments.request_payment(isp=ctx.isp, purpose="subscriber", phone=phone, amount=package.price,
                                  reference=(sub.username or sub.mac_address.replace(":", ""))[:12], user=request.auth,
                                  meta={"subscriber_id": str(sub.pk), "package_id": str(package.pk)})
    return 202, tx

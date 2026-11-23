from datetime import datetime, timedelta
from decimal import Decimal
from typing import Literal
from uuid import UUID

from django.db import transaction
from django.db.models import Count, Q
from django.db.models.functions import TruncDate
from django.shortcuts import get_object_or_404
from django.utils import timezone
from ninja import Field, Query, Router, Schema
from pydantic import EmailStr, field_validator

from apps.accounts.api import KE_PHONE_HELP, normalize_phone
from apps.accounts.auth import get_tenant, jwt_auth, platform_auth, require_platform_admin
from apps.audit import services as audit
from apps.core.errors import ApiError, PermissionDenied
from apps.security import mode as payment_mode

from . import limits, services, tariff
from .models import ADDONS, ISP, PAID_ADDONS, TariffBand, Tier

public_router = Router(tags=["tiers"])
isp_router = Router(tags=["isp"], auth=jwt_auth)
platform_router = Router(tags=["platform"], auth=platform_auth)

MAX_PAGE_SIZE = 100


# ---- schemas ---------------------------------------------------------------------------------

class TierOut(Schema):
    id: int
    code: str
    name: str
    description: str
    price_monthly: Decimal
    currency: str
    trial_days: int | None
    max_routers: int | None
    max_subscribers: int | None
    max_staff: int | None
    features: dict
    is_default_signup: bool
    is_public: bool
    is_active: bool
    sort_order: int


class TierIn(Schema):
    code: str = Field(min_length=2, max_length=40, pattern=r"^[a-z0-9-]+$")
    name: str = Field(min_length=2, max_length=80)
    description: str = ""
    price_monthly: Decimal = Field(default=Decimal("0"), ge=0, max_digits=10, decimal_places=2)
    trial_days: int | None = Field(default=None, ge=1)
    max_routers: int | None = Field(default=None, ge=0)
    max_subscribers: int | None = Field(default=None, ge=0)
    max_staff: int | None = Field(default=None, ge=1)
    features: dict = {}
    is_public: bool = True
    is_active: bool = True
    sort_order: int = 0


class TierPatch(Schema):
    name: str | None = Field(default=None, min_length=2, max_length=80)
    description: str | None = None
    price_monthly: Decimal | None = Field(default=None, ge=0, max_digits=10, decimal_places=2)
    trial_days: int | None = Field(default=None, ge=1)
    max_routers: int | None = Field(default=None, ge=0)
    max_subscribers: int | None = Field(default=None, ge=0)
    max_staff: int | None = Field(default=None, ge=1)
    features: dict | None = None
    is_default_signup: bool | None = None
    is_public: bool | None = None
    is_active: bool | None = None
    sort_order: int | None = None


class UsageItem(Schema):
    used: int
    limit: int | None


class BandOut(Schema):
    start: int
    up_to: int | None
    monthly_fee: Decimal
    per_subscriber: Decimal
    currency: str


class BandIn(Schema):
    up_to: int | None = Field(default=None, ge=1, le=10_000_000)
    monthly_fee: Decimal = Field(ge=0, max_digits=12, decimal_places=2)
    per_subscriber: Decimal = Field(default=Decimal(0), ge=0, max_digits=10, decimal_places=2)


class TariffIn(Schema):
    kind: TariffBand.Kind
    bands: list[BandIn] = Field(min_length=1, max_length=50)


class TariffOut(Schema):
    pppoe: list[BandOut]
    hotspot: list[BandOut]


class BillPart(Schema):
    subscribers: int
    band: BandOut | None
    fee: Decimal


class BillingOut(Schema):
    subscribers: int
    pppoe: BillPart
    hotspot: BillPart
    monthly_fee: Decimal
    currency: str


class CurrentISPOut(Schema):
    id: UUID
    name: str
    slug: str
    email: str
    phone: str
    wifi_name: str = ""
    status: str
    role: str
    tier: TierOut
    tier_started_at: datetime
    tier_expires_at: datetime | None
    trial: dict = {}  # {"ends_at": datetime | None, "paid": bool, "over": bool}
    addons: dict[str, bool]
    usage: dict[str, UsageItem]
    billing: BillingOut
    created_at: datetime
    test_payments: list[dict] = []  # gateways in DEV mode: [{"gateway": "mpesa", "charge": 1}]
    access: dict[str, str] = {}  # {section: "read" | "write"} for this person's role (menus)
    addon_prices: dict[str, dict] = {}  # what paid add-ons cost, shown before switching one on


class ISPProfileIn(Schema):
    """What an ISP may change about itself. The slug stays fixed: it's a stable identifier."""

    name: str | None = Field(default=None, min_length=2, max_length=120)
    email: EmailStr | None = None
    phone: str | None = Field(default=None, description=KE_PHONE_HELP)
    addons: dict[Literal["sms", "vouchers", "reports", "team"], bool] | None = None
    wifi_name: str | None = Field(default=None, max_length=64)  # "" = the business name
    accept_charges: list[Literal["sms", "team"]] = Field(default_factory=list, max_length=2)

    @field_validator("name")
    @classmethod
    def _name(cls, v: str | None) -> str | None:
        if v is None:
            return v
        v = " ".join(v.split())
        if len(v) < 2:
            raise ValueError("Enter at least 2 characters.")
        return v

    @field_validator("phone")
    @classmethod
    def _phone(cls, v: str | None) -> str | None:
        return None if v is None else normalize_phone(v)


class ISPRowOut(Schema):
    id: UUID
    name: str
    slug: str
    email: str
    phone: str
    status: str
    tier_code: str
    tier_name: str
    owner_email: str
    tier_expires_at: datetime | None
    created_at: datetime
    owner_joined: bool = True
    trial_ends_at: datetime | None = None
    paid_at: datetime | None = None
    trial_over: bool = False


class ISPPageOut(Schema):
    items: list[ISPRowOut]
    total: int
    page: int
    page_size: int


class ISPListQuery(Schema):
    q: str | None = None
    status: ISP.Status | None = None
    tier: str | None = None
    page: int = Field(default=1, ge=1)
    page_size: int = Field(default=25, ge=1, le=MAX_PAGE_SIZE)


class ISPPatch(Schema):
    tier_id: int | None = None
    tier_expires_at: datetime | None = None
    status: ISP.Status | None = None
    paid: Literal[True] | None = None   # mark as paid: the trial stops applying (can't be undone here)
    trial_ends_at: datetime | None = None  # extend or shorten an unpaid trial


class PlatformStatsOut(Schema):
    isps_total: int
    isps_active: int
    isps_suspended: int
    isps_expired: int
    by_tier: list[dict]
    routers_total: int
    routers_online: int
    routers_down: int
    routers_waiting: int
    subscribers_total: int
    monthly_revenue: Decimal
    currency: str
    by_band: dict[str, list[dict]]
    counties: list[dict] = []  # [{name, isps, isps_active}] for the region filter
    signups_30d: list[int]
    top_isps: list[dict]


# ---- public ----------------------------------------------------------------------------------

@public_router.get("/tiers", response=list[TierOut], auth=None)
def public_tiers(request):
    """Plans shown on the sign-up page."""
    return Tier.objects.filter(is_active=True, is_public=True)


@public_router.get("/tariff", response=TariffOut, auth=None)
def public_tariff(request):
    """Monthly price by number of active customers, one tariff per type (shown on sign-up)."""
    return tariff.all_bands()


# ---- current ISP -----------------------------------------------------------------------------

def _current_out(ctx) -> dict:
    isp = ctx.isp
    used = limits.current_usage(isp.pk)
    return {
        "billing": tariff.bill(tariff.active_counts([isp.pk])[isp.pk]),
        "id": isp.pk, "name": isp.name, "slug": isp.slug, "email": isp.email, "phone": isp.phone,
        "wifi_name": isp.wifi_name,
        "status": isp.status, "role": ctx.role, "tier": isp.tier,
        "tier_started_at": isp.tier_started_at, "tier_expires_at": isp.tier_expires_at,
        "created_at": isp.created_at,
        "trial": {"ends_at": isp.trial_ends_at, "paid": isp.paid_at is not None, "over": isp.trial_over},
        "addons": {a: bool((isp.addons or {}).get(a)) for a in ADDONS},
        "usage": {r: {"used": used[r], "limit": isp.tier.limit_for(r)}
                  for r in limits.LIMITED_RESOURCES},
        "test_payments": [{"gateway": g, "charge": m["charge"]} for g, m in payment_mode.current().items()
                          if m["mode"] == "dev"],
        "access": _isp_access(ctx.role),
        "addon_prices": addon_prices(),
    }


def addon_prices() -> dict:
    """{"team": {"rate": "50.00", "unit": "per staff member per month", ...}, "sms": {...}}"""
    from apps.billing.models import AddonPricing
    from apps.sms.models import Pricing

    a = AddonPricing.objects.filter(pk=1).first()
    s = Pricing.objects.filter(pk=1).first()
    return {
        "team": {"rate": str(a.staff_monthly_fee if a else "0.00"), "currency": a.currency if a else "KES",
                 "unit": "per staff member per month", "note": "The owner is free."},
        "sms": {"rate": str(s.fee_per_unit if s else "0.00"), "currency": s.currency if s else "KES",
                "unit": "per SMS unit sent to customers", "note": "Alerts to you and test messages are free."},
    }


def _isp_access(role: str) -> dict:
    from apps.accounts import roles

    return {k: "write" for k in roles.ISP_SECTIONS} if role == roles.OWNER else roles.access(roles.ISP_SECTIONS, role)


@isp_router.get("/qr")
def isp_qr(request, target: Literal["packages", "wifi"] = "packages", fmt: Literal["svg", "png"] = "svg",
           download: bool = False):
    """A QR code customers scan. `packages`: opens this ISP's sign-in page with its packages (share anywhere).
    `wifi`: joins the ISP's open Wi-Fi by itself (put it up at the hotspot); the sign-in page then pops up."""
    import io

    import segno
    from django.conf import settings
    from django.http import HttpResponse

    from apps.routers.models import wifi_name_or_default

    isp = get_tenant(request).isp
    if target == "wifi":
        ssid = wifi_name_or_default(isp.wifi_name or isp.name)
        esc = "".join("\\" + ch if ch in '\\;,:"' else ch for ch in ssid)  # the Wi-Fi QR format's escapes
        data = f"WIFI:T:nopass;S:{esc};;"
    else:
        data = f"{(settings.SITE_URL or settings.PUBLIC_BASE_URL).rstrip('/')}/portal/{isp.slug}?from=qr"
    qr = segno.make(data, error="m", micro=False)
    out = io.BytesIO()
    if fmt == "png":
        qr.save(out, kind="png", scale=12, border=3)
        ctype = "image/png"
    else:
        qr.save(out, kind="svg", scale=10, border=3, xmldecl=False, svgns=True, nl=False)
        ctype = "image/svg+xml"
    res = HttpResponse(out.getvalue(), content_type=ctype)
    res["Cache-Control"] = "private, max-age=300"
    if download:
        res["Content-Disposition"] = f'attachment; filename="{isp.slug}-{target}-qr.{fmt}"'
    return res


@isp_router.get("/setup")
def my_setup(request):
    """The setup popup: the steps to get customers online and which are done."""
    ctx = get_tenant(request)
    return services.setup_progress(ctx.isp)


@isp_router.get("/listing")
def listing_status(request):
    """'Can customers find you?': each condition for appearing in Syltech's public search, and whether it's met."""
    from apps.subscribers import listing

    return listing.status(get_tenant(request).isp)


@isp_router.get("/current", response=CurrentISPOut)
def current_isp(request):
    return _current_out(get_tenant(request))


PROFILE_EDITORS = ("owner", "admin")


@isp_router.patch("/current", response=CurrentISPOut)
def update_current_isp(request, data: ISPProfileIn):
    ctx = get_tenant(request)
    if ctx.role not in PROFILE_EDITORS:
        raise PermissionDenied("Only the owner or an admin can change the business profile.")
    changes = data.dict(exclude_unset=True, exclude_none=True)
    if "wifi_name" in changes:
        from apps.routers.models import wifi_name_or_default

        changes["wifi_name"] = wifi_name_or_default(changes["wifi_name"]) if changes["wifi_name"].strip() else ""
    accepted = set(changes.pop("accept_charges", []))
    isp = ctx.isp
    switched_on: list[str] = []
    if "addons" in changes:  # partial update: only the extras sent are switched
        was = {a: bool((isp.addons or {}).get(a)) for a in ADDONS}
        changes["addons"] = {**was, **changes["addons"]}
        switched_on = [a for a in PAID_ADDONS if changes["addons"][a] and not was[a]]
        missing = [a for a in switched_on if a not in accepted]
        if missing:  # billed add-ons need an explicit yes to the rate (the dashboard asks first)
            raise ApiError("Confirm the charges to switch this on.", code="confirm_charges",
                           details={"addons": missing, "prices": {a: addon_prices()[a] for a in missing}})
    before = {k: getattr(isp, k) for k in changes}
    changed = {k: v for k, v in changes.items() if before[k] != v}
    if changed:
        for k, v in changed.items():
            setattr(isp, k, v)
        isp.save(update_fields=[*changed, "updated_at"])
        from apps.subscribers.portal_api import forget as forget_portal

        forget_portal(isp.slug)  # the hotspot page shows the name, Wi-Fi name and vouchers: refresh it now
        audit.record("isp.profile_updated", request=request, isp=isp, target=isp,
                     payload={k: {"from": before[k], "to": v} for k, v in changed.items()})
        if switched_on:  # the rate they agreed to, on record
            prices = addon_prices()
            audit.record("isp.charges_accepted", request=request, isp=isp, target=isp,
                         payload={a: prices[a] for a in switched_on})
        if "addons" in changed and before["addons"].get("team") and not changed["addons"].get("team"):
            # Team switched off: staff lose access (and stop being billed); the owner stays.
            from .models import Membership

            Membership.objects.filter(isp=isp, is_active=True).exclude(role="owner").update(is_active=False)
    return _current_out(ctx)


# ---- platform admin --------------------------------------------------------------------------

@platform_router.get("/stats", response=PlatformStatsOut)
def platform_stats(request, county: str = ""):
    """Everything on the platform overview, in a fixed number of queries (not one per ISP). With `county`: only
    ISPs with a router there, and only the routers there."""
    require_platform_admin(request)
    from apps.routers.models import Router

    isps = ISP.objects.all()
    routers_qs = Router.objects.filter(enabled=True)
    if county:
        routers_qs = routers_qs.filter(county=county)
        isps = isps.filter(pk__in=Router.objects.filter(county=county).values("isp_id"))
    agg = isps.aggregate(
        total=Count("id"),
        active=Count("id", filter=Q(status=ISP.Status.ACTIVE)),
        suspended=Count("id", filter=Q(status=ISP.Status.SUSPENDED)),
        expired=Count("id", filter=Q(status=ISP.Status.EXPIRED)),
    )
    by_tier = [{"code": c, "name": n, "isps": k} for c, n, k in
               Tier.objects.annotate(isp_count=Count("isps", filter=Q(isps__in=isps))).order_by("sort_order")
               .values_list("code", "name", "isp_count")]
    r = routers_qs.aggregate(
        total=Count("id"),
        online=Count("id", filter=Q(status=Router.Status.ONLINE)),
        down=Count("id", filter=Q(status__in=[Router.Status.OFFLINE, Router.Status.ERROR])),
        waiting=Count("id", filter=Q(status__in=[Router.Status.PENDING, Router.Status.CONNECTING])),
    )

    # Revenue: active ISPs only; each pays the PPPoE tariff plus the hotspot tariff.
    active = list(isps.filter(status=ISP.Status.ACTIVE).values_list("id", "name"))
    ids = [i for i, _ in active]
    counts = tariff.active_counts(ids)
    routers = limits.usage_for_many("routers", ids)
    tables = tariff.all_bands()
    revenue = Decimal(0)
    band_counts: dict[str, dict[int, int]] = {k: {} for k in tariff.KINDS}
    rows = []
    for isp_id, name in active:
        b = tariff.bill(counts[isp_id], tables)
        revenue += b["monthly_fee"]
        for k in tariff.KINDS:
            if b[k]["band"]:
                band_counts[k][b[k]["band"].start] = band_counts[k].get(b[k]["band"].start, 0) + 1
        rows.append({"id": str(isp_id), "name": name, "subscribers": b["subscribers"],
                     "pppoe": counts[isp_id]["pppoe"], "hotspot": counts[isp_id]["hotspot"],
                     "routers": routers[isp_id], "monthly_fee": b["monthly_fee"]})
    rows.sort(key=lambda x: (x["monthly_fee"], x["subscribers"], x["routers"]), reverse=True)

    today = timezone.localdate()
    since = today - timedelta(days=29)
    per_day = dict(isps.filter(created_at__date__gte=since)
                   .annotate(day=TruncDate("created_at")).values("day").annotate(n=Count("id"))
                   .values_list("day", "n"))
    return {"isps_total": agg["total"], "isps_active": agg["active"],
            "isps_suspended": agg["suspended"], "isps_expired": agg["expired"],
            "by_tier": by_tier,
            "routers_total": r["total"], "routers_online": r["online"], "routers_down": r["down"],
            "routers_waiting": r["waiting"],
            "subscribers_total": sum(r["subscribers"] for r in rows),
            "monthly_revenue": revenue, "currency": "KES",
            "by_band": {k: [{"start": b.start, "up_to": b.up_to, "monthly_fee": b.monthly_fee,
                             "per_subscriber": b.per_subscriber, "isps": band_counts[k].get(b.start, 0)}
                            for b in tables[k]] for k in tariff.KINDS},
            "signups_30d": [per_day.get(since + timedelta(days=d), 0) for d in range(30)],
            "counties": [{"name": c["county"], "isps": c["n"], "isps_active": c["active"]} for c in
                         Router.objects.exclude(county="").values("county").annotate(
                             n=Count("isp", distinct=True),
                             active=Count("isp", distinct=True, filter=Q(isp__status=ISP.Status.ACTIVE)))
                         .order_by("-n", "county")],
            "top_isps": rows[:8]}


@platform_router.get("/tariff", response=TariffOut)
def get_tariff(request):
    require_platform_admin(request)
    return tariff.all_bands()


@platform_router.put("/tariff", response=TariffOut)
def put_tariff(request, data: TariffIn):
    """Replace one tariff (PPPoE or hotspot); the other is left as it is."""
    require_platform_admin(request)
    before = [{"up_to": b.up_to, "monthly_fee": str(b.monthly_fee), "per_subscriber": str(b.per_subscriber)}
              for b in tariff.bands(data.kind)]
    rows = [b.dict() for b in data.bands]
    tariff.replace(data.kind, rows)
    audit.record("tariff.updated", request=request,
                 payload={"kind": data.kind, "from": before,
                          "to": [{"up_to": r["up_to"], "monthly_fee": str(r["monthly_fee"]),
                                  "per_subscriber": str(r["per_subscriber"])} for r in rows]})
    return tariff.all_bands()


@platform_router.get("/tiers", response=list[TierOut])
def list_tiers(request):
    require_platform_admin(request)
    return Tier.objects.all()


@platform_router.post("/tiers", response={201: TierOut})
def create_tier(request, data: TierIn):
    require_platform_admin(request)
    tier = Tier.objects.create(**data.dict())
    audit.record("tier.created", request=request, target=tier, payload=data.dict(mode="json"))
    return 201, tier


@platform_router.patch("/tiers/{tier_id}", response=TierOut)
def update_tier(request, tier_id: int, data: TierPatch):
    require_platform_admin(request)
    tier = get_object_or_404(Tier, pk=tier_id)
    changes = data.dict(exclude_unset=True)
    with transaction.atomic():
        if changes.get("is_default_signup"):
            Tier.objects.filter(is_default_signup=True).exclude(pk=tier.pk).update(
                is_default_signup=False)
        for field, value in changes.items():
            setattr(tier, field, value)
        tier.save()
    audit.record("tier.updated", request=request, target=tier,
                 payload=data.dict(exclude_unset=True, mode="json"))
    return tier


@platform_router.get("/isps", response=ISPPageOut)
def list_isps(request, filters: Query[ISPListQuery]):
    require_platform_admin(request)
    qs = ISP.objects.select_related("tier", "owner").order_by("-created_at")
    if filters.q:
        qs = qs.filter(Q(name__icontains=filters.q) | Q(email__icontains=filters.q)
                       | Q(phone__icontains=filters.q) | Q(slug__icontains=filters.q))
    if filters.status:
        qs = qs.filter(status=filters.status)
    if filters.tier:
        qs = qs.filter(tier__code=filters.tier)
    total = qs.count()
    start = (filters.page - 1) * filters.page_size
    rows = qs[start:start + filters.page_size]
    return {
        "items": [_row(i) for i in rows],
        "total": total, "page": filters.page, "page_size": filters.page_size,
    }


class AddISPIn(Schema):
    isp_name: str = Field(min_length=2, max_length=120)
    owner_name: str = Field(min_length=2, max_length=120)
    email: EmailStr
    phone: str = Field(description=KE_PHONE_HELP)
    tier_id: int | None = None
    addons: list[Literal["sms", "vouchers", "reports"]] = Field(default_factory=list, max_length=3)
    paid: bool = False  # already paid Syltech (e.g. before moving here): no trial, never locked
    trial_minutes: int | None = Field(default=None, ge=1, le=365 * 24 * 60)  # empty = the platform default

    @field_validator("phone")
    @classmethod
    def _phone(cls, v: str) -> str:
        from apps.payments.models import normalize_phone

        p = normalize_phone(v)
        if not p:
            raise ValueError("Enter a Kenyan mobile number, e.g. 0712 345 678.")
        return p


class AddedISPOut(Schema):
    isp: ISPRowOut
    token: str  # the owner's invitation (shown once, to the person who added it)


def _row(isp) -> dict:
    return {"id": isp.pk, "name": isp.name, "slug": isp.slug, "email": isp.email, "phone": isp.phone,
            "status": isp.status, "tier_code": isp.tier.code, "tier_name": isp.tier.name,
            "owner_email": isp.owner.email, "tier_expires_at": isp.tier_expires_at, "created_at": isp.created_at,
            "owner_joined": isp.owner.has_usable_password(),
            "trial_ends_at": isp.trial_ends_at, "paid_at": isp.paid_at, "trial_over": isp.trial_over}


@platform_router.post("/isps", response={201: AddedISPOut})
def add_isp(request, data: AddISPIn):
    """Syltech staff add an ISP (sign-up can be invitation-only). The owner gets an email with a link to choose
    their password; the link is also returned once, to share by WhatsApp or SMS."""
    from apps.accounts import invites, tokens

    require_platform_admin(request)
    tier = get_object_or_404(Tier, pk=data.tier_id) if data.tier_id else None
    user, isp = services.register_isp(isp_name=data.isp_name, owner_name=data.owner_name, email=str(data.email),
                                      phone=data.phone, password=None, addons=data.addons, tier=tier,
                                      request=request, by_platform=True, paid=data.paid,
                                      trial_minutes=data.trial_minutes)
    token = invites.make(user, tokens.ISP)
    invites.send_invite_email(user, tokens.ISP, token, workspace=isp.name, role="the owner",
                              by=request.auth.full_name or "Syltech")
    isp = ISP.objects.select_related("tier", "owner").get(pk=isp.pk)
    return 201, {"isp": _row(isp), "token": token}


@platform_router.post("/isps/{isp_id}/invite", response=AddedISPOut)
def reinvite_owner(request, isp_id: UUID):
    """A fresh invitation link for an owner who hasn't joined yet (the old one stops working)."""
    from apps.accounts import invites, tokens

    require_platform_admin(request)
    isp = get_object_or_404(ISP.objects.select_related("tier", "owner"), pk=isp_id)
    if isp.owner.has_usable_password():
        raise ApiError("The owner has already joined. They can reset their password from the sign-in page.",
                       code="already_joined")
    invites.renew(isp.owner)
    token = invites.make(isp.owner, tokens.ISP)
    invites.send_invite_email(isp.owner, tokens.ISP, token, workspace=isp.name, role="the owner",
                              by=request.auth.full_name or "Syltech")
    audit.record("isp.owner_reinvited", request=request, isp=isp, target=isp)
    return {"isp": _row(isp), "token": token}


@platform_router.get("/isps/{isp_id}/setup")
def isp_setup(request, isp_id: UUID):
    """Where an ISP is in setting up, for the onboarding wizard and support staff: each stage, done or not."""
    require_platform_admin(request)
    isp = get_object_or_404(ISP.objects.select_related("owner"), pk=isp_id)
    return {"isp": {"id": str(isp.pk), "name": isp.name, "slug": isp.slug, "owner": isp.owner.full_name,
                    "owner_email": isp.owner.email, "phone": isp.phone, "status": isp.status},
            **services.setup_progress(isp)}


class HandoverIn(Schema):
    message: str = Field(default="", max_length=2000)


@platform_router.post("/onboarding/{isp_id}/handover")
def hand_over_setup(request, isp_id: UUID, data: HandoverIn):
    """Staff leave the remaining setup steps to the ISP: a conversation from Syltech under their support
    requests (Tickets → Syltech support) listing what's left, with an in-app alert and an email to the owner."""
    from apps.support import platform_api as support

    isp = get_object_or_404(ISP.objects.select_related("owner"), pk=isp_id)
    ticket = support.hand_over_setup(isp, staff=request.auth, message=data.message.strip(),
                                     progress=services.setup_progress(isp))
    audit.record("isp.setup_handed_over", request=request, isp=isp, target=isp,
                 payload={"ticket": ticket.pk})
    return {"ticket_id": ticket.pk}


@platform_router.patch("/isps/{isp_id}", response=ISPRowOut)
def update_isp(request, isp_id: UUID, data: ISPPatch):
    require_platform_admin(request)
    isp = get_object_or_404(ISP.objects.select_related("tier", "owner"), pk=isp_id)
    changes = data.dict(exclude_unset=True)
    if "tier_id" in changes:
        tier = get_object_or_404(Tier, pk=changes["tier_id"])
        isp = services.change_tier(isp=isp, tier=tier, expires_at=changes.get("tier_expires_at"),
                                   request=request)
    elif "tier_expires_at" in changes:
        isp.tier_expires_at = changes["tier_expires_at"]
        isp.save(update_fields=["tier_expires_at", "updated_at"])
    if changes.get("paid"):
        isp = services.mark_paid(isp, actor=request.auth, request=request, reason="marked paid by Syltech staff")
    elif "trial_ends_at" in changes:
        isp = services.set_trial(isp, changes["trial_ends_at"], request=request)
    if "status" in changes and changes["status"] != isp.status:
        isp.status = changes["status"]
        isp.save(update_fields=["status", "updated_at"])
        audit.record("isp.status_changed", request=request, isp=isp, target=isp,
                     payload={"status": isp.status})
    return _row(ISP.objects.select_related("tier", "owner").get(pk=isp.pk))


# ---- paid add-on prices (Platform → Tariff) ---------------------------------------------------------

class AddonPricingIO(Schema):
    staff_monthly_fee: Decimal = Field(ge=0, le=100000, decimal_places=2)


@platform_router.get("/addon-pricing", response=AddonPricingIO)
def get_addon_pricing(request):
    from apps.billing.models import AddonPricing

    return {"staff_monthly_fee": AddonPricing.get().staff_monthly_fee}


@platform_router.put("/addon-pricing", response=AddonPricingIO)
def put_addon_pricing(request, data: AddonPricingIO):
    """Applies from the current month's invoice on (it is re-priced until the month closes)."""
    from apps.billing.models import AddonPricing

    p = AddonPricing.get()
    if p.staff_monthly_fee != data.staff_monthly_fee:
        change = {"from": str(p.staff_monthly_fee), "to": str(data.staff_monthly_fee)}
        audit.record("platform.addon_pricing", request=request, payload={"staff_monthly_fee": change})
        p.staff_monthly_fee = data.staff_monthly_fee
        p.save(update_fields=["staff_monthly_fee", "updated_at"])
    return {"staff_monthly_fee": p.staff_monthly_fee}

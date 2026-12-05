"""The hotspot portal: the public page a customer sees when they join an ISP's Wi-Fi.

They pick a package and pay by M-Pesa (or type a voucher); their device (MAC) is registered as a
hotspot customer with a login code, the package is activated on payment, and the portal signs the device in on
the router with that code (username = password). Later, on another device or after the phone changed its
address, they sign in with the code (Login) or with the M-Pesa receipt of what they paid (Reconnect).

Hot path, so: the package list is pre-rendered JSON bytes in Redis (no ORM, no serialisation per
visit), every write is rate limited per IP / phone / device, and payment status is polled with a
per-payment token instead of a session.
"""

import hmac
from uuid import UUID

import orjson
from django.core.cache import cache
from django.db import IntegrityError, transaction
from django.http import HttpResponse
from ninja import Field, Schema
from ninja import Router as NinjaRouter
from pydantic import field_validator

from apps.audit import services as audit
from apps.core.errors import ApiError, NotFound
from apps.core.ratelimit import check_rate_limit, client_ip
from apps.packages.models import Package
from apps.payments import services as payments
from apps.payments.models import MpesaTransaction, normalize_phone
from apps.routers.models import wifi_name_or_default
from apps.tenancy.models import ISP

from . import services
from .models import Subscriber, normalize_mac

router = NinjaRouter(tags=["hotspot portal"])
PORTAL_TTL = 60  # seconds; package edits also clear it


def cache_key(slug: str) -> str:
    return f"portal:v1:{slug}"


def forget(slug: str) -> None:
    cache.delete(cache_key(slug))


def _isp(slug: str) -> ISP:
    isp = ISP.objects.filter(slug=slug, status=ISP.Status.ACTIVE).only("id", "name", "slug", "addons", "phone").first()
    if isp is None:
        raise NotFound("This hotspot isn't available.")
    return isp


def _payments_ready(isp) -> bool:
    ways = payments.payment_ways(isp)
    return ways["prompt"] or ways["direct"] is not None


class ProviderOut(Schema):
    name: str
    slug: str


@router.get("", response=list[ProviderOut], auth=None)
def find_provider(request, q: str = ""):
    """'Customer login' on the public site: find your internet provider by name (min 2 letters)."""
    term = q.strip()
    if len(term) < 2:
        return []
    check_rate_limit("portal-find", client_ip(request), limit=60, window_seconds=60)
    from .listing import listable

    found = list(ISP.objects.filter(status=ISP.Status.ACTIVE, name__icontains=term)
                 .order_by("name").values("id", "name", "slug")[:30])
    ok = listable(f["id"] for f in found)
    return [{"name": f["name"], "slug": f["slug"]} for f in found if f["id"] in ok][:8]


def near_version() -> int:
    """Bumped whenever a router's map pin or reach changes, so cached answers never go stale."""
    return cache.get_or_set("portal:near:ver", 1, None)


def forget_near() -> None:
    try:
        cache.incr("portal:near:ver")
    except ValueError:
        cache.set("portal:near:ver", 2, None)


NEAR_KM = 30  # search radius; an ISP is listed only if the visitor is within one of its sites' reach


@router.get("/near", auth=None)
def near(request, lat: float, lng: float):
    """'Internet near you': ISPs with a router site whose reach covers the visitor, nearest first, with their cheapest
    hotspot package. The browser rounds the location to ~1 km; nothing about the visitor is stored.
    Cached per ~1 km cell for a minute."""
    import math

    from django.db.models import Count, Min, Q

    from apps.routers.models import Router

    check_rate_limit("portal-near", client_ip(request), limit=60, window_seconds=60)
    lat, lng = round(lat, 2), round(lng, 2)
    if not (-5.5 <= lat <= 5.5 and 33.5 <= lng <= 42.5):
        return HttpResponse(b"[]", content_type="application/json")
    key = f"portal:near:{near_version()}:{lat}:{lng}"
    body = cache.get(key)
    if body is None:
        dlat, dlng = NEAR_KM / 111.0, NEAR_KM / (111.0 * max(0.2, math.cos(math.radians(lat))))
        sites = (Router.objects.filter(isp__status=ISP.Status.ACTIVE, enabled=True, latitude__isnull=False,
                                       latitude__range=(lat - dlat, lat + dlat),
                                       longitude__range=(lng - dlng, lng + dlng))
                 .values("isp_id", "isp__name", "isp__slug", "latitude", "longitude", "status", "site",
                         "reach_km")[:400])

        def km(a_lat, a_lng):
            p1, p2 = math.radians(lat), math.radians(float(a_lat))
            dp, dl = p2 - p1, math.radians(float(a_lng) - lng)
            h = math.sin(dp / 2) ** 2 + math.cos(p1) * math.cos(p2) * math.sin(dl / 2) ** 2
            return 6371 * 2 * math.asin(math.sqrt(h))

        isps: dict = {}
        for s in sites:
            d = km(s["latitude"], s["longitude"])
            if d > float(s["reach_km"]):
                continue  # this site doesn't reach the visitor
            e = isps.setdefault(s["isp_id"], {"name": s["isp__name"], "slug": s["isp__slug"], "distance_km": d,
                                              "sites": []})
            e["distance_km"] = min(e["distance_km"], d)
            e["sites"].append({"lat": float(s["latitude"]), "lng": float(s["longitude"]), "area": s["site"],
                               "reach_km": float(s["reach_km"]), "online": s["status"] == Router.Status.ONLINE})
        from .listing import listable

        ok = listable(isps.keys())
        isps = {k: v for k, v in isps.items() if k in ok}
        if isps:
            stats = {r["isp_id"]: r for r in Package.objects.filter(isp_id__in=isps.keys(), is_active=True)
                     .values("isp_id").annotate(cheapest_hotspot=Min("price", filter=Q(kind="hotspot")),
                                               cheapest_home=Min("price", filter=Q(kind="pppoe")), n=Count("id"))}
            for isp_id, e in isps.items():
                st = stats.get(isp_id, {})
                e["cheapest_hotspot"] = str(st["cheapest_hotspot"]) if st.get("cheapest_hotspot") is not None else None
                e["cheapest_home"] = str(st["cheapest_home"]) if st.get("cheapest_home") is not None else None
                e["packages"] = st.get("n", 0)
                e["distance_km"] = round(e["distance_km"], 1)
        body = orjson.dumps(sorted(isps.values(), key=lambda e: e["distance_km"])[:12])
        cache.set(key, body, 60)
    return HttpResponse(body, content_type="application/json", headers={"Cache-Control": "no-store"})


@router.get("/places", auth=None)
def public_places(request, q: str = ""):
    """Place search for the public site ('Kawangware', 'Chiefs Road'): Kenya only, cached a day, rate-limited."""
    from apps.geo.api import places_for

    if len(q.strip()) < 2:
        return []
    check_rate_limit("portal-places", client_ip(request), limit=40, window_seconds=60)
    try:
        return [{"name": p["name"], "detail": p["detail"], "lat": p["latitude"], "lng": p["longitude"]}
                for p in places_for(q)]
    except ApiError:
        return []  # the page still has its built-in list of areas


@router.get("/coverage", auth=None)
def coverage(request):
    """Every listed provider's router sites, for the public map's first view (it fits itself to them).
    One cached answer for everyone; cleared whenever routers or payment settings change (forget_near)."""
    from apps.routers.models import Router

    from .listing import listable

    key = f"portal:coverage:{near_version()}"
    body = cache.get(key)
    if body is None:
        rows = list(Router.objects.filter(isp__status=ISP.Status.ACTIVE, enabled=True, latitude__isnull=False)
                    .values("isp_id", "isp__name", "isp__slug", "latitude", "longitude", "site", "reach_km",
                            "status")[:3000])
        ok = listable({r["isp_id"] for r in rows})
        body = orjson.dumps([{"isp": r["isp__name"], "slug": r["isp__slug"], "lat": float(r["latitude"]),
                              "lng": float(r["longitude"]), "area": r["site"], "reach_km": float(r["reach_km"]),
                              "online": r["status"] == Router.Status.ONLINE} for r in rows if r["isp_id"] in ok])
        cache.set(key, body, 300)
    return HttpResponse(body, content_type="application/json", headers={"Cache-Control": "public, max-age=60"})


@router.get("/{slug}", auth=None)
def portal(request, slug: str):
    """What the portal shows. Served from cache as ready-made JSON bytes."""
    key = cache_key(slug)
    body = cache.get(key)
    if body is None:
        isp = _isp(slug)
        pkgs = Package.objects.filter(isp=isp, kind=Package.Kind.HOTSPOT, is_active=True).select_related("bandwidth")
        body = orjson.dumps({
            # wifi_name: what customers look for in their Wi-Fi list (the business Wi-Fi name, else the name)
            "isp": {"name": isp.name, "slug": isp.slug, "wifi_name": wifi_name_or_default(isp.wifi_name or isp.name),
                    "support": isp.phone},
            "payments": _payments_ready(isp),
            "ways": payments.payment_ways(isp),  # {"prompt": bool, "direct": {kind, number} | None}
            "vouchers": bool((isp.addons or {}).get("vouchers")),
            "packages": [{"id": str(p.id), "name": p.name, "description": p.description, "price": str(p.price),
                          "validity_value": p.validity_value, "validity_unit": p.validity_unit,
                          "download_kbps": p.bandwidth.download_kbps, "devices": p.shared_users,
                          "data_limit_mb": p.data_limit_mb} for p in pkgs.order_by("price")[:50]],
        })
        cache.set(key, body, PORTAL_TTL)
    return HttpResponse(body, content_type="application/json", headers={"Cache-Control": "no-store"})


def _mac(v):
    m = normalize_mac(v)
    if not m:
        raise ValueError("We couldn't read this device's address. Reconnect to the Wi-Fi and try again.")
    return m


class BuyIn(Schema):
    mac: str = Field(max_length=20)
    phone: str = Field(max_length=20)
    package_id: UUID

    _m = field_validator("mac")(classmethod(lambda cls, v: _mac(v)))

    @field_validator("phone")
    @classmethod
    def _phone(cls, v):
        p = normalize_phone(v)
        if not p:
            raise ValueError("Enter your Safaricom number, e.g. 0712 345 678.")
        return p


def _device(isp, mac: str, phone: str = "") -> Subscriber:
    """The hotspot customer for this device, created the first time it buys."""
    sub = Subscriber.objects.filter(isp=isp, kind=Subscriber.Kind.HOTSPOT, mac_address=mac).first()
    if sub is not None:
        if phone and sub.phone != phone:
            Subscriber.objects.filter(pk=sub.pk).update(phone=phone)
        return sub
    try:
        with transaction.atomic():
            return Subscriber.objects.create(isp=isp, kind=Subscriber.Kind.HOTSPOT, mac_address=mac, phone=phone)
    except IntegrityError:  # two taps at once
        return Subscriber.objects.get(isp=isp, kind=Subscriber.Kind.HOTSPOT, mac_address=mac)


class Started(Schema):
    id: UUID
    token: str
    amount: str
    charged: str
    test_mode: bool


@router.post("/{slug}/buy", response={202: Started}, auth=None)
def buy(request, slug: str, data: BuyIn):
    ip = client_ip(request)
    check_rate_limit("portal-buy-ip", ip, limit=10, window_seconds=600)
    check_rate_limit("portal-buy-phone", data.phone, limit=5, window_seconds=600)
    isp = _isp(slug)
    package = Package.objects.filter(isp=isp, pk=data.package_id, kind=Package.Kind.HOTSPOT, is_active=True).first()
    if package is None:
        raise ApiError("That package isn't available any more. Pick another.", code="package_unavailable")
    if not payments.payment_ways(isp)["prompt"]:
        raise ApiError("This hotspot isn't sending M-Pesa prompts. Pay at the till or paybill shown, or use a voucher.",
                       code="payments_off")
    sub = _device(isp, data.mac, data.phone)
    tx = payments.request_payment(isp=isp, purpose="subscriber", phone=data.phone, amount=package.price,
                                  reference=package.name[:12], meta={"subscriber_id": str(sub.pk),
                                                                    "package_id": str(package.pk), "portal": True})
    return 202, {"id": tx.pk, "token": tx.public_token, "amount": str(tx.amount), "charged": str(tx.charge),
                 "test_mode": tx.test_mode}


class DirectOut(Schema):
    id: UUID
    token: str
    kind: str          # paybill | till
    number: str        # the paybill or till number to pay
    account: str = ""  # paybill: the account number to type
    amount: str        # what to send


@router.post("/{slug}/pay-direct", response={202: DirectOut}, auth=None)
def pay_direct(request, slug: str, data: BuyIn):
    """The customer will pay the till/paybill themselves (Lipa na M-Pesa). We show where and how much, then the
    page waits; Safaricom's confirmation completes it (payments.match_direct) and the device goes online."""
    check_rate_limit("portal-buy-ip", client_ip(request), limit=20, window_seconds=600)
    isp = _isp(slug)
    package = Package.objects.filter(isp=isp, pk=data.package_id, kind=Package.Kind.HOTSPOT, is_active=True).first()
    if package is None:
        raise ApiError("That package isn't available any more. Pick another.", code="package_unavailable")
    sub = _device(isp, data.mac, data.phone)
    tx = payments.start_direct(isp=isp, purpose="subscriber", phone=data.phone, amount=package.price,
                               reference=package.name[:12], meta={"subscriber_id": str(sub.pk),
                                                                 "package_id": str(package.pk), "portal": True})
    m = tx.meta or {}
    return 202, {"id": tx.pk, "token": tx.public_token, "kind": m.get("kind", ""), "number": m.get("number", ""),
                 "account": m.get("account_code", ""), "amount": str(tx.charge)}


class StatusOut(Schema):
    status: str
    failure_reason: str = ""
    online: bool = False
    expires_at: str | None = None
    package: str = ""
    username: str = ""  # their login code: the portal signs the device in with it, and shows it to keep


def _online(sub: Subscriber) -> dict:
    return {"status": "paid", "online": True, "expires_at": sub.expires_at.isoformat(),
            "package": sub.package.name if sub.package else "", "username": sub.username}


# Reasons a customer can act on. Anything else is the ISP's setup and stays off the customer's screen.
CUSTOMER_REASONS = {"1", "1032", "1037", "2001", "1019", "1001", "1025", "k2_failed", "timeout", "no_payment"}
GENERIC_FAILURE = "Payments aren't working on this hotspot right now. Please try again later or ask for a voucher."


@router.get("/{slug}/payments/{tx_id}", response=StatusOut, auth=None)
def payment_status(request, slug: str, tx_id: UUID, token: str = ""):
    tx = MpesaTransaction.objects.filter(pk=tx_id, isp__slug=slug).first()
    if tx is None or not hmac.compare_digest(tx.public_token, token or ""):
        raise NotFound("Payment not found.")
    reason = ""
    if tx.status == MpesaTransaction.Status.FAILED:
        reason = tx.failure_reason if tx.result_code in CUSTOMER_REASONS else GENERIC_FAILURE
    out = {"status": tx.status, "failure_reason": reason}
    if tx.status == MpesaTransaction.Status.PAID and tx.fulfilled_at:
        sub = Subscriber.objects.filter(pk=(tx.meta or {}).get("subscriber_id")).select_related("package").first()
        if sub and sub.online_allowed:
            out.update(_online(sub))
    return out


class VoucherIn(Schema):
    mac: str = Field(max_length=20)
    code: str = Field(min_length=4, max_length=20)

    _m = field_validator("mac")(classmethod(lambda cls, v: _mac(v)))


@router.post("/{slug}/voucher", response=StatusOut, auth=None)
def use_voucher(request, slug: str, data: VoucherIn):
    # Guessing codes is the attack: few tries per network address and per device.
    check_rate_limit("portal-voucher-ip", client_ip(request), limit=10, window_seconds=900)
    check_rate_limit("portal-voucher-mac", data.mac, limit=6, window_seconds=900)
    isp = _isp(slug)
    sub = _device(isp, data.mac)
    period = services.redeem(isp=isp, code=data.code, subscriber=sub)
    return {"status": "paid", "online": True, "expires_at": period.expires_at.isoformat(),
            "package": period.package_name, "username": sub.username}


# ---- coming back: this device, a login code, or an M-Pesa receipt -------------------------------------------

class DeviceOut(Schema):
    known: bool = False       # this device has bought here before
    online: bool = False      # ...and its package is still running: the portal signs it straight back in
    package: str = ""
    expires_at: str | None = None
    ended_at: str | None = None
    username: str = ""


@router.get("/{slug}/device", response=DeviceOut, auth=None)
def device(request, slug: str, mac: str = ""):
    """The router sent a device here that has bought before (its session ended, the router restarted): welcome it
    back. The login code comes back only while its package runs, which is all the router needs to let it on."""
    m = normalize_mac(mac)
    if not m:
        return {}
    check_rate_limit("portal-device-ip", client_ip(request), limit=30, window_seconds=60)
    sub = (Subscriber.objects.filter(isp__slug=slug, kind=Subscriber.Kind.HOTSPOT, mac_address=m)
           .select_related("package").first())
    if sub is None:
        return {}
    if not sub.online_allowed:
        return {"known": True, "package": sub.package.name if sub.package else "",
                "ended_at": sub.expires_at.isoformat() if sub.expires_at else None}
    return {"known": True, **_online(sub)}


def _cannot(message: str, code: str, field: str):
    raise ApiError(message, code=code, details={"field": field})


def _usable(sub: Subscriber, field: str) -> dict:
    if sub.is_disabled:
        _cannot("This login has been switched off. Call support for help.", "login_disabled", field)
    if not sub.online_allowed:
        from django.utils import timezone

        when = f" ended {timezone.localtime(sub.expires_at):%-d %b, %H:%M}" if sub.expires_at else " hasn't started"
        _cannot(f"Your package{when}. Choose a package under Plans to get back online.", "login_expired", field)
    return _online(sub)


class LoginIn(Schema):
    username: str = Field(min_length=3, max_length=64)
    mac: str = Field(default="", max_length=20)  # this device, as the router sent it


def link_device(sub: Subscriber, mac: str) -> None:
    """A customer staff added without their device's MAC: the first device they sign in on becomes theirs, so the
    Wi-Fi knows it next time (welcome back, buying from it). The device moves over from an older account only when
    that account's package isn't running (e.g. the phone once bought an hour on its own); never from a live one."""
    m = normalize_mac(mac)
    if sub.mac_address or not m:
        return
    holder = (Subscriber.objects.filter(isp_id=sub.isp_id, kind=Subscriber.Kind.HOTSPOT, mac_address=m)
              .exclude(pk=sub.pk).first())
    if holder is not None and holder.online_allowed:
        return
    try:
        with transaction.atomic():
            if holder is not None:
                Subscriber.objects.filter(pk=holder.pk, mac_address=m).update(mac_address="")
                audit.record("subscriber.device_moved", isp=sub.isp, target=holder,
                             payload={"mac": m, "to": str(sub.pk)})
            if Subscriber.objects.filter(pk=sub.pk, mac_address="").update(mac_address=m):
                sub.mac_address = m
                audit.record("subscriber.device_linked", isp=sub.isp, target=sub, payload={"mac": m})
    except IntegrityError:  # the same device signing in to two names at once
        pass


@router.post("/{slug}/login", response=StatusOut, auth=None)
def login(request, slug: str, data: LoginIn):
    """Sign in with a username (a name staff gave, or the code from buying; the password is the same) on another
    phone, after the phone changed its address, or the first time after staff added them."""
    check_rate_limit("portal-login-ip", client_ip(request), limit=15, window_seconds=900)
    isp = _isp(slug)
    name = data.username.strip().replace(" ", "")
    sub = (Subscriber.objects.filter(isp=isp, kind=Subscriber.Kind.HOTSPOT, username__iexact=name)
           .select_related("package", "isp").first())
    if sub is None:
        _cannot("We don't know that username. Check it with your provider, or against your SMS or receipt.",
                "login_unknown", "username")
    if not sub.is_disabled:
        link_device(sub, data.mac)
    return _usable(sub, "username")


class ReconnectIn(Schema):
    receipt: str = Field(min_length=8, max_length=20)


@router.post("/{slug}/reconnect", response=StatusOut, auth=None)
def reconnect(request, slug: str, data: ReconnectIn):
    """Already paid but not online (closed the page, new phone, forgot the code): the M-Pesa receipt from their
    payment message finds what they bought."""
    check_rate_limit("portal-reconnect-ip", client_ip(request), limit=10, window_seconds=900)
    isp = _isp(slug)
    receipt = data.receipt.strip().upper().replace(" ", "")
    tx = MpesaTransaction.objects.filter(isp=isp, receipt=receipt, status=MpesaTransaction.Status.PAID).first()
    if tx is None:
        _cannot(f"We can't find M-Pesa receipt {receipt} for {isp.name}. Check it in your M-Pesa message. "
                "Just paid? Give it a minute.", "receipt_unknown", "receipt")
    meta = tx.meta or {}
    if meta.get("needs_customer"):
        _cannot("We received this payment but couldn't tell which package it was for. Call support and we'll "
                "switch you on.", "receipt_unmatched", "receipt")
    sub = (Subscriber.objects.filter(isp=isp, pk=meta.get("subscriber_id")).select_related("package").first()
           if meta.get("subscriber_id") else None)
    if sub is None:
        if tx.fulfilled_at is None and not tx.fulfil_error:
            _cannot("Payment found. We're switching it on: try again in a moment.", "receipt_pending", "receipt")
        _cannot("This payment isn't for a Wi-Fi package. Call support for help.", "receipt_other", "receipt")
    if sub.kind != Subscriber.Kind.HOTSPOT:
        _cannot("This receipt is for a home internet account, not the Wi-Fi.", "receipt_other", "receipt")
    return _usable(sub, "receipt")

"""A customer's own account (/account/<isp-slug>): their package and time left, usage right now, buying or renewing,
past packages, vouchers, and asking the ISP for help.

Signing in: username + password (home/PPPoE), or the hotspot login code alone (it is also the password), or a code
sent by SMS to the phone on their account when the ISP has SMS. A sign-in covers every service of that customer
(the services grouped under one account, or everything on the phone for SMS sign-in).

The session is a signed token (no table): it names the ISP and each service with a fingerprint of its login, so
a new password or a new login code ends the sessions that used the old one. 30 days.
"""

import hashlib
import hmac
import secrets
from dataclasses import dataclass
from datetime import timedelta
from uuid import UUID

from django.core import signing
from django.core.cache import cache
from django.db.models import Q
from django.utils import timezone
from ninja import Field, Schema
from ninja import Router as NinjaRouter
from ninja.security import HttpBearer

from apps.core.errors import ApiError, NotFound
from apps.core.ratelimit import check_rate_limit, client_ip
from apps.packages.models import Package
from apps.payments import services as payments
from apps.payments.models import MpesaTransaction, normalize_phone
from apps.tenancy.models import ISP

from . import services
from .models import Subscriber, Subscription, Voucher

router = NinjaRouter(tags=["customer account"])
SALT = "customer-session"
MAX_AGE = 30 * 86400
OTP_TTL = 600
MAX_SERVICES = 10


def _fp(sub: Subscriber) -> str:
    return hashlib.sha256(f"{sub.pk}|{sub.username}|{sub.password_enc}".encode()).hexdigest()[:12]


def _token(isp: ISP, subs: list[Subscriber]) -> dict:
    tok = signing.dumps({"i": str(isp.pk), "s": {str(s.pk): _fp(s) for s in subs[:MAX_SERVICES]}}, salt=SALT,
                        compress=True)
    return {"token": tok, "expires_in": MAX_AGE}


@dataclass
class Session:
    isp: ISP
    subs: dict  # id -> Subscriber, in a stable order

    def get(self, sub_id) -> Subscriber:
        sub = self.subs.get(str(sub_id))
        if sub is None:
            raise NotFound("That service isn't on your account.")
        return sub


class CustomerAuth(HttpBearer):
    def authenticate(self, request, token):
        try:
            data = signing.loads(token, salt=SALT, max_age=MAX_AGE)
        except signing.BadSignature:
            return None
        isp = ISP.objects.filter(pk=data.get("i"), status=ISP.Status.ACTIVE).only("id", "name", "slug", "phone",
                                                                                  "addons").first()
        if isp is None:
            return None
        want = data.get("s") or {}
        rows = (Subscriber.objects.filter(isp=isp, pk__in=list(want)).select_related("package__bandwidth", "router")
                .order_by("kind", "created_at"))
        subs = {str(s.pk): s for s in rows if hmac.compare_digest(_fp(s), want.get(str(s.pk), ""))}
        if not subs:
            return None  # every login changed since (new password / new code): sign in again
        request.customer = Session(isp=isp, subs=subs)
        return request.customer


auth = CustomerAuth()


def _isp(slug: str) -> ISP:
    isp = ISP.objects.filter(slug=slug, status=ISP.Status.ACTIVE).only("id", "name", "slug", "phone", "addons").first()
    if isp is None:
        raise NotFound("This provider isn't on Syltech.")
    return isp


def _whole_customer(sub: Subscriber) -> list[Subscriber]:
    """The service they signed in with, then the customer's other services (grouped under one account)."""
    if not sub.account_id:
        return [sub]
    others = list(Subscriber.objects.filter(account_id=sub.account_id).exclude(pk=sub.pk)
                  .order_by("created_at")[:MAX_SERVICES - 1])
    return [sub, *others]


# ---- signing in -----------------------------------------------------------------------------------------------

@router.get("/{slug}", auth=None)
def provider(request, slug: str):
    """The sign-in page: whose account this is, and which ways to sign in it offers."""
    from apps.sms import services as sms

    isp = _isp(slug)
    return {"isp": {"name": isp.name, "slug": isp.slug, "support": isp.phone},
            "sms_sign_in": bool((isp.addons or {}).get("sms")) and sms.can_send(isp)}


class SignInIn(Schema):
    username: str = Field(min_length=3, max_length=64)
    password: str = Field(default="", max_length=128)


WRONG = "That doesn't match an account. Check your username (or Wi-Fi login code) and password."


@router.post("/{slug}/sign-in", auth=None)
def sign_in(request, slug: str, data: SignInIn):
    check_rate_limit("cust-signin-ip", client_ip(request), limit=20, window_seconds=900)
    isp = _isp(slug)
    name = data.username.strip().replace(" ", "")
    check_rate_limit("cust-signin-user", f"{isp.pk}:{name.lower()}", limit=8, window_seconds=900)
    sub = Subscriber.objects.filter(isp=isp, username__iexact=name).order_by("-kind").first()  # pppoe first
    if sub is None:
        raise ApiError(WRONG, code="sign_in_failed", details={"field": "username"})
    if sub.kind == Subscriber.Kind.PPPOE:
        if not data.password:
            raise ApiError("Enter your password too (home internet accounts have one).", code="password_required",
                           details={"field": "password"})
        if not hmac.compare_digest(sub.password.encode(), data.password.encode()):
            raise ApiError(WRONG, code="sign_in_failed", details={"field": "password"})
    return _token(isp, _whole_customer(sub))


class PhoneIn(Schema):
    phone: str = Field(max_length=20)


def _otp_key(isp_id, phone) -> str:
    return f"cust-otp:{isp_id}:{phone}"


def _phone(v: str) -> str:
    p = normalize_phone(v)
    if not p:
        raise ApiError("Enter the phone number on your account, e.g. 0712 345 678.", code="validation_error",
                       details={"field": "phone"})
    return p


@router.post("/{slug}/sms-code", auth=None)
def send_code(request, slug: str, data: PhoneIn):
    """Text a 6-digit code to the phone on their account. The answer is the same whether or not the number is a
    customer's, so the page can't be used to find out who buys from whom."""
    from apps.sms import services as sms

    check_rate_limit("cust-otp-ip", client_ip(request), limit=6, window_seconds=900)
    isp = _isp(slug)
    phone = _phone(data.phone)
    check_rate_limit("cust-otp-phone", f"{isp.pk}:{phone}", limit=3, window_seconds=900)
    if not ((isp.addons or {}).get("sms") and sms.can_send(isp)):
        raise ApiError(f"{isp.name} doesn't send sign-in codes by SMS. Use your username or Wi-Fi login code.",
                       code="sms_off")
    if Subscriber.objects.filter(isp=isp, phone=phone).exists():
        code = f"{secrets.randbelow(10 ** 6):06d}"
        cache.set(_otp_key(isp.pk, phone), {"h": hashlib.sha256(code.encode()).hexdigest(), "tries": 0}, OTP_TTL)
        sms.queue(isp.pk, to=phone, purpose="action", action="sign_in_code",
                  body=f"{code} is your {isp.name} sign-in code. It works for 10 minutes. Don't share it.")
    return {"sent": True, "expires_in": OTP_TTL}


class CodeIn(Schema):
    phone: str = Field(max_length=20)
    code: str = Field(min_length=6, max_length=6)


@router.post("/{slug}/sms-code/verify", auth=None)
def verify_code(request, slug: str, data: CodeIn):
    check_rate_limit("cust-otp-verify-ip", client_ip(request), limit=20, window_seconds=900)
    isp = _isp(slug)
    phone = _phone(data.phone)
    key = _otp_key(isp.pk, phone)
    st = cache.get(key)
    if not st:
        raise ApiError("That code has expired. Ask for a new one.", code="code_expired", details={"field": "code"})
    if not hmac.compare_digest(st["h"], hashlib.sha256(data.code.strip().encode()).hexdigest()):
        st["tries"] += 1
        if st["tries"] >= 5:
            cache.delete(key)
            raise ApiError("Too many wrong tries. Ask for a new code.", code="code_expired", details={"field": "code"})
        cache.set(key, st, OTP_TTL)
        raise ApiError("That code isn't right. Check the SMS and try again.", code="code_wrong",
                       details={"field": "code"})
    cache.delete(key)
    subs = list(Subscriber.objects.filter(isp=isp, phone=phone).order_by("kind", "created_at")[:MAX_SERVICES])
    if not subs:
        raise ApiError("No account uses this phone number.", code="sign_in_failed", details={"field": "phone"})
    return _token(isp, subs)


# ---- the account ----------------------------------------------------------------------------------------------

def _pkg(p: Package | None) -> dict | None:
    if p is None:
        return None
    bw = p.bandwidth
    return {"id": str(p.pk), "name": p.name, "description": p.description, "price": str(p.price),
            "validity_value": p.validity_value, "validity_unit": p.validity_unit,
            "download_kbps": bw.download_kbps if bw else None, "upload_kbps": bw.upload_kbps if bw else None,
            "devices": p.shared_users, "data_limit_mb": p.data_limit_mb}


def _service(sub: Subscriber, now) -> dict:
    return {"id": str(sub.pk), "kind": sub.kind, "username": sub.username, "mac": sub.mac_address,
            "name": sub.full_name, "phone": sub.phone, "location": sub.location, "package": _pkg(sub.package),
            "expires_at": sub.expires_at, "state": sub.state(now), "credit": str(sub.credit),
            "last_seen_at": sub.last_seen_at}


@router.get("/me/account", auth=auth)
def me(request):
    s: Session = request.customer
    now = timezone.now()
    # When the current run began: the earliest period still running (renewals stack after it)
    from django.db.models import Min

    starts = {str(r["subscriber_id"]): r["start"] for r in
              Subscription.objects.filter(subscriber_id__in=list(s.subs), expires_at__gt=now)
              .values("subscriber_id").annotate(start=Min("starts_at"))}
    names = [x.full_name for x in s.subs.values() if x.full_name]
    return {"isp": {"name": s.isp.name, "slug": s.isp.slug, "support": s.isp.phone},
            "name": names[0] if names else "",
            "services": [{**_service(x, now), "started_at": starts.get(k)} for k, x in s.subs.items()]}


@router.get("/me/services/{sub_id}", auth=auth)
def service(request, sub_id: UUID):
    """Everything the dashboard shows for one service: usage right now, what they can buy, and their history."""
    from apps.devices.api import _live_rows

    s: Session = request.customer
    sub = s.get(sub_id)
    rows, _, _ = _live_rows(s.isp.pk, router_id=sub.router_id) if sub.router_id else _live_rows(s.isp.pk)
    sessions = [{"device": r.get("device") or r.get("maker") or "Device", "maker": r.get("maker", ""),
                 "mac": r.get("mac", ""), "uptime": r.get("uptime", 0), "down_bps": r.get("down_bps", 0),
                 "plan_kbps": r.get("plan_kbps"), "signal": r.get("signal"), "down_bytes": r.get("down_bytes", 0),
                 "up_bytes": r.get("up_bytes", 0)}
                for r in rows if r.get("sub") == str(sub.pk)][:10]
    history = [{"package": p.package_name, "price": str(p.price), "starts_at": p.starts_at, "expires_at": p.expires_at,
                "source": p.source, "receipt": p.payment.receipt if p.payment_id and p.payment else ""}
               for p in sub.subscriptions.select_related("payment").order_by("-starts_at")[:30]]
    pkgs = (Package.objects.filter(isp=s.isp, kind=sub.kind, is_active=True).select_related("bandwidth")
            .order_by("price")[:30])
    ways = payments.payment_ways(s.isp)
    cfg = payments.active_config(s.isp)
    paybill = None
    if getattr(cfg, "c2b_registered_at", None) and sub.username:
        paybill = {"number": cfg.menu_number, "kind": cfg.kind, "account": sub.username}
    return {"service": _service(sub, timezone.now()), "online": bool(sessions), "sessions": sessions,
            "history": history, "packages": [_pkg(p) for p in pkgs], "ways": ways, "paybill": paybill}


class BuyIn(Schema):
    package_id: UUID
    phone: str = Field(max_length=20)
    method: str = Field(default="prompt", pattern="^(prompt|direct)$")


@router.post("/me/services/{sub_id}/buy", auth=auth)
def buy(request, sub_id: UUID, data: BuyIn):
    """Buy or renew from the account: an M-Pesa prompt, or the till/paybill from the M-Pesa menu. The page then
    follows the payment through the portal's status endpoint with the returned token."""
    s: Session = request.customer
    sub = s.get(sub_id)
    check_rate_limit("cust-buy", str(sub.pk), limit=8, window_seconds=600)
    package = Package.objects.filter(isp=s.isp, pk=data.package_id, kind=sub.kind, is_active=True).first()
    if package is None:
        raise ApiError("That package isn't available any more. Pick another.", code="package_unavailable")
    phone = _phone(data.phone)
    meta = {"subscriber_id": str(sub.pk), "package_id": str(package.pk), "account": True}
    ref = (sub.username or package.name)[:12]
    if data.method == "direct":
        tx = payments.start_direct(isp=s.isp, purpose="subscriber", phone=phone, amount=package.price, reference=ref,
                                   meta=meta)
        m = tx.meta or {}
        return {"id": str(tx.pk), "token": tx.public_token, "kind": m.get("kind", ""), "number": m.get("number", ""),
                "account": m.get("account_code", ""), "amount": str(tx.charge), "direct": True}
    if not payments.payment_ways(s.isp)["prompt"]:
        raise ApiError(f"{s.isp.name} isn't sending M-Pesa prompts. Pay from the M-Pesa menu instead.",
                       code="payments_off")
    tx = payments.request_payment(isp=s.isp, purpose="subscriber", phone=phone, amount=package.price, reference=ref,
                                  meta=meta)
    return {"id": str(tx.pk), "token": tx.public_token, "amount": str(tx.amount), "charged": str(tx.charge),
            "test_mode": tx.test_mode, "direct": False}


# ---- vouchers ---------------------------------------------------------------------------------------------------

def _voucher(v: Voucher, subs: dict) -> dict:
    used_on = subs.get(str(v.used_by_id)) if v.used_by_id else None
    return {"code": v.code, "package": v.package.name, "kind": v.package.kind,
            "validity_value": v.package.validity_value, "validity_unit": v.package.validity_unit,
            "valid_until": v.batch.valid_until, "used_at": v.used_at,
            "used_on": (used_on.username or used_on.mac_address) if used_on else ""}


@router.get("/me/vouchers", auth=auth)
def vouchers(request):
    """Codes given to them (issued for the phone on their account) still to use, and codes they've used."""
    s: Session = request.customer
    now = timezone.now()
    phones = {x.phone for x in s.subs.values() if x.phone}
    unused = (Voucher.objects.filter(isp=s.isp, status=Voucher.Status.UNUSED, batch__for_phone__in=phones)
              .filter(Q(batch__valid_until__isnull=True) | Q(batch__valid_until__gt=now))
              .select_related("package", "batch").order_by("-id")[:30]) if phones else []
    used = (Voucher.objects.filter(isp=s.isp, used_by_id__in=list(s.subs)).select_related("package", "batch")
            .order_by("-used_at")[:30])
    return {"available": [_voucher(v, s.subs) for v in unused], "used": [_voucher(v, s.subs) for v in used]}


class VoucherIn(Schema):
    code: str = Field(min_length=4, max_length=20)


@router.post("/me/services/{sub_id}/voucher", auth=auth)
def use_voucher(request, sub_id: UUID, data: VoucherIn):
    s: Session = request.customer
    sub = s.get(sub_id)
    check_rate_limit("cust-voucher", str(sub.pk), limit=8, window_seconds=900)
    period = services.redeem(isp=s.isp, code=data.code, subscriber=sub)
    return {"package": period.package_name, "expires_at": period.expires_at}


# ---- support -----------------------------------------------------------------------------------------------------

class TicketIn(Schema):
    service_id: UUID
    category: str = Field(pattern="^(no_internet|slow|payment|device|install|other)$")
    description: str = Field(min_length=5, max_length=2000)
    contact: str = Field(default="", max_length=20)


def _ticket(t) -> dict:
    return {"id": t.id, "title": t.title, "category": t.category, "status": t.status, "description": t.description,
            "created_at": t.created_at, "updated_at": t.updated_at, "resolved_at": t.resolved_at,
            "service_id": str(t.subscriber_id) if t.subscriber_id else None}


@router.get("/me/tickets", auth=auth)
def tickets(request):
    from apps.support.models import Ticket

    s: Session = request.customer
    return [_ticket(t) for t in Ticket.objects.filter(isp=s.isp, subscriber_id__in=list(s.subs)).order_by("-id")[:30]]


@router.post("/me/tickets", auth=auth)
def report(request, data: TicketIn):
    """'Contact support': lands in the ISP's Tickets → Customers with the service attached, and rings the bell."""
    from apps.notifications.services import notify
    from apps.support.models import Ticket

    s: Session = request.customer
    sub = s.get(data.service_id)
    check_rate_limit("cust-ticket", str(sub.pk), limit=5, window_seconds=3600)
    since = timezone.now() - timedelta(hours=1)
    if Ticket.objects.filter(subscriber=sub, status="open", created_at__gte=since, category=data.category).exists():
        raise ApiError("You already reported this in the last hour. We're on it.", code="duplicate")
    label = Ticket.Category(data.category).label
    who = sub.full_name or sub.username or sub.phone
    contact = normalize_phone(data.contact) or ""
    t = Ticket.objects.create(isp=s.isp, subscriber=sub, router_id=sub.router_id, category=data.category,
                              title=f"{label}: {who}"[:140], description=data.description.strip(),
                              contact=contact or sub.phone)
    notify(s.isp.pk, kind="customer_ticket", link=f"/tickets/customers?t={t.pk}", severity="info",
           title=f"{who} reported: {label}", body=data.description.strip()[:200])
    return _ticket(t)


@router.get("/me/payments/{tx_id}", auth=auth)
def payment(request, tx_id: UUID):
    """A payment started from the account, followed until it's paid (or failed)."""
    s: Session = request.customer
    tx = MpesaTransaction.objects.filter(pk=tx_id, isp=s.isp).first()
    if tx is None or (tx.meta or {}).get("subscriber_id") not in s.subs:
        raise NotFound("Payment not found.")
    from .portal_api import CUSTOMER_REASONS, GENERIC_FAILURE

    reason = ""
    if tx.status == MpesaTransaction.Status.FAILED:
        reason = tx.failure_reason if tx.result_code in CUSTOMER_REASONS else GENERIC_FAILURE
    return {"status": tx.status, "failure_reason": reason, "done": bool(tx.fulfilled_at), "receipt": tx.receipt or ""}

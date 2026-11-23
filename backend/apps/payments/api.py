"""Payment settings for Syltech (platform) and for each ISP: choose a gateway (M-Pesa direct or
Kopo Kopo), set it up, test it. Plus the gateways' callbacks.

Secrets are write-only: they go in, they never come out. Responses only say whether each one is set,
when, and by whom. The same routes are mounted for ISPs (/isp/payments) and Syltech (/platform/payments).
"""

from datetime import datetime
from decimal import Decimal
from typing import Literal
from uuid import UUID

from django.utils import timezone
from ninja import Field, Query, Schema
from ninja import Router as NinjaRouter
from pydantic import field_validator, model_validator

from apps.accounts.auth import get_tenant, jwt_auth, platform_auth
from apps.core.errors import ApiError, NotFound
from apps.core.ratelimit import check_rate_limit
from apps.security import mode

from . import daraja, services
from .models import Gateway, KopoKopoConfig, MpesaConfig, MpesaTransaction, new_callback_token, normalize_phone

isp_router = NinjaRouter(tags=["payments"], auth=jwt_auth)
platform_router = NinjaRouter(tags=["platform payments"], auth=platform_auth)
public_router = NinjaRouter(tags=["payments callbacks"])

EDIT_ROLES = ("owner", "admin")
DIGITS = r"^\d{4,10}$"
SECRET = Field(default=None, min_length=8, max_length=300)
LABELS = {"consumer_key": "consumer key", "consumer_secret": "consumer secret", "passkey": "passkey",
          "client_id": "client ID", "client_secret": "client secret", "api_key": "API key"}


def _blank_is_keep(v):
    if isinstance(v, str):
        v = v.strip()
        return v or None
    return v


class MpesaIn(Schema):
    environment: MpesaConfig.Environment = MpesaConfig.Environment.SANDBOX
    kind: MpesaConfig.Kind = MpesaConfig.Kind.PAYBILL
    shortcode: str = Field(default="", pattern=r"^(\d{4,10})?$")  # till: the store number; empty = the till number
    use_prompts: bool = True   # M-Pesa prompts (STK): needs the passkey
    use_direct: bool = False   # customers pay the till/paybill themselves (C2B): keys only
    till_number: str = Field(default="", pattern=r"^(\d{4,10})?$")
    c2b_shortcode: str = Field(default="", pattern=r"^(\d{4,10})?$")  # menu payments, if a different number
    account_label: str = Field(default="", max_length=12, pattern=r"^[A-Za-z0-9 _-]*$")
    consumer_key: str | None = SECRET  # write-only; omit/null/blank keeps the stored value
    consumer_secret: str | None = SECRET
    passkey: str | None = SECRET

    _keep = field_validator("consumer_key", "consumer_secret", "passkey", mode="before")(
        classmethod(lambda cls, v: _blank_is_keep(v)))

    @model_validator(mode="after")
    def _till(self):
        if self.kind == MpesaConfig.Kind.TILL and not self.till_number:
            raise ValueError("Enter the till number customers pay to.")
        if self.kind == MpesaConfig.Kind.TILL and not self.shortcode:
            self.shortcode = self.till_number  # one till: its store number is usually the till itself
        if not self.shortcode:
            raise ValueError("Enter your paybill number.")
        if not (self.use_prompts or self.use_direct):
            raise ValueError("Choose at least one way for customers to pay.")
        return self


class KopoKopoIn(Schema):
    environment: KopoKopoConfig.Environment = KopoKopoConfig.Environment.SANDBOX
    till_number: str = Field(pattern=r"^[Kk]?\d{4,12}$")
    client_id: str | None = SECRET
    client_secret: str | None = SECRET
    api_key: str | None = SECRET

    _keep = field_validator("client_id", "client_secret", "api_key", mode="before")(
        classmethod(lambda cls, v: _blank_is_keep(v)))

    @field_validator("till_number")
    @classmethod
    def _upper(cls, v: str) -> str:
        return v.upper()


class ConfigOut(Schema):
    configured: bool
    ready: bool = False
    environment: str = "sandbox"
    fields: dict = {}
    secrets: dict[str, bool] = {}
    secrets_set_at: datetime | None = None
    secrets_set_by: str = ""
    last_test_at: datetime | None = None
    last_test_ok: bool | None = None
    last_test_message: str = ""
    callback_ready: bool = False
    c2b_registered_at: datetime | None = None  # paybill payments from the M-Pesa menu reach Syltech
    direct_ready: bool = False  # hotspot customers can pay the till/paybill themselves
    c2b_error: str = ""


PUBLIC_FIELDS = {Gateway.MPESA: ("kind", "shortcode", "till_number", "c2b_shortcode", "account_label", "use_prompts",
                                 "use_direct"),
                 Gateway.KOPOKOPO: ("till_number",)}


def _callback_ready() -> bool:
    from django.conf import settings

    return settings.PUBLIC_BASE_URL.startswith("https://") and not settings.PUBLIC_BASE_URL.endswith(".invalid")


def _out(cfg, gateway: str) -> dict:
    model = services.MODELS[gateway]
    if cfg is None:
        return {"configured": False, "callback_ready": _callback_ready(),
                "secrets": dict.fromkeys(model.SECRETS, False)}
    by = cfg.secrets_set_by
    return {
        "configured": True, "ready": cfg.ready, "environment": cfg.environment,
        "direct_ready": bool(getattr(cfg, "direct_ready", False)),
        "fields": {f: getattr(cfg, f) for f in PUBLIC_FIELDS[gateway]},
        "secrets": {n: cfg.has_secret(n) for n in model.SECRETS},
        "secrets_set_at": cfg.secrets_set_at, "secrets_set_by": (by.full_name or by.email) if by else "",
        "last_test_at": cfg.last_test_at, "last_test_ok": cfg.last_test_ok,
        "last_test_message": cfg.last_test_message, "callback_ready": _callback_ready(),
        "c2b_registered_at": getattr(cfg, "c2b_registered_at", None), "c2b_error": getattr(cfg, "c2b_error", ""),
    }


def _save(isp, gateway: str, data, request) -> dict:
    model = services.MODELS[gateway]
    current = services.get_config(isp, gateway)
    secrets = {n: getattr(data, n) for n in model.SECRETS if getattr(data, n)}
    env_changed = current is not None and current.environment != data.environment
    needed = model.SECRETS
    if gateway == Gateway.MPESA and not data.use_prompts:  # till/paybill only: no prompts, so no passkey
        needed = tuple(n for n in model.SECRETS if n != "passkey")
    missing = [n for n in needed if n not in secrets and (
        current is None or env_changed or not current.has_secret(n))]
    if missing:
        prefix = "Switching between sandbox and live needs that environment's keys. " if env_changed else ""
        msg = prefix + "Enter the " + ", ".join(LABELS[m] for m in missing) + "."
        raise ApiError(msg, code="validation_error", details={"fields": {m: "Required." for m in missing}})
    fields = data.dict(exclude=set(model.SECRETS))
    return _out(services.save_config(isp=isp, data=fields, secrets=secrets, request=request, gateway=gateway),
                gateway)


class OverviewOut(Schema):
    gateway: str
    modes: dict[str, dict]  # {"mpesa": {"mode": "dev", "charge": 1}, ...}
    mpesa: ConfigOut
    kopokopo: ConfigOut


class GatewayIn(Schema):
    gateway: Gateway


class TestPaymentIn(Schema):
    phone: str = Field(max_length=20)
    amount: Decimal = Field(default=Decimal("1"), ge=1, le=10)

    @field_validator("phone")
    @classmethod
    def _phone(cls, v):
        p = normalize_phone(v)
        if not p:
            raise ValueError("Enter a Safaricom number, e.g. 0712 345 678.")
        return p


class TxOut(Schema):
    id: UUID
    gateway: str
    purpose: str
    phone: str
    amount: Decimal
    charged_amount: Decimal | None
    test_mode: bool
    status: Literal["queued", "prompted", "paid", "failed"]
    receipt: str | None
    failure_reason: str
    created_at: datetime
    paid_at: datetime | None


class TxRow(TxOut):
    reference: str
    customer: dict | None = None
    package: str = ""
    fulfil_error: str = ""
    paybill: dict | None = None  # {"account", "payer", "needs_customer", "renewed", "credit_after"} for C2B


class TxPage(Schema):
    items: list[TxRow]
    total: int
    page: int
    page_size: int
    summary: dict


class TxQuery(Schema):
    status: Literal["queued", "prompted", "paid", "failed"] | None = None
    purpose: MpesaTransaction.Purpose | None = None
    q: str | None = Field(default=None, max_length=40)
    needs_customer: bool = False
    page: int = Field(default=1, ge=1)
    page_size: int = Field(default=50, ge=1, le=100)


def _tx_page(isp, f: TxQuery) -> dict:
    from django.db.models import Count, Q, Sum
    from django.utils import timezone

    base = MpesaTransaction.objects.filter(isp=isp) if isp else MpesaTransaction.objects.filter(isp__isnull=True)
    base = base.exclude(status=MpesaTransaction.Status.MERGED)  # counted on the customer's own payment
    now = timezone.localtime()
    today = now.replace(hour=0, minute=0, second=0, microsecond=0)
    month = today.replace(day=1)
    paid = Q(status=MpesaTransaction.Status.PAID)
    summary = base.filter(created_at__gte=month).aggregate(
        today_amount=Sum("amount", filter=paid & Q(paid_at__gte=today)),
        today_count=Count("id", filter=paid & Q(paid_at__gte=today)),
        month_amount=Sum("amount", filter=paid), month_count=Count("id", filter=paid),
        failed_today=Count("id", filter=Q(status=MpesaTransaction.Status.FAILED, created_at__gte=today)),
        waiting=Count("id", filter=Q(status__in=["queued", "prompted"])),
        undelivered=Count("id", filter=paid & Q(fulfilled_at__isnull=True) & ~Q(fulfil_error="")))
    summary["needs_customer"] = base.filter(paid, purpose=MpesaTransaction.Purpose.PAYBILL,
                                            meta__needs_customer=True).count()
    qs = base
    if f.status:
        qs = qs.filter(status=f.status)
    if f.purpose:
        qs = qs.filter(purpose=f.purpose)
    if f.needs_customer:
        qs = qs.filter(purpose=MpesaTransaction.Purpose.PAYBILL, meta__needs_customer=True)
    if f.q:
        term = f.q.strip()
        phone = normalize_phone(term)
        qs = qs.filter(Q(receipt__iexact=term) | Q(phone=phone or term) | Q(reference__icontains=term)
                       | Q(meta__payer__icontains=term))
    total = qs.count()
    start = (f.page - 1) * f.page_size
    rows = list(qs.order_by("-created_at")[start:start + f.page_size])
    # Customers and packages for this page in two queries (no per-row lookups)
    from apps.packages.models import Package
    from apps.subscribers.models import Subscriber

    sub_ids = {r.meta.get("subscriber_id") for r in rows if r.meta.get("subscriber_id")}
    pkg_ids = {r.meta.get("package_id") for r in rows if r.meta.get("package_id")}
    subs = {str(s.pk): s for s in Subscriber.objects.filter(pk__in=sub_ids).only(
        "id", "full_name", "username", "mac_address", "kind")} if sub_ids else {}
    pkgs = dict(Package.objects.filter(pk__in=pkg_ids).values_list("id", "name")) if pkg_ids else {}
    items = []
    for r in rows:
        s = subs.get(r.meta.get("subscriber_id") or "")
        items.append({**TxOut.from_orm(r).dict(), "reference": r.reference, "fulfil_error": r.fulfil_error,
                      "customer": {"id": str(s.pk), "name": s.full_name or s.username or s.mac_address,
                                   "kind": s.kind} if s else None,
                      "package": pkgs.get(UUID(r.meta["package_id"]), "") if r.meta.get("package_id") else "",
                      "paybill": {k: r.meta.get(k) for k in ("account", "payer", "needs_customer", "renewed",
                                                              "credit_after")}
                      if r.purpose == MpesaTransaction.Purpose.PAYBILL else None})
    return {"items": items, "total": total, "page": f.page, "page_size": f.page_size,
            "summary": {k: (str(v) if v is not None and "amount" in k else (v or 0)) for k, v in summary.items()}}


def mount(router: NinjaRouter, owner, edit_owner) -> None:
    """Register the settings routes. `owner(request)` -> ISP or None (Syltech); `edit_owner` checks roles."""

    @router.get("", response=OverviewOut)
    def overview(request):
        isp = owner(request)
        return {"gateway": services.profile(isp).gateway, "modes": mode.current(),
                "mpesa": _out(services.get_config(isp, Gateway.MPESA), Gateway.MPESA),
                "kopokopo": _out(services.get_config(isp, Gateway.KOPOKOPO), Gateway.KOPOKOPO)}

    @router.put("/gateway", response=OverviewOut)
    def choose_gateway(request, data: GatewayIn):
        isp = edit_owner(request)
        cfg = services.get_config(isp, data.gateway)
        if cfg is None or not (cfg.ready or getattr(cfg, "keys_set", False)):
            raise ApiError("Set this gateway up before using it for payments.", code="gateway_not_ready")
        services.set_gateway(isp, data.gateway, request=request)
        return overview(request)

    @router.get("/mpesa", response=ConfigOut)
    def mpesa_get(request):
        return _out(services.get_config(owner(request), Gateway.MPESA), Gateway.MPESA)

    @router.put("/mpesa", response=ConfigOut)
    def mpesa_put(request, data: MpesaIn):
        return _save(edit_owner(request), Gateway.MPESA, data, request)

    @router.get("/kopokopo", response=ConfigOut)
    def k2_get(request):
        return _out(services.get_config(owner(request), Gateway.KOPOKOPO), Gateway.KOPOKOPO)

    @router.put("/kopokopo", response=ConfigOut)
    def k2_put(request, data: KopoKopoIn):
        return _save(edit_owner(request), Gateway.KOPOKOPO, data, request)

    def _ready(isp, gateway):
        cfg = services.get_config(isp, gateway)
        keys_ok = cfg is not None and (cfg.ready or getattr(cfg, "keys_set", False))
        if not keys_ok:
            raise ApiError("Finish this gateway's settings first.", code="payments_not_configured")
        return cfg

    @router.post("/{gateway}/test-connection", response=ConfigOut)
    def test_connection(request, gateway: Gateway):
        isp = edit_owner(request)
        check_rate_limit("pay-conn", str(isp.pk if isp else "platform"), limit=10, window_seconds=600)
        return _out(services.test_connection(_ready(isp, gateway), request=request), gateway)

    @router.post("/{gateway}/test-payment", response={202: TxOut})
    def test_payment(request, gateway: Gateway, data: TestPaymentIn):
        isp = edit_owner(request)
        check_rate_limit("pay-test", str(request.auth.pk), limit=5, window_seconds=600)
        cfg = _ready(isp, gateway)
        if not cfg.ready:
            raise ApiError("M-Pesa prompts are off for this account (or the passkey is missing).", code="prompts_off")
        tx = services.request_payment(isp=isp, purpose=MpesaTransaction.Purpose.TEST, phone=data.phone,
                                      amount=data.amount, reference="TEST", user=request.auth, cfg=cfg)
        return 202, tx

    @router.get("/transactions", response=TxPage)
    def transactions(request, f: Query[TxQuery]):
        return _tx_page(owner(request), f)

    @router.get("/transactions/{tx_id}", response=TxOut)
    def transaction(request, tx_id: UUID):
        isp = owner(request)
        tx = (MpesaTransaction.objects.filter(pk=tx_id, isp=isp) if isp else
              MpesaTransaction.objects.filter(pk=tx_id, isp__isnull=True)).first()
        if tx is None:
            raise NotFound("Payment not found.")
        return tx


mount(isp_router, owner=lambda r: get_tenant(r).isp, edit_owner=lambda r: get_tenant(r, roles=EDIT_ROLES).isp)
mount(platform_router, owner=lambda r: None, edit_owner=lambda r: None)


# ---- gateway callbacks --------------------------------------------------------------------------

class Ack(Schema):
    ResultCode: int = 0
    ResultDesc: str = "Accepted"


def _json(request) -> dict:
    import orjson

    try:
        body = orjson.loads(request.body or b"{}")
    except orjson.JSONDecodeError:
        return {}
    return body if isinstance(body, dict) else {}


@public_router.post("/mpesa/callback/{token}", response=Ack, auth=None)
def mpesa_callback(request, token: str):
    """Safaricom posts the result here. The URL carries a per-payment unguessable token, the
    CheckoutRequestID must match, and recording is idempotent. Always acknowledge quickly."""
    if len(token) <= 40:
        services.handle_mpesa_callback(token, _json(request))
    return {"ResultCode": 0, "ResultDesc": "Accepted"}


class Ok(Schema):
    ok: bool


@public_router.post("/kopokopo/callback/{token}", response={200: Ok, 401: Ok}, auth=None)
def kopokopo_callback(request, token: str):
    """Kopo Kopo posts the result here, signed (X-KopoKopo-Signature, HMAC-SHA256 of the body)."""
    if len(token) > 40:
        return 401, {"ok": False}
    ok = services.handle_kopokopo_callback(token, request.body or b"",
                                           request.headers.get("X-KopoKopo-Signature", ""), _json(request))
    return (200, {"ok": True}) if ok else (401, {"ok": False})



# ---- paybill payments (C2B) -----------------------------------------------------------------------

class SafaricomUrlsOut(Schema):
    shortcode: str
    kind: str  # paybill / till
    confirmation_url: str
    validation_url: str
    stk_callback_note: str
    c2b_registered_at: datetime | None
    c2b_error: str


@isp_router.get("/safaricom-urls", response=SafaricomUrlsOut)
def safaricom_urls(request):
    """This ISP's own callback addresses, to paste into the Daraja portal or send to Safaricom (M-Pesa Go-Live /
    paybill URL registration). Generated once and stable; they only work for this ISP's paybill or till."""
    ctx = get_tenant(request)
    cfg = MpesaConfig.objects.filter(isp=ctx.isp).first()
    if cfg is None:
        raise NotFound("Save your M-Pesa (Daraja) details first; your addresses are made for that paybill or till.")
    if not cfg.c2b_token:
        MpesaConfig.objects.filter(pk=cfg.pk, c2b_token__isnull=True).update(c2b_token=new_callback_token())
        cfg.refresh_from_db(fields=["c2b_token"])
    confirm, validate = services.c2b_urls(cfg)
    return {"shortcode": cfg.menu_number or cfg.shortcode, "kind": cfg.kind, "confirmation_url": confirm,
            "validation_url": validate, "c2b_registered_at": cfg.c2b_registered_at, "c2b_error": cfg.c2b_error,
            "stk_callback_note": "Nothing to register: Syltech sends a fresh, private callback address with every "
                                 "payment prompt."}


class C2bTestOut(Schema):
    started_at: datetime
    simulated: bool      # sandbox: Syltech asked Safaricom to send a pretend payment
    instructions: str    # live: what to pay from your phone
    received: dict | None = None  # the test payment, once Safaricom reported it


def mount_c2b(router: NinjaRouter, owner, edit_owner) -> None:
    """Till/paybill (C2B) routes, for an ISP's own number (customers pay the ISP) and Syltech's (ISPs pay their
    Syltech invoices). `owner(request)` -> ISP or None (Syltech)."""
    from apps.subscribers.paybill import TEST_ACCOUNT

    @router.post("/c2b", response=ConfigOut)
    def enable_c2b(request):
        """Settings → Payments: "Turn on till/paybill payments". Registers the number with Safaricom."""
        return _out(services.enable_c2b(edit_owner(request), request=request), Gateway.MPESA)

    @router.post("/c2b/test", response=C2bTestOut)
    def c2b_test(request):
        """'Test till/paybill payments': in the sandbox Safaricom sends a pretend payment; live, pay KES 1 from
        a phone. Either way the confirmation must reach Syltech; poll GET /c2b/test?since=... for it."""
        isp = edit_owner(request)
        check_rate_limit("c2b-test", str(request.auth.pk), limit=6, window_seconds=600)
        cfg = MpesaConfig.objects.filter(isp=isp).first()
        if cfg is None or cfg.c2b_registered_at is None:
            raise ApiError("Turn on till/paybill payments first (it registers your addresses with Safaricom).",
                           code="c2b_not_registered")
        started = timezone.now()
        where = (f"Buy Goods → till {cfg.menu_number}" if cfg.kind == MpesaConfig.Kind.TILL
                 else f"Paybill → business number {cfg.menu_number}, account number {TEST_ACCOUNT}")
        if cfg.environment == MpesaConfig.Environment.SANDBOX:
            # Safaricom's sandbox simulator first; when it (or its URL registration) is down, Syltech sends the
            # pretend payment through the same path itself, so matching and recording are still tested.
            try:
                if cfg.c2b_error:
                    raise daraja.DarajaError("Safaricom's sandbox couldn't register this number.")
                daraja.c2b_simulate(cfg, amount=1, msisdn="254708374149", bill_ref=TEST_ACCOUNT)
                note = ""
            except daraja.DarajaError as exc:
                services.pretend_c2b(cfg, account=TEST_ACCOUNT)
                note = f"Safaricom's sandbox is unavailable ({exc.message}), so Syltech sent the pretend payment."
            return {"started_at": started, "simulated": True, "instructions": note}
        return {"started_at": started, "simulated": False,
                "instructions": f"From your phone: Lipa na M-Pesa → {where} → amount 1. It shows here within seconds."}

    @router.get("/c2b/test", response=C2bTestOut)
    def c2b_test_result(request, since: datetime):
        isp = edit_owner(request)
        tx = (MpesaTransaction.objects.filter(isp=isp, purpose=MpesaTransaction.Purpose.PAYBILL,
                                              created_at__gte=since).order_by("-created_at").first())
        got = None if tx is None else {"amount": str(tx.amount), "receipt": tx.receipt,
                                       "at": tx.created_at.isoformat(), "payer": (tx.meta or {}).get("payer", ""),
                                       "test": bool((tx.meta or {}).get("test"))}
        return {"started_at": since, "simulated": False, "instructions": "", "received": got}


mount_c2b(isp_router, owner=lambda r: get_tenant(r).isp, edit_owner=lambda r: get_tenant(r, roles=EDIT_ROLES).isp)
mount_c2b(platform_router, owner=lambda r: None, edit_owner=lambda r: None)


class AssignIn(Schema):
    subscriber_id: UUID


@isp_router.post("/transactions/{tx_id}/assign", response=TxOut)
def assign_paybill(request, tx_id: UUID, data: AssignIn):
    """A paybill payment whose account number matched nobody: the ISP says whose it is."""
    from apps.subscribers import paybill
    from apps.subscribers.models import Subscriber

    ctx = get_tenant(request)
    tx = MpesaTransaction.objects.filter(pk=tx_id, isp=ctx.isp, purpose=MpesaTransaction.Purpose.PAYBILL,
                                         status=MpesaTransaction.Status.PAID).first()
    sub = Subscriber.objects.filter(pk=data.subscriber_id, isp=ctx.isp).first()
    if tx is None or sub is None:
        raise NotFound("Payment or customer not found.")
    paybill.assign(tx, sub, user=ctx.user, request=request)
    tx.refresh_from_db()
    return tx


c2b_router = NinjaRouter(tags=["paybill callbacks"])


@c2b_router.post("/c2b/{token}/confirm", response=Ack, auth=None)
def c2b_confirm(request, token: str):
    """Safaricom posts every payment made to the paybill here. The address carries the ISP's unguessable
    token; receipts are recorded once. Always acknowledge: a non-zero answer only makes Safaricom retry."""
    if len(token) <= 40:
        services.handle_c2b(token, _json(request))
    return {"ResultCode": 0, "ResultDesc": "Accepted"}


@c2b_router.post("/c2b/{token}/validate", response=Ack, auth=None)
def c2b_validate(request, token: str):
    """Only called if Safaricom enabled validation for the paybill. We never turn a customer away here:
    a payment with an unknown account is kept for the ISP to assign."""
    return {"ResultCode": 0, "ResultDesc": "Accepted"}

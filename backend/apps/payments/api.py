"""M-Pesa settings for Syltech (platform) and for each ISP, test tools, and the Safaricom callback.

Secrets are write-only: they go in, they never come out. Responses only say whether each one is set,
when, and by whom.
"""

from datetime import datetime
from decimal import Decimal
from typing import Literal
from uuid import UUID

from ninja import Field, Schema
from ninja import Router as NinjaRouter
from pydantic import field_validator, model_validator

from apps.accounts.auth import get_tenant, jwt_auth, platform_auth
from apps.core.errors import ApiError, NotFound
from apps.core.ratelimit import check_rate_limit

from . import services
from .models import SECRET_FIELDS, MpesaConfig, MpesaTransaction, normalize_phone

isp_router = NinjaRouter(tags=["payments"], auth=jwt_auth)
platform_router = NinjaRouter(tags=["platform payments"], auth=platform_auth)
public_router = NinjaRouter(tags=["payments callbacks"])

EDIT_ROLES = ("owner", "admin")
DIGITS = r"^\d{4,10}$"
SECRET = Field(default=None, min_length=8, max_length=200)


class MpesaIn(Schema):
    environment: MpesaConfig.Environment = MpesaConfig.Environment.SANDBOX
    kind: MpesaConfig.Kind = MpesaConfig.Kind.PAYBILL
    shortcode: str = Field(pattern=DIGITS)
    till_number: str = Field(default="", pattern=r"^(\d{4,10})?$")
    account_label: str = Field(default="", max_length=12, pattern=r"^[A-Za-z0-9 _-]*$")
    # Write-only. Omit (or null) to keep the stored value.
    consumer_key: str | None = SECRET
    consumer_secret: str | None = SECRET
    passkey: str | None = SECRET

    @field_validator("consumer_key", "consumer_secret", "passkey", mode="before")
    @classmethod
    def _blank_is_keep(cls, v):
        return None if isinstance(v, str) and not v.strip() else (v.strip() if isinstance(v, str) else v)

    @model_validator(mode="after")
    def _till(self):
        if self.kind == MpesaConfig.Kind.TILL and not self.till_number:
            raise ValueError("Enter the till number customers pay to.")
        return self


class SecretState(Schema):
    consumer_key: bool
    consumer_secret: bool
    passkey: bool


class MpesaOut(Schema):
    configured: bool
    ready: bool = False
    environment: str = "sandbox"
    kind: str = "paybill"
    shortcode: str = ""
    till_number: str = ""
    account_label: str = ""
    secrets: SecretState = SecretState(consumer_key=False, consumer_secret=False, passkey=False)
    secrets_set_at: datetime | None = None
    secrets_set_by: str = ""
    last_test_at: datetime | None = None
    last_test_ok: bool | None = None
    last_test_message: str = ""
    callback_ready: bool = False


def _out(cfg: MpesaConfig | None) -> dict:
    from django.conf import settings

    callback_ready = settings.PUBLIC_BASE_URL.startswith("https://") and \
        not settings.PUBLIC_BASE_URL.endswith(".invalid")
    if cfg is None:
        return {"configured": False, "callback_ready": callback_ready}
    by = cfg.secrets_set_by
    return {
        "configured": True, "ready": cfg.ready, "environment": cfg.environment, "kind": cfg.kind,
        "shortcode": cfg.shortcode, "till_number": cfg.till_number, "account_label": cfg.account_label,
        "secrets": {n: cfg.has_secret(n) for n in SECRET_FIELDS},
        "secrets_set_at": cfg.secrets_set_at, "secrets_set_by": (by.full_name or by.email) if by else "",
        "last_test_at": cfg.last_test_at, "last_test_ok": cfg.last_test_ok,
        "last_test_message": cfg.last_test_message, "callback_ready": callback_ready,
    }


def _save(isp, data: MpesaIn, request):
    current = services.get_config(isp)
    secrets = {n: getattr(data, n) for n in SECRET_FIELDS if getattr(data, n)}
    env_changed = current is not None and current.environment != data.environment
    missing = [n for n in SECRET_FIELDS if n not in secrets and (
        current is None or env_changed or not current.has_secret(n))]
    if missing:
        label = {"consumer_key": "consumer key", "consumer_secret": "consumer secret", "passkey": "passkey"}
        prefix = "Switching between sandbox and live needs that environment's keys. " if env_changed else ""
        msg = prefix + "Enter the " + ", ".join(label[m] for m in missing) + "."
        raise ApiError(msg, code="validation_error", details={"fields": {m: "Required." for m in missing}})
    fields = data.dict(include={"environment", "kind", "shortcode", "till_number", "account_label"})
    return _out(services.save_config(isp=isp, data=fields, secrets=secrets, request=request))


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
    purpose: str
    phone: str
    amount: Decimal
    status: Literal["queued", "prompted", "paid", "failed"]
    receipt: str | None
    failure_reason: str
    created_at: datetime
    paid_at: datetime | None


def _ready_config(isp) -> MpesaConfig:
    cfg = services.get_config(isp)
    if cfg is None or not cfg.ready:
        raise ApiError("Finish the M-Pesa settings first.", code="mpesa_not_configured")
    return cfg


def _test_payment(isp, data: TestPaymentIn, request):
    check_rate_limit("mpesa-test", str(request.auth.pk), limit=5, window_seconds=600)
    cfg = _ready_config(isp)
    tx = services.request_payment(cfg=cfg, purpose=MpesaTransaction.Purpose.TEST, phone=data.phone,
                                  amount=data.amount, reference="TEST", isp=isp, user=request.auth)
    return 202, tx


def _get_tx(isp, tx_id: UUID):
    tx = MpesaTransaction.objects.filter(pk=tx_id, isp=isp).first() if isp else \
        MpesaTransaction.objects.filter(pk=tx_id, isp__isnull=True).first()
    if tx is None:
        raise NotFound("Payment not found.")
    return tx


# ---- ISP: their own account ---------------------------------------------------------------------

@isp_router.get("/mpesa", response=MpesaOut)
def isp_get(request):
    return _out(services.get_config(get_tenant(request).isp))


@isp_router.put("/mpesa", response=MpesaOut)
def isp_put(request, data: MpesaIn):
    return _save(get_tenant(request, roles=EDIT_ROLES).isp, data, request)


@isp_router.post("/mpesa/test-connection", response=MpesaOut)
def isp_test_connection(request):
    ctx = get_tenant(request, roles=EDIT_ROLES)
    check_rate_limit("mpesa-conn", str(ctx.isp.pk), limit=10, window_seconds=600)
    return _out(services.test_connection(_ready_config(ctx.isp), request=request))


@isp_router.post("/mpesa/test-payment", response={202: TxOut})
def isp_test_payment(request, data: TestPaymentIn):
    return _test_payment(get_tenant(request, roles=EDIT_ROLES).isp, data, request)


@isp_router.get("/mpesa/payments/{tx_id}", response=TxOut)
def isp_tx(request, tx_id: UUID):
    return _get_tx(get_tenant(request).isp, tx_id)


# ---- Platform: Syltech's own account (ISPs pay Syltech) -------------------------------------------

@platform_router.get("/mpesa", response=MpesaOut)
def platform_get(request):
    return _out(services.get_config(None))


@platform_router.put("/mpesa", response=MpesaOut)
def platform_put(request, data: MpesaIn):
    return _save(None, data, request)


@platform_router.post("/mpesa/test-connection", response=MpesaOut)
def platform_test_connection(request):
    check_rate_limit("mpesa-conn", "platform", limit=10, window_seconds=600)
    return _out(services.test_connection(_ready_config(None), request=request))


@platform_router.post("/mpesa/test-payment", response={202: TxOut})
def platform_test_payment(request, data: TestPaymentIn):
    return _test_payment(None, data, request)


@platform_router.get("/mpesa/payments/{tx_id}", response=TxOut)
def platform_tx(request, tx_id: UUID):
    return _get_tx(None, tx_id)


# ---- Safaricom callback -------------------------------------------------------------------------

class Ack(Schema):
    ResultCode: int = 0
    ResultDesc: str = "Accepted"


@public_router.post("/mpesa/callback/{token}", response=Ack, auth=None)
def mpesa_callback(request, token: str):
    """Safaricom posts the result here. The URL carries a per-payment unguessable token, the
    CheckoutRequestID must match, and recording is idempotent. Always acknowledge quickly."""
    import orjson

    if len(token) > 40:
        return {"ResultCode": 0, "ResultDesc": "Accepted"}
    try:
        body = orjson.loads(request.body or b"{}")
    except orjson.JSONDecodeError:
        body = {}
    if isinstance(body, dict):
        services.handle_callback(token, body)
    return {"ResultCode": 0, "ResultDesc": "Accepted"}

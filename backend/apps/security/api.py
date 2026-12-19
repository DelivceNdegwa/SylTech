from datetime import datetime, time
from typing import Literal
from uuid import UUID

from django.utils import timezone
from ninja import Field, Schema
from ninja import Router as NinjaRouter

from apps.accounts.auth import platform_auth
from apps.audit import services as audit
from apps.core import syld
from apps.core.errors import ApiError, NotFound
from apps.core.ratelimit import check_rate_limit

from . import services, tasks
from .models import DataKey, KeyRotation, SecuritySettings

router = NinjaRouter(tags=["platform security"], auth=platform_auth)


class RotationOut(Schema):
    owner_label: str
    trigger: str
    reencrypted: int
    error: str
    actor: str
    at: datetime


class SecurityOut(Schema):
    rotation_period: str
    rotation_time: str
    last_rotation_at: datetime | None
    next_rotation_at: datetime | None
    owners_protected: int
    retired_keys_waiting: int
    destroyed_keys: int
    grace_hours: int
    recent: list[RotationOut]


class SecurityIn(Schema):
    rotation_period: SecuritySettings.Period
    rotation_time: time


def _out() -> dict:
    s = services.settings_row()
    counts = {st: DataKey.objects.filter(status=st).count() for st in DataKey.Status.values}
    recent = [{"owner_label": r.owner_label, "trigger": r.trigger, "reencrypted": r.reencrypted,
               "error": r.error, "actor": (r.actor.full_name or r.actor.email) if r.actor else "", "at": r.at}
              for r in KeyRotation.objects.select_related("actor")[:20]]
    return {"rotation_period": s.rotation_period, "rotation_time": s.rotation_time.strftime("%H:%M"),
            "last_rotation_at": s.last_rotation_at, "next_rotation_at": s.next_rotation_at,
            "owners_protected": counts["active"], "retired_keys_waiting": counts["retired"],
            "destroyed_keys": counts["destroyed"], "grace_hours": int(services.GRACE.total_seconds() // 3600),
            "recent": recent}


@router.get("", response=SecurityOut)
def get_security(request):
    return _out()


@router.put("", response=SecurityOut)
def put_security(request, data: SecurityIn):
    s = services.settings_row()
    s.rotation_period = data.rotation_period
    s.rotation_time = data.rotation_time.replace(second=0, microsecond=0)
    s.updated_by = request.auth
    s.next_rotation_at = services.compute_next(s, timezone.now())
    s.save()
    audit.record("security.rotation_schedule_changed", request=request,
                 payload={"period": s.rotation_period, "time": s.rotation_time.strftime("%H:%M")})
    return _out()


class CustomerSignInIO(Schema):
    sms: bool


@router.get("/customer-sign-in", response=CustomerSignInIO)
def get_customer_sign_in(request):
    return {"sms": services.customer_sms_sign_in()}


@router.put("/customer-sign-in", response=CustomerSignInIO)
def put_customer_sign_in(request, data: CustomerSignInIO):
    """Platform switch: may customers sign in to their account with a code sent by SMS?"""
    s = services.settings_row()
    if s.customer_sms_sign_in != data.sms:
        s.customer_sms_sign_in = data.sms
        s.updated_by = request.auth
        s.save(update_fields=["customer_sms_sign_in", "updated_by", "updated_at"])
        audit.record("security.customer_sms_sign_in_changed", request=request, payload={"on": data.sms})
    return {"sms": s.customer_sms_sign_in}


class Queued(Schema):
    queued: bool = True


@router.post("/rotate-now", response={202: Queued})
def rotate_now(request):
    check_rate_limit("rotate-all", str(request.auth.pk), limit=3, window_seconds=600)
    syld.start(tasks.rotate_now, None, True, str(request.auth.pk))  # (isp_id, all_owners, actor_id)
    return 202, {"queued": True}


@router.post("/rotate/{isp_id}", response={202: Queued})
def rotate_isp(request, isp_id: UUID):
    from apps.tenancy.models import ISP

    if not ISP.objects.filter(pk=isp_id).exists():
        raise NotFound("ISP not found.")
    check_rate_limit("rotate-isp", str(request.auth.pk), limit=20, window_seconds=600)
    syld.start(tasks.rotate_now, str(isp_id), False, str(request.auth.pk))
    return 202, {"queued": True}


# ---- danger zone: payment mode ------------------------------------------------------------------

class GatewayModeOut(Schema):
    mode: str
    test_charge: int
    changed_at: datetime | None
    changed_by: str


class ModeOut(Schema):
    mpesa: GatewayModeOut
    kopokopo: GatewayModeOut


class ModeIn(Schema):
    gateway: Literal["mpesa", "kopokopo"]
    mode: SecuritySettings.Mode
    confirm: str = ""
    test_charge: int = Field(default=1, ge=1, le=100)


def _mode_out() -> dict:
    s = services.settings_row()
    out = {}
    for g in ("mpesa", "kopokopo"):
        by = getattr(s, f"mode_{g}_changed_by")
        out[g] = {"mode": getattr(s, f"mode_{g}"), "test_charge": getattr(s, f"test_charge_{g}"),
                  "changed_at": getattr(s, f"mode_{g}_changed_at"),
                  "changed_by": (by.full_name or by.email) if by else ""}
    return out


@router.get("/payment-mode", response=ModeOut)
def get_mode(request):
    return _mode_out()


@router.put("/payment-mode", response=ModeOut)
def put_mode(request, data: ModeIn):
    """Switch one gateway between dev (token charges) and prod (real charges). Switching requires
    typing the target mode's word ("dev" or "prod")."""
    from apps.security import mode as payment_mode

    s = services.settings_row()
    old = getattr(s, f"mode_{data.gateway}")
    switching = data.mode != old
    if switching and data.confirm.strip().lower() != data.mode:
        raise ApiError(f'Type "{data.mode}" to confirm.', code="confirmation_required", details={"field": "confirm"})
    setattr(s, f"mode_{data.gateway}", data.mode)
    setattr(s, f"test_charge_{data.gateway}", data.test_charge)
    if switching:
        setattr(s, f"mode_{data.gateway}_changed_at", timezone.now())
        setattr(s, f"mode_{data.gateway}_changed_by", request.auth)
    s.save()
    payment_mode.forget()
    audit.record("security.payment_mode_changed" if switching else "security.test_charge_changed", request=request,
                 payload={"gateway": data.gateway, "from": old, "to": data.mode, "test_charge": data.test_charge})
    return _mode_out()

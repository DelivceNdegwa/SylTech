from datetime import datetime, time
from uuid import UUID

from django.utils import timezone
from ninja import Router as NinjaRouter
from ninja import Schema

from apps.accounts.auth import platform_auth
from apps.audit import services as audit
from apps.core.errors import NotFound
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


class Queued(Schema):
    queued: bool = True


@router.post("/rotate-now", response={202: Queued})
def rotate_now(request):
    check_rate_limit("rotate-all", str(request.auth.pk), limit=3, window_seconds=600)
    tasks.rotate_now.delay(all_owners=True, actor_id=str(request.auth.pk))
    return 202, {"queued": True}


@router.post("/rotate/{isp_id}", response={202: Queued})
def rotate_isp(request, isp_id: UUID):
    from apps.tenancy.models import ISP

    if not ISP.objects.filter(pk=isp_id).exists():
        raise NotFound("ISP not found.")
    check_rate_limit("rotate-isp", str(request.auth.pk), limit=20, window_seconds=600)
    tasks.rotate_now.delay(isp_id=str(isp_id), actor_id=str(request.auth.pk))
    return 202, {"queued": True}

import logging
from datetime import date, datetime, timedelta
from zoneinfo import ZoneInfo

from django.db import models, transaction
from django.db.models.functions import Cast
from django.utils import timezone

from apps.audit import services as audit
from apps.core import crypto

from . import keyring
from .models import DataKey, KeyRotation, SecuritySettings

log = logging.getLogger(__name__)
NAIROBI = ZoneInfo("Africa/Nairobi")
GRACE = timedelta(hours=24)  # retired keys stay readable this long (in-flight work), then destroyed


def customer_sms_sign_in() -> bool:
    """Whether customers may sign in with an SMS code (platform switch, off by default)."""
    return bool(SecuritySettings.objects.filter(pk=1).values_list("customer_sms_sign_in", flat=True).first())


def settings_row() -> SecuritySettings:
    row, created = SecuritySettings.objects.get_or_create(pk=1)
    if created or (row.rotation_period != SecuritySettings.Period.OFF and row.next_rotation_at is None):
        row.next_rotation_at = compute_next(row, timezone.now())
        row.save(update_fields=["next_rotation_at"])
    return row


def _add_months(d: date, n: int) -> date:
    import calendar

    m = d.month - 1 + n
    y, m = d.year + m // 12, m % 12 + 1
    return d.replace(year=y, month=m, day=min(d.day, calendar.monthrange(y, m)[1]))


def compute_next(s: SecuritySettings, now: datetime) -> datetime | None:
    """Next run at the configured local time, one period after the last run (or the first upcoming slot)."""
    if s.rotation_period == SecuritySettings.Period.OFF:
        return None
    local_now = now.astimezone(NAIROBI)
    if s.last_rotation_at:
        last = s.last_rotation_at.astimezone(NAIROBI).date()
        d = {"daily": last + timedelta(days=1), "weekly": last + timedelta(days=7),
             "monthly": _add_months(last, 1)}[s.rotation_period]
        return datetime.combine(d, s.rotation_time, NAIROBI)
    slot = datetime.combine(local_now.date(), s.rotation_time, NAIROBI)
    return slot if slot > local_now else slot + timedelta(days=1)


def _owner_label(isp_id) -> str:
    if isp_id is None:
        return "Syltech"
    from apps.tenancy.models import ISP

    return ISP.objects.filter(pk=isp_id).values_list("name", flat=True).first() or str(isp_id)


def rotate_owner(isp_id, *, trigger: str, actor=None, request=None) -> KeyRotation:
    """New data key for one owner; re-encrypt all its secrets under it, atomically.

    Running payments are unaffected: decrypted credentials already in memory don't depend on the key,
    and a worker that read the row just before this commits can still open it with the old key,
    which stays readable for GRACE before it is destroyed.
    """
    with transaction.atomic():
        old = DataKey.objects.select_for_update().filter(
            status=DataKey.Status.ACTIVE, **keyring._owner_filter("isp_id", isp_id)).first()
        if old is not None:
            old.status, old.retired_at = DataKey.Status.RETIRED, timezone.now()
            old.save(update_fields=["status", "retired_at"])
        new = keyring._new_key(isp_id)
        count = 0
        for model, fields, owner_field in keyring.REGISTRY:
            for obj in model.objects.select_for_update().filter(**keyring._owner_filter(owner_field, isp_id)):
                changes = {}
                for f in fields:
                    token = getattr(obj, f)
                    if isinstance(token, dict):  # several secrets in one JSON field, e.g. SMS credentials
                        if token:
                            changes[f] = {k: keyring.encrypt_with(new, keyring.decrypt(v)) if v else v
                                          for k, v in token.items()}
                    elif token:
                        changes[f] = keyring.encrypt_with(new, keyring.decrypt(token))
                if changes:
                    model.objects.filter(pk=obj.pk).update(**changes)  # leaves updated_at etc. alone
                    count += len(changes)
        row = KeyRotation.objects.create(isp_id=isp_id, owner_label=_owner_label(isp_id), old_key=old,
                                         new_key=new, reencrypted=count, trigger=trigger, actor=actor)
    audit.record("security.key_rotated", request=request, actor=actor, isp=None, target=row,
                 payload={"owner": row.owner_label, "trigger": trigger, "reencrypted": count})
    return row


def owners_with_keys() -> list:
    return list(DataKey.objects.filter(status=DataKey.Status.ACTIVE).values_list("isp_id", flat=True))


def rotate_all(*, trigger: str, actor=None) -> dict:
    done = failed = 0
    for isp_id in owners_with_keys():
        try:
            rotate_owner(isp_id, trigger=trigger, actor=actor)
            done += 1
        except Exception as exc:  # one owner's problem must not stop the others
            failed += 1
            log.exception("key rotation failed for %s", isp_id)
            KeyRotation.objects.create(isp_id=isp_id, owner_label=_owner_label(isp_id), trigger=trigger,
                                       actor=actor, error=str(exc)[:255])
    return {"rotated": done, "failed": failed}


def _rows_on_key(model, field: str, marker: str):
    """Rows of `model` with a secret in `field` still encrypted under the key `marker` names. A JSON field (several
    secrets, e.g. SMS credentials) is searched as text: a plain `__startswith` on it would look up a JSON key."""
    if isinstance(model._meta.get_field(field), models.JSONField):
        return model.objects.annotate(_txt=Cast(field, models.TextField())).filter(_txt__contains=marker)
    return model.objects.filter(**{f"{field}__startswith": marker})


def _move_to_active(key: DataKey) -> int:
    """Re-encrypt anything still on a retired key (e.g. a setting saved while its owner's rotation ran) under the
    owner's active key. Row-locked and atomic, so a failure leaves everything as it was."""
    marker = f"{keyring.PREFIX}:{key.pk}:"
    moved = 0
    with transaction.atomic():
        active = keyring.active_key(key.isp_id)
        for model, fields, _ in keyring.REGISTRY:
            for f in fields:
                for obj in _rows_on_key(model, f, marker).select_for_update(of=("self",)):
                    val = getattr(obj, f)
                    if isinstance(val, dict):
                        val = {k: keyring.encrypt_with(active, keyring.decrypt(v)) if v and v.startswith(marker)
                               else v for k, v in val.items()}
                    else:
                        val = keyring.encrypt_with(active, keyring.decrypt(val))
                    model.objects.filter(pk=obj.pk).update(**{f: val})
                    moved += 1
    return moved


def destroy_retired(now=None) -> int:
    """Crypto-shred retired keys after the grace period. Anything still encrypted under one is first moved onto the
    owner's current key, so destroying a key can never make a secret unreadable."""
    now = now or timezone.now()
    destroyed = 0
    for key in DataKey.objects.filter(status=DataKey.Status.RETIRED, retired_at__lt=now - GRACE):
        try:
            moved = _move_to_active(key)
        except Exception:  # leave this key alone (still readable) and try again next run
            log.exception("couldn't move secrets off retired key %s; not destroying it", key.pk)
            continue
        if moved:
            log.warning("moved %s secret(s) off retired key %s before destroying it", moved, key.pk)
        DataKey.objects.filter(pk=key.pk, status=DataKey.Status.RETIRED).update(
            status=DataKey.Status.DESTROYED, wrapped="", destroyed_at=now)
        destroyed += 1
    keyring.forget_cached_keys()
    return destroyed


def run_if_due(now=None) -> dict | None:
    """Called every few minutes: claims the slot (so it runs once), rotates everyone, destroys old keys."""
    now = now or timezone.now()
    with transaction.atomic():
        s = SecuritySettings.objects.select_for_update().filter(pk=1).first() or settings_row()
        if s.next_rotation_at is None or now < s.next_rotation_at:
            due = False
        else:
            due = True
            s.last_rotation_at = now
            s.next_rotation_at = compute_next(s, now)
            s.save(update_fields=["last_rotation_at", "next_rotation_at"])
    result = rotate_all(trigger=KeyRotation.Trigger.SCHEDULED) if due else None
    destroy_retired(now)
    return result


def rewrap_all_keys() -> int:
    """After adding a new master key in front of FIELD_ENCRYPTION_KEY: rewrap every data key with it."""
    crypto.reset_cache()
    n = 0
    for key in DataKey.objects.exclude(status=DataKey.Status.DESTROYED).only("id", "wrapped"):
        DataKey.objects.filter(pk=key.pk).update(wrapped=crypto.rewrap(key.wrapped))
        n += 1
    return n

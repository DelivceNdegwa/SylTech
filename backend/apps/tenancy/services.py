from datetime import timedelta

from django.db import IntegrityError, transaction
from django.utils import timezone
from django.utils.crypto import get_random_string
from django.utils.text import slugify

from apps.accounts.models import User
from apps.audit import services as audit
from apps.core.errors import ApiError, Conflict

from .models import ADDONS, ISP, Membership, Tier


def default_signup_tier() -> Tier:
    tier = Tier.objects.filter(is_default_signup=True, is_active=True).first()
    if tier is None:
        raise ApiError("Sign-up is not available right now.", code="no_signup_tier", status=503)
    return tier


def _unique_slug(name: str) -> str:
    base = slugify(name)[:50] or "isp"
    if not ISP.objects.filter(slug=base).exists():
        return base
    return f"{base}-{get_random_string(5, 'abcdefghijkmnpqrstuvwxyz23456789')}"


def register_isp(*, isp_name: str, owner_name: str, email: str, phone: str, password: str | None,
                 addons: list[str] | None = None, request=None, tier=None, by_platform: bool = False,
                 paid: bool = False, trial_minutes: int | None = None) -> tuple[User, ISP]:
    """Create owner user + ISP on the default tier + owner membership, atomically. `password=None` (Syltech staff
    adding an ISP): the owner gets an invitation link and chooses their own password."""
    email = email.strip().lower()
    if User.objects.filter(email=email).exists():
        raise Conflict("An account with this email already exists. Try signing in.",
                       code="email_taken")
    from apps.content.models import Directory

    tier = tier or default_signup_tier()
    now = timezone.now()
    # Free trial: the platform default (Platform → Site content → Sign-up) unless staff set one; none when paid.
    minutes = Directory.get().trial_minutes if trial_minutes is None else trial_minutes
    trial_ends = None if paid or not minutes else now + timedelta(minutes=minutes)
    try:
        with transaction.atomic():
            user = User.objects.create_user(email=email, password=password,
                                            full_name=owner_name.strip(), phone=phone)
            if password is None:
                user.set_unusable_password()
                user.save(update_fields=["password"])
            isp = ISP.objects.create(
                name=isp_name.strip(), slug=_unique_slug(isp_name), owner=user, email=email,
                phone=phone, tier=tier, tier_started_at=now,
                addons={a: a in (addons or ()) for a in ADDONS},
                tier_expires_at=now + timedelta(days=tier.trial_days) if tier.trial_days else None,
                trial_ends_at=trial_ends, paid_at=now if paid else None,
            )
            Membership.objects.create(user=user, isp=isp, role=Membership.Role.OWNER)
            audit.record("isp.registered", request=request, actor=None if by_platform else user, isp=isp, target=isp,
                         payload={"tier": tier.code, "addons": sorted(addons or []), "by_platform": by_platform,
                                  "paid": paid, "trial_ends": trial_ends.isoformat() if trial_ends else None})
    except IntegrityError as exc:  # concurrent sign-up with the same email/slug
        raise Conflict("An account with this email already exists. Try signing in.",
                       code="email_taken") from exc
    return user, isp


def change_tier(*, isp: ISP, tier: Tier, expires_at=None, request=None) -> ISP:
    with transaction.atomic():
        isp = ISP.objects.select_for_update().get(pk=isp.pk)
        old = isp.tier_id
        now = timezone.now()
        isp.tier = tier
        isp.tier_started_at = now
        if expires_at is None and tier.trial_days:
            expires_at = now + timedelta(days=tier.trial_days)
        isp.tier_expires_at = expires_at
        if isp.status == ISP.Status.EXPIRED:
            isp.status = ISP.Status.ACTIVE
        isp.save(update_fields=["tier", "tier_started_at", "tier_expires_at", "status",
                                "updated_at"])
        audit.record("isp.tier_changed", request=request, isp=isp, target=isp,
                     payload={"from": old, "to": tier.pk})
    return isp


# ---- free trial ---------------------------------------------------------------------------------------------

def mark_paid(isp: ISP, *, actor=None, request=None, reason: str = "") -> ISP:
    """The ISP has paid Syltech: the trial no longer applies and a trial lock is lifted."""
    with transaction.atomic():
        isp = ISP.objects.select_for_update().get(pk=isp.pk)
        if isp.paid_at is not None:
            return isp
        was_locked = isp.trial_over
        isp.paid_at = timezone.now()
        fields = ["paid_at", "updated_at"]
        if was_locked and isp.status == ISP.Status.EXPIRED:
            isp.status = ISP.Status.ACTIVE
            fields.append("status")
        isp.save(update_fields=fields)
        audit.record("isp.marked_paid", request=request, actor=actor, isp=isp, target=isp,
                     payload={"reason": reason, "unlocked": was_locked})
    if was_locked:
        _forget_public(isp)
    return isp


def set_trial(isp: ISP, ends_at, *, request=None) -> ISP:
    """Staff extend (or shorten) an unpaid ISP's trial. A later end lifts the lock at once."""
    with transaction.atomic():
        isp = ISP.objects.select_for_update().get(pk=isp.pk)
        old = isp.trial_ends_at
        isp.trial_ends_at = ends_at
        fields = ["trial_ends_at", "updated_at"]
        if not isp.trial_over and isp.status == ISP.Status.EXPIRED and isp.paid_at is None:
            isp.status = ISP.Status.ACTIVE
            fields.append("status")
        isp.save(update_fields=fields)
        audit.record("isp.trial_changed", request=request, isp=isp, target=isp,
                     payload={"from": old.isoformat() if old else None, "to": ends_at.isoformat() if ends_at else None})
    _forget_public(isp)
    return isp


def lock_ended_trials() -> int:
    """Every minute (beat): unpaid ISPs whose trial ended stop selling and see the "trial ended" screen."""
    from apps.notifications.services import notify

    due = list(ISP.objects.filter(status=ISP.Status.ACTIVE, paid_at__isnull=True, trial_ends_at__lte=timezone.now())
               .only("id", "slug", "name"))
    for isp in due:
        if ISP.objects.filter(pk=isp.pk, status=ISP.Status.ACTIVE, paid_at__isnull=True).update(
                status=ISP.Status.EXPIRED, updated_at=timezone.now()):
            audit.record("isp.trial_ended", isp=isp, target=isp, payload={})
            notify(isp.pk, kind="trial_ended", link="/settings/billing", title="Your free trial has ended",
                   body="Pay Syltech to keep using your dashboard and selling on your hotspot.")
            _forget_public(isp)
    return len(due)


def warn_trials_ending() -> int:
    """A day before an unpaid trial ends (or half-way, for short test trials): one heads-up per trial end."""
    from django.core.cache import cache

    from apps.notifications.services import notify

    now = timezone.now()
    sent = 0
    for isp in ISP.objects.filter(status=ISP.Status.ACTIVE, paid_at__isnull=True, trial_ends_at__gt=now,
                                  trial_ends_at__lte=now + timedelta(days=1)).only("id", "created_at", "trial_ends_at"):
        left = isp.trial_ends_at - now
        if left > (isp.trial_ends_at - isp.created_at) / 2 and left > timedelta(hours=1):
            continue  # a short trial: wait until half of it is gone
        if not cache.add(f"trial-warn:{isp.pk}:{int(isp.trial_ends_at.timestamp())}", 1, 3 * 24 * 3600):
            continue
        notify(isp.pk, kind="trial_ending", link="/settings/billing", title="Your free trial ends soon",
               body=f"It ends {timezone.localtime(isp.trial_ends_at):%a %d %b, %H:%M}. Pay Syltech before then to "
                    "keep your dashboard and hotspot sales running.")
        sent += 1
    return sent


def _forget_public(isp: ISP) -> None:
    """The hotspot page and the public map list only active ISPs: drop their cached copies."""
    from apps.subscribers import portal_api
    from apps.subscribers.listing import forget_directory

    portal_api.forget(isp.slug)
    portal_api.forget_near()
    forget_directory()

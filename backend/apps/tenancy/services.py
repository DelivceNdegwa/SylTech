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
                 addons: list[str] | None = None, request=None, tier=None, by_platform: bool = False
                 ) -> tuple[User, ISP]:
    """Create owner user + ISP on the default tier + owner membership, atomically. `password=None` (Syltech staff
    adding an ISP): the owner gets an invitation link and chooses their own password."""
    email = email.strip().lower()
    if User.objects.filter(email=email).exists():
        raise Conflict("An account with this email already exists. Try signing in.",
                       code="email_taken")
    tier = tier or default_signup_tier()
    now = timezone.now()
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
            )
            Membership.objects.create(user=user, isp=isp, role=Membership.Role.OWNER)
            audit.record("isp.registered", request=request, actor=None if by_platform else user, isp=isp, target=isp,
                         payload={"tier": tier.code, "addons": sorted(addons or []), "by_platform": by_platform})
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

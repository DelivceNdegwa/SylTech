"""Settings → Team: an ISP's staff and their roles (the paid "team" add-on; owners and admins only).

Each staff member besides the owner is billed per month while the add-on is on (billing._staff).
New people get a set-password link; someone who already has a Syltech sign-in just gets access.
"""

from datetime import datetime
from typing import Literal
from uuid import UUID

from django.db import transaction
from ninja import Router, Schema
from pydantic import EmailStr, Field

from apps.accounts import invites, tokens
from apps.accounts.auth import get_tenant, jwt_auth
from apps.accounts.models import User
from apps.audit import services as audit
from apps.core.errors import ApiError, Conflict, NotFound, PermissionDenied

from .models import Membership

router = Router(tags=["team"], auth=jwt_auth)
RoleT = Literal["admin", "support", "finance", "technician"]
MANAGERS = ("owner", "admin")


class MemberOut(Schema):
    user_id: UUID
    email: str
    full_name: str
    role: str
    role_label: str
    is_active: bool
    joined: bool
    last_login: datetime | None
    you: bool


class TeamOut(Schema):
    enabled: bool
    rate: str
    currency: str
    billed: int  # active staff besides the owner
    members: list[MemberOut]


class InviteIn(Schema):
    email: EmailStr
    full_name: str = Field(min_length=2, max_length=150)
    role: RoleT


class MemberPatch(Schema):
    role: RoleT | None = None
    is_active: bool | None = None


class InvitedOut(Schema):
    member: MemberOut
    token: str | None  # None: they already have a sign-in and can use it straight away


def _ctx(request):
    return get_tenant(request, roles=MANAGERS)


def _out(m: Membership, me) -> dict:
    u = m.user
    return {"user_id": u.pk, "email": u.email, "full_name": u.full_name, "role": m.role,
            "role_label": m.get_role_display(), "is_active": m.is_active and u.is_active,
            "joined": u.has_usable_password(), "last_login": u.last_login, "you": u.pk == me.pk}


def _require_addon(isp) -> None:
    if not (isp.addons or {}).get("team"):
        raise ApiError("Switch on Team in Settings → General first.", code="addon_off")


@router.get("", response=TeamOut)
def team(request):
    from apps.billing.models import AddonPricing

    ctx = _ctx(request)
    rows = list(Membership.objects.filter(isp=ctx.isp).select_related("user")
                .order_by("-is_active", "created_at")[:300])
    rows.sort(key=lambda m: (m.role != "owner", not m.is_active))
    price = AddonPricing.get()
    return {"enabled": bool((ctx.isp.addons or {}).get("team")), "rate": str(price.staff_monthly_fee),
            "currency": price.currency, "billed": sum(1 for m in rows if m.is_active and m.role != "owner"),
            "members": [_out(m, ctx.user) for m in rows]}


@router.post("", response={201: InvitedOut})
def invite(request, data: InviteIn):
    ctx = _ctx(request)
    _require_addon(ctx.isp)
    if data.role == "admin" and ctx.role != "owner":
        raise PermissionDenied("Only the owner can add another admin.")
    email = data.email.lower()
    with transaction.atomic():
        user = User.objects.select_for_update().filter(email__iexact=email).first()
        if user is not None and user.is_platform_admin:
            raise Conflict("That email belongs to a Syltech platform account. Use another email.",
                           code="platform_account")
        if user is not None and Membership.objects.filter(user=user, is_active=True).exclude(isp=ctx.isp).exists():
            # One sign-in, one business for now: the dashboard has no workspace switcher yet.
            raise Conflict("That email already uses Syltech for another business. Ask them for a different email.",
                           code="other_workspace")
        if user is None:
            user = User(email=email, full_name=" ".join(data.full_name.split()))
            user.set_unusable_password()
            user.save()
        m = Membership.objects.filter(user=user, isp=ctx.isp).first()
        if m is not None and m.is_active:
            raise Conflict("They're already on your team.", code="already_member")
        if m is not None and m.role == "owner":
            raise Conflict("That's the owner's account.", code="owner")
        if m is None:
            m = Membership.objects.create(user=user, isp=ctx.isp, role=data.role)
        else:  # someone who left and is coming back
            m.role, m.is_active = data.role, True
            m.save(update_fields=["role", "is_active", "updated_at"])
    audit.record("isp.staff_invited", request=request, isp=ctx.isp, target=user, payload={"role": data.role})
    token = None if user.has_usable_password() else invites.make(user, tokens.ISP)
    if token:
        invites.send_invite_email(user, tokens.ISP, token, workspace=ctx.isp.name, role=m.get_role_display(),
                                  by=ctx.user.full_name or ctx.isp.name)
    m.user = user
    return 201, {"member": _out(m, ctx.user), "token": token}


def _member(ctx, user_id) -> Membership:
    m = Membership.objects.select_related("user").filter(isp=ctx.isp, user_id=user_id).first()
    if m is None:
        raise NotFound("Not on your team.")
    if m.role == "owner":
        raise PermissionDenied("The owner's access can't be changed here.")
    if m.role == "admin" and ctx.role != "owner":
        raise PermissionDenied("Only the owner can change an admin.")
    return m


@router.patch("/{user_id}", response=MemberOut)
def update(request, user_id: UUID, data: MemberPatch):
    ctx = _ctx(request)
    m = _member(ctx, user_id)
    if m.user_id == ctx.user.pk:
        raise ApiError("Ask the owner to change your own access.", code="self")
    if data.role == "admin" and ctx.role != "owner":
        raise PermissionDenied("Only the owner can make someone an admin.")
    if data.is_active and not m.is_active:
        _require_addon(ctx.isp)
    changes = {}
    if data.role is not None and data.role != m.role:
        changes["role"] = [m.role, data.role]
        m.role = data.role
    if data.is_active is not None and data.is_active != m.is_active:
        changes["active"] = data.is_active
        m.is_active = data.is_active
    if changes:
        m.save(update_fields=["role", "is_active", "updated_at"])
        audit.record("isp.staff_changed", request=request, isp=ctx.isp, target=m.user, payload=changes)
    return _out(m, ctx.user)


@router.post("/{user_id}/link", response=InvitedOut)
def new_link(request, user_id: UUID):
    """A fresh invitation link for someone who hasn't set a password yet (older links stop working)."""
    ctx = _ctx(request)
    m = _member(ctx, user_id)
    if not m.is_active:
        raise ApiError("Give them access again first.", code="inactive")
    if m.user.has_usable_password():
        raise ApiError("They've already set a password and can sign in.", code="already_joined")
    invites.renew(m.user)
    token = invites.make(m.user, tokens.ISP)
    invites.send_invite_email(m.user, tokens.ISP, token, workspace=ctx.isp.name, role=m.get_role_display(),
                              by=ctx.user.full_name or ctx.isp.name)
    return {"member": _out(m, ctx.user), "token": token}

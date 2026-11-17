"""Platform → Staff: Syltech's own team and their roles. Super admins only (see roles.PLATFORM_SECTIONS)."""

from datetime import datetime
from typing import Literal
from uuid import UUID

from django.db import transaction
from django.db.models import F
from ninja import Router, Schema
from pydantic import EmailStr, Field

from apps.audit import services as audit
from apps.core.errors import ApiError, Conflict, NotFound

from . import invites, roles, tokens
from .auth import platform_auth
from .models import User

router = Router(tags=["platform staff"], auth=platform_auth)
RoleT = Literal["super_admin", "network_admin", "tech", "support", "finance"]


class StaffOut(Schema):
    id: UUID
    email: str
    full_name: str
    role: str
    role_label: str
    is_active: bool
    joined: bool  # has set a password
    last_login: datetime | None
    date_joined: datetime


class InviteIn(Schema):
    email: EmailStr
    full_name: str = Field(min_length=2, max_length=150)
    role: RoleT


class StaffPatch(Schema):
    role: RoleT | None = None
    is_active: bool | None = None


class InvitedOut(Schema):
    staff: StaffOut
    token: str  # the dashboard turns it into a link; it is shown once, to the inviter


def _team():
    """Platform staff as the console shows them. Superusers (Syltech's internal engineering accounts) are the top
    level, above super admin: they never appear here, so nobody in the console can see, change or remove them."""
    return User.objects.filter(is_platform_admin=True, is_superuser=False)


def _out(u: User) -> dict:
    return {"id": u.pk, "email": u.email, "full_name": u.full_name, "role": u.platform_role,
            "role_label": roles.PLATFORM_ROLES.get(u.platform_role, ""), "is_active": u.is_active,
            "joined": u.has_usable_password(), "last_login": u.last_login, "date_joined": u.date_joined}


@router.get("", response=list[StaffOut])
def staff(request):
    return [_out(u) for u in _team().order_by("-is_active", "full_name")[:500]]


@router.post("", response={201: InvitedOut})
def invite(request, data: InviteIn):
    email = data.email.lower()
    existing = User.objects.filter(email__iexact=email).first()
    if existing is not None:
        if existing.is_platform_admin:
            raise Conflict("They're already on the Syltech team.", code="already_staff")
        raise Conflict("This email already has an ISP account. Platform accounts are separate: use another email.",
                       code="isp_account")
    user = User(email=email, full_name=" ".join(data.full_name.split()), is_platform_admin=True,
                platform_role=data.role)
    user.set_unusable_password()
    user.save()
    audit.record("platform.staff_invited", request=request, target=user, payload={"role": data.role})
    token = invites.make(user, tokens.PLATFORM)
    invites.send_invite_email(user, tokens.PLATFORM, token, workspace="the Syltech console",
                              role=roles.PLATFORM_ROLES[data.role], by=request.auth.full_name or "A Syltech admin")
    return 201, {"staff": _out(user), "token": token}


def _get(staff_id) -> User:
    u = _team().filter(pk=staff_id).first()
    if u is None:
        raise NotFound("No such staff member.")
    return u


@router.patch("/{staff_id}", response=StaffOut)
def update(request, staff_id: UUID, data: StaffPatch):
    with transaction.atomic():
        u = _team().select_for_update().filter(pk=staff_id).first()
        if u is None:
            raise NotFound("No such staff member.")
        losing_super = u.platform_role == roles.SUPER and (
            (data.role is not None and data.role != roles.SUPER) or data.is_active is False)
        if losing_super:
            others = (_team().select_for_update().filter(is_active=True, platform_role=roles.SUPER)
                      .exclude(pk=u.pk))
            if not others.exists():
                raise ApiError("Keep at least one active super admin.", code="last_super_admin")
        if u.pk == request.auth.pk and data.is_active is False:
            raise ApiError("You can't remove your own access.", code="self")
        if u.pk == request.auth.pk and data.role is not None and data.role != u.platform_role:
            raise ApiError("You can't change your own role. Ask another super admin.", code="self")
        changes = {}
        if data.role is not None and data.role != u.platform_role:
            changes["role"] = [u.platform_role, data.role]
            u.platform_role = data.role
        if data.is_active is not None and data.is_active != u.is_active:
            changes["active"] = data.is_active
            u.is_active = data.is_active
        if changes:
            u.save(update_fields=["platform_role", "is_active"])
            # New permissions apply at once: sign them out everywhere so the next request gets the new menu.
            User.objects.filter(pk=u.pk).update(token_version=F("token_version") + 1)
            audit.record("platform.staff_changed", request=request, target=u, payload=changes)
    return _out(u)


@router.post("/{staff_id}/link", response=InvitedOut)
def new_link(request, staff_id: UUID):
    """A fresh set-password link (invitation expired, or they forgot their password). Older links stop working."""
    u = _get(staff_id)
    if not u.is_active:
        raise ApiError("Give them access again first.", code="inactive")
    invites.renew(u)
    audit.record("platform.staff_link", request=request, target=u)
    token = invites.make(u, tokens.PLATFORM)
    invites.send_invite_email(u, tokens.PLATFORM, token, workspace="the Syltech console",
                              role=roles.PLATFORM_ROLES.get(u.platform_role, ""),
                              by=request.auth.full_name or "A Syltech admin")
    return {"staff": _out(u), "token": token}

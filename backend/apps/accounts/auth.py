"""Request authentication and tenant (ISP) context.

Browser clients authenticate with the httpOnly `syl_access` cookie; because a cookie is sent
automatically, unsafe methods also require the CSRF header (Django's double-submit cookie).
API clients can instead send `Authorization: Bearer <access token>` (no CSRF needed).

Which ISP a request acts on comes from the `X-ISP-ID` header; if absent and the user belongs to
exactly one ISP, that one is used.

Syltech staff can set up an ISP for them ("assist"): their own platform session plus an `X-Assist-ISP` header
reaches that ISP's dashboard routes with an admin's rights (never the owner's: team and ownership stay with the
ISP). Only some platform roles may, and every change is audited as theirs, marked "via Syltech".
"""

import re
from dataclasses import dataclass
from uuid import UUID, uuid4

from django.db import connection
from django.middleware.csrf import CsrfViewMiddleware

from apps.core.errors import NotAuthenticated, PermissionDenied
from apps.core.prepared import PreparedQuery

from . import roles as access_rules
from . import tokens
from .models import User

SAFE_METHODS = {"GET", "HEAD", "OPTIONS"}


def _requested_isp(request) -> str | None:
    """The X-ISP-ID header, if it is a well-formed UUID (anything else can never match)."""
    raw = request.headers.get("X-ISP-ID")
    if not raw:
        return None
    try:
        return str(UUID(raw))
    except ValueError:
        return "00000000-0000-0000-0000-000000000000"


def _concrete(model, prefix: str = "") -> list[str]:
    return [prefix + f.attname for f in model._meta.concrete_fields]


def _membership_query(with_isp: bool) -> PreparedQuery:
    """User + membership + ISP + tier, joined, as one precompiled query (see apps/core/prepared.py)."""
    from apps.tenancy.models import ISP, Membership, Tier

    cols = (_concrete(Membership) + _concrete(User, "user__") + _concrete(ISP, "isp__")
            + _concrete(Tier, "isp__tier__"))

    def build(user_id, isp_id=None):
        qs = Membership.objects.filter(user_id=user_id, is_active=True, user__is_active=True)
        if with_isp:
            return qs.filter(isp_id=isp_id).order_by().values_list(*cols)[:1]
        return qs.order_by().values_list(*cols)[:2]

    samples = (uuid4, uuid4) if with_isp else (uuid4,)
    return PreparedQuery(build, samples)


_MEMBERSHIP_ANY = _membership_query(with_isp=False)
_MEMBERSHIP_FOR_ISP = _membership_query(with_isp=True)


_LAYOUT: list | None = None


def _layout() -> list:
    """Per model: (model, field names, converters) in the query's column order. Built once."""
    global _LAYOUT
    if _LAYOUT is None:
        from apps.tenancy.models import ISP, Membership, Tier

        _LAYOUT = []
        for model in (Membership, User, ISP, Tier):
            fields = model._meta.concrete_fields
            # Same per-field conversion the ORM applies (e.g. JSONField decodes its text).
            convs = [getattr(f, "from_db_value", None) for f in fields]
            _LAYOUT.append((model, [f.attname for f in fields], convs))
    return _LAYOUT


def _hydrate(row: tuple):
    """Turn one joined row back into Membership with .user, .isp and .isp.tier attached."""
    out, i = [], 0
    for model, names, convs in _layout():
        values = list(row[i:i + len(names)])
        for j, conv in enumerate(convs):
            if conv is not None and values[j] is not None:
                values[j] = conv(values[j], None, connection)
        out.append(model.from_db("default", names, values))
        i += len(names)
    membership, user, isp, tier = out
    isp.tier = tier
    membership.user = user
    membership.isp = isp
    return membership


def _memberships(request, user_id) -> list:
    """The caller's user, ISP membership, ISP and tier in ONE query (joined), for get_tenant().

    At most 2 rows: one is the answer; two means "pick a workspace" when no X-ISP-ID was sent.
    """
    try:
        user_id = UUID(str(user_id))
    except ValueError:
        return []
    isp_id = _requested_isp(request)
    rows = _MEMBERSHIP_FOR_ISP(user_id, UUID(isp_id)) if isp_id else _MEMBERSHIP_ANY(user_id)
    return [_hydrate(r) for r in rows]


def _user_from_token(token: str | None, scope: str, request=None) -> User | None:
    if not token:
        return None
    payload = tokens.decode(token, tokens.ACCESS, scope)
    if payload is None:
        return None
    user = None
    if scope == tokens.ISP and request is not None:
        # ISP requests nearly always need the membership too: fetch both in one round trip.
        rows = _memberships(request, payload["sub"])
        request._tenant_rows = rows
        user = rows[0].user if rows else None
    if user is None:  # platform scope, or a user with no matching membership
        user = User.objects.filter(pk=payload["sub"], is_active=True).first()
    if user is None or user.token_version != payload.get("ver"):
        return None
    # Platform accounts only ever hold platform sessions, and vice versa.
    if (scope == tokens.PLATFORM) != user.is_platform_admin:
        return None
    return user


_API_ROOT = re.compile(r"^/api/v\d+")


def api_path(request) -> str:
    return _API_ROOT.sub("", request.path)


# Platform roles that may set up an ISP's routers, packages and payments for them.
ASSIST_ROLES = {access_rules.SUPER, access_rules.SUPPORT, access_rules.NETWORK, access_rules.TECH}


def _assisted_isp(request) -> str | None:
    raw = request.headers.get("X-Assist-ISP")
    if not raw:
        return None
    try:
        return str(UUID(raw))
    except ValueError:
        return "00000000-0000-0000-0000-000000000000"


def _assist_user(request) -> User | None:
    """A platform staff member assisting an ISP (their platform session + X-Assist-ISP), or None."""
    header = request.headers.get("Authorization", "")
    token = (header.removeprefix("Bearer ").strip() if header.startswith("Bearer ")
             else request.COOKIES.get(tokens.SCOPES[tokens.PLATFORM].access_cookie))
    user = _user_from_token(token, tokens.PLATFORM)
    if user is None:
        return None
    role = user.platform_role or (access_rules.SUPER if user.is_superuser else "")
    if role not in ASSIST_ROLES:
        raise PermissionDenied("Your role can't set up ISPs.", code="role_forbidden")
    return user


def assisting(request) -> bool:
    return getattr(request, "_assist_isp", None) is not None


def _csrf_ok(request) -> bool:
    check = CsrfViewMiddleware(lambda r: None)
    check.process_request(request)
    return check.process_view(request, None, (), {}) is None


class JWTAuth:
    """django-ninja auth callable: returns the user or None (-> 401). Each instance accepts only
    tokens of its own scope, so an ISP session can't reach platform endpoints and vice versa."""

    def __init__(self, scope: str = tokens.ISP):
        self.scope = scope

    def __call__(self, request):
        if self.scope == tokens.ISP and _assisted_isp(request):
            user = _assist_user(request)
            if user is not None:
                if request.method not in SAFE_METHODS and not request.headers.get("Authorization") \
                        and not _csrf_ok(request):
                    raise PermissionDenied("CSRF check failed. Refresh the page and try again.", code="csrf_failed")
                request.user = user
                request._assist_isp = _assisted_isp(request)
            return user
        header = request.headers.get("Authorization", "")
        if header.startswith("Bearer "):
            user = _user_from_token(header.removeprefix("Bearer ").strip(), self.scope, request)
        else:
            user = _user_from_token(request.COOKIES.get(tokens.SCOPES[self.scope].access_cookie),
                                    self.scope, request)
            if user is not None and request.method not in SAFE_METHODS and not _csrf_ok(request):
                raise PermissionDenied("CSRF check failed. Refresh the page and try again.",
                                       code="csrf_failed")
        if user is not None:
            request.user = user
            role = user.platform_role or (access_rules.SUPER if user.is_superuser else "")
            if self.scope == tokens.PLATFORM and not access_rules.platform_allowed(
                    role, request.method, api_path(request)):
                raise PermissionDenied("Your role doesn't include this part of the platform.", code="role_forbidden")
        return user


jwt_auth = JWTAuth(tokens.ISP)
platform_auth = JWTAuth(tokens.PLATFORM)


@dataclass(frozen=True)
class TenantContext:
    user: User
    isp: "object"
    membership: "object"

    @property
    def role(self) -> str:
        return self.membership.role


def get_tenant(request, *, roles: tuple[str, ...] | None = None) -> TenantContext:
    """Resolve the ISP for this request and check the caller's role.

    0 extra queries when the auth step already fetched the membership (the normal case), else 1.
    """
    from apps.tenancy.models import ISP

    user = request.auth
    if user is None:
        raise NotAuthenticated("Please sign in.")
    if assisting(request):
        return _assist_context(request, user, roles)
    rows = getattr(request, "_tenant_rows", None)
    if rows is None:
        rows = _memberships(request, user.pk)
    if len(rows) > 1:
        raise PermissionDenied("Choose an ISP workspace (X-ISP-ID header).", code="isp_required")
    membership = rows[0] if rows else None
    if membership is None:
        raise PermissionDenied("You don't have access to this ISP.", code="no_isp_access")
    if membership.isp.status == ISP.Status.SUSPENDED:
        raise PermissionDenied("This ISP account is suspended. Contact Syltech support.",
                               code="isp_suspended")
    if membership.isp.trial_over and not _open_when_locked(request):
        raise PermissionDenied("Your free trial has ended. Pay Syltech to continue (Settings → Billing).",
                               code="trial_ended")
    if roles and membership.role not in roles:
        raise PermissionDenied("Your role doesn't allow this action.", code="role_forbidden")
    if not access_rules.isp_allowed(membership.role, request.method, api_path(request)):
        raise PermissionDenied("Your role doesn't include this part of the dashboard.", code="role_forbidden")
    return TenantContext(user=user, isp=membership.isp, membership=membership)


def _assist_context(request, user, roles) -> TenantContext:
    """Syltech staff setting up an ISP: an admin's rights on that ISP (not saved as a membership)."""
    from apps.tenancy.models import ISP, Membership

    isp = ISP.objects.select_related("tier", "owner").filter(pk=request._assist_isp).first()
    if isp is None:
        raise PermissionDenied("That ISP doesn't exist.", code="no_isp_access")
    if isp.status == ISP.Status.SUSPENDED:
        raise PermissionDenied("This ISP account is suspended.", code="isp_suspended")
    membership = Membership(user=user, isp=isp, role=access_rules.ADMIN, is_active=True)
    if roles and membership.role not in roles:
        raise PermissionDenied("Only the ISP's owner can do this.", code="role_forbidden")
    path = api_path(request)
    if path.startswith(_ISP_ONLY) or not access_rules.isp_allowed(membership.role, request.method, path):
        raise PermissionDenied("Only the ISP's own team can do this.", code="role_forbidden")
    return TenantContext(user=user, isp=isp, membership=membership)


# Who works for the ISP is theirs to decide, even while Syltech sets them up.
_ISP_ONLY = ("/isp/team",)


# After an unpaid trial ends, only what's needed to pay or ask for help still works.
_LOCKED_OK = ("/isp/billing", "/isp/support", "/notifications")


def _open_when_locked(request) -> bool:
    path = api_path(request).rstrip("/")
    return (path == "/isp/current" and request.method == "GET") or path.startswith(_LOCKED_OK)


def require_platform_admin(request) -> User:
    user = request.auth
    if user is None or not user.is_platform_admin:
        raise PermissionDenied("Platform administrators only.")
    return user

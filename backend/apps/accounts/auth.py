"""Request authentication and tenant (ISP) context.

Browser clients authenticate with the httpOnly `syl_access` cookie; because a cookie is sent
automatically, unsafe methods also require the CSRF header (Django's double-submit cookie).
API clients can instead send `Authorization: Bearer <access token>` (no CSRF needed).

Which ISP a request acts on comes from the `X-ISP-ID` header; if absent and the user belongs to
exactly one ISP, that one is used.
"""

from dataclasses import dataclass

from django.middleware.csrf import CsrfViewMiddleware

from apps.core.errors import NotAuthenticated, PermissionDenied

from . import tokens
from .models import User

SAFE_METHODS = {"GET", "HEAD", "OPTIONS"}


def _user_from_token(token: str | None, scope: str) -> User | None:
    if not token:
        return None
    payload = tokens.decode(token, tokens.ACCESS, scope)
    if payload is None:
        return None
    user = User.objects.filter(pk=payload["sub"], is_active=True).first()
    if user is None or user.token_version != payload.get("ver"):
        return None
    # Platform accounts only ever hold platform sessions, and vice versa.
    if (scope == tokens.PLATFORM) != user.is_platform_admin:
        return None
    return user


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
        header = request.headers.get("Authorization", "")
        if header.startswith("Bearer "):
            user = _user_from_token(header.removeprefix("Bearer ").strip(), self.scope)
        else:
            user = _user_from_token(request.COOKIES.get(tokens.SCOPES[self.scope].access_cookie), self.scope)
            if user is not None and request.method not in SAFE_METHODS and not _csrf_ok(request):
                raise PermissionDenied("CSRF check failed. Refresh the page and try again.",
                                       code="csrf_failed")
        if user is not None:
            request.user = user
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
    """Resolve the ISP for this request and check the caller's role. 1 query."""
    from apps.tenancy.models import ISP, Membership

    user = request.auth
    if user is None:
        raise NotAuthenticated("Please sign in.")
    qs = Membership.objects.filter(user=user, is_active=True).select_related("isp", "isp__tier")
    isp_id = request.headers.get("X-ISP-ID")
    if isp_id:
        membership = qs.filter(isp_id=isp_id).first()
    else:
        memberships = list(qs[:2])
        membership = memberships[0] if len(memberships) == 1 else None
        if len(memberships) > 1:
            raise PermissionDenied("Choose an ISP workspace (X-ISP-ID header).",
                                   code="isp_required")
    if membership is None:
        raise PermissionDenied("You don't have access to this ISP.", code="no_isp_access")
    if membership.isp.status == ISP.Status.SUSPENDED:
        raise PermissionDenied("This ISP account is suspended. Contact Syltech support.",
                               code="isp_suspended")
    if roles and membership.role not in roles:
        raise PermissionDenied("Your role doesn't allow this action.", code="role_forbidden")
    return TenantContext(user=user, isp=membership.isp, membership=membership)


def require_platform_admin(request) -> User:
    user = request.auth
    if user is None or not user.is_platform_admin:
        raise PermissionDenied("Platform administrators only.")
    return user

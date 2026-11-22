from datetime import datetime
from typing import Literal
from uuid import UUID

from django.contrib.auth import authenticate
from django.contrib.auth.password_validation import validate_password
from django.core.exceptions import ValidationError
from django.http import HttpResponse
from django.middleware.csrf import get_token
from django.utils import timezone
from ninja import Router, Schema
from pydantic import EmailStr, Field, field_validator

from apps.audit import services as audit
from apps.core.errors import ApiError, NotAuthenticated, PermissionDenied
from apps.core.ratelimit import check_rate_limit, client_ip
from apps.tenancy import services as tenancy

from . import tokens
from .auth import jwt_auth, platform_auth
from .models import User

router = Router(tags=["auth"])

KE_PHONE_HELP = "Kenyan mobile number, e.g. 0712345678 or +254712345678"


def normalize_phone(value: str) -> str:
    digits = "".join(ch for ch in value if ch.isdigit())
    if digits.startswith("0") and len(digits) == 10:
        digits = "254" + digits[1:]
    elif len(digits) == 9 and digits[0] in "17":
        digits = "254" + digits
    if not (digits.startswith("254") and len(digits) == 12 and digits[3] in "17"):
        raise ValueError(f"Enter a valid {KE_PHONE_HELP}.")
    return "+" + digits


# ---- schemas ---------------------------------------------------------------------------------

class RegisterISPIn(Schema):
    isp_name: str = Field(min_length=2, max_length=120)
    owner_name: str = Field(min_length=2, max_length=150)
    email: EmailStr
    phone: str = Field(description=KE_PHONE_HELP)
    password: str = Field(min_length=8, max_length=128)
    addons: list[Literal["sms", "vouchers", "reports"]] = Field(default_factory=list, max_length=3)

    @field_validator("phone")
    @classmethod
    def _phone(cls, v: str) -> str:
        return normalize_phone(v)


class LoginIn(Schema):
    email: EmailStr
    password: str = Field(min_length=1, max_length=128)


class MembershipOut(Schema):
    isp_id: UUID
    isp_name: str
    isp_slug: str
    role: str


class UserOut(Schema):
    id: UUID
    email: str
    full_name: str
    phone: str
    is_platform_admin: bool
    memberships: list[MembershipOut]
    tour: dict = Field(default_factory=dict)
    platform_role: str = ""
    platform_access: dict[str, str] = Field(default_factory=dict)  # {section: "read" | "write"}, platform staff only


class SessionOut(Schema):
    user: UserOut
    access: str
    access_expires_at: datetime


class OkOut(Schema):
    ok: bool = True


def user_out(user: User) -> dict:
    memberships = (user.memberships.filter(is_active=True).select_related("isp")
                   .order_by("created_at"))
    return {
        "id": user.pk, "email": user.email, "full_name": user.full_name, "phone": user.phone,
        "is_platform_admin": user.is_platform_admin, "tour": user.tour or {},
        "platform_role": user.platform_role, "platform_access": _platform_access(user),
        "memberships": [{"isp_id": m.isp_id, "isp_name": m.isp.name, "isp_slug": m.isp.slug,
                         "role": m.role} for m in memberships],
    }


def _platform_access(user: User) -> dict:
    from . import roles

    if not user.is_platform_admin:
        return {}
    if user.platform_role == roles.SUPER:
        return {k: "write" for k in roles.PLATFORM_SECTIONS}
    return roles.access(roles.PLATFORM_SECTIONS, user.platform_role)


def _session(request, response: HttpResponse, user: User, scope: str = tokens.ISP) -> dict:
    pair = tokens.issue_pair(user, scope)
    tokens.set_auth_cookies(response, pair, scope)
    get_token(request)  # make sure the dashboard has a CSRF cookie for later writes
    return {"user": user_out(user), "access": pair["access"],
            "access_expires_at": pair["access_expires_at"]}


# ---- endpoints -------------------------------------------------------------------------------

@router.get("/csrf", response=OkOut, auth=None)
def csrf(request):
    """Sets the `csrftoken` cookie. The dashboard calls this once on load."""
    get_token(request)
    return {"ok": True}


@router.post("/register-isp", response={201: SessionOut}, auth=None)
def register_isp(request, response: HttpResponse, data: RegisterISPIn):
    """Create a new ISP workspace and its owner account, then sign the owner in. Closed when the platform makes
    sign-up invitation-only (Platform → Site content); Syltech staff then add ISPs themselves."""
    from apps.content.models import Directory

    if not Directory.get().open_signup:
        raise PermissionDenied("Sign-up is by invitation. Contact Syltech and we'll set up your account.",
                               code="signup_closed")
    check_rate_limit("register", client_ip(request), limit=10, window_seconds=3600)
    try:
        validate_password(data.password, User(email=data.email, full_name=data.owner_name))
    except ValidationError as exc:
        raise ApiError(" ".join(exc.messages), code="weak_password",
                       details={"field": "password"}) from exc
    user, _isp = tenancy.register_isp(isp_name=data.isp_name, owner_name=data.owner_name,
                                      email=data.email, phone=data.phone, password=data.password,
                                      addons=data.addons, request=request)
    return 201, _session(request, response, user)


@router.post("/login", response=SessionOut, auth=None)
def login(request, response: HttpResponse, data: LoginIn):
    email = data.email.lower()
    check_rate_limit("login-ip", client_ip(request), limit=30, window_seconds=300)
    check_rate_limit("login-email", email, limit=8, window_seconds=300)
    user = authenticate(request, email=email, password=data.password)
    if user is None:
        raise NotAuthenticated("Incorrect email or password.", code="invalid_credentials")
    if user.is_platform_admin:
        # Platform accounts sign in only on the platform console, with their own session.
        raise PermissionDenied("This is a Syltech platform account. Sign in at /platform/login.",
                               code="use_platform_login")
    User.objects.filter(pk=user.pk).update(last_login=datetime.now().astimezone())
    # Tied to their workspace so it shows in that ISP's activity log (people belong to one workspace).
    from apps.tenancy.models import Membership

    workspace = Membership.objects.filter(user=user, is_active=True).values_list("isp_id", flat=True).first()
    audit.record("auth.login", request=request, actor=user, isp_id=workspace)
    return _session(request, response, user)


@router.post("/refresh", response=SessionOut, auth=None)
def refresh(request, response: HttpResponse):
    """Exchange the refresh cookie for a new access + refresh pair (rotation)."""
    payload = tokens.decode(request.COOKIES.get(tokens.REFRESH_COOKIE, ""), tokens.REFRESH)
    user = None
    if payload:
        user = User.objects.filter(pk=payload["sub"], is_active=True).first()
    if user is None or user.token_version != payload.get("ver") or user.is_platform_admin:
        tokens.clear_auth_cookies(response)
        raise NotAuthenticated("Your session has expired. Please sign in again.",
                               code="session_expired")
    return _session(request, response, user)


@router.post("/logout", response=OkOut, auth=None)
def logout(request, response: HttpResponse):
    tokens.clear_auth_cookies(response)
    return {"ok": True}


@router.get("/me", response=UserOut, auth=jwt_auth)
def me(request):
    return user_out(request.auth)


class MeIn(Schema):
    full_name: str | None = Field(default=None, min_length=2, max_length=150)
    phone: str | None = Field(default=None, max_length=20, description=KE_PHONE_HELP)

    @field_validator("full_name")
    @classmethod
    def _name(cls, v: str | None) -> str | None:
        v = " ".join(v.split()) if v is not None else None
        if v is not None and len(v) < 2:
            raise ValueError("Enter your name.")
        return v

    @field_validator("phone")
    @classmethod
    def _phone(cls, v: str | None) -> str | None:
        return normalize_phone(v) if v else v


@router.patch("/me", response=UserOut, auth=jwt_auth)
def update_me(request, data: MeIn):
    """A person changes their own name or phone (shown in the sidebar, on tickets and in the audit log)."""
    user = request.auth
    changed = []
    if data.full_name is not None and data.full_name != user.full_name:
        user.full_name = data.full_name
        changed.append("full_name")
    if data.phone is not None and data.phone != user.phone:
        user.phone = data.phone
        changed.append("phone")
    if changed:
        user.save(update_fields=changed)
        audit.record("auth.profile_updated", request=request, actor=user, payload={"fields": changed})
    return user_out(user)


TOUR_CHAPTERS = Literal["start", "routers", "packages", "customers", "payments", "vouchers", "analytics",
                        "tickets", "sms", "settings",
                        # platform console
                        "p_start", "p_inbox", "p_network", "p_isps", "p_money", "p_integrations", "p_content",
                        "p_staff", "p_activity"]


class TourIn(Schema):
    done: list[TOUR_CHAPTERS] = Field(default_factory=list, max_length=20)
    dismissed: bool = False


@router.put("/me/tour", response=OkOut, auth=jwt_auth)
def save_tour(request, data: TourIn):
    return _save_tour(request, data)


def _save_tour(request, data: TourIn):
    """Remember which tour chapters this person finished, so the guide greets them as a returning user."""
    user = request.auth
    user.tour = {"seen": timezone.localdate().isoformat(), "done": sorted(set(data.done)),
                 "dismissed": data.dismissed}
    user.save(update_fields=["tour"])
    return {"ok": True}


# ---- platform console sign-in (separate session) ----------------------------------------------

platform_auth_router = Router(tags=["platform-auth"])


@platform_auth_router.post("/login", response=SessionOut, auth=None)
def platform_login(request, response: HttpResponse, data: LoginIn):
    email = data.email.lower()
    check_rate_limit("plogin-ip", client_ip(request), limit=10, window_seconds=300)
    check_rate_limit("plogin-email", email, limit=5, window_seconds=900)
    user = authenticate(request, email=email, password=data.password)
    if user is None or not user.is_platform_admin:
        # Same answer for "no such account" and "not a platform account": reveals nothing.
        raise NotAuthenticated("Incorrect email or password.", code="invalid_credentials")
    User.objects.filter(pk=user.pk).update(last_login=datetime.now().astimezone())
    audit.record("auth.platform_login", request=request, actor=user)
    return _session(request, response, user, tokens.PLATFORM)


@platform_auth_router.post("/refresh", response=SessionOut, auth=None)
def platform_refresh(request, response: HttpResponse):
    sc = tokens.SCOPES[tokens.PLATFORM]
    payload = tokens.decode(request.COOKIES.get(sc.refresh_cookie, ""), tokens.REFRESH, tokens.PLATFORM)
    user = None
    if payload:
        user = User.objects.filter(pk=payload["sub"], is_active=True, is_platform_admin=True).first()
    if user is None or user.token_version != payload.get("ver"):
        tokens.clear_auth_cookies(response, tokens.PLATFORM)
        raise NotAuthenticated("Your platform session has ended. Please sign in again.",
                               code="session_expired")
    return _session(request, response, user, tokens.PLATFORM)


@platform_auth_router.post("/logout", response=OkOut, auth=None)
def platform_logout(request, response: HttpResponse):
    tokens.clear_auth_cookies(response, tokens.PLATFORM)
    return {"ok": True}


@platform_auth_router.get("/me", response=UserOut, auth=platform_auth)
def platform_me(request):
    return user_out(request.auth)


# ---- accepting an invitation (ISP staff and Syltech staff) ---------------------------------------------

class JoinIn(Schema):
    token: str = Field(min_length=10, max_length=600)
    password: str = Field(min_length=8, max_length=128)


class InviteOut(Schema):
    email: str
    full_name: str
    workspace: str
    role: str


def _invite_info(user: User, scope: str) -> dict:
    from apps.tenancy.models import Membership

    from . import roles

    if scope == tokens.PLATFORM:
        return {"email": user.email, "full_name": user.full_name, "workspace": "Syltech",
                "role": roles.PLATFORM_ROLES.get(user.platform_role, "")}
    m = (Membership.objects.filter(user=user, is_active=True).select_related("isp").order_by("-created_at").first())
    return {"email": user.email, "full_name": user.full_name, "workspace": m.isp.name if m else "",
            "role": m.get_role_display() if m else ""}


def _read_invite(request, token: str, scope: str) -> User:
    from . import invites

    check_rate_limit(f"join-{scope}", client_ip(request), limit=20, window_seconds=300)
    user = invites.read(token, scope)
    if user is None:
        raise ApiError("This invitation link has expired or was already used. Ask for a new one.",
                       code="invite_invalid", status=400)
    return user


def _join(request, response, data: JoinIn, scope: str):
    from . import invites

    user = _read_invite(request, data.token, scope)
    try:
        invites.accept(user, data.password)
    except ValidationError as exc:
        raise ApiError(" ".join(exc.messages), code="weak_password", status=400) from exc
    audit.record("auth.invite_accepted", request=request, actor=user, payload={"scope": scope})
    return _session(request, response, user, scope)


@router.get("/join", response=InviteOut, auth=None)
def invite_info(request, t: str):
    return _invite_info(_read_invite(request, t, tokens.ISP), tokens.ISP)


@router.post("/join", response=SessionOut, auth=None)
def join(request, response: HttpResponse, data: JoinIn):
    return _join(request, response, data, tokens.ISP)


@platform_auth_router.get("/join", response=InviteOut, auth=None)
def platform_invite_info(request, t: str):
    return _invite_info(_read_invite(request, t, tokens.PLATFORM), tokens.PLATFORM)


@platform_auth_router.post("/join", response=SessionOut, auth=None)
def platform_join(request, response: HttpResponse, data: JoinIn):
    return _join(request, response, data, tokens.PLATFORM)


@platform_auth_router.put("/me/tour", response=OkOut, auth=platform_auth)
def platform_save_tour(request, data: TourIn):
    return _save_tour(request, data)



# ---- forgot password (both sides) ----------------------------------------------------------------------

class ForgotIn(Schema):
    email: EmailStr


class ResetIn(Schema):
    token: str = Field(min_length=10, max_length=600)
    password: str = Field(min_length=8, max_length=128)


def _forgot(request, data: ForgotIn, scope: str) -> dict:
    """Always the same answer, whether or not the email has an account (nothing to learn by asking)."""
    from apps.mail import services as mail

    from . import invites

    email = data.email.lower()
    check_rate_limit(f"forgot-ip-{scope}", client_ip(request), limit=10, window_seconds=900)
    check_rate_limit(f"forgot-email-{scope}", email, limit=3, window_seconds=900)
    user = User.objects.filter(email__iexact=email, is_active=True).first()
    if user is not None and user.is_platform_admin == (scope == tokens.PLATFORM) and user.has_usable_password():
        path = "/platform/reset" if scope == tokens.PLATFORM else "/reset"
        mail.send(to=user.email, kind="password_reset", subject="Reset your Syltech password",
                  title="Reset your password", lines=[
                      f"Hi {(user.full_name or '').split(' ')[0]},".replace("Hi ,", "Hi,"),
                      "Someone (hopefully you) asked to reset the password for this Syltech account. "
                      "The link works once, for one hour."],
                  button=("Choose a new password", mail.link(f"{path}?t={invites.make_reset(user, scope)}")),
                  footer="Didn't ask for this? Ignore this email; your password stays the same.")
        audit.record("auth.password_reset_requested", request=request, actor=user, payload={"scope": scope})
    return {"ok": True}


def _reset(request, response, data: ResetIn, scope: str):
    from django.db.models import F

    from . import invites

    check_rate_limit(f"reset-{scope}", client_ip(request), limit=20, window_seconds=900)
    user = invites.read_reset(data.token, scope)
    if user is None:
        raise ApiError("This reset link has expired or was already used. Ask for a new one.", code="reset_invalid",
                       status=400)
    try:
        validate_password(data.password, user)
    except ValidationError as exc:
        raise ApiError(" ".join(exc.messages), code="weak_password", status=400) from exc
    user.set_password(data.password)
    user.save(update_fields=["password"])
    User.objects.filter(pk=user.pk).update(token_version=F("token_version") + 1)  # sign out everywhere else
    user.refresh_from_db(fields=["token_version"])
    audit.record("auth.password_reset", request=request, actor=user, payload={"scope": scope})
    return _session(request, response, user, scope)


@router.post("/password/forgot", response=OkOut, auth=None)
def forgot(request, data: ForgotIn):
    return _forgot(request, data, tokens.ISP)


@router.post("/password/reset", response=SessionOut, auth=None)
def reset(request, response: HttpResponse, data: ResetIn):
    return _reset(request, response, data, tokens.ISP)


@platform_auth_router.post("/password/forgot", response=OkOut, auth=None)
def platform_forgot(request, data: ForgotIn):
    return _forgot(request, data, tokens.PLATFORM)


@platform_auth_router.post("/password/reset", response=SessionOut, auth=None)
def platform_reset(request, response: HttpResponse, data: ResetIn):
    return _reset(request, response, data, tokens.PLATFORM)


# ---- live password checklist ----------------------------------------------------------------------------

class PasswordCheckIn(Schema):
    password: str = Field(max_length=128)
    email: str = Field(default="", max_length=254)
    full_name: str = Field(default="", max_length=120)


@router.post("/password-check", auth=None)
def password_check(request, data: PasswordCheckIn):
    """Which of the sign-up rules a password passes, for the form's live checklist. The same validators run again
    when the account is saved; nothing here is stored or logged."""
    from django.contrib.auth.password_validation import (
        CommonPasswordValidator,
        MinimumLengthValidator,
        NumericPasswordValidator,
        UserAttributeSimilarityValidator,
    )

    check_rate_limit("pwcheck", client_ip(request), limit=120, window_seconds=60)
    probe = User(email=data.email.strip().lower(), full_name=data.full_name.strip())

    def passes(v) -> bool:
        try:
            v.validate(data.password, probe)
            return True
        except ValidationError:
            return False

    return {"length": passes(MinimumLengthValidator(8)), "not_numeric": passes(NumericPasswordValidator()),
            "not_common": passes(CommonPasswordValidator()),
            "not_personal": passes(UserAttributeSimilarityValidator(user_attributes=("email", "full_name")))}

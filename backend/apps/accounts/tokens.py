"""Short-lived access JWT + longer refresh JWT (HS256).

Both are delivered as httpOnly cookies to the dashboard (and as JSON for non-browser clients).
`token_version` on the user lets us revoke all of a user's sessions by incrementing it.

Two separate sessions ("scopes") that never mix:
* ISP: the ISP dashboard (`/login`). Cookies syl_access / syl_refresh / syl_session.
* platform: Syltech's own admin console (`/platform/login`). Its own cookies, shorter lifetime, and
  cookies that end when the browser closes. A token of one scope is rejected everywhere else.
"""

import time
import uuid
from dataclasses import dataclass
from datetime import UTC, datetime

import jwt
from django.conf import settings

ACCESS = "access"
REFRESH = "refresh"
ACCESS_COOKIE = "syl_access"
REFRESH_COOKIE = "syl_refresh"
REFRESH_COOKIE_PATH = "/api/v1/auth"
# Not a credential: lets the dashboard's page guard know a refresh is possible (the refresh cookie
# itself is path-scoped to the auth endpoints, so pages can't see it).
SESSION_HINT_COOKIE = "syl_session"

ISP = "isp"
PLATFORM = "platform"


@dataclass(frozen=True)
class Scope:
    name: str
    access_cookie: str
    refresh_cookie: str
    refresh_path: str
    hint_cookie: str
    persistent: bool  # False: cookies vanish when the browser closes

    @property
    def access_ttl(self) -> int:
        return settings.JWT_ACCESS_TTL_SECONDS if self.name == ISP else settings.PLATFORM_ACCESS_TTL_SECONDS

    @property
    def refresh_ttl(self) -> int:
        return settings.JWT_REFRESH_TTL_SECONDS if self.name == ISP else settings.PLATFORM_REFRESH_TTL_SECONDS


SCOPES = {
    ISP: Scope(ISP, ACCESS_COOKIE, REFRESH_COOKIE, REFRESH_COOKIE_PATH, SESSION_HINT_COOKIE, True),
    PLATFORM: Scope(PLATFORM, "syl_padmin_access", "syl_padmin_refresh", "/api/v1/platform-auth",
                    "syl_padmin_session", False),
}


def _encode(user, kind: str, ttl: int, scope: str) -> str:
    now = int(time.time())
    payload = {"sub": str(user.pk), "typ": kind, "scp": scope, "ver": user.token_version, "iat": now,
               "exp": now + ttl, "jti": uuid.uuid4().hex}
    return jwt.encode(payload, settings.JWT_SIGNING_KEY, algorithm="HS256")


def issue_pair(user, scope: str = ISP) -> dict:
    sc = SCOPES[scope]
    return {
        "access": _encode(user, ACCESS, sc.access_ttl, scope),
        "refresh": _encode(user, REFRESH, sc.refresh_ttl, scope),
        "access_expires_at": datetime.fromtimestamp(time.time() + sc.access_ttl, tz=UTC),
    }


def decode(token: str, kind: str, scope: str = ISP) -> dict | None:
    try:
        payload = jwt.decode(token, settings.JWT_SIGNING_KEY, algorithms=["HS256"],
                             options={"require": ["exp", "sub", "typ"]})
    except jwt.PyJWTError:
        return None
    if payload.get("typ") != kind or payload.get("scp", ISP) != scope:
        return None
    return payload


def set_auth_cookies(response, pair: dict, scope: str = ISP) -> None:
    sc = SCOPES[scope]
    secure = not settings.DEBUG
    age = (lambda ttl: ttl) if sc.persistent else (lambda ttl: None)  # None = browser-session cookie
    response.set_cookie(sc.access_cookie, pair["access"], max_age=age(sc.access_ttl),
                        httponly=True, secure=secure, samesite="Lax", path="/")
    response.set_cookie(sc.refresh_cookie, pair["refresh"], max_age=age(sc.refresh_ttl),
                        httponly=True, secure=secure, samesite="Strict", path=sc.refresh_path)
    response.set_cookie(sc.hint_cookie, "1", max_age=age(sc.refresh_ttl),
                        httponly=False, secure=secure, samesite="Lax", path="/")


def clear_auth_cookies(response, scope: str = ISP) -> None:
    sc = SCOPES[scope]
    response.delete_cookie(sc.access_cookie, path="/")
    response.delete_cookie(sc.refresh_cookie, path=sc.refresh_path)
    response.delete_cookie(sc.hint_cookie, path="/")

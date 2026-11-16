"""Invitations for staff (an ISP's team, or Syltech's own): a signed link to set a password and sign in.

The link carries the user id, the side (isp/platform) and the user's token_version. Accepting it sets the
password and bumps token_version, so the same link can't be used twice; changing someone's access or
re-sending also bumps it, so older links stop working. Links last three days. Nothing is stored.
"""

from django.contrib.auth.password_validation import validate_password
from django.core import signing
from django.db.models import F
from django.utils import timezone

from .models import User

SALT = "syltech.invite"
MAX_AGE = 3 * 24 * 3600


def make(user: User, scope: str) -> str:
    return signing.dumps({"u": str(user.pk), "v": user.token_version, "s": scope}, salt=SALT, compress=True)


def read(token: str, scope: str) -> User | None:
    try:
        data = signing.loads(token, salt=SALT, max_age=MAX_AGE)
    except signing.BadSignature:  # includes SignatureExpired
        return None
    if data.get("s") != scope:
        return None
    user = User.objects.filter(pk=data.get("u"), is_active=True).first()
    if user is None or user.token_version != data.get("v"):
        return None
    return user


def accept(user: User, password: str) -> User:
    validate_password(password, user)  # raises django ValidationError with readable messages
    user.set_password(password)
    if user.email_verified_at is None:
        user.email_verified_at = timezone.now()  # they opened a link sent to them
    user.save(update_fields=["password", "email_verified_at"])
    User.objects.filter(pk=user.pk).update(token_version=F("token_version") + 1)  # this link is now spent
    user.refresh_from_db(fields=["token_version"])
    return user


def renew(user: User) -> None:
    """Invalidate earlier links (and sessions) before handing out a new one."""
    User.objects.filter(pk=user.pk).update(token_version=F("token_version") + 1)
    user.refresh_from_db(fields=["token_version"])

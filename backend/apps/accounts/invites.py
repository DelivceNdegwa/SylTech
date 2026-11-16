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


# ---- password reset -------------------------------------------------------------------------------------
# A one-hour link. It carries a fingerprint of the current password hash, so it stops working once the
# password changes (used once), and the token_version, so "sign out everywhere" also kills it.

RESET_SALT = "syltech.reset"
RESET_MAX_AGE = 3600


def _fingerprint(user: User) -> str:
    """Changes whenever the password does; reveals nothing about it (a one-way digest, not part of the hash)."""
    import hashlib

    return hashlib.sha256(f"reset:{user.password}".encode()).hexdigest()[:16]


def make_reset(user: User, scope: str) -> str:
    return signing.dumps({"u": str(user.pk), "v": user.token_version, "s": scope, "p": _fingerprint(user)},
                         salt=RESET_SALT, compress=True)


def read_reset(token: str, scope: str) -> User | None:
    try:
        data = signing.loads(token, salt=RESET_SALT, max_age=RESET_MAX_AGE)
    except signing.BadSignature:
        return None
    user = User.objects.filter(pk=data.get("u"), is_active=True).first()
    if (user is None or data.get("s") != scope or user.token_version != data.get("v")
            or _fingerprint(user) != data.get("p")):
        return None
    return user


def send_invite_email(user: User, scope: str, token: str, *, workspace: str, role: str, by: str) -> None:
    from apps.mail import services as mail

    path = "/platform/join" if scope == "platform" else "/join"
    first = (user.full_name or "").split(" ")[0]
    mail.send(to=user.email, kind="invite", subject=f"You've been added to {workspace} on Syltech",
              title=f"Welcome to {workspace}", lines=[
                  f"Hi {first}," if first else "",
                  f"{by} added you as {role}. Choose a password to start; you'll sign in with {user.email}.",
                  "The link works once and expires in 3 days. If it has expired, ask for a new one."],
              button=("Choose your password", mail.link(f"{path}?t={token}")),
              footer="Didn't expect this? You can ignore this email.")

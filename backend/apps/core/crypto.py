"""Master-key encryption (Fernet). The master key lives only in the environment, never in the database.

FIELD_ENCRYPTION_KEY may hold several comma-separated keys: the first encrypts, all of them decrypt.
That lets the master key itself be rotated: add the new key in front, run
`manage.py rotate_master_key`, then remove the old one.

Used directly for router secrets, and by apps.security.keyring to wrap each owner's data key.
"""

from functools import lru_cache

from cryptography.fernet import Fernet, MultiFernet
from django.conf import settings


@lru_cache(maxsize=1)
def _fernet() -> MultiFernet:
    keys = [k.strip() for k in (settings.FIELD_ENCRYPTION_KEY or "").split(",") if k.strip()]
    if not keys:
        raise RuntimeError("FIELD_ENCRYPTION_KEY is not set")
    return MultiFernet([Fernet(k.encode()) for k in keys])


def encrypt(value: str) -> str:
    return _fernet().encrypt(value.encode()).decode()


def decrypt(token: str) -> str:
    return _fernet().decrypt(token.encode()).decode()


def rewrap(token: str) -> str:
    """Re-encrypt under the current (first) master key without exposing the value."""
    return _fernet().rotate(token.encode()).decode()


def reset_cache() -> None:
    _fernet.cache_clear()

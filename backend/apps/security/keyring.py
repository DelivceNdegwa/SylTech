"""Per-owner envelope encryption.

    master key (env) --wraps--> data key per owner (DataKey, stored wrapped) --encrypts--> secrets

A secret's stored form is "k1:<data key id>:<Fernet token>", so it always says which key opened it.
Tokens without the prefix are legacy (encrypted directly with the master key) and still readable;
the next rotation moves them onto the owner's data key.

Unwrapped data keys are held only in process memory, for at most DEK_CACHE_SECONDS, so a destroyed
key stops working everywhere within that window.
"""

import threading
import time

from cryptography.fernet import Fernet, InvalidToken
from django.db import IntegrityError, transaction

from apps.core import crypto

from .models import DataKey

PREFIX = "k1"
DEK_CACHE_SECONDS = 30 * 60

# Encrypted fields per model: (model, [fields], owner field name). Apps register theirs in ready().
REGISTRY: list[tuple[type, list[str], str]] = []

_cache: dict[int, tuple[Fernet, float]] = {}
_lock = threading.Lock()


class KeyUnavailable(Exception):
    """The data key was destroyed (or never existed): the secret can't be read any more."""


def register(model, fields: list[str], owner_field: str = "isp_id") -> None:
    if not any(m is model for m, _, _ in REGISTRY):
        REGISTRY.append((model, fields, owner_field))


def _owner_filter(owner_field: str, isp_id) -> dict:
    base = owner_field.removesuffix("_id")
    return {f"{base}__isnull": True} if isp_id is None else {owner_field: isp_id}


def _fernet_for(key: DataKey) -> Fernet:
    now = time.monotonic()
    with _lock:
        hit = _cache.get(key.pk)
        if hit and hit[1] > now:
            return hit[0]
    if key.status == DataKey.Status.DESTROYED or not key.wrapped:
        raise KeyUnavailable(f"Data key {key.pk} was destroyed.")
    f = Fernet(crypto.decrypt(key.wrapped).encode())
    with _lock:
        _cache[key.pk] = (f, now + DEK_CACHE_SECONDS)
    return f


def forget_cached_keys() -> None:
    with _lock:
        _cache.clear()


def _new_key(isp_id) -> DataKey:
    return DataKey.objects.create(isp_id=isp_id, wrapped=crypto.encrypt(Fernet.generate_key().decode()))


def active_key(isp_id) -> DataKey:
    key = DataKey.objects.filter(status=DataKey.Status.ACTIVE, **_owner_filter("isp_id", isp_id)).first()
    if key is not None:
        return key
    try:
        with transaction.atomic():
            return _new_key(isp_id)
    except IntegrityError:  # created concurrently
        return DataKey.objects.get(status=DataKey.Status.ACTIVE, **_owner_filter("isp_id", isp_id))


def encrypt_with(key: DataKey, plaintext: str) -> str:
    return f"{PREFIX}:{key.pk}:{_fernet_for(key).encrypt(plaintext.encode()).decode()}"


def encrypt(isp_id, plaintext: str) -> str:
    """Encrypt for an owner (ISP id, or None for Syltech) with that owner's active key."""
    return encrypt_with(active_key(isp_id), plaintext)


def key_id_of(token: str) -> int | None:
    if token.startswith(PREFIX + ":"):
        return int(token.split(":", 2)[1])
    return None


def decrypt(token: str) -> str:
    kid = key_id_of(token)
    if kid is None:
        return crypto.decrypt(token)  # legacy: master key directly
    key = DataKey.objects.filter(pk=kid).first()
    if key is None:
        raise KeyUnavailable(f"Data key {kid} doesn't exist.")
    try:
        return _fernet_for(key).decrypt(token.split(":", 2)[2].encode()).decode()
    except InvalidToken as exc:
        raise KeyUnavailable("Secret doesn't match its key.") from exc

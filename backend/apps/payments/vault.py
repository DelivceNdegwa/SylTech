"""Decrypted payment-gateway credentials, held only in this process's memory while payments are flowing.

- The database holds only ciphertext. Nothing decrypted is ever written to the database, Redis or logs.
- The first payment for a config decrypts its secrets once; following payments reuse them. If
  no payment uses them for SESSION_IDLE seconds they are dropped, and the next payment decrypts again.
- Changing a secret bumps `secrets_version`, so every process ignores its stale copy at once.
- The Daraja OAuth access token (valid ~1 h) is cached the same way, so a busy period costs one
  token request per hour per worker instead of one per payment.
"""

import threading
import time
from dataclasses import dataclass, field

from apps.security import keyring

SESSION_IDLE = 15 * 60  # seconds without a payment before decrypted secrets are forgotten


class Credentials:
    """Decrypted secrets of one gateway config, read as attributes (creds.passkey, creds.api_key)."""

    __slots__ = ("_values",)

    def __init__(self, values: dict[str, str]):
        object.__setattr__(self, "_values", dict(values))

    def __getattr__(self, name: str) -> str:
        try:
            return self._values[name]
        except KeyError:
            raise AttributeError(name) from None

    def __setattr__(self, name, value):
        raise AttributeError("Credentials are read-only")

    def __repr__(self) -> str:  # never leak into logs, tracebacks or error pages
        return "Credentials(<sealed>)"

    __str__ = __repr__


@dataclass
class _Entry:
    version: int
    creds: Credentials
    last_used: float
    token: str = ""
    token_expires: float = 0.0
    lock: threading.Lock = field(default_factory=threading.Lock)


_entries: dict[str, _Entry] = {}
_lock = threading.Lock()


def _key(config) -> str:
    return f"{type(config).__name__}:{config.pk}"


def _entry(config) -> _Entry:
    key = _key(config)
    now = time.monotonic()
    with _lock:
        _sweep(now)
        e = _entries.get(key)
        if e is None or e.version != config.secrets_version:
            values = {name: keyring.decrypt(getattr(config, f"{name}_enc")) for name in config.SECRETS}
            e = _Entry(version=config.secrets_version, last_used=now, creds=Credentials(values))
            _entries[key] = e
        e.last_used = now
        return e


def _sweep(now: float) -> None:
    for key in [k for k, e in _entries.items() if now - e.last_used > SESSION_IDLE]:
        del _entries[key]


def credentials(config) -> Credentials:
    return _entry(config).creds


def access_token(config, fetch) -> str:
    """Cached OAuth token; `fetch(creds) -> (token, expires_in_seconds)` is called when needed."""
    e = _entry(config)
    with e.lock:  # one refresh at a time per config, not one per thread
        if not e.token or time.monotonic() > e.token_expires:
            token, expires_in = fetch(e.creds)
            e.token, e.token_expires = token, time.monotonic() + max(60, expires_in - 120)
        return e.token


def drop_token(config) -> None:
    e = _entries.get(_key(config))
    if e:
        e.token, e.token_expires = "", 0.0


def forget(config=None) -> None:
    with _lock:
        if config is None:
            _entries.clear()
        else:
            _entries.pop(_key(config), None)


def held() -> int:
    """How many configs currently have decrypted secrets in this process (for tests/diagnostics)."""
    return len(_entries)

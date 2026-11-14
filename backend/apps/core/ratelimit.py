"""Fixed-window rate limiting on Redis. One INCR per check; safe across all API processes."""

from django.core.cache import cache

from .errors import RateLimited


def client_ip(request) -> str:
    forwarded = request.META.get("HTTP_X_FORWARDED_FOR", "")
    if forwarded:
        return forwarded.split(",")[0].strip()
    return request.META.get("REMOTE_ADDR", "unknown")


def check_rate_limit(scope: str, ident: str, *, limit: int, window_seconds: int) -> None:
    key = f"rl:{scope}:{ident}"
    added = cache.add(key, 1, timeout=window_seconds)
    count = 1 if added else cache.incr(key)
    if count > limit:
        raise RateLimited(
            "Too many attempts. Please wait a moment and try again.",
            details={"retry_after_seconds": window_seconds},
        )

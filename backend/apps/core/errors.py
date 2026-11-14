"""One error shape for the whole API: {"error": {"code": "...", "message": "...", "details": {...}}}."""

from typing import Any


class ApiError(Exception):
    status_code = 400
    code = "bad_request"

    def __init__(self, message: str, *, code: str | None = None, status: int | None = None,
                 details: dict[str, Any] | None = None):
        super().__init__(message)
        self.message = message
        if code:
            self.code = code
        if status:
            self.status_code = status
        self.details = details or {}

    def as_body(self) -> dict:
        return {"error": {"code": self.code, "message": self.message, "details": self.details}}


class NotAuthenticated(ApiError):
    status_code = 401
    code = "not_authenticated"


class PermissionDenied(ApiError):
    status_code = 403
    code = "permission_denied"


class NotFound(ApiError):
    status_code = 404
    code = "not_found"


class Conflict(ApiError):
    status_code = 409
    code = "conflict"


class TierLimitReached(ApiError):
    status_code = 402
    code = "tier_limit_reached"


class RateLimited(ApiError):
    status_code = 429
    code = "rate_limited"

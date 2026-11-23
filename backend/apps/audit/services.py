from apps.core.ratelimit import client_ip

from .models import AuditLog


def _label(target) -> str:
    """A readable name for what was acted on, kept as it was at the time (it may be renamed or deleted later)."""
    if target is None:
        return ""
    for attr in ("name", "title", "full_name", "username", "email", "phone", "mac_address"):
        v = getattr(target, attr, "")
        if isinstance(v, str) and v.strip():
            return v.strip()[:120]
    return ""


def record(action: str, *, request=None, actor=None, isp=None, target=None,
           payload: dict | None = None, isp_id=None) -> AuditLog:
    if actor is None and request is not None and getattr(request, "user", None) is not None:
        actor = request.user if getattr(request.user, "is_authenticated", False) else None
    return AuditLog.objects.create(
        action=action,
        actor=actor,
        isp=isp,
        **({"isp_id": isp_id} if isp is None and isp_id else {}),
        target_type=type(target).__name__ if target is not None else "",
        target_id=str(target.pk) if target is not None else "",
        target_label=_label(target),
        payload={**(payload or {}), **({"via": "Syltech"} if getattr(request, "_assist_isp", None) else {})},
        ip_address=client_ip(request) if request is not None else None,
    )

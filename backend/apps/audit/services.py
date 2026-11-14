from apps.core.ratelimit import client_ip

from .models import AuditLog


def record(action: str, *, request=None, actor=None, isp=None, target=None,
           payload: dict | None = None) -> AuditLog:
    if actor is None and request is not None and getattr(request, "user", None) is not None:
        actor = request.user if getattr(request.user, "is_authenticated", False) else None
    return AuditLog.objects.create(
        action=action,
        actor=actor,
        isp=isp,
        target_type=type(target).__name__ if target is not None else "",
        target_id=str(target.pk) if target is not None else "",
        payload=payload or {},
        ip_address=client_ip(request) if request is not None else None,
    )

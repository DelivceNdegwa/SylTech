from django.core.cache import cache

from .models import Notification

UNREAD_TTL = 300


def unread_key(isp_id) -> str:
    return f"notif:unread:{isp_id}"


def notify(isp_id, *, kind: str, title: str, body: str = "", link: str = "", severity: str = "info") -> Notification:
    n = Notification.objects.create(isp_id=isp_id, kind=kind, title=title[:140], body=body[:280], link=link[:200],
                                    severity=severity)
    cache.delete(unread_key(isp_id))
    return n


def unread_count(isp_id) -> int:
    """Shown on every dashboard page, polled: cached, capped (the badge shows 99+)."""
    n = cache.get(unread_key(isp_id))
    if n is None:
        n = len(Notification.objects.filter(isp_id=isp_id, read_at__isnull=True).values_list("id", flat=True)[:100])
        cache.set(unread_key(isp_id), n, UNREAD_TTL)
    return n

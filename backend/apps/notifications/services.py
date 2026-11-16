from django.core.cache import cache

from .models import Notification

UNREAD_TTL = 300


def unread_key(isp_id) -> str:
    return f"notif:unread:{isp_id}"


def notify(isp_id, *, kind: str, title: str, body: str = "", link: str = "", severity: str = "info") -> Notification:
    """The bell, always; and an email to the team members it concerns, if the ISP keeps that alert on."""
    from django.db import transaction

    n = Notification.objects.create(isp_id=isp_id, kind=kind, title=title[:140], body=body[:280], link=link[:200],
                                    severity=severity)
    cache.delete(unread_key(isp_id))
    transaction.on_commit(lambda: email_team(n))
    return n


def email_team(n: Notification) -> int:
    from apps.mail import services as mail
    from apps.tenancy.models import ISP

    from . import prefs

    isp = ISP.objects.filter(pk=n.isp_id).only("id", "name", "notify_prefs").first()
    if isp is None or not prefs.wants_email(isp, n.kind, n.severity):
        return 0
    sent = 0
    for to, first in prefs.recipients(isp, n.kind):
        e = mail.send(to=to, subject=n.title, title=n.title, kind=n.kind, isp_id=isp.pk, dedupe=f"notif:{n.pk}",
                      lines=[f"Hi {first}," if first else "", n.body],
                      button=("Open in Syltech", mail.link(n.link)) if n.link else None,
                      footer=f"You get this as part of {isp.name}'s team. Choose which alerts come by email in "
                             "Settings → Notifications.")
        sent += 1 if e else 0
    return sent


def unread_count(isp_id) -> int:
    """Shown on every dashboard page, polled: cached, capped (the badge shows 99+)."""
    n = cache.get(unread_key(isp_id))
    if n is None:
        n = len(Notification.objects.filter(isp_id=isp_id, read_at__isnull=True).values_list("id", flat=True)[:100])
        cache.set(unread_key(isp_id), n, UNREAD_TTL)
    return n

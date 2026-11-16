from datetime import timedelta

import httpx
from celery import shared_task
from django.db.models import F
from django.utils import timezone

from . import services
from .models import Broadcast, Message

KEEP = timedelta(days=400)
CHUNK = 200


@shared_task(name="apps.sms.deliver", bind=True, max_retries=4)
def deliver(self, message_id: int) -> str:
    out = services.deliver(message_id)
    if out == "retry":
        if self.request.retries < self.max_retries:
            raise self.retry(countdown=10 * 3 ** self.request.retries)
        Message.objects.filter(pk=message_id, status=Message.Status.QUEUED).update(
            status=Message.Status.FAILED, error="The provider couldn't be reached. Tried 5 times.")
        return "failed"
    return out


@shared_task(name="apps.sms.run_broadcast", soft_time_limit=3 * 3600, time_limit=3 * 3600 + 120)
def run_broadcast(broadcast_id: int) -> str:
    """Send a broadcast in the background: one message per phone, in chunks, reusing one connection.
    Progress is saved as it goes; when done, the team is told (in-app, and by SMS if alerts are on)."""
    from apps.notifications.services import notify

    b = Broadcast.objects.select_related("isp").filter(pk=broadcast_id, status=Broadcast.Status.QUEUED).first()
    if b is None:
        return "skipped"
    Broadcast.objects.filter(pk=b.pk).update(status=Broadcast.Status.SENDING)
    seen: set[str] = set()
    last = None
    qs = services.audience_qs(b.isp, b.audience).select_related("package").order_by("id")
    with httpx.Client(timeout=10.0, follow_redirects=False) as client:
        while True:
            page = list((qs.filter(id__gt=last) if last else qs)[:CHUNK])
            if not page:
                break
            last = page[-1].id
            for sub in page:
                if sub.phone in seen:
                    continue
                seen.add(sub.phone)
                text = services.render(b.body, services.context_for(sub, isp=b.isp))
                m = services.queue(b.isp_id, to=sub.phone, body=text, purpose="broadcast", broadcast=b, send=False,
                                   dedupe=f"b{b.pk}:{sub.phone}")
                if m is None:
                    continue
                out = services.deliver(m.pk, client=client)
                if out == "retry":  # one more go, then count it as failed
                    out = services.deliver(m.pk, client=client)
                    if out == "retry":
                        Message.objects.filter(pk=m.pk).update(status=Message.Status.FAILED,
                                                               error="The provider couldn't be reached.")
                        out = "failed"
                field = "sent" if out == "sent" else "failed"
                Broadcast.objects.filter(pk=b.pk).update(**{field: F(field) + 1})
    b.refresh_from_db()
    Broadcast.objects.filter(pk=b.pk).update(status=Broadcast.Status.DONE, finished_at=timezone.now())
    summary = f"{b.sent} sent" + (f", {b.failed} failed" if b.failed else "")
    notify(b.isp_id, kind="broadcast_done", severity="info" if not b.failed else "low",
           link="/analytics/customers?tab=broadcasts", title="Broadcast sent", body=f"{summary}. \"{b.body[:60]}…\"")
    services.alert_isp(b.isp_id, f"Syltech: your broadcast to {b.audience_label or 'customers'} is done: {summary}.",
                       dedupe=f"bdone:{b.pk}")
    return summary


@shared_task(name="apps.sms.expiry_reminders")
def expiry_reminders(limit: int = 2000) -> int:
    """Hourly: home customers whose package ends in the next 23-25 hours get a reminder (once per period)."""
    from apps.subscribers.models import Subscriber

    now = timezone.now()
    from django.db.models import Q

    # by SMS (ISP uses SMS, customer has a phone) and/or by email (customer has an address)
    reachable = (Q(isp__addons__sms=True) & ~Q(phone="")) | ~Q(email="")
    due = (Subscriber.objects.filter(kind="pppoe", is_disabled=False, expires_at__gt=now + timedelta(hours=23),
                                     expires_at__lte=now + timedelta(hours=25))
           .filter(reachable).select_related("isp", "package")[:limit])
    n = 0
    for sub in due:
        services.send_action(sub, "expiry_reminder", dedupe=f"rem:{sub.pk}:{int(sub.expires_at.timestamp())}")
        n += 1
    return n


@shared_task(name="apps.sms.prune")
def prune(batch: int = 5000) -> int:
    cutoff, done = timezone.now() - KEEP, 0
    while True:
        ids = list(Message.objects.filter(created_at__lt=cutoff).values_list("id", flat=True)[:batch])
        if not ids:
            return done
        done += Message.objects.filter(id__in=ids).delete()[0]

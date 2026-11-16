from datetime import timedelta

from celery import shared_task
from django.core.mail import EmailMultiAlternatives
from django.utils import timezone

from .models import Email


@shared_task(name="apps.mail.deliver", bind=True, max_retries=4, soft_time_limit=30, time_limit=40)
def deliver(self, email_id: int) -> str:
    e = Email.objects.filter(pk=email_id, status=Email.Status.QUEUED).first()
    if e is None:
        return "skipped"
    from django.conf import settings

    msg = EmailMultiAlternatives(e.subject, e.text, settings.DEFAULT_FROM_EMAIL, [e.to])
    if e.html:
        msg.attach_alternative(e.html, "text/html")
    try:
        msg.send(fail_silently=False)
    except Exception as exc:  # SMTP down, rejected, timeout: try again with backoff, then give up visibly
        if self.request.retries < self.max_retries:
            raise self.retry(countdown=30 * 2 ** self.request.retries) from exc
        Email.objects.filter(pk=e.pk).update(status=Email.Status.FAILED, error=str(exc)[:255])
        return "failed"
    Email.objects.filter(pk=e.pk).update(status=Email.Status.SENT, sent_at=timezone.now(), error="")
    return "sent"


@shared_task(name="apps.mail.prune")
def prune(days: int = 90, batch: int = 5000) -> int:
    cutoff = timezone.now() - timedelta(days=days)
    removed = 0
    while True:
        ids = list(Email.objects.filter(created_at__lt=cutoff).values_list("id", flat=True)[:batch])
        if not ids:
            return removed
        removed += Email.objects.filter(id__in=ids).delete()[0]

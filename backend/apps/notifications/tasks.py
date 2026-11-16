from datetime import timedelta

from celery import shared_task
from django.utils import timezone

from .models import Notification

KEEP = timedelta(days=90)


@shared_task(name="apps.notifications.prune")
def prune(batch: int = 5000) -> int:
    """Daily: drop notifications older than 90 days, in small batches."""
    cutoff, done = timezone.now() - KEEP, 0
    while True:
        ids = list(Notification.objects.filter(created_at__lt=cutoff).values_list("id", flat=True)[:batch])
        if not ids:
            return done
        done += Notification.objects.filter(id__in=ids).delete()[0]

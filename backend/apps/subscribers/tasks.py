from celery import shared_task
from django.db import transaction
from django.utils import timezone

from apps.packages.services import queue_sync
from apps.routers.models import Router

from .models import Subscriber


@shared_task(name="apps.subscribers.expire_due")
def expire_due(batch: int = 2000) -> int:
    """Every 30 s: customers whose time ran out are switched off on their routers.

    Uses a partial index (only rows not yet handled), so the cost doesn't grow with the customer base.
    Routers are marked once per batch and synced once each (one session switches off many customers).
    """
    now = timezone.now()
    with transaction.atomic():
        due = list(Subscriber.objects.select_for_update(skip_locked=True)
                   .filter(expires_at__lte=now, expired_handled_at__isnull=True)
                   .values_list("id", "isp_id", "router_id", "kind")[:batch])
        if not due:
            return 0
        Subscriber.objects.filter(pk__in=[d[0] for d in due]).update(expired_handled_at=now)
        direct = {d[2] for d in due if d[2]}
        isps_all_hotspot = {d[1] for d in due if not d[2] and d[3] == Subscriber.Kind.HOTSPOT}
        routers = Router.objects.filter(pk__in=direct) | Router.objects.filter(
            isp_id__in=isps_all_hotspot, mode__in=[Router.Mode.HOTSPOT, Router.Mode.BOTH])
        ids = list(routers.values_list("id", flat=True).distinct())
        Router.objects.filter(pk__in=ids).update(packages_changed_at=now)
        online = list(Router.objects.filter(pk__in=ids, status=Router.Status.ONLINE, enabled=True)
                      .values_list("id", flat=True))
        transaction.on_commit(lambda: queue_sync(online))
        homes = [d[0] for d in due if d[3] == Subscriber.Kind.PPPOE]
        if homes:
            transaction.on_commit(lambda: _tell_expired(homes))
    return len(due)


def _tell_expired(ids) -> None:
    """Home customers whose package just ended get the "package ended" SMS (if their ISP uses SMS)."""
    from django.db.models import Q

    from apps.sms import services as sms

    reachable = (Q(isp__addons__sms=True) & ~Q(phone="")) | ~Q(email="")
    for sub in Subscriber.objects.filter(reachable, pk__in=ids).select_related("isp", "package"):
        sms.send_action(sub, "expired", dedupe=f"exp:{sub.pk}:{int(sub.expires_at.timestamp())}")

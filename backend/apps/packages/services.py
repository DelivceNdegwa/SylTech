from django.core.cache import cache
from django.db import transaction
from django.db.models import Q
from django.utils import timezone

from apps.routers.models import Router

from .models import Package


def packages_for(router: Router) -> list[Package]:
    """Every package that belongs on this router (one query)."""
    from apps.core.demo import SAMPLE

    return list(Package.objects.filter(isp_id=router.isp_id).exclude(description=SAMPLE)
                .filter(Q(all_routers=True) | Q(routers=router)).distinct()
                .select_related("bandwidth"))


def _queued_key(router_id) -> str:
    return f"pkg-sync-queued:{router_id}"


def queue_sync(router_ids) -> None:
    """Enqueue one sync per router, skipping routers that already have one waiting."""
    from django.conf import settings

    from . import tasks

    if settings.GO_GATEWAY:  # syld syncs every router whose packages_changed_at moved (callers always bump it)
        return

    for rid in router_ids:
        if cache.add(_queued_key(rid), "1", timeout=120):
            tasks.sync_router.delay(str(rid))


def packages_changed(isp_id) -> None:
    """Call inside the write's transaction: marks the ISP's routers out of date, syncs online ones
    after commit. A full reconcile per router is cheap (an ISP has tens of profiles, not thousands).
    """
    Router.objects.filter(isp_id=isp_id).update(packages_changed_at=timezone.now())
    from apps.subscribers.portal_api import forget as forget_portal
    from apps.tenancy.models import ISP

    slug = ISP.objects.filter(pk=isp_id).values_list("slug", flat=True).first()
    if slug:
        transaction.on_commit(lambda: forget_portal(slug))
    online = list(Router.objects.filter(isp_id=isp_id, status=Router.Status.ONLINE, enabled=True)
                  .values_list("id", flat=True))
    if online:
        transaction.on_commit(lambda: queue_sync(online))


def clear_queued(router_id) -> None:
    cache.delete(_queued_key(router_id))

from celery import shared_task
from django.db.models import F, Q
from django.utils import timezone

from apps.routers import routeros
from apps.routers.models import Router
from apps.routers.tasks import router_lock
from apps.subscribers import mikrotik as subscriber_sync

from . import mikrotik, services


@shared_task(name="apps.packages.sync_router", bind=True, max_retries=30)
def sync_router(self, router_id: str) -> str:
    """Reconcile one router's package profiles and subscribers. Records when it started reading, so a change made
    while it runs leaves the router "pending" and gets its own sync."""
    services.clear_queued(router_id)  # from here on, a new change queues a fresh sync
    with router_lock(router_id) as ok:
        if not ok:  # a health check is talking to this router; try again shortly
            raise self.retry(countdown=3)
        router = Router.objects.filter(pk=router_id).first()
        if router is None or router.status != Router.Status.ONLINE:
            return "skipped"  # synced when it comes online (see pending_syncs)
        started = timezone.now()
        if router.connection == Router.Connection.DEMO:  # no device: pretend the sync went through
            Router.objects.filter(pk=router_id).update(packages_synced_at=started, package_sync_error="")
            return "demo"
        packages = services.packages_for(router)
        managed = router.package_profiles or {}
        try:
            # One session: package profiles first, then the customers that use them.
            with routeros.session(router) as api:
                problems = mikrotik.sync(router, packages, managed, api)
                Router.objects.filter(pk=router_id).update(package_profiles=managed)
                router.package_profiles = managed
                problems += subscriber_sync.sync(router, api)
        except routeros.RouterAuthFailed:
            Router.objects.filter(pk=router_id).update(
                package_sync_error="The router refused Syltech's login.")
            return "auth_failed"
        except routeros.RouterUnreachable as exc:
            Router.objects.filter(pk=router_id).update(
                package_sync_error=f"Router unreachable: {exc}"[:255])
            return "unreachable"  # stays pending; retried by pending_syncs
        finally:  # keep track of what was created even if the router dropped mid-way
            Router.objects.filter(pk=router_id).update(package_profiles=managed)
        Router.objects.filter(pk=router_id).update(packages_synced_at=started,
                                                   package_sync_error=" ".join(problems)[:255])
        return "problems" if problems else "synced"


def pending_router_ids(limit: int = 500) -> list:
    """Online routers whose profiles are out of date."""
    return list(Router.objects.filter(status=Router.Status.ONLINE, enabled=True)
                .filter(Q(packages_synced_at__isnull=True)
                        | Q(packages_synced_at__lt=F("packages_changed_at")))
                .values_list("id", flat=True)[:limit])


@shared_task(name="apps.packages.pending_syncs")
def pending_syncs() -> int:
    """Every minute: catch routers that came online or missed a sync."""
    ids = pending_router_ids()
    services.queue_sync(ids)
    return len(ids)

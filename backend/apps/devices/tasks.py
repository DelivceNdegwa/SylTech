"""Live collector: once a minute, read who's online on every router that's up (one task per router)."""

from datetime import timedelta

from celery import shared_task
from django.core.cache import cache
from django.utils import timezone

from apps.routers import routeros
from apps.routers.models import Router
from apps.routers.tasks import router_lock

from . import demo, live, speedtest  # noqa: F401  (speedtest: its router tasks register with Celery)
from .models import CustomerIssue
from .reader import read_live


@shared_task(name="apps.devices.collect_all")
def collect_all() -> int:
    """Every minute: fan out one collection per online router; every 5 minutes, the paid-but-offline sweep."""
    ids = list(Router.objects.filter(status=Router.Status.ONLINE, enabled=True).values_list("id", flat=True))
    for rid in ids:
        collect_router.delay(str(rid))
    if cache.add("live:paid-offline-sweep", 1, timeout=290):
        sweep_paid_offline.delay()
    return len(ids)


@shared_task(bind=True, name="apps.devices.collect_router", soft_time_limit=40, time_limit=50, max_retries=4)
def collect_router(self, router_id: str) -> str:
    router = Router.objects.filter(pk=router_id, enabled=True).only(
        "id", "isp_id", "name", "site", "status", "connection", "host", "vpn_ip", "api_port", "api_username",
        "api_password_enc").first()
    if router is None or router.status != Router.Status.ONLINE:
        return "skipped"
    if router.connection == Router.Connection.DEMO:
        # pretend it has been watched for a while, so the screens look like a running network
        cache.add(live._since_key(router.pk), timezone.now().timestamp() - 3 * 3600, 86400)
        live.ingest(router, demo.readings(router))
        return "demo"
    with router_lock(router_id, ttl=45) as ok:
        if not ok:
            # a sync or health check has the router (they start on the same minute): try again in a few seconds,
            # or a router that syncs every minute would never be read and everyone on it would look offline
            if self.request.retries < self.max_retries:
                raise self.retry(countdown=7)
            return "busy"
        try:
            with routeros.session(router) as api:
                readings = read_live(api)
        except (routeros.RouterUnreachable, routeros.RouterAuthFailed, OSError):
            return "unreachable"  # the health check decides whether it's offline
    live.ingest(router, readings)
    return "ok"


@shared_task(name="apps.devices.sweep_paid_offline")
def sweep_paid_offline() -> dict:
    return live.paid_offline()


@shared_task(name="apps.devices.prune")
def prune(days: int = 180, batch: int = 5000) -> int:
    """Closed issues older than six months go; open ones stay however old they are."""
    cutoff = timezone.now() - timedelta(days=days)
    removed = 0
    while True:
        ids = list(CustomerIssue.objects.filter(ended_at__lt=cutoff).values_list("id", flat=True)[:batch])
        if not ids:
            return removed
        removed += CustomerIssue.objects.filter(id__in=ids).delete()[0]

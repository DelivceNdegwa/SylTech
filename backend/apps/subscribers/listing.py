"""Which ISPs the public provider search may show.

An ISP is listed only when a customer who finds it can actually buy: it is active, has at least one router
switched on, and has a payment method set up (in production that must be a live account, not sandbox).
ISPs whose routers are all down right now are hidden unless Platform → Site content says otherwise.

Bounded: a fixed number of queries for any number of candidate ISPs.
"""

from django.conf import settings
from django.core.cache import cache
from django.db.models import Count, Q

DIRECTORY_KEY = "portal:directory"


def show_unhealthy() -> bool:
    v = cache.get(DIRECTORY_KEY)
    if v is None:
        from apps.content.models import Directory

        v = Directory.get().show_unhealthy
        cache.set(DIRECTORY_KEY, v, 300)
    return v


def forget_directory() -> None:
    cache.delete(DIRECTORY_KEY)


def listable(isp_ids) -> set:
    """The subset of these ISPs the public may see."""
    from apps.payments.models import KopoKopoConfig, MpesaConfig, PaymentProfile
    from apps.routers.models import Router

    ids = set(isp_ids)
    if not ids:
        return set()
    routers = {r["isp_id"]: r for r in Router.objects.filter(isp_id__in=ids, enabled=True).values("isp_id").annotate(
        n=Count("id"), up=Count("id", filter=Q(status=Router.Status.ONLINE)))}
    unhealthy_ok = show_unhealthy()
    ids = {i for i in ids if i in routers and (unhealthy_ok or routers[i]["up"] > 0)}
    if not ids:
        return set()
    gateway = dict(PaymentProfile.objects.filter(isp_id__in=ids).values_list("isp_id", "gateway"))
    live_only = not settings.DEBUG  # development lists sandbox (demo) accounts too
    ok = set()
    for model, name in ((MpesaConfig, "mpesa"), (KopoKopoConfig, "kopokopo")):
        qs = model.objects.filter(isp_id__in=ids)
        if live_only:
            qs = qs.filter(environment="production")
        for cfg in qs:
            if gateway.get(cfg.isp_id, "mpesa") == name and cfg.ready:
                ok.add(cfg.isp_id)
    return ok

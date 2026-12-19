"""Which ISPs the public provider search may show.

An ISP is listed only when a customer who finds it can actually buy: it is active, has at least one router
switched on, and has a payment method set up. While Syltech's payments for that gateway are in test mode (staging,
pilots: prompts charge KES 1) a sandbox account counts; in live mode only a production account does.
ISPs whose routers are all down right now are hidden unless Platform → Site content says otherwise.

Bounded: a fixed number of queries for any number of candidate ISPs.
"""

from django.conf import settings
from django.core.cache import cache
from django.db.models import Count, Q

DIRECTORY_KEY = "portal:directory"


def _directory() -> dict:
    v = cache.get(DIRECTORY_KEY)
    if not isinstance(v, dict):
        from apps.content.models import Directory

        d = Directory.get()
        v = {"show_unhealthy": d.show_unhealthy, "list_without_payments": d.list_without_payments}
        cache.set(DIRECTORY_KEY, v, 300)
    return v


def show_unhealthy() -> bool:
    return _directory()["show_unhealthy"]


def without_payments() -> bool:
    """Platform setting: ISPs appear on the map before they've connected M-Pesa."""
    return _directory()["list_without_payments"]


def forget_directory() -> None:
    from apps.core import syld

    cache.delete(DIRECTORY_KEY)
    syld.forget("directory")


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
    if without_payments():
        return ids
    gateway = dict(PaymentProfile.objects.filter(isp_id__in=ids).values_list("isp_id", "gateway"))
    from apps.security import mode

    ok = set()
    for model, name in ((MpesaConfig, "mpesa"), (KopoKopoConfig, "kopokopo")):
        qs = model.objects.filter(isp_id__in=ids)
        if not settings.DEBUG and not mode.is_test(name):  # live payments need a live account
            qs = qs.filter(environment="production")
        for cfg in qs:
            if gateway.get(cfg.isp_id, "mpesa") == name and cfg.takes_payments:
                ok.add(cfg.isp_id)
    return ok


SHORT = {
    "active": "your Syltech account isn't active",
    "router": "no router is switched on",
    "pin": "no router has its location pinned",
    "payments": "payments aren't connected with a live account",
    "online": "no router is online right now",
}


def status(isp) -> dict:
    """Why an ISP is or isn't shown to customers (the dashboard's 'Can customers find you?')."""
    from apps.payments.models import KopoKopoConfig, MpesaConfig, PaymentProfile
    from apps.routers.models import Router
    from apps.security import mode

    routers = Router.objects.filter(isp=isp, enabled=True)
    gateway = PaymentProfile.objects.filter(isp=isp).values_list("gateway", flat=True).first() or "mpesa"
    cfg = (MpesaConfig if gateway == "mpesa" else KopoKopoConfig).objects.filter(isp=isp).first()
    live_needed = not settings.DEBUG and not mode.is_test(gateway)
    checks = [
        {"key": "active", "ok": isp.status == isp.Status.ACTIVE, "label": "Your Syltech account is active",
         "href": "/settings/billing"},
        {"key": "router", "ok": routers.exists(), "label": "At least one router is switched on", "href": "/routers"},
        {"key": "pin", "ok": routers.filter(latitude__isnull=False).exists(),
         "label": "A router has its location pinned (customers search by where they are)", "href": "/routers"},
        {"key": "payments", "ok": without_payments() or bool(
            cfg and cfg.takes_payments and (not live_needed or cfg.environment == "production")),
         "label": "Payments are connected" + (" with a live (production) account; sandbox keys count only while "
                                              "Syltech's payments are in test mode" if live_needed else ""),
         "href": "/settings/payments"},
    ]
    if not show_unhealthy():
        checks.append({"key": "online", "ok": routers.filter(status=Router.Status.ONLINE).exists(),
                       "label": "At least one router is online right now", "href": "/routers"})
    listed = all(c["ok"] for c in checks)
    unhealthy_ok = show_unhealthy()

    def why_not(r) -> str:
        if not r["enabled"]:
            return "Switched off"
        if r["latitude"] is None:
            return "No location pinned"
        if not unhealthy_ok and r["status"] != Router.Status.ONLINE:
            return "Offline right now: it shows again when it's back"
        if not listed:
            todo = next(c for c in checks if not c["ok"])
            short = SHORT.get(todo["key"], todo["label"])
            if todo["key"] == "payments" and not live_needed:
                short = "payments aren't connected"
            return "Your account isn't listed yet: " + short
        return ""

    per_router = [{"id": str(r["id"]), "name": r["name"], "visible": not why_not(r), "reason": why_not(r)}
                  for r in Router.objects.filter(isp=isp).values("id", "name", "enabled", "latitude", "status")
                  .order_by("name")[:500]]
    return {"listed": listed, "checks": checks, "portal": f"/portal/{isp.slug}", "routers": per_router,
            "visible_routers": sum(r["visible"] for r in per_router)}

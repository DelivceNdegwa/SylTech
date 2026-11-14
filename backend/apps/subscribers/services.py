import secrets
import string
from decimal import Decimal

from django.db import IntegrityError, transaction
from django.utils import timezone

from apps.audit import services as audit
from apps.core.errors import ApiError, Conflict
from apps.packages.models import Package
from apps.packages.services import queue_sync
from apps.routers.models import Router

from .models import Subscriber, Subscription

PASSWORD_ALPHABET = "".join(c for c in string.ascii_letters + string.digits if c not in "0OolI1")


def new_password(n: int = 10) -> str:
    return "".join(secrets.choice(PASSWORD_ALPHABET) for _ in range(n))


def routers_for(sub: Subscriber):
    """Routers that carry this subscriber (ids). Hotspot without a router = every hotspot router."""
    if sub.router_id:
        return [sub.router_id]
    if sub.kind == Subscriber.Kind.HOTSPOT:
        return list(Router.objects.filter(isp_id=sub.isp_id, mode__in=[Router.Mode.HOTSPOT, Router.Mode.BOTH])
                    .values_list("id", flat=True))
    return []


def changed(sub: Subscriber, extra_router_ids=()) -> None:
    """Mark the subscriber's routers out of date; sync the online ones after commit (debounced)."""
    ids = set(routers_for(sub)) | {r for r in extra_router_ids if r}
    if not ids:
        return
    Router.objects.filter(pk__in=ids).update(packages_changed_at=timezone.now())
    online = list(Router.objects.filter(pk__in=ids, status=Router.Status.ONLINE).values_list("id", flat=True))
    if online:
        transaction.on_commit(lambda: queue_sync(online))


def _conflict(exc: IntegrityError, kind: str):
    if "username" in str(exc):
        return Conflict("Another customer already uses this username.", code="username_taken",
                        details={"field": "username"})
    if kind == Subscriber.Kind.HOTSPOT:
        return Conflict("This device is already registered.", code="mac_taken", details={"field": "mac_address"})
    return Conflict("Duplicate customer.", code="duplicate")


def save(sub: Subscriber, *, password: str | None = None, request=None, previous_router_id=None,
         creating: bool = False) -> Subscriber:
    try:
        with transaction.atomic():
            if password:
                sub.password = password
            sub.save()
            audit.record("subscriber.created" if creating else "subscriber.updated", request=request,
                         isp=sub.isp, target=sub, payload={"kind": sub.kind, "login": sub.login_name})
            changed(sub, extra_router_ids=[previous_router_id])
    except IntegrityError as exc:
        raise _conflict(exc, sub.kind) from None
    return sub


def assign_package(sub: Subscriber, package: Package, *, source=Subscription.Source.MANUAL, price=None,
                   payment=None, user=None, request=None, now=None) -> Subscription:
    """Give the subscriber a package. If they still have time left, the new period starts when it
    ends (renewing early never loses days); otherwise it starts now."""
    if package.kind != sub.kind:
        raise ApiError(f"That's a {package.get_kind_display()} package; this customer is {sub.get_kind_display()}.",
                       code="validation_error", details={"field": "package_id"})
    now = now or timezone.now()
    with transaction.atomic():
        sub = Subscriber.objects.select_for_update().get(pk=sub.pk)
        start = sub.expires_at if sub.expires_at and sub.expires_at > now and sub.package_id == package.pk else now
        end = package.expires_at(start)
        period = Subscription.objects.create(
            isp_id=sub.isp_id, subscriber=sub, package=package, package_name=package.name,
            price=Decimal(price if price is not None else package.price), starts_at=start, expires_at=end,
            source=source, payment=payment, created_by=user)
        sub.package, sub.expires_at, sub.expired_handled_at = package, end, None
        sub.save(update_fields=["package", "expires_at", "expired_handled_at", "updated_at"])
        audit.record("subscriber.package_assigned", request=request, actor=user, isp=sub.isp, target=sub,
                     payload={"package": package.name, "source": source, "until": end.isoformat()})
        changed(sub)
    return period


def set_disabled(sub: Subscriber, disabled: bool, request=None) -> Subscriber:
    sub.is_disabled = disabled
    sub.save(update_fields=["is_disabled", "updated_at"])
    audit.record("subscriber.disabled" if disabled else "subscriber.enabled", request=request, isp=sub.isp,
                 target=sub, payload={"login": sub.login_name})
    changed(sub)
    return sub


def delete(sub: Subscriber, request=None) -> None:
    router_ids = routers_for(sub)
    with transaction.atomic():
        audit.record("subscriber.deleted", request=request, isp=sub.isp, target=sub,
                     payload={"kind": sub.kind, "login": sub.login_name})
        sub.delete()
        if router_ids:
            Router.objects.filter(pk__in=router_ids).update(packages_changed_at=timezone.now())
            online = list(Router.objects.filter(pk__in=router_ids, status=Router.Status.ONLINE)
                          .values_list("id", flat=True))
            transaction.on_commit(lambda: queue_sync(online))

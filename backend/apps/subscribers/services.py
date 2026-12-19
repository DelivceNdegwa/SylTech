import secrets
import string
from datetime import timedelta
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
    """Routers that carry this subscriber (ids). PPPoE: every PPPoE router. Hotspot without a router = every
    hotspot router."""
    if sub.kind == Subscriber.Kind.PPPOE:
        return list(Router.objects.filter(isp_id=sub.isp_id, mode__in=[Router.Mode.PPPOE, Router.Mode.BOTH])
                    .values_list("id", flat=True))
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
    online = list(Router.objects.filter(pk__in=ids, status=Router.Status.ONLINE, enabled=True)
                  .values_list("id", flat=True))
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


MAX_EXPIRY_AHEAD = timedelta(days=2 * 365)


def set_expiry(sub: Subscriber, expires_at, *, reason: str = "", user=None, request=None, now=None) -> Subscriber:
    """Staff set exactly when this customer's service ends (a goodwill extension, a correction, or ending it now).
    The current period is updated too, the routers re-sync (extending reconnects an expired customer; a time in
    the past ends the service at once via the expiry sweep), and the change is audited with the reason."""
    now = now or timezone.now()
    if expires_at > now + MAX_EXPIRY_AHEAD:
        raise ApiError("Pick a date within the next two years.", code="validation_error",
                       details={"field": "expires_at"})
    with transaction.atomic():
        sub = Subscriber.objects.select_for_update().get(pk=sub.pk)
        if sub.package_id is None:
            raise ApiError("Give this customer a package first; then you can change when it ends.",
                           code="no_package")
        before = sub.expires_at
        sub.expires_at, sub.expired_handled_at = expires_at, None  # past: the sweep ends it now
        sub.save(update_fields=["expires_at", "expired_handled_at", "updated_at"])
        period = sub.subscriptions.order_by("-starts_at", "-created_at").first()
        if period is not None:
            Subscription.objects.filter(pk=period.pk).update(expires_at=expires_at)
        audit.record("subscriber.expiry_changed", request=request, actor=user, isp=sub.isp, target=sub,
                     payload={"from": before.isoformat() if before else None, "to": expires_at.isoformat(),
                              "reason": reason[:200]})
        changed(sub)
    if expires_at <= now:
        from django.conf import settings

        from .tasks import expire_due

        if not settings.GO_GATEWAY:  # syld's expiry loop ends it within seconds
            transaction.on_commit(lambda: expire_due.delay())
    return sub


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
            online = list(Router.objects.filter(pk__in=router_ids, status=Router.Status.ONLINE, enabled=True)
                          .values_list("id", flat=True))
            transaction.on_commit(lambda: queue_sync(online))


def fulfil_payment(tx) -> None:
    """A customer's M-Pesa payment arrived: give them the package they paid for (exactly once)."""
    meta = tx.meta or {}
    sub = Subscriber.objects.filter(isp_id=tx.isp_id, pk=meta.get("subscriber_id")).first()
    package = Package.objects.filter(isp_id=tx.isp_id, pk=meta.get("package_id")).first()
    if sub is None or package is None:
        raise ValueError("Paid, but the customer or package no longer exists. Assign it manually.")
    if Subscription.objects.filter(payment=tx).exists():
        return
    assign_package(sub, package, source=Subscription.Source.PAYMENT, price=tx.amount, payment=tx)

    def text():  # after the package is saved: tell the customer (if the ISP uses SMS)
        from apps.payments.services import kes
        from apps.sms import services as sms

        fresh = Subscriber.objects.select_related("isp", "package").get(pk=sub.pk)
        sms.send_action(fresh, "payment_received", dedupe=f"pay:{tx.pk}", amount=kes(tx.amount),
                        receipt=tx.receipt or "")
    transaction.on_commit(text)


# ---- vouchers ------------------------------------------------------------------------------------

MAX_BATCH = 1000
CODE_LENGTH = 8


def vouchers_enabled(isp) -> None:
    if not (isp.addons or {}).get("vouchers"):
        raise ApiError("Vouchers are off for your business. Switch them on in Settings → General.",
                       code="vouchers_disabled")


def create_batch(*, isp, package: Package, count: int, name: str, valid_until=None, user=None, request=None,
                 purpose: str = "sale", unit_price=None, issued_to: str = "", note: str = ""):
    from .models import VOUCHER_ALPHABET, Voucher, VoucherBatch

    vouchers_enabled(isp)
    if valid_until is not None and valid_until <= timezone.now():
        raise ApiError("The use-by time must be in the future.", code="validation_error",
                       details={"field": "valid_until"})
    if not 1 <= count <= MAX_BATCH:
        raise ApiError(f"Make between 1 and {MAX_BATCH} codes at a time.", code="validation_error",
                       details={"field": "count"})
    with transaction.atomic():
        from apps.payments.models import normalize_phone

        batch = VoucherBatch.objects.create(isp=isp, name=name, package=package, count=count,
                                            valid_until=valid_until, created_by=user, purpose=purpose,
                                            unit_price=unit_price, issued_to=issued_to[:120], note=note[:255],
                                            for_phone=(normalize_phone(issued_to) or "") if count == 1 else "")
        existing = set()
        made: list[str] = []
        while len(made) < count:  # 31^8 ≈ 850 billion codes: collisions are rare; re-draw any that happen
            need = count - len(made)
            drawn = {"".join(secrets.choice(VOUCHER_ALPHABET) for _ in range(CODE_LENGTH)) for _ in range(need)}
            existing |= set(Voucher.objects.filter(isp=isp, code__in=drawn).values_list("code", flat=True))
            made += [c for c in drawn if c not in existing and c not in made][:need]
        Voucher.objects.bulk_create([Voucher(isp=isp, batch=batch, code=c, package=package) for c in made],
                                    batch_size=500)
        audit.record("vouchers.batch_created", request=request, actor=user, isp=isp, target=batch,
                     payload={"package": package.name, "count": count, "purpose": purpose,
                              "unit_price": str(unit_price) if unit_price is not None else None,
                              "issued_to": issued_to, "note": note})
    return batch


def normalize_code(raw: str) -> str:
    return (raw or "").strip().upper().replace("-", "").replace(" ", "")


def redeem(*, isp, code: str, subscriber: Subscriber, user=None, request=None):
    """Use a voucher for a customer. Each code works once; checked and used in one locked step."""
    from .models import Voucher

    vouchers_enabled(isp)
    with transaction.atomic():
        v = (Voucher.objects.select_for_update().select_related("batch", "package")
             .filter(isp=isp, code=normalize_code(code)).first())
        if v is None:
            raise ApiError("That code doesn't exist. Check it and try again.", code="voucher_invalid",
                           details={"field": "code"})
        if v.status == Voucher.Status.USED:
            raise ApiError("That code has already been used.", code="voucher_used", details={"field": "code"})
        if v.status == Voucher.Status.VOID or (v.batch.valid_until and v.batch.valid_until < timezone.now()):
            raise ApiError("That code is no longer valid.", code="voucher_expired", details={"field": "code"})
        if v.package.kind != subscriber.kind:
            raise ApiError(f"That code is for {v.package.get_kind_display()} customers.", code="voucher_wrong_kind",
                           details={"field": "code"})
        price = v.batch.unit_price if v.batch.unit_price is not None else v.package.price
        period = assign_package(subscriber, v.package, source=Subscription.Source.VOUCHER, price=price,
                                user=user, request=request)
        v.status, v.used_by, v.used_at = Voucher.Status.USED, subscriber, timezone.now()
        v.save(update_fields=["status", "used_by", "used_at", "updated_at"])
    return period


def link_device(sub: Subscriber, mac: str) -> None:
    """A customer staff added without their device's MAC: the first device they sign in on becomes theirs, so the
    Wi-Fi knows it next time (welcome back, buying from it). The device moves over from an older account only when
    that account's package isn't running (e.g. the phone once bought an hour on its own); never from a live one."""
    from .models import normalize_mac

    m = normalize_mac(mac)
    if sub.mac_address or not m:
        return
    holder = (Subscriber.objects.filter(isp_id=sub.isp_id, kind=Subscriber.Kind.HOTSPOT, mac_address=m)
              .exclude(pk=sub.pk).first())
    if holder is not None and holder.online_allowed:
        return
    try:
        with transaction.atomic():
            if holder is not None:
                Subscriber.objects.filter(pk=holder.pk, mac_address=m).update(mac_address="")
                audit.record("subscriber.device_moved", isp=sub.isp, target=holder,
                             payload={"mac": m, "to": str(sub.pk)})
            if Subscriber.objects.filter(pk=sub.pk, mac_address="").update(mac_address=m):
                sub.mac_address = m
                audit.record("subscriber.device_linked", isp=sub.isp, target=sub, payload={"mac": m})
    except IntegrityError:  # the same device signing in to two names at once
        pass

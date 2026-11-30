"""Money paid straight to the ISP's paybill (no prompt): find the customer, add it to their credit, renew.

How a customer pays: Lipa na M-Pesa → Paybill → the ISP's number → account = their PPPoE username or hotspot
login code (or the phone number on their account) → amount. The amount goes into their credit; while the credit
covers their package, the package renews (paying for three months renews three times). What's left stays as credit.

When nobody matches the account typed, the payment waits under Payments as "needs a customer" and the
ISP assigns it. Money is never dropped.
"""

import re
from decimal import Decimal

from django.db import transaction

from apps.audit import services as audit

from .models import Subscriber, Subscription

MAX_PERIODS = 12  # a year in advance at most from one payment; the rest stays as credit


def _clean(account: str) -> str:
    return re.sub(r"\s+", "", account or "").lower()


def find(isp_id, account: str) -> Subscriber | None:
    """The customer an account number points at: PPPoE username or hotspot login code first, then the phone on
    their account."""
    from apps.payments.models import normalize_phone

    acc = _clean(account)
    if not acc:
        return None
    sub = (Subscriber.objects.filter(isp_id=isp_id, username__iexact=acc)
           .order_by("-kind").first())  # pppoe before hotspot, should a username differ from a code only by case
    if sub is not None:
        return sub
    phone = normalize_phone(acc)
    if phone:
        matches = list(Subscriber.objects.filter(isp_id=isp_id, phone=phone).order_by("kind", "-created_at")[:2])
        # one person can't be guessed between two accounts with the same phone: leave it for the ISP
        if len(matches) == 1 or (matches and matches[0].kind == Subscriber.Kind.PPPOE != matches[1].kind):
            return matches[0]
    return None


TEST_ACCOUNT = "SYLTECHTEST"  # the "Test till/paybill payments" check: recorded, never credited to anyone


def apply(tx) -> None:
    """Fulfilment for paybill/till payments (registered in apps.py). Runs once per payment."""
    from apps.payments.services import match_direct

    if str((tx.meta or {}).get("account", "")).strip().upper() == TEST_ACCOUNT:
        tx.meta = {**(tx.meta or {}), "test": True}
        tx.save(update_fields=["meta"])
        return
    matched = match_direct(tx)  # a hotspot customer waiting at the sign-in page for this payment
    if matched is not None:
        tx.meta = {**(tx.meta or {}), "for_payment": str(matched.pk)}
        tx.save(update_fields=["meta"])
        return
    sub = find(tx.isp_id, (tx.meta or {}).get("account", ""))
    if sub is None:
        tx.meta = {**(tx.meta or {}), "needs_customer": True}
        tx.save(update_fields=["meta"])
        return
    credit(tx, sub)


def credit(tx, sub: Subscriber, user=None, request=None) -> dict:
    """Add the payment to the customer's credit, then renew their package as many times as it covers."""
    from .services import assign_package

    with transaction.atomic():
        sub = Subscriber.objects.select_for_update(of=("self",)).get(pk=sub.pk)  # lock the customer only
        balance = sub.credit + tx.amount
        renewed = 0
        pkg = sub.package
        price = Decimal(pkg.price) if pkg is not None else Decimal(0)
        while pkg is not None and price > 0 and balance >= price and renewed < MAX_PERIODS:
            assign_package(sub, pkg, source=Subscription.Source.PAYMENT, price=price, payment=tx, user=user)
            balance -= price
            renewed += 1
        Subscriber.objects.filter(pk=sub.pk).update(credit=balance)
        tx.meta = {**(tx.meta or {}), "subscriber_id": str(sub.pk), "renewed": renewed, "credit_after": str(balance),
                   "needs_customer": False}
        tx.save(update_fields=["meta"])
        if user is not None:
            audit.record("payments.paybill_assigned", request=request, actor=user, isp=sub.isp, target=sub,
                         payload={"receipt": tx.receipt, "amount": str(tx.amount), "renewed": renewed})

        def text():  # tell the customer what their money did (if the ISP uses SMS)
            from apps.payments.services import kes
            from apps.sms import services as sms

            fresh = Subscriber.objects.select_related("isp", "package").get(pk=sub.pk)
            sms.send_action(fresh, "payment_received", dedupe=f"pay:{tx.pk}", amount=kes(tx.amount),
                            receipt=tx.receipt or "")
        transaction.on_commit(text)
    return {"renewed": renewed, "credit": balance}


def assign(tx, sub: Subscriber, user=None, request=None) -> dict:
    """The ISP says whose payment this is (the account number didn't match anyone)."""
    from apps.payments.models import MpesaTransaction

    with transaction.atomic():
        tx = MpesaTransaction.objects.select_for_update().get(pk=tx.pk)
        if not (tx.meta or {}).get("needs_customer"):
            from apps.core.errors import ApiError

            raise ApiError("This payment already belongs to a customer.", code="already_assigned")
        return credit(tx, sub, user=user, request=request)


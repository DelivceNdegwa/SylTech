import calendar
from datetime import date, datetime, time, timedelta
from decimal import Decimal

from django.db import IntegrityError, transaction
from django.utils import timezone

from apps.audit import services as audit
from apps.core.errors import ApiError
from apps.tenancy import tariff
from apps.tenancy.models import ISP

from .models import Invoice, InvoiceEntry

DUE_AFTER_DAYS = 7  # due a week after the month ends


def month_bounds(d: date) -> tuple[date, date]:
    start = d.replace(day=1)
    return start, start.replace(day=calendar.monthrange(d.year, d.month)[1])


def _band(b) -> str:
    if b is None:
        return ""
    return f"{max(1, b.start)}+" if b.up_to is None else f"{max(1, b.start)}–{b.up_to}"


def _number(isp: ISP, start: date) -> str:
    n = Invoice.objects.filter(period_start=start).count() + 1
    return f"SYL-{start:%Y-%m}-{n:04d}"


def _sms(inv: Invoice) -> tuple[int, Decimal, Decimal]:
    """SMS parts the ISP sent through Syltech this month (customer messages and broadcasts; alerts to the ISP
    and tests are free) and Syltech's fee for them. One indexed aggregate."""
    from django.db.models import Sum

    from apps.sms.models import Message, Pricing

    tz = timezone.get_current_timezone()
    start = datetime.combine(inv.period_start, time.min, tz)
    end = datetime.combine(inv.period_end + timedelta(days=1), time.min, tz)
    units = Message.objects.filter(isp_id=inv.isp_id, status="sent", sent_at__gte=start, sent_at__lt=end,
                                   purpose__in=["action", "broadcast"]).aggregate(n=Sum("units"))["n"] or 0
    rate = Pricing.objects.filter(pk=1).values_list("fee_per_unit", flat=True).first() or Decimal(0)
    return units, rate, (rate * units).quantize(Decimal("0.01"))


def _staff(inv: Invoice) -> tuple[int, Decimal, Decimal]:
    """Team add-on: active staff besides the owner, at the monthly rate. Nothing while the add-on is off."""
    from apps.tenancy.models import Membership

    from .models import AddonPricing

    isp = inv.isp
    if not (isp.addons or {}).get("team"):
        return 0, Decimal(0), Decimal(0)
    n = Membership.objects.filter(isp_id=inv.isp_id, is_active=True).exclude(role="owner").count()
    rate = AddonPricing.objects.filter(pk=1).values_list("staff_monthly_fee", flat=True).first() or Decimal(0)
    return n, rate, (rate * n).quantize(Decimal("0.01"))


def _price(inv: Invoice, counts: dict | None = None) -> None:
    counts = counts or tariff.active_counts([inv.isp_id])[inv.isp_id]
    b = tariff.bill(counts)
    inv.pppoe_count, inv.pppoe_fee, inv.pppoe_band = counts["pppoe"], b["pppoe"]["fee"], _band(b["pppoe"]["band"])
    inv.hotspot_count, inv.hotspot_fee = counts["hotspot"], b["hotspot"]["fee"]
    inv.hotspot_band = _band(b["hotspot"]["band"])
    inv.sms_units, inv.sms_rate, inv.sms_fee = _sms(inv)  # only priced while accruing and at close
    inv.staff_count, inv.staff_rate, inv.staff_fee = _staff(inv)
    inv.amount, inv.currency = b["monthly_fee"] + inv.sms_fee + inv.staff_fee, b["currency"]


def current_invoice(isp: ISP, today: date | None = None) -> Invoice:
    """This month's (accruing) invoice, created on first use and re-priced from live counts."""
    today = today or timezone.localdate()
    start, end = month_bounds(today)
    inv = Invoice.objects.filter(isp=isp, period_start=start).first()
    if inv is None:
        for _ in range(3):  # invoice numbers are sequential per month; retry on a clash
            try:
                with transaction.atomic():
                    inv = Invoice(isp=isp, period_start=start, period_end=end,
                                  due_date=end + timedelta(days=DUE_AFTER_DAYS), number=_number(isp, start))
                    _price(inv)
                    inv.save()
                    break
            except IntegrityError:
                inv = Invoice.objects.filter(isp=isp, period_start=start).first()
                if inv:
                    break
    if inv.status == Invoice.Status.ACCRUING:
        _price(inv)
        Invoice.objects.filter(pk=inv.pk).update(
            pppoe_count=inv.pppoe_count, pppoe_fee=inv.pppoe_fee, pppoe_band=inv.pppoe_band,
            hotspot_count=inv.hotspot_count, hotspot_fee=inv.hotspot_fee, hotspot_band=inv.hotspot_band,
            sms_units=inv.sms_units, sms_rate=inv.sms_rate, sms_fee=inv.sms_fee,
            staff_count=inv.staff_count, staff_rate=inv.staff_rate, staff_fee=inv.staff_fee,
            amount=inv.amount, updated_at=timezone.now())
    return inv


def close(inv: Invoice, now=None) -> Invoice:
    """Month over: freeze the amount from the final counts. Nothing owed = paid straight away."""
    now = now or timezone.now()
    with transaction.atomic():
        inv = Invoice.objects.select_for_update().get(pk=inv.pk)
        if inv.status != Invoice.Status.ACCRUING:
            return inv
        _price(inv)
        inv.closed_at = now
        old = inv.status
        inv.status = Invoice.Status.PAID if inv.amount <= 0 else Invoice.Status.DUE
        if inv.status == Invoice.Status.PAID:
            inv.paid_at = now
        elif inv.amount_paid > 0:  # paid early (e.g. to end a free trial)
            _settle(inv)
        inv.save()
        InvoiceEntry.objects.create(invoice=inv, kind=InvoiceEntry.Kind.STATUS, from_status=old, to_status=inv.status,
                                    reason="Month closed; amount fixed from active customers.")
        if inv.status == Invoice.Status.DUE:
            from apps.notifications.services import notify

            notify(inv.isp_id, kind="invoice_due", link="/settings/billing",
                   title=f"Your {inv.period_start:%B} Syltech invoice is ready",
                   body=f"Invoice {inv.number}: KES {inv.amount:,.2f}, due {inv.due_date:%-d %B}. "
                        "Pay by M-Pesa from Settings → Billing.")
    return inv


def roll(today: date | None = None) -> dict:
    """Hourly: open this month's invoice for every active ISP and close last month's."""
    today = today or timezone.localdate()
    opened = closed = 0
    for isp in ISP.objects.filter(status=ISP.Status.ACTIVE).only("id"):
        if not Invoice.objects.filter(isp=isp, period_start=today.replace(day=1)).exists():
            current_invoice(isp, today)
            opened += 1
    for inv in Invoice.objects.filter(status=Invoice.Status.ACCRUING, period_end__lt=today):
        close(inv)
        closed += 1
    return {"opened": opened, "closed": closed}


def payable(inv: Invoice) -> bool:
    """Open invoices; and, for an ISP that has never paid (free trial), this month's invoice early, so a trial
    that has ended can be unlocked by paying."""
    if inv.status in Invoice.OPEN:
        return True
    return inv.status == Invoice.Status.ACCRUING and inv.isp.paid_at is None


def _settle(inv: Invoice) -> None:
    if inv.status in (Invoice.Status.REVERSED, Invoice.Status.ACCRUING):  # accruing: settled when the month closes
        return
    if inv.amount_paid >= inv.amount and inv.amount > 0:
        inv.status, inv.paid_at = Invoice.Status.PAID, inv.paid_at or timezone.now()
    elif inv.amount_paid > 0:
        inv.status = Invoice.Status.PARTIALLY_PAID
    elif inv.status in (Invoice.Status.PAID, Invoice.Status.PARTIALLY_PAID):
        inv.status = Invoice.Status.DUE


def record_payment(inv: Invoice, *, amount: Decimal, method: str, reference: str = "", tx=None, actor=None,
                   reason: str = "", request=None) -> InvoiceEntry:
    if amount <= 0:
        raise ApiError("Enter an amount above zero.", code="validation_error", details={"field": "amount"})
    with transaction.atomic():
        inv = Invoice.objects.select_for_update().get(pk=inv.pk)
        if not payable(inv):
            raise ApiError("This invoice isn't open for payment.", code="invoice_not_open")
        entry = InvoiceEntry.objects.create(invoice=inv, kind=InvoiceEntry.Kind.PAYMENT, amount=amount, method=method,
                                            reference=reference[:64], payment=tx, actor=actor, reason=reason[:255])
        old = inv.status
        inv.amount_paid += amount
        inv.status_reason = ""
        _settle(inv)
        inv.save()
        if inv.isp.paid_at is None:  # the first payment to Syltech ends the free trial (and lifts a trial lock)
            from apps.tenancy.services import mark_paid

            mark_paid(inv.isp, actor=actor, reason=f"invoice {inv.number}")
        audit.record("invoice.payment_recorded", request=request, actor=actor, isp=inv.isp, target=inv,
                     payload={"amount": str(amount), "method": method, "reference": reference, "from": old,
                              "to": inv.status})
        from apps.notifications.services import notify

        left = inv.balance
        notify(inv.isp_id, kind="invoice_paid", link="/settings/billing",
               title=f"Payment received for invoice {inv.number}",
               body=f"KES {amount:,.2f} received{f' ({reference})' if reference else ''}. "
                    + ("The invoice is fully paid. Thank you." if left <= 0 else f"KES {left:,.2f} still to pay."))
    return entry


def reverse_payment(entry: InvoiceEntry, *, reason: str, actor, request=None) -> InvoiceEntry:
    if not reason.strip():
        raise ApiError("Say why the payment is being reversed.", code="validation_error", details={"field": "reason"})
    with transaction.atomic():
        inv = Invoice.objects.select_for_update().get(pk=entry.invoice_id)
        if entry.kind != InvoiceEntry.Kind.PAYMENT or InvoiceEntry.objects.filter(
                invoice=inv, kind=InvoiceEntry.Kind.REVERSAL, reference=f"entry:{entry.pk}").exists():
            raise ApiError("Only a payment can be reversed, once.", code="not_reversible")
        rev = InvoiceEntry.objects.create(invoice=inv, kind=InvoiceEntry.Kind.REVERSAL, amount=entry.amount,
                                          method=entry.method, reference=f"entry:{entry.pk}", reason=reason[:255],
                                          actor=actor)
        old = inv.status
        inv.amount_paid = max(Decimal(0), inv.amount_paid - entry.amount)
        inv.paid_at = None if inv.amount_paid < inv.amount else inv.paid_at
        _settle(inv)
        inv.save()
        audit.record("invoice.payment_reversed", request=request, actor=actor, isp=inv.isp, target=inv,
                     payload={"amount": str(entry.amount), "reason": reason, "from": old, "to": inv.status})
    return rev


def set_status(inv: Invoice, status: str, *, reason: str, actor, request=None) -> Invoice:
    """Manual override by a platform admin, e.g. when something went wrong. A reason is required."""
    if not reason.strip():
        raise ApiError("Say why you're changing the status.", code="validation_error", details={"field": "reason"})
    if status == Invoice.Status.ACCRUING:
        raise ApiError("An invoice can't be set back to accruing.", code="validation_error")
    with transaction.atomic():
        inv = Invoice.objects.select_for_update().get(pk=inv.pk)
        old = inv.status
        if inv.status == Invoice.Status.ACCRUING:
            _price(inv)
            inv.closed_at = timezone.now()
        inv.status, inv.status_reason = status, reason[:255]
        if status == Invoice.Status.PAID:
            inv.paid_at = inv.paid_at or timezone.now()
        inv.save()
        InvoiceEntry.objects.create(invoice=inv, kind=InvoiceEntry.Kind.STATUS, from_status=old, to_status=status,
                                    reason=reason[:255], actor=actor)
        audit.record("invoice.status_changed", request=request, actor=actor, isp=inv.isp, target=inv,
                     payload={"from": old, "to": status, "reason": reason})
    return inv


# ---- M-Pesa / Kopo Kopo payments into Syltech's account ---------------------------------------

def start_payment(inv: Invoice, *, phone: str, user=None, amount: Decimal | None = None):
    from apps.payments import services as payments

    if not payable(inv):
        raise ApiError("This invoice isn't open for payment.", code="invoice_not_open")
    amount = amount or inv.balance
    if amount <= 0:
        raise ApiError("Nothing is owed on this invoice.", code="nothing_due")
    return payments.request_payment(isp=None, purpose="isp_invoice", phone=phone, amount=amount,
                                    reference=inv.number[-12:], user=user,
                                    meta={"invoice_id": str(inv.pk), "isp_id": str(inv.isp_id)})


def payment_succeeded(tx) -> None:
    inv = Invoice.objects.filter(pk=(tx.meta or {}).get("invoice_id")).first()
    if inv is None:
        raise ValueError("Paid, but the invoice no longer exists. Record it manually.")
    if InvoiceEntry.objects.filter(payment=tx).exists():
        return
    # paid at the till/paybill: record what actually arrived (it may be more than the balance)
    amount = Decimal((tx.meta or {}).get("paid_amount") or tx.amount)
    record_payment(inv, amount=amount, method=tx.gateway, reference=tx.receipt or "", tx=tx,
                   actor=tx.initiated_by)


def payment_failed(tx) -> None:
    if (tx.meta or {}).get("direct"):
        return  # they said they'd pay at the till/paybill and didn't (yet): nothing failed on the invoice
    inv = Invoice.objects.filter(pk=(tx.meta or {}).get("invoice_id")).first()
    if inv is None:
        return
    with transaction.atomic():
        inv = Invoice.objects.select_for_update().get(pk=inv.pk)
        InvoiceEntry.objects.create(invoice=inv, kind=InvoiceEntry.Kind.PAYMENT_FAILED, amount=tx.amount,
                                    method=tx.gateway, reason=tx.failure_reason[:255], actor=tx.initiated_by)
        if inv.status in (Invoice.Status.DUE, Invoice.Status.FAILED):  # partly paid stays partly paid
            inv.status, inv.status_reason = Invoice.Status.FAILED, tx.failure_reason[:255]
            inv.save(update_fields=["status", "status_reason", "updated_at"])


# ---- paying Syltech's own till/paybill from the M-Pesa menu -------------------------------------------

def account_for(inv: Invoice) -> str:
    """The paybill account number for an invoice: its number without dashes (SYL2026110042)."""
    from apps.payments.services import plain_account

    return plain_account(inv.number)


def pay_ways() -> dict:
    """How ISPs can pay Syltech: {"prompt": bool, "direct": {kind, number} | None} (Syltech's own settings)."""
    from apps.payments.services import payment_ways

    return payment_ways(None)


def start_direct_payment(inv: Invoice, *, phone: str, user=None):
    """The ISP will pay Syltech's till/paybill from the M-Pesa menu: record what we expect, then wait."""
    from apps.payments import services as payments

    if not payable(inv):
        raise ApiError("This invoice isn't open for payment.", code="invoice_not_open")
    if inv.balance <= 0:
        raise ApiError("Nothing is owed on this invoice.", code="nothing_due")
    tx = payments.start_direct(isp=None, purpose="isp_invoice", phone=phone, amount=inv.balance,
                               reference=inv.number[-12:], account_code=account_for(inv),
                               meta={"invoice_id": str(inv.pk), "isp_id": str(inv.isp_id)})
    if user is not None:
        tx.initiated_by = user
        tx.save(update_fields=["initiated_by"])
    return tx


def platform_paybill(tx) -> None:
    """Fulfilment for money paid to Syltech's till/paybill (registered in apps.py). Runs once per payment:
    a waiting "pay at till/paybill" request first, then the invoice number typed as the account; anything
    else waits under Platform → Billing for staff to assign. Money is never dropped."""
    from apps.payments.services import match_direct, plain_account
    from apps.subscribers.paybill import TEST_ACCOUNT

    account = plain_account((tx.meta or {}).get("account", ""))
    if account == TEST_ACCOUNT:
        tx.meta = {**(tx.meta or {}), "test": True}
        tx.save(update_fields=["meta"])
        return
    matched = match_direct(tx)
    if matched is not None:
        tx.meta = {**(tx.meta or {}), "for_payment": str(matched.pk)}
        tx.save(update_fields=["meta"])
        return
    inv = None
    if account:
        candidates = Invoice.objects.select_related("isp").filter(number__iendswith=account[-4:])
        inv = next((i for i in candidates if account_for(i) == account), None)
    if inv is None or not payable(inv):
        tx.meta = {**(tx.meta or {}), "needs_invoice": True}
        tx.save(update_fields=["meta"])
        return
    assign_paybill(tx, inv)


def assign_paybill(tx, inv: Invoice, *, actor=None, request=None) -> InvoiceEntry:
    """Apply a till/paybill payment to an invoice (matched by account, or chosen by Syltech staff)."""
    if InvoiceEntry.objects.filter(payment=tx).exists():
        raise ApiError("This payment is already on an invoice.", code="already_assigned")
    entry = record_payment(inv, amount=tx.amount, method="mpesa", reference=tx.receipt or "", tx=tx, actor=actor,
                           request=request, reason="" if actor is None else "Matched by Syltech staff")
    meta = {k: v for k, v in (tx.meta or {}).items() if k != "needs_invoice"}
    tx.meta = {**meta, "invoice_id": str(inv.pk), "isp_id": str(inv.isp_id)}
    tx.save(update_fields=["meta"])
    return entry

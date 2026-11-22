from datetime import date, datetime
from decimal import Decimal
from uuid import UUID

from django.db.models import Count, F, Q, Sum
from django.utils import timezone
from ninja import Field, Query, Schema
from ninja import Router as NinjaRouter
from pydantic import field_validator

from apps.accounts.auth import get_tenant, jwt_auth, platform_auth
from apps.core.errors import NotFound
from apps.core.ratelimit import check_rate_limit
from apps.payments.models import MpesaTransaction, normalize_phone

from . import services
from .models import Invoice, InvoiceEntry

isp_router = NinjaRouter(tags=["billing"], auth=jwt_auth)
platform_router = NinjaRouter(tags=["platform billing"], auth=platform_auth)


class InvoiceOut(Schema):
    id: UUID
    number: str
    isp: dict
    period_start: date
    period_end: date
    due_date: date
    status: str
    status_reason: str
    overdue: bool
    pppoe_count: int
    pppoe_fee: Decimal
    pppoe_band: str
    hotspot_count: int
    hotspot_fee: Decimal
    hotspot_band: str
    sms_units: int = 0
    sms_rate: Decimal = Decimal(0)
    sms_fee: Decimal = Decimal(0)
    staff_count: int = 0
    staff_rate: Decimal = Decimal(0)
    staff_fee: Decimal = Decimal(0)
    amount: Decimal
    amount_paid: Decimal
    balance: Decimal
    currency: str
    paid_at: datetime | None

    @staticmethod
    def resolve_isp(obj) -> dict:
        return {"id": str(obj.isp_id), "name": obj.isp.name}

    @staticmethod
    def resolve_overdue(obj) -> bool:
        return obj.status in Invoice.OPEN and obj.due_date < timezone.localdate()


class EntryOut(Schema):
    id: int
    kind: str
    amount: Decimal
    method: str
    reference: str
    from_status: str
    to_status: str
    reason: str
    actor: str
    at: datetime
    reversible: bool = False

    @staticmethod
    def resolve_actor(obj) -> str:
        return (obj.actor.full_name or obj.actor.email) if obj.actor else "Syltech"


class InvoiceDetail(InvoiceOut):
    entries: list[EntryOut]

    @staticmethod
    def resolve_entries(obj) -> list:
        return obj.ledger


def _detail(inv: Invoice) -> Invoice:
    """The invoice with its ledger attached (resolved once by the schema)."""
    entries = list(inv.entries.select_related("actor")[:100])
    reversed_ids = {e.reference.removeprefix("entry:") for e in entries if e.kind == InvoiceEntry.Kind.REVERSAL}
    for e in entries:
        e.reversible = e.kind == InvoiceEntry.Kind.PAYMENT and str(e.pk) not in reversed_ids
    inv.ledger = entries
    return inv


class PayIn(Schema):
    phone: str = Field(max_length=20)

    @field_validator("phone")
    @classmethod
    def _phone(cls, v):
        p = normalize_phone(v)
        if not p:
            raise ValueError("Enter a Safaricom number, e.g. 0712 345 678.")
        return p


class TxOut(Schema):
    id: UUID
    status: str
    amount: Decimal
    charged_amount: Decimal | None
    test_mode: bool
    failure_reason: str


# ---- ISP: what I owe Syltech ---------------------------------------------------------------------

class IspBillingOut(Schema):
    current: InvoiceOut
    invoices: list[InvoiceOut]
    outstanding: Decimal
    ways: dict = {}  # how to pay Syltech: {"prompt": bool, "direct": {kind, number} | None}


@isp_router.get("", response=IspBillingOut)
def my_billing(request):
    ctx = get_tenant(request)
    current = services.current_invoice(ctx.isp)
    current.isp = ctx.isp
    invoices = list(Invoice.objects.filter(isp=ctx.isp).exclude(pk=current.pk).select_related("isp")[:24])
    outstanding = Invoice.objects.filter(isp=ctx.isp, status__in=Invoice.OPEN).aggregate(
        s=Sum(F("amount") - F("amount_paid")))["s"] or Decimal(0)
    return {"current": current, "invoices": invoices, "outstanding": outstanding, "ways": services.pay_ways()}


def _my_invoice(ctx, invoice_id) -> Invoice:
    inv = Invoice.objects.select_related("isp").filter(isp=ctx.isp, pk=invoice_id).first()
    if inv is None:
        raise NotFound("Invoice not found.")
    return inv


@isp_router.get("/invoices/{invoice_id}", response=InvoiceDetail)
def my_invoice(request, invoice_id: UUID):
    return _detail(_my_invoice(get_tenant(request), invoice_id))


@isp_router.post("/invoices/{invoice_id}/pay", response={202: TxOut})
def pay_invoice(request, invoice_id: UUID, data: PayIn):
    ctx = get_tenant(request, roles=("owner", "admin", "finance"))
    check_rate_limit("invoice-pay", str(ctx.isp.pk), limit=10, window_seconds=600)
    tx = services.start_payment(_my_invoice(ctx, invoice_id), phone=data.phone, user=request.auth)
    return 202, tx


class DirectOut(Schema):
    id: UUID
    kind: str      # paybill | till
    number: str    # Syltech's paybill or till
    account: str   # paybill: the account number to type (the invoice number)
    amount: str


@isp_router.post("/invoices/{invoice_id}/pay-direct", response={202: DirectOut})
def pay_invoice_direct(request, invoice_id: UUID, data: PayIn):
    """Pay Syltech's till/paybill from the M-Pesa menu: shows where and how much, then the page waits for it."""
    ctx = get_tenant(request, roles=("owner", "admin", "finance"))
    check_rate_limit("invoice-pay", str(ctx.isp.pk), limit=10, window_seconds=600)
    tx = services.start_direct_payment(_my_invoice(ctx, invoice_id), phone=data.phone, user=request.auth)
    m = tx.meta or {}
    return 202, {"id": tx.pk, "kind": m.get("kind", ""), "number": m.get("number", ""),
                 "account": m.get("account_code", ""), "amount": str(tx.charge)}


@isp_router.get("/payments/{tx_id}", response=TxOut)
def my_payment(request, tx_id: UUID):
    ctx = get_tenant(request)
    tx = MpesaTransaction.objects.filter(pk=tx_id, purpose="isp_invoice", meta__isp_id=str(ctx.isp.pk)).first()
    if tx is None:
        raise NotFound("Payment not found.")
    return tx


# ---- Platform: receivables ----------------------------------------------------------------------

class InvoiceQuery(Schema):
    status: Invoice.Status | None = None
    overdue: bool | None = None
    q: str | None = Field(default=None, max_length=80)
    page: int = Field(default=1, ge=1)
    page_size: int = Field(default=50, ge=1, le=100)


class InvoicePage(Schema):
    items: list[InvoiceOut]
    total: int
    page: int
    page_size: int
    summary: dict


@platform_router.get("/invoices", response=InvoicePage)
def receivables(request, f: Query[InvoiceQuery]):
    today = timezone.localdate()
    month = today.replace(day=1)
    open_q = Q(status__in=Invoice.OPEN)
    agg = Invoice.objects.aggregate(
        outstanding=Sum(F("amount") - F("amount_paid"), filter=open_q),
        overdue=Sum(F("amount") - F("amount_paid"), filter=open_q & Q(due_date__lt=today)),
        overdue_count=Count("id", filter=open_q & Q(due_date__lt=today)),
        accruing=Sum("amount", filter=Q(status=Invoice.Status.ACCRUING)),
        failed=Count("id", filter=Q(status=Invoice.Status.FAILED)))
    collected = InvoiceEntry.objects.filter(at__date__gte=month).aggregate(
        p=Sum("amount", filter=Q(kind="payment")), r=Sum("amount", filter=Q(kind="reversal")))
    summary = {"outstanding": str(agg["outstanding"] or 0), "overdue": str(agg["overdue"] or 0),
               "overdue_count": agg["overdue_count"], "accruing": str(agg["accruing"] or 0),
               "failed_count": agg["failed"],
               "collected_this_month": str((collected["p"] or 0) - (collected["r"] or 0))}
    qs = Invoice.objects.select_related("isp")
    if f.status:
        qs = qs.filter(status=f.status)
    if f.overdue:
        qs = qs.filter(open_q, due_date__lt=today)
    if f.q:
        qs = qs.filter(Q(isp__name__icontains=f.q) | Q(number__icontains=f.q))
    total = qs.count()
    start = (f.page - 1) * f.page_size
    return {"items": list(qs.order_by("-period_start", "isp__name")[start:start + f.page_size]), "total": total,
            "page": f.page, "page_size": f.page_size, "summary": summary}


def _invoice(invoice_id) -> Invoice:
    inv = Invoice.objects.select_related("isp").filter(pk=invoice_id).first()
    if inv is None:
        raise NotFound("Invoice not found.")
    return inv


@platform_router.get("/invoices/{invoice_id}", response=InvoiceDetail)
def invoice(request, invoice_id: UUID):
    return _detail(_invoice(invoice_id))


class StatusIn(Schema):
    status: Invoice.Status
    reason: str = Field(min_length=3, max_length=255)


@platform_router.post("/invoices/{invoice_id}/status", response=InvoiceDetail)
def change_status(request, invoice_id: UUID, data: StatusIn):
    services.set_status(_invoice(invoice_id), data.status, reason=data.reason, actor=request.auth, request=request)
    return _detail(_invoice(invoice_id))


class ManualPaymentIn(Schema):
    amount: Decimal = Field(gt=0, max_digits=12, decimal_places=2)
    method: InvoiceEntry.Method
    reference: str = Field(default="", max_length=64)
    reason: str = Field(default="", max_length=255)


@platform_router.post("/invoices/{invoice_id}/payments", response=InvoiceDetail)
def record_manual_payment(request, invoice_id: UUID, data: ManualPaymentIn):
    inv = _invoice(invoice_id)
    services.record_payment(inv, amount=data.amount, method=data.method, reference=data.reference,
                            reason=data.reason or "Recorded by Syltech staff", actor=request.auth, request=request)
    return _detail(_invoice(invoice_id))


class ReverseIn(Schema):
    reason: str = Field(min_length=3, max_length=255)


@platform_router.post("/entries/{entry_id}/reverse", response=InvoiceDetail)
def reverse(request, entry_id: int, data: ReverseIn):
    entry = InvoiceEntry.objects.filter(pk=entry_id).first()
    if entry is None:
        raise NotFound("Entry not found.")
    services.reverse_payment(entry, reason=data.reason, actor=request.auth, request=request)
    return _detail(_invoice(entry.invoice_id))


@platform_router.post("/roll", response=dict)
def roll_now(request):
    """Open this month's invoices and close finished months now (normally hourly)."""
    return services.roll()


# ---- Platform: till/paybill payments that matched no invoice ---------------------------------------------

class UnmatchedOut(Schema):
    id: UUID
    amount: Decimal
    receipt: str | None
    account: str
    payer: str
    phone: str
    created_at: datetime


@platform_router.get("/unmatched", response=list[UnmatchedOut])
def unmatched(request):
    """Money paid to Syltech's till/paybill that couldn't be matched to an invoice (wrong account number, or a
    till payment nobody said they'd make). Staff choose the invoice; it's never dropped."""
    rows = MpesaTransaction.objects.filter(isp__isnull=True, purpose=MpesaTransaction.Purpose.PAYBILL,
                                           status=MpesaTransaction.Status.PAID,
                                           meta__needs_invoice=True).order_by("-created_at")[:100]
    return [{"id": t.pk, "amount": t.amount, "receipt": t.receipt, "account": (t.meta or {}).get("account", ""),
             "payer": (t.meta or {}).get("payer", ""), "phone": t.phone, "created_at": t.created_at} for t in rows]


class AssignIn(Schema):
    invoice_id: UUID


@platform_router.post("/unmatched/{tx_id}/assign", response=InvoiceDetail)
def assign_unmatched(request, tx_id: UUID, data: AssignIn):
    tx = MpesaTransaction.objects.filter(pk=tx_id, isp__isnull=True, purpose=MpesaTransaction.Purpose.PAYBILL,
                                         status=MpesaTransaction.Status.PAID, meta__needs_invoice=True).first()
    if tx is None:
        raise NotFound("Payment not found, or it's already on an invoice.")
    inv = _invoice(data.invoice_id)
    services.assign_paybill(tx, inv, actor=request.auth, request=request)
    return _detail(_invoice(inv.pk))

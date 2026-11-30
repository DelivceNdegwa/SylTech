"""Development-only endpoints that stand in for the hardware in the customer journey (see apps.core.demo).

- /dev/phone      the customer's phone: M-Pesa prompts for demo providers wait here to be answered
- /dev/hotspot    the MikroTik hotspot: which providers to join, and whether a device is let online
- /dev/paybill    the phone's "Lipa na M-Pesa → Paybill": a payment to a demo provider's paybill (C2B)

Mounted only when DEBUG is on (config/api.py).
"""

import secrets
from datetime import timedelta
from uuid import UUID

from django.utils import timezone
from ninja import Router, Schema
from ninja.errors import HttpError

from apps.payments import services as payments
from apps.payments.models import MpesaTransaction
from apps.routers.models import Router as MikroTik
from apps.subscribers.models import Subscriber, normalize_mac
from apps.tenancy.models import ISP

from . import demo

router = Router(tags=["development"])

# What the "phone" can answer, as M-Pesa result codes.
ANSWERS = {"pay": ("0", "The service request is processed successfully."),
           "cancel": ("1032", "Request cancelled by user."),
           "wrong_pin": ("2001", "The initiator information is invalid."),
           "no_funds": ("1", "The balance is insufficient for the transaction.")}


def _guard():
    if not demo.enabled():
        raise HttpError(404, "Not found")


class Provider(Schema):
    name: str
    slug: str
    demo: bool
    sites: list[str]


@router.get("/providers", response=list[Provider], auth=None)
def providers(request):
    """Providers whose hotspot can be joined here: demo ones first, then any others with hotspot routers."""
    _guard()
    out = []
    for isp in ISP.objects.filter(status=ISP.Status.ACTIVE).order_by("name"):
        sites = list(MikroTik.objects.filter(isp=isp, mode__in=[MikroTik.Mode.HOTSPOT, MikroTik.Mode.BOTH])
                     .values_list("site", flat=True))
        if sites:
            out.append({"name": isp.name, "slug": isp.slug, "demo": demo.is_demo_isp(isp), "sites": sites})
    return sorted(out, key=lambda p: (not p["demo"], p["name"]))


class Prompt(Schema):
    id: UUID
    provider: str
    phone: str
    amount: str
    charged: str
    reference: str
    status: str
    failure_reason: str
    created_at: str


@router.get("/phone", response=list[Prompt], auth=None)
def phone(request):
    """Recent prompts for demo providers, newest first (the last 30 minutes)."""
    _guard()
    since = timezone.now() - timedelta(minutes=30)
    txs = (MpesaTransaction.objects.filter(isp__slug__startswith=demo.PREFIX, created_at__gte=since)
           .select_related("isp").order_by("-created_at")[:20])
    return [{"id": t.pk, "provider": t.isp.name, "phone": t.phone, "amount": str(t.amount),
             "charged": str(t.charge), "reference": t.reference, "status": t.status,
             "failure_reason": t.failure_reason, "created_at": t.created_at.isoformat()} for t in txs]


class AnswerIn(Schema):
    answer: str


@router.post("/phone/{tx_id}", response=Prompt, auth=None)
def answer(request, tx_id: UUID, data: AnswerIn):
    """Answer a prompt the way the customer would on their phone."""
    _guard()
    tx = MpesaTransaction.objects.select_related("isp").filter(pk=tx_id, isp__slug__startswith=demo.PREFIX).first()
    if tx is None:
        raise HttpError(404, "No such prompt.")
    if data.answer not in ANSWERS:
        raise HttpError(400, f"Answer with one of: {', '.join(ANSWERS)}.")
    code, desc = ANSWERS[data.answer]
    meta = {"MpesaReceiptNumber": "SIM" + secrets.token_hex(4).upper()[:7], "Amount": str(tx.charge)} \
        if code == "0" else None
    tx = payments.apply_result(tx.pk, code=code, desc=desc, meta=meta)
    return {"id": tx.pk, "provider": tx.isp.name, "phone": tx.phone, "amount": str(tx.amount),
            "charged": str(tx.charge), "reference": tx.reference, "status": tx.status,
            "failure_reason": tx.failure_reason, "created_at": tx.created_at.isoformat()}


class SmsOut(Schema):
    id: int
    provider: str
    to: str
    body: str
    purpose: str
    created_at: str


@router.get("/sms", response=list[SmsOut], auth=None)
def sms_inbox(request):
    """SMS 'sent' by demo providers (they go nowhere): the test phone's messages."""
    _guard()
    from apps.sms.models import Message

    msgs = (Message.objects.filter(isp__slug__startswith=demo.PREFIX, status="sent").select_related("isp")
            .order_by("-id")[:30])
    return [{"id": m.pk, "provider": m.isp.name, "to": m.to, "body": m.body, "purpose": m.purpose,
             "created_at": m.created_at.isoformat()} for m in msgs]


class DeviceOut(Schema):
    provider: str
    allowed: bool
    package: str = ""
    expires_at: str | None = None


@router.get("/hotspot/{slug}", response=DeviceOut, auth=None)
def device(request, slug: str, username: str = "", password: str = ""):
    """What the hotspot decides when a device signs in: with a login code (username = password), or by MAC for
    customers made before login codes."""
    _guard()
    isp = ISP.objects.filter(slug=slug).first()
    if isp is None:
        raise HttpError(404, "No such provider.")
    hot = Subscriber.objects.filter(isp=isp, kind=Subscriber.Kind.HOTSPOT).select_related("package")
    mac = normalize_mac(username)
    sub = (hot.filter(mac_address=mac, username="").first() if mac
           else hot.filter(username=username).first() if password == username else None)
    if sub is None or not sub.online_allowed:
        return {"provider": isp.name, "allowed": False}
    return {"provider": isp.name, "allowed": True, "package": sub.package.name if sub.package else "",
            "expires_at": sub.expires_at.isoformat()}


class PayBillIn(Schema):
    slug: str
    account: str
    amount: int
    name: str = "Test Customer"


class PayBillOut(Schema):
    receipt: str
    paybill: str
    matched: bool
    renewed: int
    credit_after: str


@router.post("/paybill", response=PayBillOut, auth=None)
def pay_bill(request, data: PayBillIn):
    """The phone's "Lipa na M-Pesa → Paybill": a payment to a demo provider's paybill, delivered the way
    Safaricom would deliver it (the same confirmation handler, no prompt)."""
    _guard()
    isp = ISP.objects.filter(slug=data.slug).first()
    if isp is None or not demo.is_demo_isp(isp) or not 1 <= data.amount <= 150000:
        raise HttpError(400, "Only demo providers, and KES 1 to 150,000.")
    cfg = payments.active_config(isp)
    if not getattr(cfg, "c2b_token", None):
        cfg = payments.enable_c2b(isp)
    receipt = "SIM" + "".join(secrets.choice("ABCDEFGHJKLMNPQRSTUVWXYZ23456789") for _ in range(7))
    first, _, last = data.name.partition(" ")
    payments.handle_c2b(cfg.c2b_token, {
        "TransactionType": "Pay Bill", "TransID": receipt,
        "TransTime": timezone.localtime().strftime("%Y%m%d%H%M%S"),
        "TransAmount": str(data.amount), "BusinessShortCode": cfg.menu_number, "BillRefNumber": data.account,
        "MSISDN": "2547" + "".join(secrets.choice("0123456789") for _ in range(8)),
        "FirstName": first, "LastName": last,
    })
    tx = MpesaTransaction.objects.get(receipt=receipt)
    meta = tx.meta or {}
    return {"receipt": receipt, "paybill": cfg.menu_number, "matched": not meta.get("needs_customer"),
            "renewed": meta.get("renewed", 0), "credit_after": meta.get("credit_after") or "0"}


class MailOut(Schema):
    id: int
    to: str
    subject: str
    text: str
    kind: str
    status: str
    created_at: str


@router.get("/mail", response=list[MailOut], auth=None)
def mail_inbox(request):
    """Every email "sent" lately (development has no mail server: they're printed and recorded)."""
    _guard()
    from apps.mail.models import Email

    return [{"id": e.id, "to": e.to, "subject": e.subject, "text": e.text, "kind": e.kind, "status": e.status,
             "created_at": e.created_at.isoformat()} for e in Email.objects.order_by("-id")[:30]]

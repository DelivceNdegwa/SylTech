import csv
import io
from datetime import datetime
from decimal import Decimal
from uuid import UUID

from django.db.models import Count, Q
from django.http import HttpResponse
from django.utils import timezone
from ninja import Field, Query, Schema
from ninja import Router as NinjaRouter

from apps.accounts.auth import get_tenant, jwt_auth
from apps.audit import services as audit
from apps.core.errors import ApiError, NotFound
from apps.packages.models import Package

from . import services
from .models import Subscriber, Voucher, VoucherBatch

router = NinjaRouter(tags=["vouchers"], auth=jwt_auth)
MAKE_ROLES = ("owner", "admin")
USE_ROLES = ("owner", "admin", "support")


class BatchIn(Schema):
    package_id: UUID
    count: int = Field(ge=1, le=services.MAX_BATCH)
    name: str = Field(default="", max_length=80)
    valid_until: datetime | None = None


class IssueIn(Schema):
    """One code for one customer: paid cash, M-Pesa didn't go through, or goodwill."""
    package_id: UUID
    purpose: VoucherBatch.Purpose = VoucherBatch.Purpose.CASH
    amount_received: Decimal | None = Field(default=None, ge=0, le=1_000_000)
    issued_to: str = Field(default="", max_length=120)
    note: str = Field(default="", max_length=255)
    valid_until: datetime | None = None


class BatchOut(Schema):
    id: UUID
    name: str
    purpose: str
    unit_price: Decimal | None
    issued_to: str
    note: str
    package: dict
    count: int
    used: int
    unused: int
    void: int
    valid_until: datetime | None
    created_at: datetime
    created_by: str


class CodeOut(Schema):
    code: str
    status: str
    used_at: datetime | None
    used_by: str


class CodePage(Schema):
    items: list[CodeOut]
    total: int
    page: int
    page_size: int


def _batches(isp):
    return (VoucherBatch.objects.filter(isp=isp).select_related("package", "created_by")
            .annotate(used=Count("vouchers", filter=Q(vouchers__status="used")),
                      unused=Count("vouchers", filter=Q(vouchers__status="unused")),
                      void=Count("vouchers", filter=Q(vouchers__status="void"))))


def _out(b) -> dict:
    u = b.created_by
    return {"id": b.id, "name": b.name, "purpose": b.purpose, "unit_price": b.unit_price, "issued_to": b.issued_to,
            "note": b.note, "count": b.count, "used": b.used, "unused": b.unused, "void": b.void,
            "valid_until": b.valid_until, "created_at": b.created_at,
            "created_by": (u.full_name or u.email) if u else "",
            "package": {"id": str(b.package_id), "name": b.package.name, "kind": b.package.kind,
                        "price": str(b.package.price)}}


def _batch(ctx, batch_id) -> VoucherBatch:
    b = _batches(ctx.isp).filter(pk=batch_id).first()
    if b is None:
        raise NotFound("Voucher batch not found.")
    return b


@router.get("/batches", response=list[BatchOut])
def list_batches(request):
    ctx = get_tenant(request)
    return [_out(b) for b in _batches(ctx.isp)[:200]]


@router.post("/batches", response={201: BatchOut})
def create_batch(request, data: BatchIn):
    ctx = get_tenant(request, roles=MAKE_ROLES)
    package = Package.objects.filter(isp=ctx.isp, pk=data.package_id).first()
    if package is None:
        raise ApiError("Choose one of your packages.", code="validation_error", details={"field": "package_id"})
    name = data.name.strip() or f"{data.count} x {package.name} · {timezone.localdate():%d %b %Y}"
    b = services.create_batch(isp=ctx.isp, package=package, count=data.count, name=name,
                              valid_until=data.valid_until, user=request.auth, request=request)
    return 201, _out(_batch(ctx, b.pk))


class IssuedOut(Schema):
    code: str
    batch: BatchOut


@router.post("/issue", response={201: IssuedOut})
def issue_one(request, data: IssueIn):
    """Issue a single code to give a customer (by SMS/WhatsApp). They type it on the hotspot page,
    or staff use it on their account. Who issued it, why and any money taken are recorded."""
    ctx = get_tenant(request, roles=USE_ROLES)
    package = Package.objects.filter(isp=ctx.isp, pk=data.package_id).first()
    if package is None:
        raise ApiError("Choose one of your packages.", code="validation_error", details={"field": "package_id"})
    if data.purpose == VoucherBatch.Purpose.SALE:
        raise ApiError("Use 'Make vouchers' for cards to sell.", code="validation_error", details={"field": "purpose"})
    if data.purpose in (VoucherBatch.Purpose.MPESA_ISSUE, VoucherBatch.Purpose.GOODWILL) and not data.note.strip():
        raise ApiError("Add a short note (e.g. the M-Pesa receipt or what went wrong).", code="validation_error",
                       details={"field": "note"})
    price = data.amount_received if data.purpose == VoucherBatch.Purpose.CASH else Decimal(0)
    if price is None:
        price = package.price
    label = VoucherBatch.Purpose(data.purpose).label
    b = services.create_batch(isp=ctx.isp, package=package, count=1, purpose=data.purpose, unit_price=price,
                              name=f"{label}: {data.issued_to.strip() or package.name}"[:80], issued_to=data.issued_to,
                              note=data.note, valid_until=data.valid_until, user=request.auth, request=request)
    code = Voucher.objects.get(batch=b).code
    return 201, {"code": code, "batch": _out(_batch(ctx, b.pk))}


@router.get("/batches/{batch_id}/codes", response=CodePage)
def batch_codes(request, batch_id: UUID, page: int = Query(1, ge=1), page_size: int = Query(100, ge=1, le=500)):
    ctx = get_tenant(request, roles=USE_ROLES)
    b = _batch(ctx, batch_id)
    qs = Voucher.objects.filter(batch=b).select_related("used_by").order_by("id")
    start = (page - 1) * page_size
    items = [{"code": v.code, "status": v.status, "used_at": v.used_at,
              "used_by": str(v.used_by) if v.used_by else ""} for v in qs[start:start + page_size]]
    return {"items": items, "total": b.count, "page": page, "page_size": page_size}


@router.get("/batches/{batch_id}/codes.csv")
def batch_csv(request, batch_id: UUID):
    """For printing cards: code, package, price, valid until. Downloads are audited."""
    ctx = get_tenant(request, roles=MAKE_ROLES)
    b = _batch(ctx, batch_id)
    buf = io.StringIO()
    w = csv.writer(buf)
    w.writerow(["code", "package", "price_kes", "valid_until", "status"])
    for code, status in Voucher.objects.filter(batch=b).order_by("id").values_list("code", "status").iterator():
        w.writerow([f"{code[:4]}-{code[4:]}", b.package.name, b.package.price,
                    b.valid_until.date().isoformat() if b.valid_until else "", status])
    audit.record("vouchers.exported", request=request, isp=ctx.isp, target=b, payload={"count": b.count})
    resp = HttpResponse(buf.getvalue(), content_type="text/csv")
    resp["Content-Disposition"] = f'attachment; filename="vouchers-{b.pk}.csv"'
    resp["Cache-Control"] = "no-store"
    return resp


@router.post("/batches/{batch_id}/void", response=BatchOut)
def void_batch(request, batch_id: UUID):
    """Cancel every unused code in a batch (e.g. cards lost or stolen). Used codes are unaffected."""
    ctx = get_tenant(request, roles=MAKE_ROLES)
    b = _batch(ctx, batch_id)
    n = Voucher.objects.filter(batch=b, status=Voucher.Status.UNUSED).update(status=Voucher.Status.VOID)
    audit.record("vouchers.batch_voided", request=request, isp=ctx.isp, target=b, payload={"voided": n})
    return _out(_batch(ctx, batch_id))


class RedeemIn(Schema):
    code: str = Field(min_length=4, max_length=20)
    subscriber_id: UUID


@router.post("/redeem", response=dict)
def redeem(request, data: RedeemIn):
    ctx = get_tenant(request, roles=USE_ROLES)
    sub = Subscriber.objects.filter(isp=ctx.isp, pk=data.subscriber_id).first()
    if sub is None:
        raise NotFound("Customer not found.")
    period = services.redeem(isp=ctx.isp, code=data.code, subscriber=sub, user=request.auth, request=request)
    return {"package": period.package_name, "expires_at": period.expires_at}

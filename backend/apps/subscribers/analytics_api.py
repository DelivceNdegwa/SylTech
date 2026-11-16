"""Customers and Payments analytics for an ISP.

Each number is one grouped query over indexed columns (isp + time); nothing loops over rows in Python.
Results are cached for a minute per ISP and period: these pages are glanced at, not used to reconcile.
"""

from datetime import timedelta
from decimal import Decimal
from zoneinfo import ZoneInfo

from django.conf import settings
from django.core.cache import cache
from django.db.models import Count, Q, Sum
from django.db.models.functions import TruncDate
from django.utils import timezone
from ninja import Field, Query, Schema
from ninja import Router as NinjaRouter

from apps.accounts.auth import get_tenant, jwt_auth
from apps.payments.daraja import result_text
from apps.payments.models import MpesaTransaction

from .models import Subscriber, Subscription

payments_router = NinjaRouter(tags=["analytics"], auth=jwt_auth)
customers_router = NinjaRouter(tags=["analytics"], auth=jwt_auth)

TZ = ZoneInfo(settings.TIME_ZONE)
PERIODS = (7, 30, 90)
CACHE_TTL = 60
NO_ANSWER = {"timeout", "1037"}


class PeriodQuery(Schema):
    days: int = Field(default=30, ge=1, le=90)


def _period(q: PeriodQuery) -> int:
    return min(PERIODS, key=lambda d: abs(d - q.days))


def _cached(key: str, build):
    data = cache.get(key)
    if data is None:
        data = build()
        cache.set(key, data, CACHE_TTL)
    return data


def _days(start, end) -> list:
    d, last, out = timezone.localtime(start, TZ).date(), timezone.localtime(end, TZ).date(), []
    while d <= last:
        out.append(d)
        d += timedelta(days=1)
    return out


def _money(v) -> str:
    return str((v or Decimal(0)).quantize(Decimal("0.01")))


# --- payments ---------------------------------------------------------------------------------------------


def payments_for(isp_id, days: int, now=None) -> dict:
    now = now or timezone.now()
    start = now - timedelta(days=days)
    subs = Subscription.objects.filter(isp_id=isp_id, starts_at__gte=start, starts_at__lte=now)
    revenue = subs.aggregate(
        total=Sum("price"), sales=Count("id"),
        mpesa=Sum("price", filter=Q(source=Subscription.Source.PAYMENT)),
        vouchers=Sum("price", filter=Q(source=Subscription.Source.VOUCHER)),
        manual=Sum("price", filter=Q(source=Subscription.Source.MANUAL)),
        hotspot=Sum("price", filter=Q(subscriber__kind=Subscriber.Kind.HOTSPOT)),
        pppoe=Sum("price", filter=Q(subscriber__kind=Subscriber.Kind.PPPOE)),
    )
    by_day = {r["d"]: r for r in subs.annotate(d=TruncDate("starts_at", tzinfo=TZ)).values("d")
              .annotate(total=Sum("price"), sales=Count("id"))}
    packages = list(subs.values("package_name").annotate(total=Sum("price"), sales=Count("id"))
                    .order_by("-total")[:8])

    tx = MpesaTransaction.objects.filter(isp_id=isp_id, purpose=MpesaTransaction.Purpose.SUBSCRIBER,
                                         created_at__gte=start, created_at__lte=now)
    t = tx.aggregate(
        attempts=Count("id"),
        paid=Count("id", filter=Q(status="paid")),
        failed=Count("id", filter=Q(status="failed")),
        pending=Count("id", filter=Q(status__in=["queued", "prompted"])),
        undelivered=Count("id", filter=Q(status="paid", fulfilled_at__isnull=True)),
        collected=Sum("amount", filter=Q(status="paid")),
    )
    tx_day = {r["d"]: r for r in tx.annotate(d=TruncDate("created_at", tzinfo=TZ)).values("d")
              .annotate(paid=Count("id", filter=Q(status="paid")), failed=Count("id", filter=Q(status="failed")))}
    reasons = list(tx.filter(status="failed").values("result_code").annotate(n=Count("id")).order_by("-n")[:8])
    gateways = list(tx.values("gateway").annotate(paid=Count("id", filter=Q(status="paid")), attempts=Count("id"))
                    .order_by("-attempts"))
    done = t["paid"] + t["failed"]
    return {
        "days": days,
        "revenue": {k: _money(revenue[k]) for k in ("total", "mpesa", "vouchers", "manual", "hotspot", "pppoe")}
        | {"sales": revenue["sales"]},
        "payments": {**{k: t[k] for k in ("attempts", "paid", "failed", "pending", "undelivered")},
                     "collected": _money(t["collected"]),
                     "success_rate": round(100 * t["paid"] / done, 1) if done else None,
                     "average": _money((t["collected"] or 0) / t["paid"]) if t["paid"] else None},
        "daily": [{"date": d.isoformat(), "revenue": _money(by_day.get(d, {}).get("total")),
                   "sales": by_day.get(d, {}).get("sales", 0), "paid": tx_day.get(d, {}).get("paid", 0),
                   "failed": tx_day.get(d, {}).get("failed", 0)} for d in _days(start, now)],
        "packages": [{"name": p["package_name"], "revenue": _money(p["total"]), "sales": p["sales"]} for p in packages],
        "failures": [{"code": r["result_code"] or "?", "n": r["n"],
                      "reason": "No answer from the phone" if r["result_code"] in NO_ANSWER
                      else result_text(r["result_code"] or "", "Other")} for r in reasons],
        "gateways": [{"gateway": g["gateway"], "attempts": g["attempts"], "paid": g["paid"]} for g in gateways],
    }


@payments_router.get("")
def payments(request, q: Query[PeriodQuery]):
    ctx = get_tenant(request)
    days = _period(q)
    return _cached(f"an:pay:{ctx.isp.pk}:{days}", lambda: payments_for(ctx.isp.pk, days))


# --- customers --------------------------------------------------------------------------------------------


def customers_for(isp_id, days: int, now=None) -> dict:
    now = now or timezone.now()
    start = now - timedelta(days=days)
    base = Subscriber.objects.filter(isp_id=isp_id)
    live = Q(is_disabled=False)
    active = live & Q(expires_at__gt=now)
    home = live & Q(kind="pppoe", expires_at__gt=now)
    c = base.aggregate(
        total=Count("id"),
        active=Count("id", filter=active),
        active_pppoe=Count("id", filter=active & Q(kind="pppoe")),
        active_hotspot=Count("id", filter=active & Q(kind="hotspot")),
        # Home (PPPoE) customers only, like the Subscribers list: hotspot packages are hours long, always "expiring".
        expiring_24h=Count("id", filter=home & Q(expires_at__lte=now + timedelta(hours=24))),
        expiring_3d=Count("id", filter=home & Q(expires_at__lte=now + timedelta(days=3))),
        lapsed_7d=Count("id", filter=live & Q(expires_at__lte=now, expires_at__gt=now - timedelta(days=7))),
        never=Count("id", filter=live & Q(expires_at__isnull=True)),
        disabled=Count("id", filter=Q(is_disabled=True)),
        new=Count("id", filter=Q(created_at__gte=start)),
    )
    areas = list(base.filter(active).values("kind", "router__site").annotate(n=Count("id")).order_by("-n")[:30])
    by_area: dict[str, dict] = {}
    for a in areas:
        name = a["router__site"] or ("Hotspot, any router" if a["kind"] == "hotspot" else "No router set")
        e = by_area.setdefault(name, {"name": name, "pppoe": 0, "hotspot": 0})
        e[a["kind"]] += a["n"]
    packages = list(base.filter(active).values("package__name").annotate(n=Count("id")).order_by("-n")[:8])
    new_day = {r["d"]: r["n"] for r in base.filter(created_at__gte=start).annotate(d=TruncDate("created_at", tzinfo=TZ))
               .values("d").annotate(n=Count("id"))}
    buyers = Subscription.objects.filter(isp_id=isp_id, starts_at__gte=start).values("subscriber_id").annotate(
        n=Count("id"))
    b = {"buyers": buyers.count(), "repeat": buyers.filter(n__gte=2).count()}
    return {
        "days": days, "counts": c,
        "by_area": sorted(by_area.values(), key=lambda e: -(e["pppoe"] + e["hotspot"]))[:12],
        "packages": [{"name": p["package__name"] or "No package", "n": p["n"]} for p in packages],
        "new_daily": [{"date": d.isoformat(), "n": new_day.get(d, 0)} for d in _days(start, now)],
        "buyers": b["buyers"], "repeat_buyers": b["repeat"],
        "repeat_rate": round(100 * b["repeat"] / b["buyers"], 1) if b["buyers"] else None,
    }


@customers_router.get("")
def customers(request, q: Query[PeriodQuery]):
    ctx = get_tenant(request)
    days = _period(q)
    return _cached(f"an:cust:{ctx.isp.pk}:{days}", lambda: customers_for(ctx.isp.pk, days))

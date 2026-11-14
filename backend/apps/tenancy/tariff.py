"""The platform tariff: what an ISP pays Syltech each month, by how many active customers it has.

There are two tariffs, one per customer type (PPPoE customers and hotspot users), each a table of
bands. An ISP's monthly fee is the PPPoE fee for its active PPPoE customers plus the hotspot fee
for its active hotspot users. Customers are never capped; they're billed.
"""

from collections.abc import Callable
from dataclasses import dataclass
from decimal import Decimal

from django.core.cache import cache
from django.db import transaction

from .models import TariffBand

KINDS = (TariffBand.Kind.PPPOE, TariffBand.Kind.HOTSPOT)
CACHE_KEY = "tariff:bands:v3:{kind}"


@dataclass(frozen=True)
class Band:
    start: int
    up_to: int | None
    monthly_fee: Decimal          # flat base
    currency: str
    per_subscriber: Decimal = Decimal(0)

    def fee_for(self, subscribers: int) -> Decimal:
        """What an ISP with this many subscribers pays: base + rate x subscribers."""
        return self.monthly_fee + self.per_subscriber * subscribers


def bands(kind: str = TariffBand.Kind.PPPOE) -> list[Band]:
    """One tariff's bands in order, each with its computed start. Cached; cleared on every save."""
    key = CACHE_KEY.format(kind=kind)
    cached = cache.get(key)
    if cached is not None:
        return cached
    out, start = [], 0
    for b in TariffBand.objects.filter(kind=kind):
        out.append(Band(start=start, up_to=b.up_to, monthly_fee=b.monthly_fee, currency=b.currency,
                        per_subscriber=b.per_subscriber))
        start = (b.up_to or 0) + 1
    cache.set(key, out, 300)
    return out


def all_bands() -> dict[str, list[Band]]:
    return {k: bands(k) for k in KINDS}


def band_for(subscribers: int, table: list[Band]) -> Band | None:
    """The band a count falls in. Above the last band (no "and above" band yet) the last band
    applies, so an ISP is never left without a price."""
    for b in table:
        if b.up_to is None or subscribers <= b.up_to:
            return b
    return table[-1] if table else None


def bill(counts: dict[str, int], tables: dict[str, list[Band]] | None = None) -> dict:
    """{"pppoe": {"subscribers", "band", "fee"}, "hotspot": {...}, "monthly_fee", "currency"}.
    A type with no customers costs nothing (an ISP selling only hotspot pays no PPPoE base fee)."""
    tables = tables or all_bands()
    out: dict = {}
    total, currency = Decimal(0), "KES"
    for kind in KINDS:
        n = counts.get(kind, 0)
        band = band_for(n, tables[kind]) if n else None
        fee = band.fee_for(n) if band else Decimal(0)
        out[kind] = {"subscribers": n, "band": band, "fee": fee}
        total += fee
        currency = band.currency if band else currency
    out["monthly_fee"], out["currency"] = total, currency
    out["subscribers"] = sum(counts.get(k, 0) for k in KINDS)
    return out


# Active customers by type, per ISP. Registered by the subscribers app (tenancy never imports it).
_active_counter: Callable[[list], dict] | None = None


def register_active_counter(fn: Callable[[list], dict]) -> None:
    global _active_counter
    _active_counter = fn


def active_counts(isp_ids: list) -> dict:
    """{isp_id: {"pppoe": n, "hotspot": m}} in a fixed number of queries."""
    found = _active_counter(isp_ids) if _active_counter else {}
    return {i: {k: found.get(i, {}).get(k, 0) for k in KINDS} for i in isp_ids}


def validate(rows: list[dict]) -> None:
    from apps.core.errors import ApiError

    if not rows:
        raise ApiError("Add at least one band.", code="invalid_tariff")
    prev = -1
    for i, r in enumerate(rows):
        up_to, fee = r.get("up_to"), r["monthly_fee"]
        if fee < 0 or r.get("per_subscriber", 0) < 0:
            raise ApiError("Fees can't be negative.", code="invalid_tariff", details={"row": i})
        if up_to is None:
            if i != len(rows) - 1:
                raise ApiError("Only the last band can be \"and above\".", code="invalid_tariff",
                               details={"row": i})
            continue
        if up_to <= prev:
            raise ApiError("Each band must end higher than the one before it.", code="invalid_tariff",
                           details={"row": i})
        prev = up_to


def replace(kind: str, rows: list[dict], currency: str = "KES") -> list[Band]:
    """Swap one tariff atomically (it's edited as one table). The other tariff is untouched."""
    validate(rows)
    with transaction.atomic():
        TariffBand.objects.filter(kind=kind).delete()
        TariffBand.objects.bulk_create(
            TariffBand(kind=kind, up_to=r.get("up_to"), monthly_fee=r["monthly_fee"],
                       per_subscriber=r.get("per_subscriber", 0), currency=currency) for r in rows)
    cache.delete(CACHE_KEY.format(kind=kind))
    return bands(kind)

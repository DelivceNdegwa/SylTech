"""The platform tariff: monthly fee by subscriber count. Subscribers are never capped; they're billed."""

from dataclasses import dataclass
from decimal import Decimal

from django.core.cache import cache
from django.db import transaction

from .models import TariffBand

CACHE_KEY = "tariff:bands:v2"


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


def bands() -> list[Band]:
    """All bands in order, each with its computed start. Cached; cleared on every save."""
    cached = cache.get(CACHE_KEY)
    if cached is not None:
        return cached
    out, start = [], 0
    for b in TariffBand.objects.all():
        out.append(Band(start=start, up_to=b.up_to, monthly_fee=b.monthly_fee, currency=b.currency,
                        per_subscriber=b.per_subscriber))
        start = (b.up_to or 0) + 1
    cache.set(CACHE_KEY, out, 300)
    return out


def band_for(subscribers: int, table: list[Band] | None = None) -> Band | None:
    """The band a subscriber count falls in. Above the last band (no "and above" band yet) the
    last band applies, so an ISP is never left without a price."""
    table = bands() if table is None else table
    for b in table:
        if b.up_to is None or subscribers <= b.up_to:
            return b
    return table[-1] if table else None


def fee_for(subscribers: int, table: list[Band] | None = None) -> Decimal | None:
    band = band_for(subscribers, table)
    return band.fee_for(subscribers) if band else None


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


def replace(rows: list[dict], currency: str = "KES") -> list[Band]:
    """Swap the whole tariff atomically (it's edited as one table)."""
    validate(rows)
    with transaction.atomic():
        TariffBand.objects.all().delete()
        TariffBand.objects.bulk_create(
            TariffBand(up_to=r.get("up_to"), monthly_fee=r["monthly_fee"],
                       per_subscriber=r.get("per_subscriber", 0), currency=currency) for r in rows)
    cache.delete(CACHE_KEY)
    return bands()

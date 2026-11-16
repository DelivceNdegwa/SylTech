import calendar
import uuid
from datetime import datetime, timedelta

from django.db import models

from apps.routers.models import Router
from apps.tenancy.models import TenantModel


def fmt_rate(kbps: int) -> str:
    """RouterOS rate: 5000 -> "5M", 512 -> "512k" (MikroTik uses 1M = 1000k)."""
    return f"{kbps // 1000}M" if kbps % 1000 == 0 else f"{kbps}k"


class Bandwidth(TenantModel):
    """A speed profile (download / upload, optional burst) that packages share.

    Rates are in kbps, from the customer's point of view.
    """

    id = models.UUIDField(primary_key=True, default=uuid.uuid4, editable=False)
    name = models.CharField(max_length=60)
    download_kbps = models.PositiveIntegerField()
    upload_kbps = models.PositiveIntegerField()
    burst_download_kbps = models.PositiveIntegerField(null=True, blank=True)
    burst_upload_kbps = models.PositiveIntegerField(null=True, blank=True)
    burst_seconds = models.PositiveSmallIntegerField(null=True, blank=True)

    class Meta:
        constraints = [models.UniqueConstraint(fields=["isp", "name"], name="bandwidth_unique_name_per_isp")]
        ordering = ["download_kbps", "name"]

    def __str__(self) -> str:
        return self.name

    @property
    def has_burst(self) -> bool:
        return bool(self.burst_download_kbps and self.burst_upload_kbps and self.burst_seconds)

    def rate_limit(self) -> str:
        """RouterOS `rate-limit`: rx/tx from the router's side of the customer link = upload/download.

        With burst: "up/down burst-up/burst-down threshold-up/threshold-down time/time". The burst
        threshold is 3/4 of the normal rate, the usual MikroTik setting.
        """
        base = f"{fmt_rate(self.upload_kbps)}/{fmt_rate(self.download_kbps)}"
        if not self.has_burst:
            return base
        burst = f"{fmt_rate(self.burst_upload_kbps)}/{fmt_rate(self.burst_download_kbps)}"
        threshold = f"{fmt_rate(self.upload_kbps * 3 // 4)}/{fmt_rate(self.download_kbps * 3 // 4)}"
        return f"{base} {burst} {threshold} {self.burst_seconds}/{self.burst_seconds}"


def add_months(start: datetime, months: int) -> datetime:
    """Calendar months; the day is clamped (31 Jan + 1 month = 28/29 Feb)."""
    m = start.month - 1 + months
    year, month = start.year + m // 12, m % 12 + 1
    day = min(start.day, calendar.monthrange(year, month)[1])
    return start.replace(year=year, month=month, day=day)


class Package(TenantModel):
    """What an ISP sells: a speed, a price and how long it lasts. Pushed to routers as a profile."""

    class Kind(models.TextChoices):
        HOTSPOT = "hotspot", "Hotspot"
        PPPOE = "pppoe", "PPPoE"

    class Unit(models.TextChoices):
        MINUTES = "minutes", "Minutes"
        HOURS = "hours", "Hours"
        DAYS = "days", "Days"
        MONTHS = "months", "Months"

    id = models.UUIDField(primary_key=True, default=uuid.uuid4, editable=False)
    kind = models.CharField(max_length=8, choices=Kind.choices)
    name = models.CharField(max_length=60)
    description = models.CharField(max_length=160, blank=True)
    bandwidth = models.ForeignKey(Bandwidth, on_delete=models.PROTECT, related_name="packages")
    price = models.DecimalField(max_digits=10, decimal_places=2)
    validity_value = models.PositiveIntegerField()
    validity_unit = models.CharField(max_length=8, choices=Unit.choices)
    # Hotspot only
    shared_users = models.PositiveSmallIntegerField(default=1, help_text="Devices per customer at once.")
    data_limit_mb = models.PositiveIntegerField(null=True, blank=True, help_text="Empty = unlimited data.")
    # PPPoE only
    address_pool = models.CharField(max_length=40, blank=True,
                                    help_text="Router IP pool for customers; empty = router default.")
    is_active = models.BooleanField(default=True, help_text="Inactive packages aren't offered to new buyers.")
    all_routers = models.BooleanField(default=True)
    allow_broadcasts = models.BooleanField(default=True, help_text="Customers on this package can get broadcasts.")
    routers = models.ManyToManyField(Router, blank=True, related_name="packages")

    class Meta:
        constraints = [
            models.UniqueConstraint(fields=["isp", "kind", "name"], name="package_unique_name_per_isp_kind"),
        ]
        indexes = [models.Index(fields=["isp", "kind", "is_active"], name="package_isp_kind_idx")]
        ordering = ["kind", "price", "name"]

    def __str__(self) -> str:
        return self.name

    def expires_at(self, start: datetime) -> datetime:
        """When a purchase made at `start` runs out."""
        if self.validity_unit == self.Unit.MONTHS:
            return add_months(start, self.validity_value)
        return start + timedelta(**{self.validity_unit: self.validity_value})

    def serves(self, router: Router) -> bool:
        return router.mode in (self.kind, Router.Mode.BOTH)

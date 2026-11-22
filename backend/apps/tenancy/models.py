import uuid
from decimal import Decimal

from django.conf import settings
from django.db import models
from django.db.models import Q

from apps.core.models import TimeStampedModel


class Tier(TimeStampedModel):
    """A Syltech subscription plan for ISPs. Limits are edited by platform admins at runtime.

    A NULL limit means "unlimited".
    """

    code = models.SlugField(max_length=40, unique=True)
    name = models.CharField(max_length=80)
    description = models.CharField(max_length=255, blank=True)
    price_monthly = models.DecimalField(max_digits=10, decimal_places=2, default=Decimal("0.00"))
    currency = models.CharField(max_length=3, default="KES")
    trial_days = models.PositiveIntegerField(
        null=True, blank=True,
        help_text="If set, ISPs on this tier expire after this many days. Empty = no expiry.")
    max_routers = models.PositiveIntegerField(null=True, blank=True)
    max_subscribers = models.PositiveIntegerField(null=True, blank=True)
    max_staff = models.PositiveIntegerField(null=True, blank=True)
    features = models.JSONField(default=dict, blank=True,
                                help_text='Feature flags, e.g. {"vouchers": false, "sms": true}')
    is_default_signup = models.BooleanField(
        default=False, help_text="New ISPs are placed on this tier. Only one tier can have it.")
    is_public = models.BooleanField(default=True, help_text="Shown on the sign-up/pricing page.")
    is_active = models.BooleanField(default=True)
    sort_order = models.PositiveSmallIntegerField(default=0)

    class Meta:
        ordering = ["sort_order", "price_monthly"]
        constraints = [
            models.UniqueConstraint(fields=["is_default_signup"], condition=Q(is_default_signup=True),
                                    name="tier_single_default_signup"),
        ]

    def __str__(self) -> str:
        return self.name

    def limit_for(self, resource: str) -> int | None:
        return getattr(self, f"max_{resource}")


# Optional extras an ISP switches on for itself (at sign-up or later in Settings).
ADDONS = ("sms", "vouchers", "reports", "team")
PAID_ADDONS = ("sms", "team")  # billed on the Syltech invoice; switching one on needs the ISP to accept the rate


def default_addons() -> dict:
    return dict.fromkeys(ADDONS, False)


class ISP(TimeStampedModel):
    """A tenant: one internet service provider business using Syltech."""

    class Status(models.TextChoices):
        ACTIVE = "active", "Active"
        SUSPENDED = "suspended", "Suspended"
        EXPIRED = "expired", "Tier expired"

    id = models.UUIDField(primary_key=True, default=uuid.uuid4, editable=False)
    name = models.CharField(max_length=120)
    # The Wi-Fi name customers see on this ISP's routers (blank = the business name). Pushed only when asked.
    wifi_name = models.CharField(max_length=32, blank=True)
    slug = models.SlugField(max_length=60, unique=True)
    owner = models.ForeignKey(settings.AUTH_USER_MODEL, on_delete=models.PROTECT,
                              related_name="owned_isps")
    email = models.EmailField()
    phone = models.CharField(max_length=20)
    country = models.CharField(max_length=2, default="KE")
    status = models.CharField(max_length=16, choices=Status.choices, default=Status.ACTIVE)
    tier = models.ForeignKey(Tier, on_delete=models.PROTECT, related_name="isps")
    tier_started_at = models.DateTimeField()
    tier_expires_at = models.DateTimeField(null=True, blank=True)
    # Free trial: an ISP that hasn't paid Syltech is locked out (dashboard and hotspot sales) once it ends.
    # paid_at: marked paid when added, or set by the first payment recorded on any invoice. Null trial = no trial.
    trial_ends_at = models.DateTimeField(null=True, blank=True)
    paid_at = models.DateTimeField(null=True, blank=True)
    addons = models.JSONField(default=default_addons, blank=True,
                              help_text="Optional extras the ISP chose: sms, vouchers, reports.")
    notify_prefs = models.JSONField(default=dict, blank=True,
                                    help_text="Which alerts also go by email (see apps.notifications.prefs).")

    class Meta:
        verbose_name = "ISP"
        verbose_name_plural = "ISPs"
        indexes = [
            models.Index(fields=["status", "-created_at"], name="isp_status_created_idx"),
            models.Index(fields=["tier_expires_at"], name="isp_tier_expires_idx",
                         condition=Q(tier_expires_at__isnull=False)),
        ]

    def __str__(self) -> str:
        return self.name

    @property
    def trial_over(self) -> bool:
        """Locked: the free trial ended and Syltech hasn't been paid."""
        from django.utils import timezone

        return self.paid_at is None and self.trial_ends_at is not None and self.trial_ends_at <= timezone.now()


class Membership(TimeStampedModel):
    """Links a user to an ISP with a role. A user can belong to several ISPs."""

    class Role(models.TextChoices):
        OWNER = "owner", "Owner"
        ADMIN = "admin", "Administrator"
        SUPPORT = "support", "Customer support"
        FINANCE = "finance", "Finance"
        TECHNICIAN = "technician", "Technician"

    user = models.ForeignKey(settings.AUTH_USER_MODEL, on_delete=models.CASCADE,
                             related_name="memberships")
    isp = models.ForeignKey(ISP, on_delete=models.CASCADE, related_name="memberships")
    role = models.CharField(max_length=16, choices=Role.choices)
    is_active = models.BooleanField(default=True)

    class Meta:
        constraints = [
            models.UniqueConstraint(fields=["user", "isp"], name="membership_unique_user_isp"),
        ]
        indexes = [models.Index(fields=["isp", "role"], name="membership_isp_role_idx")]

    def __str__(self) -> str:
        return f"{self.user_id} @ {self.isp_id} ({self.role})"


class TenantModel(TimeStampedModel):
    """Base for every ISP-owned record. Always filter by `isp` — see `for_isp()`."""

    isp = models.ForeignKey(ISP, on_delete=models.CASCADE, related_name="+", db_index=True)

    class Meta:
        abstract = True


class TariffBand(models.Model):
    """One price band of the platform tariff: what an ISP pays per month for its subscriber count.

    Bands are defined by their upper bound, so they can never overlap or leave gaps: band N covers
    (previous band's up_to + 1) .. up_to. The last band may have up_to = NULL ("and above").
    """

    class Kind(models.TextChoices):
        PPPOE = "pppoe", "PPPoE customers"
        HOTSPOT = "hotspot", "Hotspot users"

    kind = models.CharField(max_length=8, choices=Kind.choices, default=Kind.PPPOE,
                            help_text="Each customer type has its own tariff; an ISP pays both.")
    up_to = models.PositiveIntegerField(null=True, blank=True,
                                        help_text="Highest subscriber count in this band; empty = and above.")
    monthly_fee = models.DecimalField(max_digits=12, decimal_places=2,
                                      help_text="Flat base fee for the month.")
    per_subscriber = models.DecimalField(max_digits=10, decimal_places=2, default=0,
                                         help_text="Added for every subscriber (0 = flat band).")
    currency = models.CharField(max_length=3, default="KES")
    updated_at = models.DateTimeField(auto_now=True)

    class Meta:
        ordering = ["kind", models.F("up_to").asc(nulls_last=True)]
        constraints = [
            models.UniqueConstraint(fields=["kind", "up_to"], name="tariff_unique_band_end_per_kind"),
            models.UniqueConstraint(fields=["kind", "currency"], condition=Q(up_to__isnull=True),
                                    name="tariff_single_open_band_per_kind"),
        ]

    def __str__(self) -> str:
        return f"{self.kind} <= {self.up_to or 'inf'}: {self.currency} {self.monthly_fee}"

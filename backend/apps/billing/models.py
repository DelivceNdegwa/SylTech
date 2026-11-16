import uuid
from decimal import Decimal

from django.conf import settings
from django.db import models
from django.db.models import Q

from apps.core.models import TimeStampedModel


class Invoice(TimeStampedModel):
    """What an ISP owes Syltech for one calendar month (PPPoE tariff + hotspot tariff).

    accruing        the month is still running; the amount follows the ISP's customers
    due             the month closed; the amount is fixed and payment is expected
    partially_paid  some money received, not all
    paid            settled
    failed          the last payment attempt failed (reason kept); still owed
    reversed        cancelled (e.g. billed in error); nothing owed
    """

    class Status(models.TextChoices):
        ACCRUING = "accruing", "Accruing"
        DUE = "due", "Due"
        PARTIALLY_PAID = "partially_paid", "Partially paid"
        PAID = "paid", "Paid"
        FAILED = "failed", "Payment failed"
        REVERSED = "reversed", "Reversed"

    OPEN = (Status.DUE, Status.PARTIALLY_PAID, Status.FAILED)

    id = models.UUIDField(primary_key=True, default=uuid.uuid4, editable=False)
    number = models.CharField(max_length=24, unique=True, help_text="e.g. SYL-2026-11-0042")
    isp = models.ForeignKey("tenancy.ISP", on_delete=models.PROTECT, related_name="invoices")
    period_start = models.DateField()
    period_end = models.DateField()
    due_date = models.DateField()
    status = models.CharField(max_length=16, choices=Status.choices, default=Status.ACCRUING)
    status_reason = models.CharField(max_length=255, blank=True)
    pppoe_count = models.PositiveIntegerField(default=0)
    pppoe_fee = models.DecimalField(max_digits=12, decimal_places=2, default=Decimal(0))
    pppoe_band = models.CharField(max_length=40, blank=True)
    hotspot_count = models.PositiveIntegerField(default=0)
    hotspot_fee = models.DecimalField(max_digits=12, decimal_places=2, default=Decimal(0))
    hotspot_band = models.CharField(max_length=40, blank=True)
    sms_units = models.PositiveIntegerField(default=0, help_text="SMS parts sent this month (not alerts or tests).")
    sms_rate = models.DecimalField(max_digits=8, decimal_places=2, default=Decimal(0))
    sms_fee = models.DecimalField(max_digits=12, decimal_places=2, default=Decimal(0))
    staff_count = models.PositiveIntegerField(default=0, help_text="Team add-on: staff besides the owner.")
    staff_rate = models.DecimalField(max_digits=8, decimal_places=2, default=Decimal(0))
    staff_fee = models.DecimalField(max_digits=12, decimal_places=2, default=Decimal(0))
    amount = models.DecimalField(max_digits=12, decimal_places=2, default=Decimal(0))
    amount_paid = models.DecimalField(max_digits=12, decimal_places=2, default=Decimal(0))
    currency = models.CharField(max_length=3, default="KES")
    closed_at = models.DateTimeField(null=True, blank=True)
    paid_at = models.DateTimeField(null=True, blank=True)

    class Meta:
        constraints = [models.UniqueConstraint(fields=["isp", "period_start"], name="invoice_one_per_isp_month")]
        indexes = [
            models.Index(fields=["isp", "-period_start"], name="invoice_isp_period_idx"),
            models.Index(fields=["status", "due_date"], name="invoice_status_due_idx"),
        ]
        ordering = ["-period_start"]

    def __str__(self) -> str:
        return self.number

    @property
    def balance(self) -> Decimal:
        return max(Decimal(0), self.amount - self.amount_paid)


class InvoiceEntry(models.Model):
    """The invoice's ledger: money in, money reversed, and every status change with who and why."""

    class Kind(models.TextChoices):
        PAYMENT = "payment", "Payment received"
        PAYMENT_FAILED = "payment_failed", "Payment failed"
        REVERSAL = "reversal", "Payment reversed"
        STATUS = "status", "Status changed"
        NOTE = "note", "Note"

    class Method(models.TextChoices):
        MPESA = "mpesa", "M-Pesa"
        KOPOKOPO = "kopokopo", "Kopo Kopo"
        CASH = "cash", "Cash"
        BANK = "bank", "Bank transfer"
        OTHER = "other", "Other"

    invoice = models.ForeignKey(Invoice, on_delete=models.CASCADE, related_name="entries")
    kind = models.CharField(max_length=16, choices=Kind.choices)
    amount = models.DecimalField(max_digits=12, decimal_places=2, default=Decimal(0))
    method = models.CharField(max_length=10, choices=Method.choices, blank=True)
    reference = models.CharField(max_length=64, blank=True, help_text="M-Pesa receipt, bank ref…")
    from_status = models.CharField(max_length=16, blank=True)
    to_status = models.CharField(max_length=16, blank=True)
    reason = models.CharField(max_length=255, blank=True)
    payment = models.OneToOneField("payments.MpesaTransaction", null=True, blank=True, on_delete=models.SET_NULL,
                                   related_name="invoice_entry")
    actor = models.ForeignKey(settings.AUTH_USER_MODEL, null=True, blank=True, on_delete=models.SET_NULL,
                              related_name="+")
    at = models.DateTimeField(auto_now_add=True)

    class Meta:
        ordering = ["-at", "-id"]
        indexes = [models.Index(fields=["invoice", "-at"], name="invoiceentry_inv_idx")]
        constraints = [
            # A reversal must point at what it reverses (via reference) and every manual change needs a reason.
            models.CheckConstraint(condition=~Q(kind="status") | ~Q(reason=""), name="invoiceentry_status_has_reason"),
        ]

    def __str__(self) -> str:
        return f"{self.kind} {self.amount}"


class AddonPricing(models.Model):
    """What Syltech charges for paid add-ons (one row, set by finance in Platform → Tariff). SMS has its own
    per-unit fee in apps.sms (Pricing)."""

    id = models.PositiveSmallIntegerField(primary_key=True, default=1, editable=False)
    staff_monthly_fee = models.DecimalField(max_digits=8, decimal_places=2, default=Decimal("0.00"),
                                            help_text="Team add-on: per staff member (not the owner) per month.")
    currency = models.CharField(max_length=3, default="KES")
    updated_at = models.DateTimeField(auto_now=True)

    def __str__(self) -> str:
        return f"{self.currency} {self.staff_monthly_fee}/staff"

    @classmethod
    def get(cls) -> "AddonPricing":
        return cls.objects.get_or_create(pk=1)[0]

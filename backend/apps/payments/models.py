import re
import secrets
import uuid

from django.conf import settings
from django.db import models
from django.db.models import Q

from apps.core.models import TimeStampedModel

SECRET_FIELDS = ("consumer_key", "consumer_secret", "passkey")


class MpesaConfig(TimeStampedModel):
    """M-Pesa (Safaricom Daraja) settings. `isp` NULL = Syltech's own account (ISPs pay Syltech);
    otherwise the ISP's account (its customers pay the ISP).

    Secrets are write-only: stored encrypted, never returned by the API, decrypted only when a
    payment runs (see vault.py).
    """

    class Environment(models.TextChoices):
        SANDBOX = "sandbox", "Sandbox (testing)"
        PRODUCTION = "production", "Live"

    class Kind(models.TextChoices):
        PAYBILL = "paybill", "Paybill"
        TILL = "till", "Till (Buy Goods)"

    id = models.UUIDField(primary_key=True, default=uuid.uuid4, editable=False)
    isp = models.OneToOneField("tenancy.ISP", null=True, blank=True, on_delete=models.CASCADE,
                               related_name="mpesa_config")
    environment = models.CharField(max_length=10, choices=Environment.choices,
                                   default=Environment.SANDBOX)
    kind = models.CharField(max_length=8, choices=Kind.choices, default=Kind.PAYBILL)
    shortcode = models.CharField(max_length=12, help_text="Business shortcode used with the API. "
                                 "For a paybill it is the paybill number.")
    till_number = models.CharField(max_length=12, blank=True, help_text="Till mode only.")
    account_label = models.CharField(max_length=12, blank=True,
                                     help_text="Shown on the customer's M-Pesa prompt (paybill).")

    consumer_key_enc = models.TextField(blank=True)
    consumer_secret_enc = models.TextField(blank=True)
    passkey_enc = models.TextField(blank=True)
    # Bumped whenever any secret changes, so every process drops its decrypted copy.
    secrets_version = models.PositiveIntegerField(default=0)
    secrets_set_at = models.DateTimeField(null=True, blank=True)
    secrets_set_by = models.ForeignKey(settings.AUTH_USER_MODEL, null=True, blank=True,
                                       on_delete=models.SET_NULL, related_name="+")

    last_test_at = models.DateTimeField(null=True, blank=True)
    last_test_ok = models.BooleanField(null=True)
    last_test_message = models.CharField(max_length=255, blank=True)

    class Meta:
        constraints = [
            # One row per ISP and exactly one with isp = NULL (Syltech's own): NULLS NOT DISTINCT.
            models.UniqueConstraint(fields=["isp"], nulls_distinct=False, name="mpesa_one_config_per_owner"),
        ]

    def __str__(self) -> str:
        return f"M-Pesa {self.kind} {self.shortcode} ({'Syltech' if self.isp_id is None else self.isp_id})"

    def has_secret(self, name: str) -> bool:
        return bool(getattr(self, f"{name}_enc"))

    @property
    def ready(self) -> bool:
        return bool(self.shortcode) and all(self.has_secret(n) for n in SECRET_FIELDS) and (
            self.kind == self.Kind.PAYBILL or bool(self.till_number))

    def set_secret(self, name: str, value: str) -> None:
        """Encrypt with this owner's own data key (see apps.security.keyring)."""
        from apps.security import keyring

        assert name in SECRET_FIELDS
        setattr(self, f"{name}_enc", keyring.encrypt(self.isp_id, value))

    @property
    def party_b(self) -> str:
        """Where the money goes: the paybill (shortcode) or the till number."""
        return self.till_number if self.kind == self.Kind.TILL else self.shortcode


PHONE_RE = re.compile(r"^(?:\+?254|0)?([71]\d{8})$")


def normalize_phone(raw: str) -> str | None:
    """0712345678 / +254712345678 / 254112345678 -> 2547xxxxxxxx / 2541xxxxxxxx; else None."""
    m = PHONE_RE.match(re.sub(r"[\s-]", "", raw or ""))
    return f"254{m.group(1)}" if m else None


def new_callback_token() -> str:
    return secrets.token_urlsafe(24)


class MpesaTransaction(TimeStampedModel):
    """One M-Pesa payment prompt (STK push) and its outcome. The payment rail both billing sides use."""

    class Status(models.TextChoices):
        QUEUED = "queued", "Queued"
        PROMPTED = "prompted", "Prompt sent to phone"
        PAID = "paid", "Paid"
        FAILED = "failed", "Failed"

    class Purpose(models.TextChoices):
        TEST = "test", "Test payment"
        ISP_INVOICE = "isp_invoice", "ISP pays Syltech"
        SUBSCRIBER = "subscriber", "Customer pays ISP"

    id = models.UUIDField(primary_key=True, default=uuid.uuid4, editable=False)
    config = models.ForeignKey(MpesaConfig, on_delete=models.PROTECT, related_name="transactions")
    isp = models.ForeignKey("tenancy.ISP", null=True, blank=True, on_delete=models.PROTECT,
                            related_name="+", help_text="Whose account the money is for (NULL = Syltech).")
    purpose = models.CharField(max_length=12, choices=Purpose.choices)
    reference = models.CharField(max_length=64, blank=True, help_text="What is being paid, e.g. invoice id.")
    phone = models.CharField(max_length=12)
    amount = models.DecimalField(max_digits=12, decimal_places=2)
    status = models.CharField(max_length=10, choices=Status.choices, default=Status.QUEUED)
    callback_token = models.CharField(max_length=40, unique=True, default=new_callback_token)
    merchant_request_id = models.CharField(max_length=64, blank=True)
    checkout_request_id = models.CharField(max_length=64, null=True, blank=True, unique=True)
    receipt = models.CharField(max_length=20, null=True, blank=True, unique=True,
                               help_text="M-Pesa receipt number; unique so a payment counts once.")
    result_code = models.CharField(max_length=10, blank=True)
    failure_reason = models.CharField(max_length=255, blank=True)
    paid_at = models.DateTimeField(null=True, blank=True)
    raw_callback = models.JSONField(null=True, blank=True)
    initiated_by = models.ForeignKey(settings.AUTH_USER_MODEL, null=True, blank=True,
                                     on_delete=models.SET_NULL, related_name="+")

    class Meta:
        indexes = [
            models.Index(fields=["isp", "-created_at"], name="mpesatx_isp_created_idx"),
            models.Index(fields=["created_at"], name="mpesatx_pending_idx",
                         condition=Q(status__in=["queued", "prompted"])),
            models.Index(fields=["purpose", "reference"], name="mpesatx_purpose_ref_idx"),
        ]
        ordering = ["-created_at"]

    def __str__(self) -> str:
        return f"{self.phone} {self.amount} {self.status}"

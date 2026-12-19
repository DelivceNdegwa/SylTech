import re
import secrets
import uuid

from django.conf import settings
from django.db import models
from django.db.models import Q

from apps.core.models import TimeStampedModel

SECRET_FIELDS = ("consumer_key", "consumer_secret", "passkey")  # M-Pesa (Daraja)


class Gateway(models.TextChoices):
    MPESA = "mpesa", "M-Pesa (Safaricom Daraja)"
    KOPOKOPO = "kopokopo", "Kopo Kopo"


class Environment(models.TextChoices):
    SANDBOX = "sandbox", "Sandbox (testing)"
    PRODUCTION = "production", "Live"


class GatewayConfig(TimeStampedModel):
    """Shared shape of a payment gateway's settings. `isp` NULL = Syltech's own account.

    Secrets are write-only: stored encrypted with the owner's own data key (apps.security.keyring),
    never returned by the API, decrypted only in memory when a payment runs (vault.py).
    """

    SECRETS: tuple[str, ...] = ()
    Environment = Environment

    id = models.UUIDField(primary_key=True, default=uuid.uuid4, editable=False)
    isp = models.OneToOneField("tenancy.ISP", null=True, blank=True, on_delete=models.CASCADE,
                               related_name="%(class)s")
    environment = models.CharField(max_length=10, choices=Environment.choices, default=Environment.SANDBOX)
    # Bumped whenever any secret changes, so every process drops its decrypted copy.
    secrets_version = models.PositiveIntegerField(default=0)
    secrets_set_at = models.DateTimeField(null=True, blank=True)
    secrets_set_by = models.ForeignKey(settings.AUTH_USER_MODEL, null=True, blank=True,
                                       on_delete=models.SET_NULL, related_name="+")
    last_test_at = models.DateTimeField(null=True, blank=True)
    last_test_ok = models.BooleanField(null=True)
    last_test_message = models.CharField(max_length=255, blank=True)

    class Meta:
        abstract = True

    def has_secret(self, name: str) -> bool:
        return bool(getattr(self, f"{name}_enc"))

    @property
    def secrets_complete(self) -> bool:
        return all(self.has_secret(n) for n in self.SECRETS)

    def set_secret(self, name: str, value: str) -> None:
        """Encrypt with this owner's own data key (see apps.security.keyring)."""
        from apps.security import keyring

        assert name in self.SECRETS
        setattr(self, f"{name}_enc", keyring.encrypt(self.isp_id, value))


class MpesaConfig(GatewayConfig):
    """Safaricom Daraja directly: the owner's own paybill or till and Daraja app."""

    SECRETS = SECRET_FIELDS

    class Kind(models.TextChoices):
        PAYBILL = "paybill", "Paybill"
        TILL = "till", "Till (Buy Goods)"

    kind = models.CharField(max_length=8, choices=Kind.choices, default=Kind.PAYBILL)
    shortcode = models.CharField(max_length=12, help_text="Business shortcode used with the API. "
                                 "For a paybill it is the paybill number.")
    till_number = models.CharField(max_length=12, blank=True, help_text="Till mode only.")
    account_label = models.CharField(max_length=12, blank=True,
                                     help_text="Shown on the customer's M-Pesa prompt (paybill).")
    consumer_key_enc = models.TextField(blank=True)
    consumer_secret_enc = models.TextField(blank=True)
    passkey_enc = models.TextField(blank=True)
    # Paybill / till payments made without a prompt (Daraja C2B). The token is the secret part of the
    # confirmation address Safaricom calls; registered_at says Safaricom accepted the addresses.
    c2b_token = models.CharField(max_length=40, null=True, blank=True, unique=True)
    c2b_registered_at = models.DateTimeField(null=True, blank=True)
    c2b_error = models.CharField(max_length=255, blank=True)
    # The number registered for menu payments, when it differs from the one above: Safaricom's sandbox uses
    # 600xxx for C2B but 174379 for prompts; some tills register under their store number. Blank = party_b.
    c2b_shortcode = models.CharField(max_length=12, blank=True)
    # How customers may pay on the hotspot page: an M-Pesa prompt (STK, needs the passkey), paying the till or
    # paybill themselves (Lipa na M-Pesa; confirmed by C2B, no passkey needed), or both.
    use_prompts = models.BooleanField(default=True)
    use_direct = models.BooleanField(default=False)

    class Meta:
        constraints = [
            # One row per ISP and exactly one with isp = NULL (Syltech's own): NULLS NOT DISTINCT.
            models.UniqueConstraint(fields=["isp"], nulls_distinct=False, name="mpesa_one_config_per_owner"),
        ]

    def __str__(self) -> str:
        return f"M-Pesa {self.kind} {self.shortcode} ({'Syltech' if self.isp_id is None else self.isp_id})"

    @property
    def has_number(self) -> bool:
        return bool(self.shortcode) and (self.kind == self.Kind.PAYBILL or bool(self.till_number))

    @property
    def ready(self) -> bool:
        """Can send M-Pesa prompts (STK): number, Daraja keys and the Lipa Na M-Pesa Online passkey."""
        return self.use_prompts and self.has_number and self.secrets_complete

    @property
    def keys_set(self) -> bool:
        return self.has_secret("consumer_key") and self.has_secret("consumer_secret")

    @property
    def direct_ready(self) -> bool:
        """Customers can pay the till/paybill themselves and Syltech hears about it (C2B registered)."""
        return self.use_direct and self.has_number and self.keys_set and self.c2b_registered_at is not None

    @property
    def takes_payments(self) -> bool:
        return self.ready or self.direct_ready

    @property
    def party_b(self) -> str:
        """Where the money goes: the paybill (shortcode) or the till number."""
        return self.till_number if self.kind == self.Kind.TILL else self.shortcode

    @property
    def menu_number(self) -> str:
        """The number customers pay from the M-Pesa menu (C2B): registered with Safaricom and shown to them."""
        return self.c2b_shortcode or self.party_b


class KopoKopoConfig(GatewayConfig):
    """Kopo Kopo (K2 Connect): M-Pesa STK push to the owner's Kopo Kopo till."""

    SECRETS = ("client_id", "client_secret", "api_key")

    till_number = models.CharField(max_length=20, help_text="Online payments account (K000000) or till number.")
    client_id_enc = models.TextField(blank=True)
    client_secret_enc = models.TextField(blank=True)
    api_key_enc = models.TextField(blank=True)

    class Meta:
        constraints = [
            models.UniqueConstraint(fields=["isp"], nulls_distinct=False, name="k2_one_config_per_owner"),
        ]

    def __str__(self) -> str:
        return f"Kopo Kopo {self.till_number} ({'Syltech' if self.isp_id is None else self.isp_id})"

    @property
    def ready(self) -> bool:
        return bool(self.till_number) and self.secrets_complete

    direct_ready = False  # Kopo Kopo: prompts only here

    @property
    def takes_payments(self) -> bool:
        return self.ready


class PaymentProfile(TimeStampedModel):
    """Which gateway an owner (ISP, or Syltech when isp is NULL) collects with."""

    isp = models.OneToOneField("tenancy.ISP", null=True, blank=True, on_delete=models.CASCADE,
                               related_name="payment_profile")
    gateway = models.CharField(max_length=10, choices=Gateway.choices, default=Gateway.MPESA)

    class Meta:
        constraints = [
            models.UniqueConstraint(fields=["isp"], nulls_distinct=False, name="paymentprofile_one_per_owner"),
        ]

    def __str__(self) -> str:
        return f"{self.isp_id or 'Syltech'}: {self.gateway}"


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
        AWAITING = "awaiting", "Waiting for the customer to pay the till/paybill"
        MERGED = "merged", "Counted on the customer's payment"  # a till/paybill payment matched to a waiting one
        PAID = "paid", "Paid"
        FAILED = "failed", "Failed"

    class Purpose(models.TextChoices):
        TEST = "test", "Test payment"
        ISP_INVOICE = "isp_invoice", "ISP pays Syltech"
        SUBSCRIBER = "subscriber", "Customer pays ISP"
        PAYBILL = "c2b", "Customer paid the paybill"  # no prompt: matched to a customer by account number

    id = models.UUIDField(primary_key=True, default=uuid.uuid4, editable=False)
    gateway = models.CharField(max_length=10, choices=Gateway.choices, default=Gateway.MPESA)
    config = models.ForeignKey(MpesaConfig, null=True, blank=True, on_delete=models.PROTECT,
                               related_name="transactions")
    k2_config = models.ForeignKey(KopoKopoConfig, null=True, blank=True, on_delete=models.PROTECT,
                                  related_name="transactions")
    isp = models.ForeignKey("tenancy.ISP", null=True, blank=True, on_delete=models.PROTECT,
                            related_name="+", help_text="Whose account the money is for (NULL = Syltech).")
    purpose = models.CharField(max_length=12, choices=Purpose.choices)
    reference = models.CharField(max_length=64, blank=True, help_text="What is being paid, e.g. invoice id.")
    phone = models.CharField(max_length=12)
    amount = models.DecimalField(max_digits=12, decimal_places=2,
                                 help_text="What is being paid for (the real amount owed).")
    charged_amount = models.DecimalField(max_digits=12, decimal_places=2, null=True, blank=True,
                                         help_text="What the phone prompt asked for. Differs only in test mode.")
    test_mode = models.BooleanField(default=False, help_text="Platform was in test mode: a token amount was charged.")
    status = models.CharField(max_length=10, choices=Status.choices, default=Status.QUEUED)
    callback_token = models.CharField(max_length=40, unique=True, default=new_callback_token)
    merchant_request_id = models.CharField(max_length=64, blank=True)
    checkout_request_id = models.CharField(max_length=255, null=True, blank=True, unique=True,
                                           help_text="Daraja CheckoutRequestID, or the Kopo Kopo payment URL.")
    receipt = models.CharField(max_length=20, null=True, blank=True, unique=True,
                               help_text="M-Pesa receipt number; unique so a payment counts once.")
    result_code = models.CharField(max_length=10, blank=True)
    failure_reason = models.CharField(max_length=255, blank=True)
    paid_at = models.DateTimeField(null=True, blank=True)
    raw_callback = models.JSONField(null=True, blank=True)
    meta = models.JSONField(default=dict, blank=True,
                            help_text="What to do once paid, e.g. {subscriber_id, package_id} (see fulfilment).")
    public_token = models.CharField(max_length=40, default=new_callback_token, editable=False,
                                    help_text="Lets the buyer's browser poll this payment without signing in.")
    fulfilled_at = models.DateTimeField(null=True, blank=True)
    fulfil_error = models.CharField(max_length=255, blank=True)
    initiated_by = models.ForeignKey(settings.AUTH_USER_MODEL, null=True, blank=True,
                                     on_delete=models.SET_NULL, related_name="+")

    class Meta:
        indexes = [
            models.Index(fields=["isp", "-created_at"], name="mpesatx_isp_created_idx"),
            models.Index(fields=["created_at"], name="mpesatx_pending_idx",
                         condition=Q(status__in=["queued", "prompted"])),
            models.Index(fields=["purpose", "reference"], name="mpesatx_purpose_ref_idx"),
            # syld's polls: customers who said they'd pay at the till, and paid payments not yet delivered
            models.Index(fields=["created_at"], name="mpesatx_awaiting_idx", condition=Q(status="awaiting")),
            models.Index(fields=["paid_at"], name="mpesatx_unfulfilled_idx",
                         condition=Q(status="paid", fulfilled_at__isnull=True)),
        ]
        ordering = ["-created_at"]

    def __str__(self) -> str:
        return f"{self.phone} {self.amount} {self.status}"

    @property
    def gateway_config(self):
        return self.k2_config if self.gateway == Gateway.KOPOKOPO else self.config

    @property
    def charge(self):
        return self.charged_amount if self.charged_amount is not None else self.amount

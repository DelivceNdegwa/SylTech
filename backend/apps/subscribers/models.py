import re
import uuid
from datetime import timedelta

from django.conf import settings
from django.db import models
from django.db.models import Q
from django.db.models.functions import Upper
from django.utils import timezone

from apps.packages.models import Package
from apps.routers.models import Router
from apps.tenancy.models import TenantModel

MAC_RE = re.compile(r"^" + r"[:-]?".join([r"([0-9A-F]{2})"] * 6) + r"$")
EXPIRING_WITHIN = timedelta(days=7)  # client's rule: flag PPPoE customers a week before expiry
VOUCHER_ALPHABET = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"  # no 0/O, 1/I/L: easy to read off a printed card
LOGIN_CODE_LENGTH = 6  # 31^6 ≈ 890 million: short enough to type, and the portal rate-limits guesses


def new_login_code(isp_id) -> str:
    """A hotspot customer's login code, unused in this ISP (also by a PPPoE username, ignoring case)."""
    import secrets

    while True:
        code = "".join(secrets.choice(VOUCHER_ALPHABET) for _ in range(LOGIN_CODE_LENGTH))
        if not Subscriber.objects.filter(isp_id=isp_id, username__iexact=code).exists():
            return code


def normalize_mac(raw: str) -> str | None:
    """aa-bb-cc-dd-ee-ff / aabbccddeeff / AA:BB:... -> AA:BB:CC:DD:EE:FF."""
    m = MAC_RE.match((raw or "").strip().upper().replace(".", ""))
    return ":".join(m.groups()) if m else None


class CustomerAccount(TenantModel):
    """One person or business with more than one service: e.g. home internet and a shop line, or a PPPoE line
    and a hotspot phone. Each service (Subscriber) keeps its own login, package, expiry and router; the account
    only groups them under one name. Created when a second service is added for someone."""

    id = models.UUIDField(primary_key=True, default=uuid.uuid4, editable=False)
    name = models.CharField(max_length=120, blank=True)
    phone = models.CharField(max_length=12, blank=True)
    email = models.EmailField(blank=True)

    def __str__(self) -> str:
        return self.name or self.phone or str(self.pk)


class Subscriber(TenantModel):
    """Someone who buys internet from the ISP: a PPPoE account or a hotspot device (by MAC)."""

    class Kind(models.TextChoices):
        PPPOE = "pppoe", "PPPoE"
        HOTSPOT = "hotspot", "Hotspot"

    id = models.UUIDField(primary_key=True, default=uuid.uuid4, editable=False)
    kind = models.CharField(max_length=8, choices=Kind.choices)
    full_name = models.CharField(max_length=120, blank=True)
    phone = models.CharField(max_length=12, blank=True, help_text="2547XXXXXXXX")
    email = models.EmailField(blank=True)
    location = models.CharField(max_length=160, blank=True, help_text="Estate, building, house number.")
    # Exact spot (set at sign-up or later on site, e.g. by the installer with their phone's GPS); county, sub-county
    # and ward are filled from it (apps.geo.kenya).
    latitude = models.DecimalField(max_digits=8, decimal_places=5, null=True, blank=True)
    longitude = models.DecimalField(max_digits=8, decimal_places=5, null=True, blank=True)
    county = models.CharField(max_length=40, blank=True)
    subcounty = models.CharField(max_length=60, blank=True)
    ward = models.CharField(max_length=60, blank=True)
    located_at = models.DateTimeField(null=True, blank=True)
    router = models.ForeignKey(Router, null=True, blank=True, on_delete=models.SET_NULL, related_name="subscribers",
                               help_text="PPPoE: the router they were last seen online through (their login is on "
                                         "every PPPoE router). Hotspot: empty = all hotspot routers.")
    # Their name on the router, required when staff add them. PPPoE: with its own password. Hotspot: also the
    # password (same value, as on WifiPay); customers who buy on the Wi-Fi page get a short code (new_login_code).
    username = models.CharField(max_length=64, blank=True)
    password_enc = models.TextField(blank=True)
    # Device MAC: for hotspot, filled in by the customer's first sign-in on the Wi-Fi (staff needn't know it);
    # for PPPoE an optional lock to one device (caller-id).
    mac_address = models.CharField(max_length=17, blank=True)
    notes = models.CharField(max_length=255, blank=True)

    # Current service, kept on the row so lists and the expiry sweep never join history.
    package = models.ForeignKey(Package, null=True, blank=True, on_delete=models.SET_NULL, related_name="+")
    expires_at = models.DateTimeField(null=True, blank=True)
    is_disabled = models.BooleanField(default=False, help_text="Switched off by the ISP regardless of expiry.")
    account = models.ForeignKey(CustomerAccount, null=True, blank=True, on_delete=models.SET_NULL,
                                related_name="services", help_text="Groups several services of one customer.")
    credit = models.DecimalField(max_digits=12, decimal_places=2, default=0,
                                 help_text="Paybill money not yet used for a package (part payments, extra paid).")
    expired_handled_at = models.DateTimeField(null=True, blank=True,
                                              help_text="When the expiry sweep cut the service off.")
    last_seen_at = models.DateTimeField(null=True, blank=True,
                                        help_text="Last time the live collector saw them online (to 5 minutes).")

    class Meta:
        constraints = [
            models.UniqueConstraint(fields=["isp", "username"], condition=~Q(username=""),
                                    name="subscriber_unique_username"),
            models.UniqueConstraint(fields=["isp", "mac_address"], condition=Q(kind="hotspot") & ~Q(mac_address=""),
                                    name="subscriber_unique_hotspot_mac"),
        ]
        indexes = [
            models.Index(fields=["isp", "kind", "-created_at"], name="subscriber_isp_kind_idx"),
            models.Index(fields=["isp", "expires_at"], name="subscriber_isp_expiry_idx"),
            # The expiry sweep: active rows whose time ran out and that haven't been cut off yet.
            models.Index(fields=["expires_at"], name="subscriber_due_expiry_idx",
                         condition=Q(expired_handled_at__isnull=True, expires_at__isnull=False)),
            models.Index(fields=["isp", "phone"], name="subscriber_isp_phone_idx"),
            models.Index(fields=["isp", "mac_address"], name="subscriber_isp_mac_idx"),
            # Signing in (on the Wi-Fi, at one provider or at /account without naming one) and new login codes
            # match the username ignoring case; usernames are near-unique, so one column serves every lookup.
            models.Index(Upper("username"), name="subscriber_login_idx"),
        ]
        ordering = ["-created_at"]

    def __str__(self) -> str:
        return self.username or self.mac_address or self.full_name or str(self.pk)

    def save(self, *args, **kwargs):
        if self.kind == self.Kind.HOTSPOT and not self.username:
            self.username = new_login_code(self.isp_id)
            if kwargs.get("update_fields") is not None:
                kwargs["update_fields"] = {*kwargs["update_fields"], "username"}
        super().save(*args, **kwargs)

    @property
    def password(self) -> str:
        from apps.security import keyring

        return keyring.decrypt(self.password_enc) if self.password_enc else ""

    @password.setter
    def password(self, value: str) -> None:
        from apps.security import keyring

        self.password_enc = keyring.encrypt(self.isp_id, value)

    def state(self, now=None) -> str:
        """disabled / never / expired / expiring / active."""
        now = now or timezone.now()
        if self.is_disabled:
            return "disabled"
        if self.expires_at is None:
            return "never"
        if self.expires_at <= now:
            return "expired"
        if self.kind == self.Kind.PPPOE and self.expires_at - now <= EXPIRING_WITHIN:
            return "expiring"
        return "active"

    @property
    def online_allowed(self) -> bool:
        return not self.is_disabled and self.expires_at is not None and self.expires_at > timezone.now()

    @property
    def login_name(self) -> str:
        """Name of the account on the router: the username (PPPoE, and hotspot login code); the MAC for hotspot
        customers made before login codes existed."""
        return self.username or self.mac_address


class Subscription(TenantModel):
    """One period of service: a package bought (or given) for a time window. History, never edited."""

    class Source(models.TextChoices):
        MANUAL = "manual", "Added by staff"
        PAYMENT = "payment", "Paid by M-Pesa"
        VOUCHER = "voucher", "Voucher"

    id = models.UUIDField(primary_key=True, default=uuid.uuid4, editable=False)
    subscriber = models.ForeignKey(Subscriber, on_delete=models.CASCADE, related_name="subscriptions")
    package = models.ForeignKey(Package, null=True, on_delete=models.SET_NULL, related_name="+")
    package_name = models.CharField(max_length=60, help_text="Kept even if the package is deleted later.")
    price = models.DecimalField(max_digits=10, decimal_places=2)
    starts_at = models.DateTimeField()
    expires_at = models.DateTimeField()
    source = models.CharField(max_length=8, choices=Source.choices)
    payment = models.ForeignKey("payments.MpesaTransaction", null=True, blank=True, on_delete=models.SET_NULL,
                                related_name="+")
    created_by = models.ForeignKey(settings.AUTH_USER_MODEL, null=True, blank=True, on_delete=models.SET_NULL,
                                   related_name="+")

    class Meta:
        indexes = [
            models.Index(fields=["subscriber", "-starts_at"], name="subscription_sub_idx"),
            models.Index(fields=["isp", "-starts_at"], name="subscription_isp_start_idx"),
        ]
        ordering = ["-starts_at"]

    def __str__(self) -> str:
        return f"{self.package_name} {self.starts_at:%Y-%m-%d} → {self.expires_at:%Y-%m-%d}"




class VoucherBatch(TenantModel):
    """Prepaid codes for one package: a printed batch to sell (e.g. 100 x "1 Hour" cards), or a single
    code issued to one customer (paid cash, M-Pesa didn't go through, goodwill)."""

    class Purpose(models.TextChoices):
        SALE = "sale", "Cards to sell"
        CASH = "cash", "Paid in cash"
        MPESA_ISSUE = "mpesa_issue", "M-Pesa problem"
        GOODWILL = "goodwill", "Goodwill / compensation"

    id = models.UUIDField(primary_key=True, default=uuid.uuid4, editable=False)
    name = models.CharField(max_length=80)
    purpose = models.CharField(max_length=12, choices=Purpose.choices, default=Purpose.SALE)
    unit_price = models.DecimalField(max_digits=10, decimal_places=2, null=True, blank=True,
                                     help_text="Money taken per code (recorded on redemption). Empty = package price.")
    issued_to = models.CharField(max_length=120, blank=True, help_text="Single codes: who it was for (name/phone).")
    for_phone = models.CharField(max_length=12, blank=True, db_index=True,
                                 help_text="issued_to as a phone: the code shows in that customer's account.")
    note = models.CharField(max_length=255, blank=True)
    package = models.ForeignKey(Package, on_delete=models.PROTECT, related_name="+")
    count = models.PositiveIntegerField()
    valid_until = models.DateTimeField(null=True, blank=True, help_text="Unused codes stop working after this.")
    created_by = models.ForeignKey(settings.AUTH_USER_MODEL, null=True, blank=True, on_delete=models.SET_NULL,
                                   related_name="+")

    class Meta:
        ordering = ["-created_at"]

    def __str__(self) -> str:
        return self.name


class Voucher(TenantModel):
    class Status(models.TextChoices):
        UNUSED = "unused", "Not used yet"
        USED = "used", "Used"
        VOID = "void", "Cancelled"

    id = models.BigAutoField(primary_key=True)
    batch = models.ForeignKey(VoucherBatch, on_delete=models.CASCADE, related_name="vouchers")
    code = models.CharField(max_length=12)
    package = models.ForeignKey(Package, on_delete=models.PROTECT, related_name="+")
    status = models.CharField(max_length=6, choices=Status.choices, default=Status.UNUSED)
    used_by = models.ForeignKey(Subscriber, null=True, blank=True, on_delete=models.SET_NULL, related_name="+")
    used_at = models.DateTimeField(null=True, blank=True)

    class Meta:
        constraints = [models.UniqueConstraint(fields=["isp", "code"], name="voucher_unique_code_per_isp")]
        indexes = [models.Index(fields=["batch", "status"], name="voucher_batch_status_idx")]

    def __str__(self) -> str:
        return self.code

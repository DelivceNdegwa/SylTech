from datetime import time

from django.conf import settings
from django.db import models
from django.db.models import Q


class DataKey(models.Model):
    """One owner's data-encryption key (owner = an ISP, or NULL for Syltech itself).

    The key itself is stored only wrapped (encrypted) with the master key from the environment.
    Each owner's secrets are encrypted with that owner's key, so one leaked key exposes one owner.
    """

    class Status(models.TextChoices):
        ACTIVE = "active", "Active"
        RETIRED = "retired", "Retired (still readable during the grace period)"
        DESTROYED = "destroyed", "Destroyed"

    isp = models.ForeignKey("tenancy.ISP", null=True, blank=True, on_delete=models.CASCADE, related_name="+")
    status = models.CharField(max_length=10, choices=Status.choices, default=Status.ACTIVE)
    wrapped = models.TextField(blank=True)
    created_at = models.DateTimeField(auto_now_add=True)
    retired_at = models.DateTimeField(null=True, blank=True)
    destroyed_at = models.DateTimeField(null=True, blank=True)

    class Meta:
        constraints = [
            models.UniqueConstraint(fields=["isp"], condition=Q(status="active"), nulls_distinct=False,
                                    name="datakey_one_active_per_owner"),
        ]
        indexes = [models.Index(fields=["status", "retired_at"], name="datakey_status_retired_idx")]

    def __str__(self) -> str:
        return f"key {self.pk} ({self.status})"


def default_payment_mode() -> str:
    """Safe default: real charges everywhere except a local debug machine."""
    return "dev" if settings.DEBUG else "prod"


class SecuritySettings(models.Model):
    """Platform-wide security settings (a single row)."""

    class Period(models.TextChoices):
        OFF = "off", "Off"
        DAILY = "daily", "Daily"
        WEEKLY = "weekly", "Weekly"
        MONTHLY = "monthly", "Monthly"

    id = models.PositiveSmallIntegerField(primary_key=True, default=1, editable=False)
    rotation_period = models.CharField(max_length=8, choices=Period.choices, default=Period.MONTHLY)
    rotation_time = models.TimeField(default=time(3, 0), help_text="Local time (Africa/Nairobi).")
    # Customers signing in to their account (/account) with a code texted to their phone. Off until Syltech turns it
    # on: each code is an SMS the ISP pays for, and a texted code is only as safe as the SIM.
    customer_sms_sign_in = models.BooleanField(default=False)
    last_rotation_at = models.DateTimeField(null=True, blank=True)
    next_rotation_at = models.DateTimeField(null=True, blank=True)

    # Danger zone: in "dev" (test) mode every payment prompt charges a token amount, while bills and
    # receipts keep the real amount. For end-to-end testing with real phones and real gateways.
    class Mode(models.TextChoices):
        DEV = "dev", "Development (token charges)"
        PROD = "prod", "Production (real charges)"

    # Each gateway has its own mode, so e.g. M-Pesa can be live while Kopo Kopo is still being tested.
    mode_mpesa = models.CharField(max_length=4, choices=Mode.choices, default=default_payment_mode)
    mode_kopokopo = models.CharField(max_length=4, choices=Mode.choices, default=default_payment_mode)
    test_charge_mpesa = models.PositiveIntegerField(default=1, help_text="KES per prompt in dev mode (M-Pesa).")
    test_charge_kopokopo = models.PositiveIntegerField(default=1, help_text="KES per prompt in dev mode (Kopo Kopo).")
    mode_mpesa_changed_at = models.DateTimeField(null=True, blank=True)
    mode_mpesa_changed_by = models.ForeignKey(settings.AUTH_USER_MODEL, null=True, blank=True,
                                              on_delete=models.SET_NULL, related_name="+")
    mode_kopokopo_changed_at = models.DateTimeField(null=True, blank=True)
    mode_kopokopo_changed_by = models.ForeignKey(settings.AUTH_USER_MODEL, null=True, blank=True,
                                                 on_delete=models.SET_NULL, related_name="+")
    updated_at = models.DateTimeField(auto_now=True)
    updated_by = models.ForeignKey(settings.AUTH_USER_MODEL, null=True, blank=True, on_delete=models.SET_NULL,
                                   related_name="+")

    def __str__(self) -> str:
        return f"rotation {self.rotation_period} at {self.rotation_time:%H:%M}"


class KeyRotation(models.Model):
    """Log of every rotation: who/what triggered it and how many secrets were re-encrypted."""

    class Trigger(models.TextChoices):
        SCHEDULED = "scheduled", "Scheduled"
        MANUAL = "manual", "Manual"
        FIRST_USE = "first_use", "First key"

    isp = models.ForeignKey("tenancy.ISP", null=True, blank=True, on_delete=models.SET_NULL, related_name="+")
    owner_label = models.CharField(max_length=120)
    old_key = models.ForeignKey(DataKey, null=True, blank=True, on_delete=models.SET_NULL, related_name="+")
    new_key = models.ForeignKey(DataKey, null=True, blank=True, on_delete=models.SET_NULL, related_name="+")
    reencrypted = models.PositiveIntegerField(default=0)
    trigger = models.CharField(max_length=10, choices=Trigger.choices)
    actor = models.ForeignKey(settings.AUTH_USER_MODEL, null=True, blank=True, on_delete=models.SET_NULL,
                              related_name="+")
    error = models.CharField(max_length=255, blank=True)
    at = models.DateTimeField(auto_now_add=True, db_index=True)

    class Meta:
        ordering = ["-at"]

    def __str__(self) -> str:
        return f"{self.owner_label} {self.trigger} {self.at:%Y-%m-%d %H:%M}"

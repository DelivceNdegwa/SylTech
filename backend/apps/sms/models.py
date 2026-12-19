"""SMS: provider templates (set up by Syltech, no code), each ISP's provider settings, message templates,
the sent-message log (also what Syltech's per-unit fee is billed from), and broadcasts."""

import uuid
from decimal import Decimal

from django.conf import settings
from django.db import models
from django.db.models import Q


class Provider(models.Model):
    """How to talk to one SMS company, described as data: a request template and how to read the answer.

    Never code: placeholders like {{to}} are filled with values and then encoded, so nothing in a template
    can run. Draft until a platform admin sends a real test through it and marks it verified; only verified
    providers are offered to ISPs. Editing a verified provider sends it back to draft.
    """

    class Status(models.TextChoices):
        DRAFT = "draft", "Draft (not offered to ISPs)"
        VERIFIED = "verified", "Verified"
        DISABLED = "disabled", "Switched off"

    class Format(models.TextChoices):
        JSON = "json", "JSON body"
        FORM = "form", "Form body"
        QUERY = "query", "Query string (GET)"

    class Phone(models.TextChoices):
        P254 = "254", "2547XXXXXXXX"
        PLUS = "+254", "+2547XXXXXXXX"
        LOCAL = "0", "07XXXXXXXX"

    id = models.UUIDField(primary_key=True, default=uuid.uuid4, editable=False)
    name = models.CharField(max_length=60, unique=True)
    website = models.URLField(blank=True)
    status = models.CharField(max_length=10, choices=Status.choices, default=Status.DRAFT)
    method = models.CharField(max_length=6, default="POST")
    url = models.URLField(max_length=300)
    body_format = models.CharField(max_length=6, choices=Format.choices, default=Format.JSON)
    headers = models.JSONField(default=dict, blank=True, help_text='{"apiKey": "{{secret.api_key}}"}')
    params = models.JSONField(default=dict, blank=True, help_text='{"to": "{{to}}", "message": "{{message}}"}')
    secret_fields = models.JSONField(default=list, blank=True,
                                     help_text='[{"key": "api_key", "label": "API key", "secret": true}]')
    sender_label = models.CharField(max_length=40, default="Sender ID")
    phone_format = models.CharField(max_length=4, choices=Phone.choices, default=Phone.P254)
    success_path = models.CharField(max_length=120, blank=True,
                                    help_text="e.g. responses.0.respose-code; empty = any 2xx")
    success_values = models.JSONField(default=list, blank=True, help_text='["200", "Success"]')
    message_id_path = models.CharField(max_length=120, blank=True)
    error_path = models.CharField(max_length=120, blank=True)
    notes = models.TextField(blank=True, max_length=2000)
    builtin = models.BooleanField(default=False)
    version = models.PositiveIntegerField(default=1)
    last_test_at = models.DateTimeField(null=True, blank=True)
    last_test_ok = models.BooleanField(null=True)
    last_test_message = models.CharField(max_length=255, blank=True)
    last_test_version = models.PositiveIntegerField(null=True, blank=True)
    verified_at = models.DateTimeField(null=True, blank=True)
    verified_by = models.ForeignKey(settings.AUTH_USER_MODEL, null=True, blank=True, on_delete=models.SET_NULL,
                                    related_name="+")
    created_at = models.DateTimeField(auto_now_add=True)
    updated_at = models.DateTimeField(auto_now=True)

    class Meta:
        ordering = ["name"]

    def __str__(self) -> str:
        return self.name


class IspSms(models.Model):
    """One ISP's SMS settings: their provider, their credentials (encrypted with their own key) and sender."""

    isp = models.OneToOneField("tenancy.ISP", on_delete=models.CASCADE, related_name="sms")
    provider = models.ForeignKey(Provider, null=True, blank=True, on_delete=models.PROTECT, related_name="+")
    secrets = models.JSONField(default=dict, blank=True, help_text="{field: encrypted value}; never returned.")
    sender_id = models.CharField(max_length=40, blank=True)
    enabled = models.BooleanField(default=True)
    system_alerts = models.BooleanField(default=True, help_text="SMS the ISP about critical outages and finished "
                                                                 "broadcasts.")
    alert_phone = models.CharField(max_length=12, blank=True, help_text="Where alerts go; empty = the owner's phone.")
    last_test_at = models.DateTimeField(null=True, blank=True)
    last_test_ok = models.BooleanField(null=True)
    last_test_message = models.CharField(max_length=255, blank=True)
    updated_at = models.DateTimeField(auto_now=True)

    def __str__(self) -> str:
        return f"SMS for {self.isp_id}"

    @property
    def ready(self) -> bool:
        if not (self.enabled and self.provider_id and self.provider.status == Provider.Status.VERIFIED):
            return False
        needed = [f["key"] for f in self.provider.secret_fields]
        return all(self.secrets.get(k) for k in needed) and bool(self.sender_id)


class Template(models.Model):
    """A message an ISP sends. Action templates (payment received, expiry reminder...) override the
    built-in text; custom ones are for broadcasts."""

    id = models.BigAutoField(primary_key=True)
    isp = models.ForeignKey("tenancy.ISP", on_delete=models.CASCADE, related_name="+")
    action = models.CharField(max_length=24, blank=True, help_text="Empty = a custom (broadcast) template.")
    name = models.CharField(max_length=60)
    body = models.TextField(max_length=640)
    enabled = models.BooleanField(default=True)
    updated_at = models.DateTimeField(auto_now=True)

    class Meta:
        constraints = [models.UniqueConstraint(fields=["isp", "action"], condition=~Q(action=""),
                                               name="sms_template_one_per_action")]
        indexes = [models.Index(fields=["isp", "action"], name="sms_template_isp_idx")]

    def __str__(self) -> str:
        return self.name


class Broadcast(models.Model):
    """One message to many customers, sent in the background."""

    class Status(models.TextChoices):
        QUEUED = "queued", "Queued"
        SENDING = "sending", "Sending"
        DONE = "done", "Sent"
        FAILED = "failed", "Stopped"

    id = models.BigAutoField(primary_key=True)
    isp = models.ForeignKey("tenancy.ISP", on_delete=models.CASCADE, related_name="+")
    body = models.TextField(max_length=640)
    audience = models.JSONField(default=dict)
    audience_label = models.CharField(max_length=160, blank=True)
    status = models.CharField(max_length=8, choices=Status.choices, default=Status.QUEUED)
    total = models.PositiveIntegerField(default=0)
    sent = models.PositiveIntegerField(default=0)
    failed = models.PositiveIntegerField(default=0)
    error = models.CharField(max_length=255, blank=True)
    created_by = models.ForeignKey(settings.AUTH_USER_MODEL, null=True, blank=True, on_delete=models.SET_NULL,
                                   related_name="+")
    created_at = models.DateTimeField(auto_now_add=True)
    finished_at = models.DateTimeField(null=True, blank=True)

    class Meta:
        indexes = [models.Index(fields=["isp", "-id"], name="broadcast_isp_idx"),
                   # broadcasts waiting to start (polled every few seconds)
                   models.Index(fields=["id"], name="broadcast_pending_idx",
                                condition=Q(status__in=["queued", "sending"]))]

    def __str__(self) -> str:
        return f"Broadcast {self.pk}"


class Message(models.Model):
    """Every SMS sent through an ISP's provider. `units` = SMS parts, what Syltech's fee is counted on.
    Kept 13 months (billing and the ISP's history)."""

    class Status(models.TextChoices):
        QUEUED = "queued", "Queued"
        SENT = "sent", "Sent"
        FAILED = "failed", "Failed"

    class Purpose(models.TextChoices):
        ACTION = "action", "Automatic message"
        BROADCAST = "broadcast", "Broadcast"
        SYSTEM = "system", "Alert to the ISP"
        TEST = "test", "Test"

    id = models.BigAutoField(primary_key=True)
    isp = models.ForeignKey("tenancy.ISP", on_delete=models.CASCADE, related_name="+")
    to = models.CharField(max_length=16)
    body = models.TextField(max_length=640)
    units = models.PositiveSmallIntegerField(default=1)
    purpose = models.CharField(max_length=10, choices=Purpose.choices)
    action = models.CharField(max_length=24, blank=True)
    status = models.CharField(max_length=8, choices=Status.choices, default=Status.QUEUED)
    provider_name = models.CharField(max_length=60, blank=True)
    provider_message_id = models.CharField(max_length=80, blank=True)
    error = models.CharField(max_length=255, blank=True)
    broadcast = models.ForeignKey(Broadcast, null=True, blank=True, on_delete=models.SET_NULL, related_name="+")
    dedupe = models.CharField(max_length=80, blank=True, help_text="Stops the same automatic message twice.")
    created_at = models.DateTimeField(auto_now_add=True)
    sent_at = models.DateTimeField(null=True, blank=True)

    class Meta:
        indexes = [
            models.Index(fields=["isp", "-id"], name="smsmsg_isp_idx"),
            models.Index(fields=["isp", "sent_at"], name="smsmsg_isp_sent_idx", condition=Q(status="sent")),
            models.Index(fields=["created_at"], name="smsmsg_created_idx"),
            # the sender polls for queued messages every few seconds: an index of only those stays tiny
            models.Index(fields=["id"], name="smsmsg_queued_idx", condition=Q(status="queued")),
        ]
        constraints = [models.UniqueConstraint(fields=["isp", "dedupe"], condition=~Q(dedupe=""),
                                               name="smsmsg_dedupe")]

    def __str__(self) -> str:
        return f"{self.to}: {self.body[:30]}"


class Pricing(models.Model):
    """Syltech's fee per SMS unit sent through the platform (on top of what the provider charges the ISP).
    One row. Alerts to the ISP and tests are free."""

    id = models.PositiveSmallIntegerField(primary_key=True, default=1)
    fee_per_unit = models.DecimalField(max_digits=8, decimal_places=2, default=Decimal("0.00"))
    currency = models.CharField(max_length=3, default="KES")
    updated_at = models.DateTimeField(auto_now=True)

    def __str__(self) -> str:
        return f"{self.currency} {self.fee_per_unit}/unit"

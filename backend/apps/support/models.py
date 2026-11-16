from django.conf import settings
from django.db import models
from django.db.models import Q


class Ticket(models.Model):
    """A customer's problem, from report to fix: "no internet since morning", "paid but not connected"."""

    class Status(models.TextChoices):
        OPEN = "open", "Open"
        IN_PROGRESS = "in_progress", "Being worked on"
        RESOLVED = "resolved", "Resolved"

    class Category(models.TextChoices):
        NO_INTERNET = "no_internet", "No internet"
        SLOW = "slow", "Slow internet"
        PAYMENT = "payment", "Payment or package"
        DEVICE = "device", "Device or Wi-Fi"
        INSTALL = "install", "Installation or move"
        OTHER = "other", "Other"

    class Priority(models.TextChoices):
        LOW = "low", "Low"
        NORMAL = "normal", "Normal"
        HIGH = "high", "High"

    id = models.BigAutoField(primary_key=True)
    isp = models.ForeignKey("tenancy.ISP", on_delete=models.CASCADE, related_name="+")
    subscriber = models.ForeignKey("subscribers.Subscriber", null=True, blank=True, on_delete=models.SET_NULL,
                                   related_name="tickets")
    router = models.ForeignKey("routers.Router", null=True, blank=True, on_delete=models.SET_NULL, related_name="+")
    title = models.CharField(max_length=140)
    description = models.TextField(blank=True, max_length=4000)
    category = models.CharField(max_length=12, choices=Category.choices, default=Category.OTHER)
    priority = models.CharField(max_length=8, choices=Priority.choices, default=Priority.NORMAL)
    status = models.CharField(max_length=12, choices=Status.choices, default=Status.OPEN)
    contact = models.CharField(max_length=40, blank=True, help_text="Phone to call back, if not the customer's.")
    assignee = models.ForeignKey(settings.AUTH_USER_MODEL, null=True, blank=True, on_delete=models.SET_NULL,
                                 related_name="+")
    created_by = models.ForeignKey(settings.AUTH_USER_MODEL, null=True, blank=True, on_delete=models.SET_NULL,
                                   related_name="+")
    created_at = models.DateTimeField(auto_now_add=True)
    updated_at = models.DateTimeField(auto_now=True)
    resolved_at = models.DateTimeField(null=True, blank=True)

    class Meta:
        indexes = [
            models.Index(fields=["isp", "-id"], name="ticket_isp_id_idx"),
            models.Index(fields=["isp", "status", "-id"], name="ticket_isp_status_idx"),
            models.Index(fields=["isp", "-resolved_at"], name="ticket_isp_resolved_idx",
                         condition=Q(resolved_at__isnull=False)),
            models.Index(fields=["subscriber", "-id"], name="ticket_subscriber_idx"),
        ]

    def __str__(self) -> str:
        return f"#{self.pk} {self.title}"


class TicketNote(models.Model):
    """An update on a ticket: what was tried, what the customer said. Status changes are logged here too."""

    id = models.BigAutoField(primary_key=True)
    ticket = models.ForeignKey(Ticket, on_delete=models.CASCADE, related_name="notes")
    author = models.ForeignKey(settings.AUTH_USER_MODEL, null=True, blank=True, on_delete=models.SET_NULL,
                               related_name="+")
    body = models.TextField(max_length=2000)
    kind = models.CharField(max_length=10, default="note")  # note | status
    created_at = models.DateTimeField(auto_now_add=True)

    class Meta:
        indexes = [models.Index(fields=["ticket", "id"], name="ticketnote_ticket_idx")]

    def __str__(self) -> str:
        return self.body[:40]

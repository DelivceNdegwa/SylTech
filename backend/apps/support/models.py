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


class PlatformTicket(models.Model):
    """An ISP asking Syltech for help (Tickets → Syltech support), or reporting a problem such as a failed SMS
    provider test. Handled in Platform → Inbox: customer support triages and can forward to network, tech or
    finance; replies are seen by the ISP, internal notes are not."""

    class Status(models.TextChoices):
        OPEN = "open", "Open"
        IN_PROGRESS = "in_progress", "Being worked on"
        WAITING = "waiting", "Waiting for the ISP"
        RESOLVED = "resolved", "Resolved"

    class Category(models.TextChoices):
        ROUTERS = "routers", "Routers and network"
        PAYMENTS = "payments", "Payments and M-Pesa"
        SMS = "sms", "SMS"
        BILLING = "billing", "Syltech bill"
        ACCOUNT = "account", "Account and access"
        OTHER = "other", "Something else"

    class Team(models.TextChoices):
        SUPPORT = "support", "Customer support"
        NETWORK = "network_admin", "Network"
        TECH = "tech", "Tech"
        FINANCE = "finance", "Finance"

    # where a new request goes first, by what it's about (support can always forward)
    TEAM_FOR = {"routers": "network_admin", "payments": "tech", "sms": "tech", "billing": "finance",
                "account": "support", "other": "support"}

    id = models.BigAutoField(primary_key=True)
    isp = models.ForeignKey("tenancy.ISP", on_delete=models.CASCADE, related_name="+")
    opened_by = models.ForeignKey(settings.AUTH_USER_MODEL, null=True, on_delete=models.SET_NULL, related_name="+")
    title = models.CharField(max_length=140)
    description = models.TextField(max_length=4000, blank=True)
    category = models.CharField(max_length=10, choices=Category.choices, default=Category.OTHER)
    priority = models.CharField(max_length=8, choices=Ticket.Priority.choices, default=Ticket.Priority.NORMAL)
    status = models.CharField(max_length=12, choices=Status.choices, default=Status.OPEN)
    team = models.CharField(max_length=14, choices=Team.choices, default=Team.SUPPORT)
    assignee = models.ForeignKey(settings.AUTH_USER_MODEL, null=True, blank=True, on_delete=models.SET_NULL,
                                 related_name="+")
    context = models.JSONField(default=dict, blank=True)  # e.g. the SMS provider test that failed
    created_at = models.DateTimeField(auto_now_add=True)
    updated_at = models.DateTimeField(auto_now=True)
    resolved_at = models.DateTimeField(null=True, blank=True)

    class Meta:
        indexes = [
            models.Index(fields=["isp", "-id"], name="pticket_isp_idx"),
            models.Index(fields=["team", "status", "-id"], name="pticket_team_idx"),
            models.Index(fields=["assignee", "status"], name="pticket_assignee_idx"),
        ]

    def __str__(self) -> str:
        return f"#{self.pk} {self.title}"


class PlatformTicketNote(models.Model):
    """A message on a platform ticket: a reply the ISP sees, an internal note, or a status/forward record."""

    class Kind(models.TextChoices):
        REPLY = "reply", "Reply"
        INTERNAL = "internal", "Internal note"
        EVENT = "event", "Change"

    id = models.BigAutoField(primary_key=True)
    ticket = models.ForeignKey(PlatformTicket, on_delete=models.CASCADE, related_name="notes")
    author = models.ForeignKey(settings.AUTH_USER_MODEL, null=True, on_delete=models.SET_NULL, related_name="+")
    from_isp = models.BooleanField(default=False)
    kind = models.CharField(max_length=8, choices=Kind.choices, default=Kind.REPLY)
    body = models.TextField(max_length=4000)
    created_at = models.DateTimeField(auto_now_add=True)

    class Meta:
        indexes = [models.Index(fields=["ticket", "id"], name="pticketnote_ticket_idx")]

    def __str__(self) -> str:
        return self.body[:40]

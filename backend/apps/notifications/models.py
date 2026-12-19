from django.db import models
from django.db.models import Q


class Notification(models.Model):
    """Something an ISP's team should know about (a router down, back up, ...). Shared by the team: one
    "read" for everyone. Small rows, kept 90 days (tasks.prune)."""

    class Severity(models.TextChoices):
        INFO = "info", "Info"
        LOW = "low", "Low"
        HIGH = "high", "High"
        CRITICAL = "critical", "Critical"

    id = models.BigAutoField(primary_key=True)
    isp = models.ForeignKey("tenancy.ISP", on_delete=models.CASCADE, related_name="+")
    kind = models.CharField(max_length=32)  # router_down, router_up, router_critical
    severity = models.CharField(max_length=8, choices=Severity.choices, default=Severity.INFO)
    title = models.CharField(max_length=140)
    body = models.CharField(max_length=280, blank=True)
    link = models.CharField(max_length=200, blank=True)
    created_at = models.DateTimeField(auto_now_add=True)
    read_at = models.DateTimeField(null=True, blank=True)

    class Meta:
        indexes = [
            models.Index(fields=["isp", "-created_at"], name="notif_isp_created_idx"),
            models.Index(fields=["isp"], condition=Q(read_at__isnull=True), name="notif_isp_unread_idx"),
            models.Index(fields=["created_at"], name="notif_created_idx"),  # pruning
            models.Index(fields=["isp", "-id"], name="notif_isp_id_idx"),  # the bell's pages (keyset on the id)
        ]

    def __str__(self) -> str:
        return self.title

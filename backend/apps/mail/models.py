"""Every email Syltech sends, so delivery can be checked and retried. Kept 90 days (tasks.prune).
Bodies are kept for that time too: the development inbox (/dev/phone) and support need to see them."""

from django.db import models
from django.db.models import Q


class Email(models.Model):
    class Status(models.TextChoices):
        QUEUED = "queued", "Queued"
        SENT = "sent", "Sent"
        FAILED = "failed", "Failed"

    id = models.BigAutoField(primary_key=True)
    isp = models.ForeignKey("tenancy.ISP", null=True, blank=True, on_delete=models.CASCADE, related_name="+")
    to = models.EmailField()
    subject = models.CharField(max_length=200)
    text = models.TextField(max_length=8000)
    html = models.TextField(blank=True, max_length=40000)
    kind = models.CharField(max_length=32)  # invite, password_reset, router_down, payment_received, ...
    dedupe = models.CharField(max_length=80, blank=True)
    status = models.CharField(max_length=8, choices=Status.choices, default=Status.QUEUED)
    error = models.CharField(max_length=255, blank=True)
    created_at = models.DateTimeField(auto_now_add=True)
    sent_at = models.DateTimeField(null=True, blank=True)

    class Meta:
        constraints = [
            # the same alert or receipt is never emailed twice to the same person (retries, double events)
            models.UniqueConstraint(fields=["to", "dedupe"], condition=~Q(dedupe=""), name="email_once"),
        ]
        indexes = [
            models.Index(fields=["isp", "-created_at"], name="email_isp_created_idx"),
            models.Index(fields=["created_at"], name="email_created_idx"),
            # the sender polls for queued emails every few seconds: an index of only those stays tiny
            models.Index(fields=["id"], name="email_queued_idx", condition=Q(status="queued")),
        ]

    def __str__(self) -> str:
        return f"{self.to}: {self.subject}"

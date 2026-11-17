from django.conf import settings
from django.db import models


class AuditLog(models.Model):
    """Append-only record of important administrative actions (proposal §2.1)."""

    isp = models.ForeignKey("tenancy.ISP", null=True, blank=True, on_delete=models.CASCADE,
                            related_name="audit_logs")
    actor = models.ForeignKey(settings.AUTH_USER_MODEL, null=True, blank=True,
                              on_delete=models.SET_NULL, related_name="+")
    action = models.CharField(max_length=64)  # e.g. "isp.registered", "tier.updated"
    target_type = models.CharField(max_length=64, blank=True)
    target_id = models.CharField(max_length=64, blank=True)
    target_label = models.CharField(max_length=120, blank=True)  # its name then ("Juja tower"), for the activity log
    payload = models.JSONField(default=dict, blank=True)
    ip_address = models.GenericIPAddressField(null=True, blank=True)
    created_at = models.DateTimeField(auto_now_add=True)

    class Meta:
        indexes = [
            models.Index(fields=["isp", "-created_at"], name="audit_isp_created_idx"),
            models.Index(fields=["action", "-created_at"], name="audit_action_created_idx"),
        ]

    def __str__(self) -> str:
        return f"{self.action} by {self.actor_id} at {self.created_at:%Y-%m-%d %H:%M}"

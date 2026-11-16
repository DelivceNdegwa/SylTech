"""Customer issues: the only thing written to the database by the live collector.

Live readings (who's online, signal, speed) live in Redis for a few minutes and are never stored. When a
reading shows a problem that lasts, an issue is opened (one per customer and kind) and closed when it
clears, so a year of issues for a large ISP is a few MB.
"""

from django.db import models
from django.db.models import Q


class CustomerIssue(models.Model):
    class Kind(models.TextChoices):
        # unhealthy: the customer is having a bad time
        PAID_OFFLINE = "paid_offline", "Paid but not connected"
        RECONNECTS = "reconnects", "Keeps reconnecting"
        WEAK_SIGNAL = "weak_signal", "Weak Wi-Fi signal"
        # anomalies: something is set up wrong (often costs the ISP money)
        NO_LIMIT = "no_limit", "No speed limit on the router"
        OVER_PLAN = "over_plan", "Getting more than their plan"
        AFTER_EXPIRY = "after_expiry", "Online after the package ended"
        SHARING = "sharing", "More devices than the package allows"

    ANOMALIES = (Kind.NO_LIMIT, Kind.OVER_PLAN, Kind.AFTER_EXPIRY, Kind.SHARING)

    id = models.BigAutoField(primary_key=True)
    isp = models.ForeignKey("tenancy.ISP", on_delete=models.CASCADE, related_name="+")
    subscriber = models.ForeignKey("subscribers.Subscriber", on_delete=models.CASCADE, related_name="issues")
    router = models.ForeignKey("routers.Router", null=True, blank=True, on_delete=models.SET_NULL, related_name="+")
    kind = models.CharField(max_length=14, choices=Kind.choices)
    anomaly = models.BooleanField(default=False)
    started_at = models.DateTimeField()
    last_seen_at = models.DateTimeField(help_text="Last time the problem was observed.")
    ended_at = models.DateTimeField(null=True, blank=True)
    evidence = models.JSONField(default=dict, blank=True)  # e.g. {"signal": -79, "device": "Galaxy A14"}

    class Meta:
        constraints = [
            models.UniqueConstraint(fields=["subscriber", "kind"], condition=Q(ended_at__isnull=True),
                                    name="customerissue_one_open_per_kind"),
        ]
        indexes = [
            models.Index(fields=["isp", "-started_at"], name="custissue_isp_started_idx"),
            models.Index(fields=["isp", "anomaly"], name="custissue_isp_open_idx", condition=Q(ended_at__isnull=True)),
            models.Index(fields=["router"], name="custissue_router_open_idx", condition=Q(ended_at__isnull=True)),
            models.Index(fields=["ended_at"], name="custissue_ended_idx", condition=Q(ended_at__isnull=False)),
        ]

    def __str__(self) -> str:
        return f"{self.subscriber_id} {self.kind}"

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


class SpeedTest(models.Model):
    """One speed test, run in a browser against Cloudflare's nearest server (like fast.com) while Syltech watches
    the customer's speed queue on the router. The burst peak is the best second in the opening seconds (the
    package's burst), sustained is the steady speed after it (the plan)."""

    class Target(models.TextChoices):
        CUSTOMER = "customer", "Customer"
        PACKAGE = "package", "Package"

    class Source(models.TextChoices):
        STAFF = "staff", "Staff"
        CUSTOMER = "customer", "Customer"

    isp = models.ForeignKey("tenancy.ISP", on_delete=models.CASCADE, related_name="speed_tests")
    target = models.CharField(max_length=10, choices=Target.choices)
    source = models.CharField(max_length=10, choices=Source.choices, default=Source.STAFF)
    subscriber = models.ForeignKey("subscribers.Subscriber", null=True, blank=True, on_delete=models.CASCADE,
                                   related_name="speed_tests")
    package = models.ForeignKey("packages.Package", null=True, blank=True, on_delete=models.SET_NULL,
                                related_name="speed_tests")
    router = models.ForeignKey("routers.Router", null=True, blank=True, on_delete=models.SET_NULL,
                               related_name="speed_tests")
    started_by = models.ForeignKey("accounts.User", null=True, blank=True, on_delete=models.SET_NULL,
                                   related_name="+")
    login = models.CharField(max_length=64, blank=True)  # the router login being tested (a test login for packages)
    kind = models.CharField(max_length=10, blank=True)  # hotspot | pppoe
    # what the package promises (kbps), copied so old tests still read right after a package changes
    plan_down_kbps = models.PositiveIntegerField(null=True, blank=True)
    plan_up_kbps = models.PositiveIntegerField(null=True, blank=True)
    burst_down_kbps = models.PositiveIntegerField(null=True, blank=True)
    burst_up_kbps = models.PositiveIntegerField(null=True, blank=True)
    burst_seconds = models.PositiveIntegerField(null=True, blank=True)
    # measured on the device
    down_kbps = models.PositiveIntegerField(null=True, blank=True)  # sustained
    up_kbps = models.PositiveIntegerField(null=True, blank=True)
    peak_down_kbps = models.PositiveIntegerField(null=True, blank=True)  # burst peak
    peak_up_kbps = models.PositiveIntegerField(null=True, blank=True)
    latency_ms = models.PositiveIntegerField(null=True, blank=True)
    jitter_ms = models.PositiveIntegerField(null=True, blank=True)
    server = models.CharField(max_length=60, blank=True)  # Cloudflare location, e.g. "Nairobi (NBO)"
    # seen on the router's queue for this login during the test
    router_peak_down_kbps = models.PositiveIntegerField(null=True, blank=True)
    router_down_kbps = models.PositiveIntegerField(null=True, blank=True)
    router_note = models.CharField(max_length=255, blank=True)
    samples = models.JSONField(default=dict, blank=True)  # per-second speeds: {"down": [...], "up": [...]}
    status = models.CharField(max_length=10, default="running")  # running | done | failed
    created_at = models.DateTimeField(auto_now_add=True)
    finished_at = models.DateTimeField(null=True, blank=True)

    class Meta:
        indexes = [models.Index(fields=["isp", "-created_at"]), models.Index(fields=["subscriber", "-created_at"])]

    def __str__(self) -> str:
        return f"Speed test {self.pk} ({self.login})"

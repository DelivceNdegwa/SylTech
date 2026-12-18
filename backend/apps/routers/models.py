import uuid

from django.db import models
from django.db.models import Q
from django.utils import timezone

from apps.core import crypto
from apps.tenancy.models import TenantModel


def wifi_name_or_default(name: str) -> str:
    """A valid Wi-Fi name: printable, single spaces, at most 32 bytes (the Wi-Fi limit)."""
    clean = " ".join("".join(ch for ch in name if ch.isprintable()).split())
    while len(clean.encode()) > 32:
        clean = clean[:-1].rstrip()
    return clean or "Wi-Fi"


class Router(TenantModel):
    """A MikroTik router an ISP has registered with Syltech."""

    class Status(models.TextChoices):
        PENDING = "pending", "Waiting for router"
        CONNECTING = "connecting", "Tunnel up, verifying"
        ONLINE = "online", "Online"
        OFFLINE = "offline", "Offline"
        ERROR = "error", "Needs attention"

    class Mode(models.TextChoices):
        HOTSPOT = "hotspot", "Hotspot"
        PPPOE = "pppoe", "PPPoE"
        BOTH = "both", "Hotspot and PPPoE"

    class Connection(models.TextChoices):
        VPN = "vpn", "Secure tunnel (WireGuard)"
        DIRECT = "direct", "Direct (development only)"
        DEMO = "demo", "Demo router (development only, no device)"

    id = models.UUIDField(primary_key=True, default=uuid.uuid4, editable=False)
    name = models.CharField(max_length=80)
    site = models.CharField(max_length=120, blank=True)
    # Where the router/tower is: shows the ISP on the public "internet near you" map. Optional.
    latitude = models.DecimalField(max_digits=8, decimal_places=5, null=True, blank=True)
    longitude = models.DecimalField(max_digits=8, decimal_places=5, null=True, blank=True)
    # Filled from the pin (apps.geo.kenya, offline): for grouping and filtering by county, sub-county and ward.
    county = models.CharField(max_length=40, blank=True, db_index=True)
    subcounty = models.CharField(max_length=60, blank=True)
    ward = models.CharField(max_length=60, blank=True)
    reach_km = models.DecimalField(max_digits=4, decimal_places=1, default=3,
                                   help_text="How far this site's service reaches; customers inside see this ISP.")
    mode = models.CharField(max_length=10, choices=Mode.choices, default=Mode.BOTH)
    status = models.CharField(max_length=12, choices=Status.choices, default=Status.PENDING)
    connection = models.CharField(max_length=8, choices=Connection.choices, default=Connection.VPN)
    # Off = no longer in use: not health-checked, no downtime records or alerts, left off the dashboard and map.
    enabled = models.BooleanField(default=True)

    class Tunnel(models.TextChoices):
        WIREGUARD = "wireguard", "WireGuard (RouterOS 7)"
        OPENVPN = "openvpn", "OpenVPN (RouterOS 6)"

    # Secure tunnel (connection = vpn). RouterOS 7 uses WireGuard; RouterOS 6 OpenVPN (see routers/openvpn.py).
    tunnel = models.CharField(max_length=10, choices=Tunnel.choices, default=Tunnel.WIREGUARD)
    ovpn_password_enc = models.TextField(blank=True)
    vpn_ip = models.GenericIPAddressField(protocol="IPv4", null=True, blank=True, unique=True)
    wg_public_key = models.CharField(max_length=60, blank=True)
    wg_private_key_enc = models.TextField(blank=True)
    last_handshake_at = models.DateTimeField(null=True, blank=True)
    wg_endpoint = models.CharField(max_length=64, blank=True,
                                   help_text="Router's last public ip:port seen by the hub.")

    # Wi-Fi (radios this router broadcasts on). wifi_name: blank = the ISP's Wi-Fi name.
    wifi_name = models.CharField(max_length=32, blank=True)
    radios = models.JSONField(default=list, blank=True,
                              help_text="Last read: [{name, menu, ssid, mode, disabled, running, band}].")
    wifi_error = models.CharField(max_length=255, blank=True)
    # Hotspot Syltech set up itself after the router connected ("" = not tried yet; ready | skipped | failed)
    hotspot_state = models.CharField(max_length=10, blank=True)
    hotspot_note = models.CharField(max_length=255, blank=True)
    # fingerprint of the sign-in page, domain and server IP last written to the router: when it no longer matches
    # (new server, domain, ISP link or template), Syltech repoints the hotspot by itself
    hotspot_target = models.CharField(max_length=32, blank=True)
    # PPPoE server for home customers (routeros.setup_pppoe): ready / existing (the router's own) / skipped /
    # failed / pending; set up by itself the first time a PPPoE router comes online.
    pppoe_state = models.CharField(max_length=10, blank=True)
    pppoe_note = models.CharField(max_length=255, blank=True)

    # RouterOS API access
    host = models.CharField(max_length=255, blank=True, help_text="Direct mode only.")
    api_port = models.PositiveIntegerField(default=8728)
    api_username = models.CharField(max_length=64, default="syltech-api")
    api_password_enc = models.TextField()

    # What the router reports about itself
    identity = models.CharField(max_length=120, blank=True)
    board_name = models.CharField(max_length=120, blank=True)
    model = models.CharField(max_length=120, blank=True)
    serial = models.CharField(max_length=60, blank=True)
    ros_version = models.CharField(max_length=60, blank=True)
    architecture = models.CharField(max_length=30, blank=True)
    uptime = models.CharField(max_length=40, blank=True)
    cpu_load = models.PositiveSmallIntegerField(null=True, blank=True)
    memory_total = models.BigIntegerField(null=True, blank=True)
    memory_free = models.BigIntegerField(null=True, blank=True)
    stats = models.JSONField(default=dict, blank=True,
                             help_text="Latest clients / connections / traffic / error snapshot.")
    ports = models.JSONField(default=list, blank=True,
                             help_text="Ethernet ports and link state: [{name, running}]")

    last_seen_at = models.DateTimeField(null=True, blank=True)
    first_online_at = models.DateTimeField(null=True, blank=True)
    last_error = models.CharField(max_length=255, blank=True)

    # Package profiles on the router: in sync when the last successful sync started after the last
    # change. A new router starts "changed" so it receives the ISP's packages when it comes online.
    packages_changed_at = models.DateTimeField(default=timezone.now)
    packages_synced_at = models.DateTimeField(null=True, blank=True)
    package_sync_error = models.CharField(max_length=255, blank=True)
    package_profiles = models.JSONField(default=dict, blank=True,
                                        help_text="Profiles Syltech created: {kind: {package_id: name}}")

    class Meta:
        constraints = [
            models.UniqueConstraint(fields=["isp", "name"], name="router_unique_name_per_isp"),
            models.CheckConstraint(
                condition=Q(connection__in=["direct", "demo"]) | Q(vpn_ip__isnull=False),
                name="router_vpn_needs_ip",
            ),
        ]
        indexes = [models.Index(fields=["isp", "status"], name="router_isp_status_idx")]
        ordering = ["name"]

    def __str__(self) -> str:
        return self.name

    # secrets ---------------------------------------------------------------------------------
    @property
    def api_password(self) -> str:
        return crypto.decrypt(self.api_password_enc)

    @api_password.setter
    def api_password(self, value: str) -> None:
        self.api_password_enc = crypto.encrypt(value)

    @property
    def effective_wifi_name(self) -> str:
        return wifi_name_or_default(self.wifi_name or self.isp.wifi_name or self.isp.name)

    @property
    def ovpn_password(self) -> str:
        return crypto.decrypt(self.ovpn_password_enc) if self.ovpn_password_enc else ""

    @ovpn_password.setter
    def ovpn_password(self, value: str) -> None:
        self.ovpn_password_enc = crypto.encrypt(value)

    @property
    def ovpn_username(self) -> str:
        return f"syltech-{str(self.pk).replace('-', '')[:16]}"

    @property
    def wg_private_key(self) -> str:
        return crypto.decrypt(self.wg_private_key_enc) if self.wg_private_key_enc else ""

    @wg_private_key.setter
    def wg_private_key(self, value: str) -> None:
        self.wg_private_key_enc = crypto.encrypt(value)

    @property
    def package_sync_state(self) -> str:
        if self.packages_synced_at is None or self.packages_synced_at < self.packages_changed_at:
            return "pending"
        return "error" if self.package_sync_error else "synced"

    @property
    def api_host(self) -> str:
        return self.vpn_ip if self.connection == self.Connection.VPN else self.host


class RouterEvent(models.Model):
    """Status changes and errors, newest first. Feeds the router timeline and outage history."""

    router = models.ForeignKey(Router, on_delete=models.CASCADE, related_name="events")
    kind = models.CharField(max_length=32)  # created, tunnel_up, online, offline, error, rotated
    message = models.CharField(max_length=255)
    created_at = models.DateTimeField(auto_now_add=True)

    class Meta:
        indexes = [models.Index(fields=["router", "-created_at"], name="routerevent_router_idx")]
        ordering = ["-created_at"]

    def __str__(self) -> str:
        return f"{self.kind}: {self.message}"


class RouterSample(models.Model):
    """One health-check snapshot, for trend lines. Kept for 48 h (see tasks.prune_samples).

    ~1 row per router per minute. At large fleet sizes move this to a TimescaleDB hypertable or a
    monthly-partitioned table; the read path (GET /routers/{id}/samples) is already bounded.
    """

    router = models.ForeignKey(Router, on_delete=models.CASCADE, related_name="samples")
    at = models.DateTimeField()
    clients = models.PositiveIntegerField(default=0)
    pppoe = models.PositiveIntegerField(default=0)
    hotspot = models.PositiveIntegerField(default=0)
    dhcp = models.PositiveIntegerField(default=0)
    wireless = models.PositiveIntegerField(default=0)
    connections = models.PositiveIntegerField(default=0)
    rx_bps = models.BigIntegerField(default=0)
    tx_bps = models.BigIntegerField(default=0)
    errors_delta = models.PositiveIntegerField(default=0)
    cpu_load = models.PositiveSmallIntegerField(null=True)

    class Meta:
        indexes = [models.Index(fields=["router", "-at"], name="routersample_router_at_idx"),
                   models.Index(fields=["at"], name="routersample_at_idx")]

    def __str__(self) -> str:
        return f"{self.router_id} @ {self.at:%H:%M}"


class RouterIncident(models.Model):
    """One outage: when a router stopped answering and when it came back. One small row per outage (not per
    check), so a year of history for a large fleet stays tiny. Availability is computed from these.

    `severity` is the highest level the outage reached (see incidents.severity_of); `notified` the highest one
    the ISP was told about.
    """

    class Severity(models.TextChoices):
        LOW = "low", "Low"
        HIGH = "high", "High"
        CRITICAL = "critical", "Critical"

    id = models.BigAutoField(primary_key=True)
    isp = models.ForeignKey("tenancy.ISP", on_delete=models.CASCADE, related_name="+")
    router = models.ForeignKey(Router, on_delete=models.CASCADE, related_name="incidents")
    started_at = models.DateTimeField()
    ended_at = models.DateTimeField(null=True, blank=True)
    cause = models.CharField(max_length=16)  # offline (stopped answering) | error (answers, refuses Syltech)
    customers = models.PositiveIntegerField(default=0, help_text="Customers on this router when it went down.")
    severity = models.CharField(max_length=8, choices=Severity.choices, default=Severity.LOW)
    notified = models.CharField(max_length=8, blank=True)
    note = models.CharField(max_length=120, blank=True)

    class Meta:
        indexes = [
            models.Index(fields=["isp", "-started_at"], name="incident_isp_started_idx"),
            models.Index(fields=["router", "-started_at"], name="incident_router_started_idx"),
            models.Index(fields=["isp"], condition=models.Q(ended_at__isnull=True), name="incident_isp_open_idx"),
        ]
        constraints = [
            models.UniqueConstraint(fields=["router"], condition=models.Q(ended_at__isnull=True),
                                    name="incident_one_open_per_router"),
        ]

    def __str__(self) -> str:
        return f"{self.router_id} down {self.started_at:%Y-%m-%d %H:%M}"


class SetupTemplate(models.Model):
    """A router setup template changed under Platform → Settings → Router setup (routers/setup_templates.py).
    No row = the built-in default."""
    key = models.CharField(max_length=32, primary_key=True)
    body = models.TextField()
    updated_at = models.DateTimeField(auto_now=True)
    updated_by = models.ForeignKey("accounts.User", null=True, blank=True, on_delete=models.SET_NULL, related_name="+")

    def __str__(self) -> str:
        return self.key


class SetupTemplateVersion(models.Model):
    """Every save (and reset), so any earlier version can be restored."""
    key = models.CharField(max_length=32, db_index=True)
    body = models.TextField()
    note = models.CharField(max_length=200, blank=True)
    saved_at = models.DateTimeField(auto_now_add=True)
    saved_by = models.ForeignKey("accounts.User", null=True, blank=True, on_delete=models.SET_NULL, related_name="+")

    class Meta:
        ordering = ["-saved_at"]

    def __str__(self) -> str:
        return f"{self.key} @ {self.saved_at:%Y-%m-%d %H:%M}"

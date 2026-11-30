"""Which alerts reach an ISP's team by email, and who on the team gets them.

In-app alerts (the bell) always appear. Email is per ISP and per kind of alert (Settings → Notifications);
each kind goes to the roles it concerns, e.g. outages to technicians, invoices to finance.
"""

EVENTS: dict[str, dict] = {
    "router_down": {"label": "A router is down (urgent outages only)", "roles": ("owner", "admin", "technician"),
                    "email": True, "min_severity": "high"},
    "router_up": {"label": "A router is back online", "roles": ("owner", "admin", "technician"), "email": False},
    "broadcast_done": {"label": "A broadcast finished sending", "roles": ("owner", "admin", "support"), "email": True},
    "invoice_due": {"label": "Your Syltech invoice is ready", "roles": ("owner", "admin", "finance"), "email": True},
    "invoice_paid": {"label": "Payment to Syltech received", "roles": ("owner", "admin", "finance"), "email": True},
    "trial_ending": {"label": "Your free trial is ending", "roles": ("owner", "admin", "finance"), "email": True},
    "trial_ended": {"label": "Your free trial has ended", "roles": ("owner", "admin", "finance"), "email": True},
    "customer_ticket": {"label": "A customer reported a problem from their account",
                        "roles": ("owner", "admin", "support"), "email": False},
    "support_reply": {"label": "Syltech replied to a support request", "roles": ("owner", "admin"), "email": False},
}
CUSTOMER_EMAIL = "customer_email"  # also email customers who have an address: receipts, reminders, package ended
SEVERITY_RANK = {"info": 0, "low": 1, "high": 2, "critical": 3}


def current(isp) -> dict:
    """{"router_down": True, ..., "customer_email": True} with defaults filled in."""
    saved = (getattr(isp, "notify_prefs", None) or {})
    out = {k: bool(saved.get(k, e["email"])) for k, e in EVENTS.items()}
    out[CUSTOMER_EMAIL] = bool(saved.get(CUSTOMER_EMAIL, True))
    return out


def wants_email(isp, kind: str, severity: str = "info") -> bool:
    e = EVENTS.get(kind)
    if e is None or not current(isp).get(kind):
        return False
    return SEVERITY_RANK.get(severity, 0) >= SEVERITY_RANK.get(e.get("min_severity", "info"), 0)


def recipients(isp, kind: str) -> list[tuple[str, str]]:
    """(email, first name) of the active team members whose role this alert concerns."""
    from apps.tenancy.models import Membership

    roles = EVENTS.get(kind, {}).get("roles", ("owner",))
    return [(m.user.email, (m.user.full_name or "").split(" ")[0])
            for m in Membership.objects.filter(isp=isp, is_active=True, user__is_active=True, role__in=roles)
            .select_related("user").only("user__email", "user__full_name")[:50]]

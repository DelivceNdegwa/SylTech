"""Who may see and change what: one table per side, checked on every request.

Platform staff (Syltech's own team) have a platform role. ISP staff have a role on their membership. Each
table maps API path prefixes to the roles that may read (GET/HEAD) and the roles that may write; the
longest matching prefix wins. The dashboard asks /me for the same table to build the menu, so the menu
and the server never disagree.
"""
import re

ALL = "*"

# ---- platform ------------------------------------------------------------------------------------------

SUPER, NETWORK, TECH, SUPPORT, FINANCE = "super_admin", "network_admin", "tech", "support", "finance"
PLATFORM_ROLES = {
    SUPER: "Super admin",
    NETWORK: "Network admin",
    TECH: "Tech",
    SUPPORT: "Customer support",
    FINANCE: "Finance",
}

# section: (path prefixes, roles that can read, roles that can write)
PLATFORM_SECTIONS: dict[str, tuple[tuple[str, ...], set | str, set | str]] = {
    "account": (("/platform-auth",), ALL, ALL),  # your own sign-in, profile and tour
    "places": (("/geo",), ALL, ALL),  # place search and county/ward outlines for maps
    "overview": (("/platform/stats",), ALL, {SUPER}),
    "network": (("/platform/network",), {SUPER, NETWORK, TECH, SUPPORT}, {SUPER, NETWORK}),
    "isps": (("/platform/isps",), ALL, {SUPER, SUPPORT, FINANCE}),
    # setting an ISP up for them, and leaving the rest to them (same roles as X-Assist-ISP)
    "onboarding": (("/platform/onboarding",), ALL, {SUPER, SUPPORT, NETWORK, TECH}),
    "billing": (("/platform/billing",), {SUPER, FINANCE, SUPPORT}, {SUPER, FINANCE}),
    "tariff": (("/platform/tariff", "/platform/tiers", "/platform/addon-pricing"), {SUPER, FINANCE, SUPPORT},
               {SUPER, FINANCE}),
    "content": (("/platform/content",), {SUPER, SUPPORT}, {SUPER, SUPPORT}),
    "sms": (("/platform/sms",), {SUPER, TECH, SUPPORT}, {SUPER, TECH}),
    "sms_pricing": (("/platform/sms/pricing",), {SUPER, TECH, FINANCE}, {SUPER, FINANCE}),
    "payments": (("/platform/payments",), {SUPER, TECH, FINANCE}, {SUPER, TECH}),
    "security": (("/platform/security",), {SUPER, TECH}, {SUPER, TECH}),
    "payment_mode": (("/platform/security/payment-mode",), ALL, {SUPER, TECH}),  # the test-mode banner
    "staff": (("/platform/staff",), {SUPER}, {SUPER}),
    "activity": (("/platform/activity",), {SUPER}, {SUPER}),
    "router_setup": (("/platform/router-setup",), {SUPER, TECH, NETWORK}, {SUPER, TECH}),
    "inbox": (("/platform/inbox",), ALL, ALL),  # each role sees its team's queue (support/platform_api.py)
}

# ---- ISP -----------------------------------------------------------------------------------------------

OWNER, ADMIN, ISP_SUPPORT, ISP_FINANCE, TECHNICIAN = "owner", "admin", "support", "finance", "technician"
MANAGERS = {OWNER, ADMIN}

ISP_SECTIONS: dict[str, tuple[tuple[str, ...], set | str, set | str]] = {
    "overview": (("/isp/current", "/analytics/down-now"), ALL, MANAGERS),
    "alerts": (("/notifications",), ALL, ALL),  # everyone's bell: reading and marking as read
    "notify_settings": (("/notifications/prefs",), MANAGERS, MANAGERS),
    "routers": (("/routers",), {OWNER, ADMIN, TECHNICIAN, ISP_SUPPORT}, {OWNER, ADMIN, TECHNICIAN}),
    "packages": (("/packages", "/bandwidths", "/package-sync"), ALL, {OWNER, ADMIN}),
    "subscribers": (("/subscribers",), {OWNER, ADMIN, ISP_SUPPORT, ISP_FINANCE, TECHNICIAN},
                    {OWNER, ADMIN, ISP_SUPPORT}),
    "payments": (("/isp/payments/transactions",), {OWNER, ADMIN, ISP_FINANCE, ISP_SUPPORT},
                 {OWNER, ADMIN, ISP_FINANCE, ISP_SUPPORT}),  # write = match paybill payments to customers
    "payment_settings": (("/isp/payments",), {OWNER, ADMIN, ISP_FINANCE}, {OWNER, ADMIN}),
    "vouchers": (("/vouchers",), {OWNER, ADMIN, ISP_SUPPORT, ISP_FINANCE}, {OWNER, ADMIN, ISP_SUPPORT}),
    "availability": (("/analytics/availability", "/analytics/incidents", "/analytics/live"),
                     {OWNER, ADMIN, TECHNICIAN, ISP_SUPPORT}, {OWNER, ADMIN, TECHNICIAN}),
    "customer_analytics": (("/analytics/customers",), {OWNER, ADMIN, ISP_SUPPORT, ISP_FINANCE}, {OWNER, ADMIN}),
    "payment_analytics": (("/analytics/payments",), {OWNER, ADMIN, ISP_FINANCE}, {OWNER, ADMIN}),
    "tickets": (("/tickets",), {OWNER, ADMIN, ISP_SUPPORT, TECHNICIAN}, {OWNER, ADMIN, ISP_SUPPORT, TECHNICIAN}),
    "sms": (("/isp/sms",), {OWNER, ADMIN, ISP_SUPPORT}, {OWNER, ADMIN}),
    "billing": (("/isp/billing",), {OWNER, ADMIN, ISP_FINANCE}, {OWNER, ADMIN, ISP_FINANCE}),
    "team": (("/isp/team",), MANAGERS, MANAGERS),
    "activity": (("/isp/activity",), MANAGERS, MANAGERS),  # who did what: owner and admins
    "syltech_support": (("/isp/support",), ALL, ALL),  # anyone on the team can ask Syltech for help
}


def _match(table: dict, path: str):
    best, best_len = None, -1
    for name, (prefixes, read, write) in table.items():
        for p in prefixes:
            if (path == p or path.startswith(p.rstrip("/") + "/") or path.startswith(p + "?")) and len(p) > best_len:
                best, best_len = (name, read, write), len(p)
    return best


def _has(roles, role: str) -> bool:
    return roles == ALL or role in roles


def allowed(table: dict, role: str, method: str, path: str, default_read=ALL, default_write=ALL) -> bool:
    """May this role make this request? `path` is relative to the API root, e.g. /platform/billing/invoices."""
    hit = _match(table, path)
    read, write = (hit[1], hit[2]) if hit else (default_read, default_write)
    return _has(read if method in ("GET", "HEAD", "OPTIONS") else write, role)


def access(table: dict, role: str) -> dict[str, str]:
    """{section: "write" | "read"} for the sections this role can see (for building menus)."""
    out = {}
    for name, (_, read, write) in table.items():
        if _has(write, role):
            out[name] = "write"
        elif _has(read, role):
            out[name] = "read"
    return out


def platform_allowed(role: str, method: str, path: str) -> bool:
    if role == SUPER:
        return True
    # Anything not listed belongs to super admins only, so a new platform endpoint is safe by default.
    return allowed(PLATFORM_SECTIONS, role, method, path, default_read={SUPER}, default_write={SUPER})


# Writes a role may make outside its sections: technicians pin a customer's location on site.
_EXTRA_WRITES = {TECHNICIAN: re.compile(r"^/subscribers/[0-9a-f-]{36}/location$")}


def isp_allowed(role: str, method: str, path: str) -> bool:
    if role == OWNER:
        return True
    extra = _EXTRA_WRITES.get(role)
    if extra and method == "PUT" and extra.match(path):
        return True
    return allowed(ISP_SECTIONS, role, method, path)

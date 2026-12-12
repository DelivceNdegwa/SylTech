"""The activity log: audit records as plain sentences, grouped into categories people filter by.

Every action recorded with apps.audit.services.record should have a line here; one that doesn't still shows
(as its raw name) so nothing is ever hidden. Payload details are shown as short "key: value" pairs, skipping
anything secret-looking.
"""
from __future__ import annotations

CATEGORIES = {
    "sign_in": "Sign-ins",
    "team": "Team",
    "network": "Routers",
    "packages": "Packages",
    "customers": "Customers",
    "payments": "Payments",
    "messages": "SMS and alerts",
    "settings": "Settings",
    "billing": "Billing",
    "security": "Security",
    "platform": "Platform",
    "support": "Support",
}

# action: (category, what happened). The target's name, when there is one, follows the phrase.
ACTIONS: dict[str, tuple[str, str]] = {
    "auth.login": ("sign_in", "signed in"),
    "auth.platform_login": ("sign_in", "signed in to the platform console"),
    "auth.invite_accepted": ("team", "accepted their invitation and joined"),
    "auth.password_reset_requested": ("sign_in", "asked for a password reset link"),
    "auth.password_reset": ("sign_in", "reset their password"),
    "auth.profile_updated": ("settings", "updated their profile"),
    "isp.registered": ("platform", "signed up the business"),
    "isp.profile_updated": ("settings", "updated the business details"),
    "isp.notify_prefs": ("settings", "changed who gets notified"),
    "isp.charges_accepted": ("billing", "switched on a paid add-on"),
    "isp.export": ("settings", "downloaded a report"),
    "isp.staff_invited": ("team", "invited"),
    "isp.staff_changed": ("team", "changed the role or access of"),
    "isp.owner_reinvited": ("platform", "sent a new invitation to the owner of"),
    "isp.marked_paid": ("billing", "marked as paid (trial no longer applies)"),
    "isp.trial_changed": ("billing", "changed the free trial of"),
    "isp.trial_ended": ("billing", "free trial ended, locked until paid:"),
    "isp.setup_handed_over": ("platform", "left the remaining setup steps to"),
    "isp.status_changed": ("platform", "changed the account status of"),
    "isp.tier_changed": ("platform", "changed the plan of"),
    "router.created": ("network", "added the router"),
    "router.deleted": ("network", "deleted the router"),
    "router.enabled": ("network", "switched on or off the router"),
    "router.credentials_rotated": ("security", "renewed the sign-in Syltech uses on"),
    "router.hotspot_setup": ("network", "asked Syltech to set up the hotspot on"),
    "router.pppoe_setup": ("network", "asked Syltech to set up PPPoE on"),
    "router.session_cut": ("network", "disconnected a live session on"),
    "subscriber.device_linked": ("customers", "linked a phone to"),
    "subscriber.device_moved": ("customers", "moved a phone away from"),
    "router.wifi_changed": ("network", "changed the Wi-Fi name of"),
    "router.setup_downloaded": ("network", "downloaded the setup (the router ran the one-paste script) for"),
    "bandwidth.created": ("packages", "created the speed"),
    "bandwidth.updated": ("packages", "changed the speed"),
    "bandwidth.deleted": ("packages", "deleted the speed"),
    "package.created": ("packages", "created the package"),
    "package.updated": ("packages", "changed the package"),
    "package.deleted": ("packages", "deleted the package"),
    "package.activated": ("packages", "switched on or off the package"),
    "subscriber.created": ("customers", "added the customer"),
    "subscriber.deleted": ("customers", "deleted the customer"),
    "subscriber.disabled": ("customers", "blocked or unblocked"),
    "subscriber.located": ("customers", "pinned the location of"),
    "subscriber.package_assigned": ("customers", "changed the package of"),
    "subscriber.expiry_changed": ("customers", "changed when the service ends for"),
    "subscriber.password_viewed": ("security", "viewed the PPPoE password of"),
    "subscriber.password_reset": ("security", "reset the PPPoE password of"),
    "vouchers.batch_created": ("payments", "printed vouchers"),
    "vouchers.batch_voided": ("payments", "cancelled a voucher batch"),
    "vouchers.exported": ("payments", "downloaded voucher codes"),
    "payments.gateway_selected": ("payments", "chose the payment gateway"),
    "payments.paybill_assigned": ("payments", "matched a paybill payment to"),
    "mpesa.settings_saved": ("payments", "saved the M-Pesa settings"),
    "mpesa.connection_tested": ("payments", "tested the M-Pesa connection"),
    "kopokopo.settings_saved": ("payments", "saved the Kopo Kopo settings"),
    "sms.settings_saved": ("messages", "saved the SMS settings"),
    "sms.broadcast": ("messages", "sent a broadcast"),
    "sms.provider_saved": ("platform", "saved the SMS provider"),
    "sms.provider_tested": ("platform", "tested the SMS provider"),
    "sms.provider_verified": ("platform", "verified the SMS provider"),
    "sms.provider_failed": ("platform", "marked as failing the SMS provider"),
    "sms.pricing_updated": ("billing", "changed the SMS price"),
    "invoice.payment_recorded": ("billing", "recorded a payment on"),
    "invoice.payment_reversed": ("billing", "reversed a payment on"),
    "invoice.status_changed": ("billing", "changed the status of"),
    "tariff.updated": ("billing", "changed the tariff"),
    "tier.created": ("billing", "created the plan"),
    "tier.updated": ("billing", "changed the plan"),
    "platform.router_setup_changed": ("platform", "changed a router setup template"),
    "platform.addon_pricing": ("billing", "changed add-on prices"),
    "platform.staff_invited": ("team", "invited to the Syltech team"),
    "platform.staff_changed": ("team", "changed the role or access of"),
    "platform.staff_link": ("team", "sent a new sign-in link to"),
    "security.key_rotated": ("security", "rotated the encryption key for"),
    "security.payment_mode_changed": ("security", "switched payment test mode"),
    "security.rotation_schedule_changed": ("security", "changed the key rotation schedule"),
    "content.directory_changed": ("platform", "changed the ISP directory"),
    "content.legal_saved": ("platform", "edited"),
    "content.faq_saved": ("platform", "edited the FAQ"),
    "content.post_saved": ("platform", "edited the post"),
    "support.platform_ticket_opened": ("support", "asked Syltech for help:"),
    "support.platform_ticket_changed": ("support", "updated the support request"),
}

SECRETISH = ("token", "secret", "password", "passkey", "key", "pin")
PAYLOAD_SKIP = {"name", "title"}  # already in the sentence


def category_of(action: str) -> str:
    return ACTIONS.get(action, ("settings", ""))[0]


def actions_in(category: str) -> list[str]:
    return [a for a, (c, _) in ACTIONS.items() if c == category]


def _value(v) -> str:
    if isinstance(v, bool):
        return "yes" if v else "no"
    if isinstance(v, list) and len(v) == 2 and not any(isinstance(x, (list, dict)) for x in v):
        return f"{_value(v[0])} → {_value(v[1])}"
    if isinstance(v, list):
        return ", ".join(_value(x) for x in v[:6]) + ("…" if len(v) > 6 else "")
    if isinstance(v, dict):
        return ", ".join(f"{k} {_value(x)}" for k, x in list(v.items())[:6])
    return "—" if v in (None, "") else str(v)


def details(payload: dict) -> str:
    out = []
    for k, v in (payload or {}).items():
        if k in PAYLOAD_SKIP or any(s in k.lower() for s in SECRETISH) and k != "secrets_changed":
            continue
        out.append(f"{k.replace('_', ' ')}: {_value(v)}")
    return "; ".join(out)[:300]


def sentence(action: str, label: str, payload: dict) -> str:
    phrase = ACTIONS.get(action, ("", action))[1]
    name = label or (payload or {}).get("name") or (payload or {}).get("title") or ""
    return f"{phrase} {name}".strip() if name else phrase

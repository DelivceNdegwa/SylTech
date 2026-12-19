"""Sending SMS for an ISP: automatic messages (payment received, expiry), alerts to the ISP itself,
broadcasts, and tests. Every message is a row in Message first and is sent by a Celery task, never inside a
web request or a database transaction."""

import re
from datetime import timedelta

from django.conf import settings
from django.db import IntegrityError, transaction
from django.db.models import Q
from django.utils import timezone

from apps.core.errors import ApiError

from .models import Broadcast, IspSms, Message, Provider, Template

PLACEHOLDERS = {
    "name": "Customer's name (or 'there')",
    "package": "Package name",
    "amount": "Amount paid, e.g. 60",
    "expires": "When their time ends, e.g. Tue 16 Nov, 9:00 PM",
    "receipt": "M-Pesa receipt",
    "login": "Their login: the Wi-Fi login code (hotspot) or PPPoE username",
    "isp": "Your business name",
    "isp_phone": "Your contact phone",
}

ACTIONS = {
    "payment_received": {
        "name": "Payment received",
        "when": "A customer pays by M-Pesa and their package starts.",
        "body": "Hi {{name}}, we received KES {{amount}} for {{package}}. You're connected until {{expires}}. "
                "Login: {{login}}. Receipt {{receipt}}. {{isp}}",
    },
    "expiry_reminder": {
        "name": "Expiry reminder",
        "when": "About a day before a home (PPPoE) customer's package ends.",
        "body": "Hi {{name}}, your {{package}} internet ends {{expires}}. Renew by M-Pesa to stay connected. "
                "Questions? Call {{isp_phone}}. {{isp}}",
    },
    "expired": {
        "name": "Package ended",
        "when": "A home (PPPoE) customer's package has just ended.",
        "body": "Hi {{name}}, your {{package}} internet has ended. Renew by M-Pesa to get back online. {{isp}}",
    },
}

TOKEN = re.compile(r"\{\{\s*([a-z_]+)\s*\}\}")
DEMO_PROVIDER = "Test phone (development)"  # made by seed_demo; see deliver()
MAX_BODY = 640


def check_text(body: str) -> str:
    body = (body or "").strip()
    if not body:
        raise ApiError("Write the message.", code="validation_error", details={"field": "body"})
    if len(body) > MAX_BODY:
        raise ApiError(f"Keep it under {MAX_BODY} characters.", code="validation_error", details={"field": "body"})
    unknown = {t for t in TOKEN.findall(body) if t not in PLACEHOLDERS}
    if unknown:
        raise ApiError(f"Unknown placeholder {{{{{sorted(unknown)[0]}}}}}. Available: "
                       + ", ".join(f"{{{{{k}}}}}" for k in PLACEHOLDERS), code="validation_error",
                       details={"field": "body"})
    return body


def render(body: str, ctx: dict) -> str:
    return TOKEN.sub(lambda m: str(ctx.get(m.group(1), "")), body).strip()


def when(dt) -> str:
    return timezone.localtime(dt).strftime("%a %d %b, %-I:%M %p") if dt else ""


def context_for(sub, *, isp=None, amount="", receipt="") -> dict:
    isp = isp or sub.isp
    return {"name": (sub.full_name or "").split(" ")[0] or "there", "package": sub.package.name if sub.package else "",
            "amount": amount, "expires": when(sub.expires_at), "receipt": receipt, "isp": isp.name,
            "isp_phone": isp.phone, "login": sub.username}


# --- config ----------------------------------------------------------------------------------------------


def config(isp_id) -> IspSms | None:
    return IspSms.objects.select_related("provider").filter(isp_id=isp_id).first()


def secrets_of(cfg: IspSms) -> dict:
    from apps.security import keyring

    return {k: keyring.decrypt(v) for k, v in (cfg.secrets or {}).items() if v}


def save_config(isp, *, provider: Provider | None, secrets: dict, sender_id: str, enabled: bool,
                system_alerts: bool, alert_phone: str) -> IspSms:
    from apps.security import keyring

    with transaction.atomic():
        cfg, _ = IspSms.objects.select_for_update().get_or_create(isp=isp)
        if provider is not None and provider.pk != cfg.provider_id:
            cfg.provider = provider
            cfg.secrets = {}  # another company's keys mean nothing here
        stored = dict(cfg.secrets or {})
        allowed = {f["key"] for f in (cfg.provider.secret_fields if cfg.provider else [])}
        for k, v in secrets.items():
            if k in allowed and v:
                stored[k] = keyring.encrypt(isp.pk, v)
        cfg.secrets = {k: v for k, v in stored.items() if k in allowed}
        cfg.sender_id, cfg.enabled = sender_id.strip(), enabled
        cfg.system_alerts, cfg.alert_phone = system_alerts, alert_phone
        cfg.last_test_at = cfg.last_test_ok = None
        cfg.last_test_message = ""
        cfg.save()
    return cfg


def template_body(isp_id, action: str) -> tuple[str, bool]:
    t = Template.objects.filter(isp_id=isp_id, action=action).only("body", "enabled").first()
    return (t.body, t.enabled) if t else (ACTIONS[action]["body"], True)


# --- queueing --------------------------------------------------------------------------------------------


def queue(isp_id, *, to: str, body: str, purpose: str, action: str = "", dedupe: str = "", broadcast=None,
          send: bool = True) -> Message | None:
    """Record the message; the sending task picks it up after commit. Returns None for a duplicate."""
    from .engine import units

    try:
        with transaction.atomic():
            m = Message.objects.create(isp_id=isp_id, to=to, body=body[:MAX_BODY], units=units(body), purpose=purpose,
                                       action=action, dedupe=dedupe[:80], broadcast=broadcast)
    except IntegrityError:
        return None  # already sent this automatic message
    if send and not settings.GO_GATEWAY:  # with syld, it sends every queued message within seconds
        from . import tasks

        transaction.on_commit(lambda: tasks.deliver.delay(m.pk))
    return m


def deliver(message_id: int, client=None) -> str:
    """Send one queued message through the ISP's provider. Returns sent / failed / retry."""
    from . import engine

    m = Message.objects.filter(pk=message_id, status=Message.Status.QUEUED).first()
    if m is None:
        return "skipped"
    cfg = config(m.isp_id)
    if cfg is None or not cfg.ready:
        Message.objects.filter(pk=m.pk).update(status=Message.Status.FAILED,
                                               error="SMS isn't set up or the provider isn't available.")
        return "failed"
    p = cfg.provider
    from apps.core import demo

    if demo.enabled() and p.name == DEMO_PROVIDER:  # development: lands on /dev/phone, nothing leaves the machine
        Message.objects.filter(pk=m.pk).update(status=Message.Status.SENT, provider_name=p.name,
                                               provider_message_id=f"SIM-{m.pk}", sent_at=timezone.now())
        return "sent"
    try:
        req = engine.build(p, secrets=secrets_of(cfg), sender=cfg.sender_id, to=m.to, message=m.body)
        res = engine.send(req, p, client=client)
    except engine.SendError as exc:
        if exc.retryable:
            return "retry"
        Message.objects.filter(pk=m.pk).update(status=Message.Status.FAILED, error=exc.message[:255],
                                               provider_name=p.name)
        return "failed"
    except engine.TemplateError as exc:
        Message.objects.filter(pk=m.pk).update(status=Message.Status.FAILED, error=str(exc)[:255],
                                               provider_name=p.name)
        return "failed"
    Message.objects.filter(pk=m.pk).update(
        status=Message.Status.SENT if res.ok else Message.Status.FAILED, provider_name=p.name,
        provider_message_id=res.message_id, error=res.error, sent_at=timezone.now() if res.ok else None)
    return "sent" if res.ok else "failed"


def can_send(isp) -> bool:
    cfg = config(isp.pk)
    return bool(cfg and cfg.ready)


EMAIL_SUBJECT = {"payment_received": "Payment received", "expiry_reminder": "Your internet package ends soon",
                 "expired": "Your internet package has ended"}


def _email_customer(sub, action: str, body: str, dedupe: str) -> None:
    """The same message by email, for customers with an address (if the ISP keeps customer emails on)."""
    from apps.mail import services as mail
    from apps.notifications import prefs

    if not sub.email or not prefs.current(sub.isp).get(prefs.CUSTOMER_EMAIL):
        return
    mail.send(to=sub.email, subject=f"{EMAIL_SUBJECT.get(action, 'Your internet')} · {sub.isp.name}",
              title=EMAIL_SUBJECT.get(action, sub.isp.name), lines=[body], kind=f"customer_{action}",
              isp_id=sub.isp_id, dedupe=f"c:{dedupe}", footer=f"From {sub.isp.name}, your internet provider.")


def send_action(sub, action: str, *, dedupe: str, **ctx) -> Message | None:
    """An automatic message to a customer: by SMS if the ISP has SMS on, and by email if they have an address.
    The wording is the ISP's (Settings → SMS → Messages) for both."""
    isp = sub.isp
    if sub.email:
        body, enabled = template_body(isp.pk, action)
        if enabled:
            _email_customer(sub, action, render(body, context_for(sub, isp=isp, **ctx)), dedupe)
    if not (isp.addons or {}).get("sms") or not sub.phone or not can_send(isp):
        return None
    body, enabled = template_body(isp.pk, action)
    if not enabled:
        return None
    return queue(isp.pk, to=sub.phone, body=render(body, context_for(sub, isp=isp, **ctx)), purpose="action",
                 action=action, dedupe=dedupe)


def alert_isp(isp_id, text: str, dedupe: str = "") -> Message | None:
    """An alert to the ISP itself (critical outage, broadcast finished), if they keep alerts on. Free."""
    from apps.tenancy.models import ISP

    cfg = config(isp_id)
    if cfg is None or not cfg.system_alerts or not cfg.ready:
        return None
    isp = ISP.objects.select_related("owner").only("phone", "owner__phone").get(pk=isp_id)
    to = cfg.alert_phone or getattr(isp.owner, "phone", "") or isp.phone
    if not to:
        return None
    return queue(isp_id, to=to, body=text[:300], purpose="system", dedupe=dedupe)


# --- broadcasts ------------------------------------------------------------------------------------------


AUDIENCE_STATES = ("active", "expiring", "expired", "all")


def audience_qs(isp, audience: dict):
    """Customers a broadcast reaches: with a phone, on a package that allows broadcasts, matching the filters."""
    from apps.subscribers.models import Subscriber

    now = timezone.now()
    qs = Subscriber.objects.filter(isp=isp, is_disabled=False, package__allow_broadcasts=True).exclude(phone="")
    kind = audience.get("kind")
    if kind in ("pppoe", "hotspot"):
        qs = qs.filter(kind=kind)
    state = audience.get("state", "active")
    if state == "active":
        qs = qs.filter(expires_at__gt=now)
    elif state == "expiring":
        qs = qs.filter(expires_at__gt=now, expires_at__lte=now + timedelta(days=3))
    elif state == "expired":
        qs = qs.filter(expires_at__lte=now, expires_at__gt=now - timedelta(days=30))
    if audience.get("router_id"):
        qs = qs.filter(Q(router_id=audience["router_id"]) | Q(kind="hotspot", router__isnull=True))
    if audience.get("package_id"):
        qs = qs.filter(package_id=audience["package_id"])
    return qs


def start_broadcast(isp, *, body: str, audience: dict, label: str, user) -> Broadcast:
    from . import tasks

    if not (isp.addons or {}).get("sms"):
        raise ApiError("Switch on SMS in Settings → General first.", code="sms_off")
    if not can_send(isp):
        raise ApiError("Set up your SMS provider in Settings → SMS first.", code="sms_not_ready")
    body = check_text(body)
    total = audience_qs(isp, audience).values("phone").distinct().count()
    if total == 0:
        raise ApiError("No customers match. Widen the filters.", code="empty_audience")
    with transaction.atomic():
        b = Broadcast.objects.create(isp=isp, body=body, audience=audience, audience_label=label[:160], total=total,
                                     created_by=user)
        if not settings.GO_GATEWAY:  # syld starts queued broadcasts within seconds
            transaction.on_commit(lambda: tasks.run_broadcast.delay(b.pk))
    return b

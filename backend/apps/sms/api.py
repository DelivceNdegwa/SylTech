"""SMS endpoints. ISP side: provider settings, test, templates, sent log, broadcasts. Platform side: provider
templates (create, import from curl, test, verify) and Syltech's fee per SMS unit."""

from datetime import datetime, time
from decimal import Decimal
from typing import Literal
from uuid import UUID

from django.db import transaction
from django.db.models import Count, Q, Sum
from django.shortcuts import get_object_or_404
from django.utils import timezone
from ninja import Field, Query, Schema
from ninja import Router as NinjaRouter

from apps.accounts.auth import get_tenant, jwt_auth, platform_auth, require_platform_admin
from apps.audit import services as audit
from apps.core.errors import ApiError, NotFound
from apps.payments.models import normalize_phone

from . import engine, services
from .models import Broadcast, IspSms, Message, Pricing, Provider, Template

isp_router = NinjaRouter(tags=["sms"], auth=jwt_auth)
platform_router = NinjaRouter(tags=["platform-sms"], auth=platform_auth)

MANAGE = ("owner", "admin")
SEND = ("owner", "admin", "support")


def _phone(v: str, field="to") -> str:
    p = normalize_phone(v or "")
    if not p:
        raise ApiError("Enter a Kenyan mobile number, e.g. 0712 345 678.", code="validation_error",
                       details={"field": field})
    return p


# =========================================================================================================
# ISP
# =========================================================================================================


class ProviderPublic(Schema):
    id: UUID
    name: str
    website: str
    secret_fields: list[dict]
    sender_label: str
    notes: str


@isp_router.get("/providers", response=list[ProviderPublic])
def providers(request):
    get_tenant(request)
    return Provider.objects.filter(status=Provider.Status.VERIFIED).order_by("name")


class ConfigOut(Schema):
    provider_id: UUID | None
    provider_name: str
    secret_fields: list[dict]
    secrets_set: list[str]
    sender_label: str
    sender_id: str
    enabled: bool
    system_alerts: bool
    alert_phone: str
    ready: bool
    sms_addon: bool
    last_test_at: datetime | None
    last_test_ok: bool | None
    last_test_message: str


def _config_out(isp) -> dict:
    cfg = services.config(isp.pk) or IspSms(isp=isp)
    p = cfg.provider if cfg.provider_id else None
    return {"provider_id": cfg.provider_id, "provider_name": p.name if p else "",
            "secret_fields": [{"key": f["key"], "label": f["label"]} for f in (p.secret_fields if p else [])],
            "secrets_set": sorted(k for k, v in (cfg.secrets or {}).items() if v),
            "sender_label": p.sender_label if p else "Sender ID", "sender_id": cfg.sender_id,
            "enabled": cfg.enabled, "system_alerts": cfg.system_alerts, "alert_phone": cfg.alert_phone,
            "ready": bool(cfg.pk and cfg.ready), "sms_addon": bool((isp.addons or {}).get("sms")),
            "last_test_at": cfg.last_test_at, "last_test_ok": cfg.last_test_ok,
            "last_test_message": cfg.last_test_message}


@isp_router.get("/config", response=ConfigOut)
def get_config(request):
    return _config_out(get_tenant(request).isp)


class ConfigIn(Schema):
    provider_id: UUID | None = None
    secrets: dict[str, str] = Field(default_factory=dict, description="Only the ones being set or replaced.")
    sender_id: str = Field(default="", max_length=40)
    enabled: bool = True
    system_alerts: bool = True
    alert_phone: str = Field(default="", max_length=20)


@isp_router.put("/config", response=ConfigOut)
def put_config(request, data: ConfigIn):
    ctx = get_tenant(request, roles=MANAGE)
    provider = None
    if data.provider_id:
        provider = Provider.objects.filter(pk=data.provider_id, status=Provider.Status.VERIFIED).first()
        if provider is None:
            raise ApiError("Pick one of the providers in the list.", code="validation_error",
                           details={"field": "provider_id"})
    alert = _phone(data.alert_phone, "alert_phone") if data.alert_phone.strip() else ""
    secrets = {k: v.strip() for k, v in data.secrets.items() if isinstance(v, str) and v.strip()}
    if any(len(v) > 500 for v in secrets.values()):
        raise ApiError("That credential is too long.", code="validation_error")
    services.save_config(ctx.isp, provider=provider, secrets=secrets, sender_id=data.sender_id, enabled=data.enabled,
                         system_alerts=data.system_alerts, alert_phone=alert)
    audit.record("sms.settings_saved", request=request, isp=ctx.isp,
                 payload={"provider": provider.name if provider else None, "sender_id": data.sender_id,
                          "secrets_changed": sorted(secrets), "enabled": data.enabled,
                          "system_alerts": data.system_alerts})
    return _config_out(ctx.isp)


class TestIn(Schema):
    to: str = Field(max_length=20)
    message: str = Field(default="", max_length=300)


class TestOut(Schema):
    ok: bool
    message: str
    status: int | None = None
    response: str = ""
    request: dict = Field(default_factory=dict)


def _run_test(p: Provider, *, secrets: dict, sender: str, to: str, message: str) -> dict:
    from apps.core import demo

    if demo.enabled() and p.name == services.DEMO_PROVIDER:
        return {"ok": True, "message": "Sent to the test phone (/dev/phone).", "request": {}}
    try:
        req = engine.build(p, secrets=secrets, sender=sender, to=to, message=message)
        res = engine.send(req, p)
    except (engine.SendError, engine.TemplateError) as exc:
        return {"ok": False, "message": getattr(exc, "message", str(exc)), "request": {}}
    return {"ok": res.ok, "status": res.status, "response": res.response[:1500], "request": req.preview(secrets),
            "message": f"Sent. The provider's message ID is {res.message_id}." if res.ok and res.message_id
            else ("Sent." if res.ok else res.error)}


@isp_router.post("/config/test", response=TestOut)
def test_config(request, data: TestIn):
    """Send a real test SMS with the saved settings (the ISP sees right away whether it works)."""
    ctx = get_tenant(request, roles=MANAGE)
    cfg = services.config(ctx.isp.pk)
    if cfg is None or not cfg.provider_id:
        raise ApiError("Choose a provider and save your details first.", code="sms_not_ready")
    if not cfg.ready:
        raise ApiError("Fill in every field and save before testing.", code="sms_not_ready")
    # Sent like any other message (so it shows in Sent), but right now, so the result can be shown.
    m = services.queue(ctx.isp.pk, to=_phone(data.to), purpose="test", send=False,
                       body=data.message.strip() or f"Test from {ctx.isp.name} on Syltech. SMS is working.")
    result = services.deliver(m.pk)
    m.refresh_from_db()
    if result == "retry":
        Message.objects.filter(pk=m.pk).update(status=Message.Status.FAILED, error="The provider couldn't be reached.")
        m.error = "The provider couldn't be reached. Check the details and try again."
    ok = m.status == Message.Status.SENT
    msg = (f"Sent. The provider's message ID is {m.provider_message_id}." if m.provider_message_id else "Sent.") \
        if ok else (m.error or "It didn't go through.")
    IspSms.objects.filter(pk=cfg.pk).update(last_test_at=timezone.now(), last_test_ok=ok, last_test_message=msg[:255])
    return {"ok": ok, "message": msg}


# --- templates -------------------------------------------------------------------------------------------


class TemplateOut(Schema):
    id: int | None
    action: str
    name: str
    when: str
    body: str
    default_body: str
    enabled: bool
    custom: bool


@isp_router.get("/templates")
def templates(request):
    ctx = get_tenant(request)
    rows = {t.action: t for t in Template.objects.filter(isp=ctx.isp).exclude(action="")}
    actions = [{"id": rows[a].pk if a in rows else None, "action": a, "name": d["name"], "when": d["when"],
                "body": rows[a].body if a in rows else d["body"], "default_body": d["body"],
                "enabled": rows[a].enabled if a in rows else True, "custom": False}
               for a, d in services.ACTIONS.items()]
    custom = [{"id": t.pk, "action": "", "name": t.name, "when": "Used for broadcasts.", "body": t.body,
               "default_body": "", "enabled": t.enabled, "custom": True}
              for t in Template.objects.filter(isp=ctx.isp, action="").order_by("name")[:100]]
    return {"actions": actions, "custom": custom, "placeholders": services.PLACEHOLDERS}


class ActionIn(Schema):
    body: str = Field(max_length=640)
    enabled: bool = True


@isp_router.put("/templates/action/{action}", response=TemplateOut)
def put_action(request, action: str, data: ActionIn):
    ctx = get_tenant(request, roles=MANAGE)
    if action not in services.ACTIONS:
        raise NotFound("No such message.")
    body = services.check_text(data.body)
    t, _ = Template.objects.update_or_create(isp=ctx.isp, action=action, defaults={
        "name": services.ACTIONS[action]["name"], "body": body, "enabled": data.enabled})
    d = services.ACTIONS[action]
    return {"id": t.pk, "action": action, "name": d["name"], "when": d["when"], "body": t.body,
            "default_body": d["body"], "enabled": t.enabled, "custom": False}


class CustomIn(Schema):
    name: str = Field(min_length=2, max_length=60)
    body: str = Field(max_length=640)


@isp_router.post("/templates/custom", response={201: TemplateOut})
def add_custom(request, data: CustomIn):
    ctx = get_tenant(request, roles=SEND)
    t = Template.objects.create(isp=ctx.isp, action="", name=data.name.strip(), body=services.check_text(data.body))
    return 201, {"id": t.pk, "action": "", "name": t.name, "when": "Used for broadcasts.", "body": t.body,
                 "default_body": "", "enabled": True, "custom": True}


@isp_router.put("/templates/custom/{template_id}", response=TemplateOut)
def edit_custom(request, template_id: int, data: CustomIn):
    ctx = get_tenant(request, roles=SEND)
    t = get_object_or_404(Template, isp=ctx.isp, action="", pk=template_id)
    t.name, t.body = data.name.strip(), services.check_text(data.body)
    t.save()
    return {"id": t.pk, "action": "", "name": t.name, "when": "Used for broadcasts.", "body": t.body,
            "default_body": "", "enabled": t.enabled, "custom": True}


@isp_router.delete("/templates/custom/{template_id}")
def delete_custom(request, template_id: int):
    ctx = get_tenant(request, roles=SEND)
    Template.objects.filter(isp=ctx.isp, action="", pk=template_id).delete()
    return {"ok": True}


# --- sent log and usage ----------------------------------------------------------------------------------


class MessageOut(Schema):
    id: int
    to: str
    body: str
    units: int
    purpose: str
    action: str
    status: str
    error: str
    created_at: datetime
    sent_at: datetime | None


class MessagePage(Schema):
    items: list[MessageOut]
    next: int | None = None
    total: int | None = None
    page: int | None = None


@isp_router.get("/messages", response=MessagePage)
def messages(request, before: int | None = None, purpose: str | None = None, status: str | None = None,
             limit: int = Query(30, ge=1, le=100), page: int | None = Query(None, ge=1, le=10000)):
    ctx = get_tenant(request)
    qs = Message.objects.filter(isp=ctx.isp).only("id", "to", "body", "units", "purpose", "action", "status",
                                                  "error", "created_at", "sent_at")
    if purpose in Message.Purpose.values:
        qs = qs.filter(purpose=purpose)
    if status in Message.Status.values:
        qs = qs.filter(status=status)
    if page:
        start = (page - 1) * limit
        return {"items": list(qs.order_by("-id")[start:start + limit]), "total": qs.count(), "page": page}
    if before:
        qs = qs.filter(id__lt=before)
    items = list(qs.order_by("-id")[:limit + 1])
    return {"items": items[:limit], "next": items[limit - 1].id if len(items) > limit else None}


@isp_router.get("/usage")
def usage(request):
    """This month so far: messages and units sent, and Syltech's fee (added to the monthly invoice)."""
    ctx = get_tenant(request)
    tz = timezone.get_current_timezone()
    today = timezone.localdate()
    start = datetime.combine(today.replace(day=1), time.min, tz)
    agg = Message.objects.filter(isp=ctx.isp, created_at__gte=start).aggregate(
        sent=Count("id", filter=Q(status="sent")), failed=Count("id", filter=Q(status="failed")),
        units=Sum("units", filter=Q(status="sent", purpose__in=["action", "broadcast"])))
    rate = Pricing.objects.filter(pk=1).values_list("fee_per_unit", flat=True).first() or Decimal(0)
    units = agg["units"] or 0
    return {"sent": agg["sent"], "failed": agg["failed"], "billable_units": units, "fee_per_unit": str(rate),
            "fee": str((rate * units).quantize(Decimal("0.01"))), "currency": "KES"}


# --- broadcasts ------------------------------------------------------------------------------------------


class Audience(Schema):
    kind: Literal["all", "pppoe", "hotspot"] = "all"
    state: Literal["active", "expiring", "expired", "all"] = "active"
    router_id: UUID | None = None
    package_id: UUID | None = None


def _audience(ctx, a: Audience) -> dict:
    out = a.dict()
    out["router_id"] = str(a.router_id) if a.router_id else None
    out["package_id"] = str(a.package_id) if a.package_id else None
    return out


class PreviewIn(Schema):
    audience: Audience
    body: str = Field(default="", max_length=640)


@isp_router.post("/broadcasts/preview")
def preview(request, data: PreviewIn):
    ctx = get_tenant(request, roles=SEND)
    qs = services.audience_qs(ctx.isp, _audience(ctx, data.audience))
    count = qs.values("phone").distinct().count()
    sample = qs.select_related("package").first()
    text = services.render(data.body, services.context_for(sample, isp=ctx.isp)) if (sample and data.body) else ""
    return {"recipients": count, "sample": text, "units": engine.units(text) if text else 0,
            "excluded_note": "Customers on packages with broadcasts switched off, and customers without a phone "
                             "number, are left out."}


class BroadcastIn(Schema):
    audience: Audience
    body: str = Field(max_length=640)
    label: str = Field(default="", max_length=160)


class BroadcastOut(Schema):
    id: int
    body: str
    audience_label: str
    status: str
    total: int
    sent: int
    failed: int
    created_at: datetime
    finished_at: datetime | None


@isp_router.post("/broadcasts", response={201: BroadcastOut})
def send_broadcast(request, data: BroadcastIn):
    ctx = get_tenant(request, roles=SEND)
    b = services.start_broadcast(ctx.isp, body=data.body, audience=_audience(ctx, data.audience),
                                 label=data.label or "customers", user=ctx.user)
    audit.record("sms.broadcast", request=request, isp=ctx.isp, target=b,
                 payload={"recipients": b.total, "audience": b.audience})
    return 201, b


class BroadcastPage(Schema):
    items: list[BroadcastOut]
    next: int | None


@isp_router.get("/broadcasts", response=BroadcastPage)
def list_broadcasts(request, before: int | None = None, limit: int = Query(20, ge=1, le=50)):
    ctx = get_tenant(request)
    qs = Broadcast.objects.filter(isp=ctx.isp)
    if before:
        qs = qs.filter(id__lt=before)
    items = list(qs.order_by("-id")[:limit + 1])
    return {"items": items[:limit], "next": items[limit - 1].id if len(items) > limit else None}


# =========================================================================================================
# Platform
# =========================================================================================================


class ProviderIn(Schema):
    name: str = Field(min_length=2, max_length=60)
    website: str = Field(default="", max_length=200)
    method: Literal["GET", "POST"] = "POST"
    url: str = Field(max_length=300)
    body_format: Literal["json", "form", "query"] = "json"
    headers: dict[str, str] = Field(default_factory=dict)
    params: dict = Field(default_factory=dict)
    secret_fields: list[dict] = Field(default_factory=list, max_length=8)
    sender_label: str = Field(default="Sender ID", max_length=40)
    phone_format: Literal["254", "+254", "0"] = "254"
    success_path: str = Field(default="", max_length=120)
    success_values: list[str] = Field(default_factory=list, max_length=10)
    message_id_path: str = Field(default="", max_length=120)
    error_path: str = Field(default="", max_length=120)
    notes: str = Field(default="", max_length=2000)


class ProviderOut(ProviderIn):
    id: UUID
    status: str
    builtin: bool
    version: int
    in_use: int = 0
    last_test_at: datetime | None
    last_test_ok: bool | None
    last_test_message: str
    last_test_version: int | None
    verified_at: datetime | None


def _provider_out(p: Provider) -> dict:
    d = {f: getattr(p, f) for f in ProviderOut.model_fields if f != "in_use" and hasattr(p, f)}
    d["in_use"] = IspSms.objects.filter(provider=p).count()
    return d


CORE = ("method", "url", "body_format", "headers", "params", "secret_fields", "phone_format", "success_path",
        "success_values", "message_id_path", "error_path")


def _save(p: Provider, data: ProviderIn, request) -> Provider:
    changes = data.dict()
    changes["secret_fields"] = [{"key": str(f.get("key", "")).strip(), "label": str(f.get("label", "")).strip()}
                                for f in changes["secret_fields"]]
    core_changed = any(getattr(p, f, None) != changes[f] for f in CORE) if p.pk else True
    for k, v in changes.items():
        setattr(p, k, v.strip() if isinstance(v, str) else v)
    try:
        engine.validate(p)
    except engine.TemplateError as exc:
        raise ApiError(str(exc), code="validation_error") from exc
    if core_changed and p.pk:
        p.version += 1
        if p.status == Provider.Status.VERIFIED:
            p.status, p.verified_at = Provider.Status.DRAFT, None  # needs a fresh test before ISPs see it again
    p.save()
    audit.record("sms.provider_saved", request=request, target=p,
                 payload={"name": p.name, "version": p.version, "status": p.status})
    return p


@platform_router.get("/providers", response=list[ProviderOut])
def platform_providers(request):
    require_platform_admin(request)
    return [_provider_out(p) for p in Provider.objects.all()]


@platform_router.post("/providers", response={201: ProviderOut})
def create_provider(request, data: ProviderIn):
    require_platform_admin(request)
    if Provider.objects.filter(name__iexact=data.name.strip()).exists():
        raise ApiError("There's already a provider with that name.", code="validation_error", details={"field": "name"})
    return 201, _provider_out(_save(Provider(), data, request))


@platform_router.get("/providers/{provider_id}", response=ProviderOut)
def get_provider(request, provider_id: UUID):
    require_platform_admin(request)
    return _provider_out(get_object_or_404(Provider, pk=provider_id))


@platform_router.put("/providers/{provider_id}", response=ProviderOut)
def update_provider(request, provider_id: UUID, data: ProviderIn):
    require_platform_admin(request)
    with transaction.atomic():
        p = Provider.objects.select_for_update().get(pk=provider_id)
        return _provider_out(_save(p, data, request))


@platform_router.delete("/providers/{provider_id}")
def delete_provider(request, provider_id: UUID):
    require_platform_admin(request)
    p = get_object_or_404(Provider, pk=provider_id)
    if IspSms.objects.filter(provider=p).exists():
        raise ApiError("ISPs use this provider. Switch it off instead.", code="provider_in_use")
    p.delete()
    return {"ok": True}


class CurlIn(Schema):
    command: str = Field(max_length=6000)


@platform_router.post("/parse-curl")
def parse_curl(request, data: CurlIn):
    require_platform_admin(request)
    try:
        return engine.parse_curl(data.command)
    except engine.TemplateError as exc:
        raise ApiError(str(exc), code="validation_error", details={"field": "command"}) from exc


class PlatformTestIn(Schema):
    secrets: dict[str, str] = Field(default_factory=dict)
    sender: str = Field(default="", max_length=40)
    to: str = Field(max_length=20)
    message: str = Field(default="", max_length=300)


@platform_router.post("/providers/{provider_id}/test", response=TestOut)
def test_provider(request, provider_id: UUID, data: PlatformTestIn):
    """Act as an ISP: send one real SMS with credentials typed here (never stored)."""
    user = require_platform_admin(request)
    p = get_object_or_404(Provider, pk=provider_id)
    out = _run_test(p, secrets=data.secrets, sender=data.sender.strip(), to=_phone(data.to),
                    message=data.message.strip() or "Syltech provider test. If you got this, it works.")
    Provider.objects.filter(pk=p.pk).update(last_test_at=timezone.now(), last_test_ok=out["ok"],
                                            last_test_message=out["message"][:255], last_test_version=p.version)
    audit.record("sms.provider_tested", request=request, actor=user, target=p,
                 payload={"ok": out["ok"], "version": p.version})
    return out


class StatusIn(Schema):
    status: Literal["verified", "draft", "disabled"]


@platform_router.post("/providers/{provider_id}/status", response=ProviderOut)
def set_provider_status(request, provider_id: UUID, data: StatusIn):
    user = require_platform_admin(request)
    with transaction.atomic():
        p = Provider.objects.select_for_update().get(pk=provider_id)
        if data.status == "verified" and not (p.last_test_ok and p.last_test_version == p.version):
            raise ApiError("Send a successful test with this version first.", code="needs_test")
        p.status = data.status
        p.verified_at, p.verified_by = (timezone.now(), user) if data.status == "verified" else (None, None)
        p.save()
    audit.record(f"sms.provider_{data.status}", request=request, actor=user, target=p, payload={"name": p.name})
    return _provider_out(p)


class PricingIO(Schema):
    fee_per_unit: Decimal = Field(ge=0, le=100, max_digits=8, decimal_places=2)


@platform_router.get("/pricing", response=PricingIO)
def get_pricing(request):
    require_platform_admin(request)
    return Pricing.objects.get_or_create(pk=1)[0]


@platform_router.put("/pricing", response=PricingIO)
def put_pricing(request, data: PricingIO):
    require_platform_admin(request)
    p, _ = Pricing.objects.get_or_create(pk=1)
    before = str(p.fee_per_unit)
    p.fee_per_unit = data.fee_per_unit
    p.save()
    audit.record("sms.pricing_updated", request=request, payload={"from": before, "to": str(p.fee_per_unit)})
    return p


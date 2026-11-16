from datetime import datetime

from django.core.cache import cache
from django.utils import timezone
from ninja import Field, Query, Schema
from ninja import Router as NinjaRouter

from apps.accounts.auth import get_tenant, jwt_auth

from . import services
from .models import Notification

router = NinjaRouter(tags=["notifications"], auth=jwt_auth)


class NotificationOut(Schema):
    id: int
    kind: str
    severity: str
    title: str
    body: str
    link: str
    created_at: datetime
    read_at: datetime | None


class PageQuery(Schema):
    before: int | None = Field(default=None, description="Keyset cursor: the last id of the previous page.")
    limit: int = Field(default=20, ge=1, le=50)
    unread: bool = False


class PageOut(Schema):
    items: list[NotificationOut]
    next: int | None
    unread: int


@router.get("", response=PageOut)
def list_notifications(request, q: Query[PageQuery]):
    """Newest first, keyset-paginated (fast at any depth)."""
    ctx = get_tenant(request)
    qs = Notification.objects.filter(isp=ctx.isp)
    if q.unread:
        qs = qs.filter(read_at__isnull=True)
    if q.before:
        qs = qs.filter(id__lt=q.before)
    items = list(qs.order_by("-id")[:q.limit + 1])
    more = len(items) > q.limit
    items = items[:q.limit]
    return {"items": items, "next": items[-1].id if more else None, "unread": services.unread_count(ctx.isp.pk)}


class CountOut(Schema):
    unread: int


@router.get("/unread", response=CountOut)
def unread(request):
    return {"unread": services.unread_count(get_tenant(request).isp.pk)}


class ReadIn(Schema):
    ids: list[int] = Field(default_factory=list, max_length=100)
    all: bool = False


@router.post("/read", response=CountOut)
def mark_read(request, data: ReadIn):
    ctx = get_tenant(request)
    qs = Notification.objects.filter(isp=ctx.isp, read_at__isnull=True)
    if not data.all:
        qs = qs.filter(id__in=data.ids)
    qs.update(read_at=timezone.now())
    cache.delete(services.unread_key(ctx.isp.pk))
    return {"unread": services.unread_count(ctx.isp.pk)}



# ---- which alerts also go by email (Settings → Notifications; owners and admins) -------------------------

class PrefsOut(Schema):
    events: list[dict]  # [{"key", "label", "who", "email"}]
    customer_email: bool


class PrefsIn(Schema):
    email: dict[str, bool]


@router.get("/prefs", response=PrefsOut)
def get_prefs(request):
    from . import prefs

    ctx = get_tenant(request)
    cur = prefs.current(ctx.isp)
    who = {"owner": "owner", "admin": "admins", "technician": "technicians", "support": "support", "finance": "finance"}
    return {"events": [{"key": k, "label": e["label"], "who": ", ".join(who[r] for r in e["roles"]), "email": cur[k]}
                       for k, e in prefs.EVENTS.items()],
            "customer_email": cur[prefs.CUSTOMER_EMAIL]}


@router.put("/prefs", response=PrefsOut)
def put_prefs(request, data: PrefsIn):
    from apps.audit import services as audit

    from . import prefs

    ctx = get_tenant(request)
    allowed = set(prefs.EVENTS) | {prefs.CUSTOMER_EMAIL}
    new = {**prefs.current(ctx.isp), **{k: bool(v) for k, v in data.email.items() if k in allowed}}
    if new != prefs.current(ctx.isp):
        ctx.isp.notify_prefs = new
        ctx.isp.save(update_fields=["notify_prefs", "updated_at"])
        audit.record("isp.notify_prefs", request=request, isp=ctx.isp, target=ctx.isp, payload=new)
    return get_prefs(request)

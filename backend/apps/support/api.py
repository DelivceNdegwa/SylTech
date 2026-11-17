"""Customer tickets for an ISP: list (keyset pages), open, update, notes, and counts for the Customers page."""

from datetime import datetime, timedelta
from typing import Literal
from uuid import UUID

from django.db import transaction
from django.db.models import Avg, Count, DurationField, ExpressionWrapper, F, Q
from django.utils import timezone
from ninja import Field, Query, Schema
from ninja import Router as NinjaRouter

from apps.accounts.auth import get_tenant, jwt_auth
from apps.core.errors import ApiError, NotFound

from .models import Ticket, TicketNote

router = NinjaRouter(tags=["support"], auth=jwt_auth)

StatusT = Literal["open", "in_progress", "resolved"]
CategoryT = Literal["no_internet", "slow", "payment", "device", "install", "other"]
PriorityT = Literal["low", "normal", "high"]


class Person(Schema):
    id: UUID | None = None
    name: str = ""


class TicketOut(Schema):
    id: int
    title: str
    category: str
    priority: str
    status: str
    contact: str
    subscriber_id: UUID | None
    subscriber: str
    router_id: UUID | None
    router: str
    assignee: str
    created_at: datetime
    updated_at: datetime
    resolved_at: datetime | None


class NoteOut(Schema):
    id: int
    body: str
    kind: str
    author: str
    created_at: datetime


class TicketDetail(TicketOut):
    description: str
    notes: list[NoteOut]


def _who(sub) -> str:
    if sub is None:
        return ""
    return sub.full_name or sub.username or sub.phone or sub.mac_address


def _row(t: Ticket) -> dict:
    return {"id": t.id, "title": t.title, "category": t.category, "priority": t.priority, "status": t.status,
            "contact": t.contact, "subscriber_id": t.subscriber_id, "subscriber": _who(t.subscriber),
            "router_id": t.router_id, "router": t.router.name if t.router else "",
            "assignee": (t.assignee.full_name or t.assignee.email) if t.assignee else "",
            "created_at": t.created_at, "updated_at": t.updated_at, "resolved_at": t.resolved_at}


def _qs(isp):
    return Ticket.objects.filter(isp=isp).select_related("subscriber", "router", "assignee").only(
        "id", "title", "category", "priority", "status", "contact", "subscriber_id", "router_id", "assignee_id",
        "created_at", "updated_at", "resolved_at", "subscriber__full_name", "subscriber__username",
        "subscriber__phone", "subscriber__mac_address", "router__name", "assignee__full_name", "assignee__email")


class ListQuery(Schema):
    status: Literal["open", "in_progress", "resolved", "unresolved", "all"] = "unresolved"
    category: CategoryT | None = None
    subscriber_id: UUID | None = None
    q: str | None = Field(default=None, max_length=60)
    before: int | None = None
    page: int | None = Field(default=None, ge=1, le=10000)
    limit: int = Field(default=25, ge=1, le=100)


class Page(Schema):
    items: list[TicketOut]
    next: int | None = None
    total: int | None = None
    page: int | None = None


@router.get("", response=Page)
def list_tickets(request, f: Query[ListQuery]):
    ctx = get_tenant(request)
    qs = _qs(ctx.isp)
    if f.status == "unresolved":
        qs = qs.exclude(status=Ticket.Status.RESOLVED)
    elif f.status != "all":
        qs = qs.filter(status=f.status)
    if f.category:
        qs = qs.filter(category=f.category)
    if f.subscriber_id:
        qs = qs.filter(subscriber_id=f.subscriber_id)
    if f.q:
        term = f.q.strip()
        cond = (Q(title__icontains=term) | Q(subscriber__full_name__icontains=term)
                | Q(subscriber__phone__icontains=term))
        if term.lstrip("#").isdigit():
            cond |= Q(id=int(term.lstrip("#")))
        qs = qs.filter(cond)
    if f.page:
        start = (f.page - 1) * f.limit
        return {"items": [_row(t) for t in qs.order_by("-id")[start:start + f.limit]], "total": qs.count(),
                "page": f.page}
    if f.before:
        qs = qs.filter(id__lt=f.before)
    items = list(qs.order_by("-id")[:f.limit + 1])
    return {"items": [_row(t) for t in items[:f.limit]],
            "next": items[f.limit - 1].id if len(items) > f.limit else None}


class TicketIn(Schema):
    title: str = Field(min_length=3, max_length=140)
    description: str = Field(default="", max_length=4000)
    category: CategoryT = "other"
    priority: PriorityT = "normal"
    subscriber_id: UUID | None = None
    router_id: UUID | None = None
    contact: str = Field(default="", max_length=40)


def _linked(ctx, subscriber_id, router_id):
    from apps.routers.models import Router
    from apps.subscribers.models import Subscriber

    sub = Subscriber.objects.filter(isp=ctx.isp, pk=subscriber_id).only("id", "router_id").first() \
        if subscriber_id else None
    if subscriber_id and sub is None:
        raise ApiError("That customer isn't in your workspace.", code="validation_error",
                       details={"field": "subscriber_id"})
    rid = router_id or (sub.router_id if sub else None)
    if rid and not Router.objects.filter(isp=ctx.isp, pk=rid).exists():
        raise ApiError("That router isn't in your workspace.", code="validation_error", details={"field": "router_id"})
    return sub, rid


def _detail(isp, ticket_id: int) -> dict:
    t = _qs(isp).defer(None).filter(pk=ticket_id).first()
    if t is None:
        raise NotFound("Ticket not found.")
    notes = TicketNote.objects.filter(ticket=t).select_related("author").order_by("id")[:200]
    return {**_row(t), "description": t.description,
            "notes": [{"id": n.id, "body": n.body, "kind": n.kind, "created_at": n.created_at,
                       "author": (n.author.full_name or n.author.email) if n.author else "Syltech"} for n in notes]}


@router.post("", response={201: TicketDetail})
def open_ticket(request, data: TicketIn):
    ctx = get_tenant(request)
    sub, rid = _linked(ctx, data.subscriber_id, data.router_id)
    t = Ticket.objects.create(isp=ctx.isp, subscriber=sub, router_id=rid, title=data.title.strip(),
                              description=data.description.strip(), category=data.category, priority=data.priority,
                              contact=data.contact.strip(), created_by=ctx.user)
    return 201, _detail(ctx.isp, t.pk)


@router.get("/stats")
def stats(request, days: int = Query(30, ge=1, le=90)):
    ctx = get_tenant(request)
    since = timezone.now() - timedelta(days=days)
    qs = Ticket.objects.filter(isp=ctx.isp)
    c = qs.aggregate(open=Count("id", filter=Q(status="open")), in_progress=Count("id", filter=Q(status="in_progress")),
                     high=Count("id", filter=~Q(status="resolved") & Q(priority="high")),
                     opened=Count("id", filter=Q(created_at__gte=since)),
                     resolved=Count("id", filter=Q(resolved_at__gte=since)))
    took = qs.filter(resolved_at__gte=since).aggregate(
        avg=Avg(ExpressionWrapper(F("resolved_at") - F("created_at"), output_field=DurationField())))["avg"]
    cats = list(qs.filter(created_at__gte=since).values("category").annotate(n=Count("id")).order_by("-n"))
    return {**c, "avg_resolve_s": int(took.total_seconds()) if took else None, "categories": cats}


@router.get("/{ticket_id}", response=TicketDetail)
def get_ticket(request, ticket_id: int):
    return _detail(get_tenant(request).isp, ticket_id)


class TicketPatch(Schema):
    status: StatusT | None = None
    priority: PriorityT | None = None
    category: CategoryT | None = None
    assignee_id: UUID | None = None
    title: str | None = Field(default=None, min_length=3, max_length=140)
    note: str = Field(default="", max_length=2000, description="Optional note saved with the change.")


STATUS_WORDS = {"open": "Reopened", "in_progress": "Marked as being worked on", "resolved": "Resolved"}


@router.patch("/{ticket_id}", response=TicketDetail)
def update_ticket(request, ticket_id: int, data: TicketPatch):
    ctx = get_tenant(request)
    with transaction.atomic():
        t = Ticket.objects.select_for_update().filter(isp=ctx.isp, pk=ticket_id).first()
        if t is None:
            raise NotFound("Ticket not found.")
        changes = data.dict(exclude_unset=True, exclude={"note"})
        if "assignee_id" in changes and changes["assignee_id"] is not None:
            from apps.tenancy.models import Membership

            if not Membership.objects.filter(isp=ctx.isp, user_id=changes["assignee_id"]).exists():
                raise ApiError("Assign it to someone on your team.", code="validation_error",
                               details={"field": "assignee_id"})
        new_status = changes.get("status")
        for k, v in changes.items():
            setattr(t, k, v.strip() if isinstance(v, str) else v)
        if new_status and new_status != Ticket.objects.filter(pk=t.pk).values_list("status", flat=True).first():
            t.resolved_at = timezone.now() if new_status == "resolved" else None
            note = f": {data.note.strip()}" if data.note.strip() else ""
            TicketNote.objects.create(ticket=t, author=ctx.user, kind="status", body=STATUS_WORDS[new_status] + note)
        elif data.note.strip():
            TicketNote.objects.create(ticket=t, author=ctx.user, body=data.note.strip())
        t.save()
    return _detail(ctx.isp, t.pk)


class NoteIn(Schema):
    body: str = Field(min_length=1, max_length=2000)


@router.post("/{ticket_id}/notes", response=TicketDetail)
def add_note(request, ticket_id: int, data: NoteIn):
    ctx = get_tenant(request)
    t = Ticket.objects.filter(isp=ctx.isp, pk=ticket_id).only("id").first()
    if t is None:
        raise NotFound("Ticket not found.")
    TicketNote.objects.create(ticket=t, author=ctx.user, body=data.body.strip())
    Ticket.objects.filter(pk=t.pk).update(updated_at=timezone.now())
    return _detail(ctx.isp, t.pk)


@router.get("/team/members", response=list[Person])
def team(request):
    from apps.tenancy.models import Membership

    ctx = get_tenant(request)
    return [{"id": m.user_id, "name": m.user.full_name or m.user.email}
            for m in Membership.objects.filter(isp=ctx.isp).select_related("user").order_by("user__full_name")[:100]]

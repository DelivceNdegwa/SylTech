"""Tickets between ISPs and Syltech.

ISP side (/isp/support): open a request, follow it, reply. Internal notes are never shown to the ISP.
Platform side (/platform/inbox): a queue per team. Super admins and customer support see everything;
network, tech and finance see their team's queue and anything assigned to them. Support (and super admins)
forward tickets between teams; anyone can hand a ticket back to support.
"""

from typing import Literal

from django.db import transaction
from django.db.models import Count, Q
from django.utils import timezone
from ninja import Field, Query, Schema
from ninja import Router as NinjaRouter

from apps.accounts import roles
from apps.accounts.auth import get_tenant, jwt_auth, platform_auth
from apps.accounts.models import User
from apps.audit import services as audit
from apps.core.errors import NotFound, PermissionDenied

from .models import PlatformTicket, PlatformTicketNote

isp_router = NinjaRouter(tags=["syltech support"], auth=jwt_auth)
platform_router = NinjaRouter(tags=["platform inbox"], auth=platform_auth)

CategoryT = Literal["routers", "payments", "sms", "billing", "account", "other"]
PriorityT = Literal["low", "normal", "high"]
StatusT = Literal["open", "in_progress", "waiting", "resolved"]
TeamT = Literal["support", "network_admin", "tech", "finance"]
SEES_ALL = (roles.SUPER, roles.SUPPORT)


def _who(u) -> str:
    return (u.full_name or u.email) if u else ""


def _row(t: PlatformTicket) -> dict:
    return {"id": t.id, "title": t.title, "category": t.category, "category_label": t.get_category_display(),
            "priority": t.priority, "status": t.status, "status_label": t.get_status_display(), "team": t.team,
            "team_label": t.get_team_display(), "isp": t.isp.name, "isp_id": t.isp_id, "opened_by": _who(t.opened_by),
            "assignee": _who(t.assignee), "assignee_id": t.assignee_id, "created_at": t.created_at,
            "updated_at": t.updated_at, "resolved_at": t.resolved_at}


def _notes(t: PlatformTicket, *, internal: bool) -> list[dict]:
    qs = t.notes.select_related("author").order_by("id")
    if not internal:
        qs = qs.exclude(kind=PlatformTicketNote.Kind.INTERNAL)
    return [{"id": n.id, "kind": n.kind, "body": n.body, "from_isp": n.from_isp, "author": _who(n.author),
             "created_at": n.created_at} for n in qs[:300]]


def _page(qs, before: int | None, limit: int, page: int | None = None) -> dict:
    if page:
        start = (page - 1) * limit
        rows = list(qs.select_related("isp", "opened_by", "assignee").order_by("-id")[start:start + limit])
        return {"items": [_row(t) for t in rows], "next": None, "total": qs.count(), "page": page}
    if before:
        qs = qs.filter(id__lt=before)
    rows = list(qs.select_related("isp", "opened_by", "assignee").order_by("-id")[: limit + 1])
    more = len(rows) > limit
    rows = rows[:limit]
    return {"items": [_row(t) for t in rows], "next": rows[-1].id if more and rows else None}


def _email_staff(t: PlatformTicket, subject: str, line: str) -> None:
    """Tell the team that owns the ticket (and support) by email."""
    from apps.mail import services as mail

    team_roles = {t.team, roles.SUPPORT, roles.SUPER} if t.team != roles.SUPPORT else {roles.SUPPORT, roles.SUPER}
    for u in User.objects.filter(is_platform_admin=True, is_active=True, platform_role__in=team_roles)[:30]:
        mail.send(to=u.email, subject=subject, title=subject, kind="platform_ticket",
                  dedupe=f"pt:{t.pk}:{subject}"[:80],
                  lines=[line, f"{t.isp.name} · {t.get_category_display()} · {t.get_priority_display()} priority"],
                  button=("Open in the inbox", mail.link(f"/platform/inbox?t={t.pk}")))


# ---- ISP side ---------------------------------------------------------------------------------------------

class OpenIn(Schema):
    title: str = Field(min_length=4, max_length=140)
    description: str = Field(default="", max_length=4000)
    category: CategoryT = "other"
    priority: PriorityT = "normal"
    context: dict = Field(default_factory=dict)  # e.g. {"sms_test": {...}}; kept small


class ReplyIn(Schema):
    body: str = Field(min_length=1, max_length=4000)


class ListQ(Schema):
    status: Literal["open", "resolved", "all"] = "open"
    before: int | None = None
    page: int | None = Field(None, ge=1, le=10000)
    limit: int = Field(25, ge=1, le=100)


@isp_router.get("")
def my_tickets(request, q: Query[ListQ]):
    ctx = get_tenant(request)
    qs = PlatformTicket.objects.filter(isp=ctx.isp)
    if q.status == "open":
        qs = qs.exclude(status="resolved")
    elif q.status == "resolved":
        qs = qs.filter(status="resolved")
    return _page(qs, q.before, q.limit, q.page)


@isp_router.post("", response={201: dict})
def open_ticket(request, data: OpenIn):
    import orjson

    ctx = get_tenant(request)
    from apps.core.ratelimit import check_rate_limit

    check_rate_limit("pticket", str(ctx.isp.pk), limit=20, window_seconds=3600)
    context = data.context if len(orjson.dumps(data.context)) <= 4000 else {}
    with transaction.atomic():
        t = PlatformTicket.objects.create(isp=ctx.isp, opened_by=ctx.user, title=data.title.strip(),
                                          description=data.description.strip(), category=data.category,
                                          priority=data.priority, team=PlatformTicket.TEAM_FOR[data.category],
                                          context=context)
        audit.record("support.platform_ticket_opened", request=request, isp=ctx.isp, target=t)
        transaction.on_commit(lambda: _email_staff(t, f"New request from {ctx.isp.name}: {t.title}"[:200],
                                                   data.description[:500] or t.title))
    t = PlatformTicket.objects.select_related("isp", "opened_by", "assignee").get(pk=t.pk)
    return 201, {**_row(t), "description": t.description, "context": t.context, "notes": []}


def _mine(ctx, ticket_id) -> PlatformTicket:
    t = PlatformTicket.objects.select_related("isp", "opened_by", "assignee").filter(pk=ticket_id, isp=ctx.isp).first()
    if t is None:
        raise NotFound("No such request.")
    return t


@isp_router.get("/{ticket_id}")
def my_ticket(request, ticket_id: int):
    t = _mine(get_tenant(request), ticket_id)
    return {**_row(t), "description": t.description, "context": t.context, "notes": _notes(t, internal=False)}


@isp_router.post("/{ticket_id}/reply")
def isp_reply(request, ticket_id: int, data: ReplyIn):
    ctx = get_tenant(request)
    t = _mine(ctx, ticket_id)
    with transaction.atomic():
        PlatformTicketNote.objects.create(ticket=t, author=ctx.user, from_isp=True, body=data.body.strip())
        if t.status in ("waiting", "resolved"):  # their answer, or "it's back": the ticket is live again
            t.status, t.resolved_at = "open", None
        t.save(update_fields=["status", "resolved_at", "updated_at"])
        transaction.on_commit(lambda: _email_staff(t, f"{ctx.isp.name} replied: {t.title}"[:200], data.body[:500]))
    return my_ticket(request, ticket_id)


# ---- platform side ---------------------------------------------------------------------------------------

def _role(request) -> str:
    u = request.auth
    return u.platform_role or (roles.SUPER if u.is_superuser else "")


def _visible(request):
    qs = PlatformTicket.objects.all()
    role = _role(request)
    if role not in SEES_ALL:
        qs = qs.filter(Q(team=role) | Q(assignee=request.auth))
    return qs


class InboxQ(Schema):
    team: Literal["all", "support", "network_admin", "tech", "finance", "mine"] = "all"
    status: Literal["active", "open", "in_progress", "waiting", "resolved", "all"] = "active"
    q: str = Field("", max_length=80)
    before: int | None = None
    page: int | None = Field(None, ge=1, le=10000)
    limit: int = Field(30, ge=1, le=100)


@platform_router.get("")
def inbox(request, q: Query[InboxQ]):
    qs = _visible(request)
    if q.team == "mine":
        qs = qs.filter(assignee=request.auth)
    elif q.team != "all":
        qs = qs.filter(team=q.team)
    if q.status == "active":
        qs = qs.exclude(status="resolved")
    elif q.status != "all":
        qs = qs.filter(status=q.status)
    if term := q.q.strip():
        by_id = Q(id=int(term)) if term.isdigit() else Q(pk__in=[])
        qs = qs.filter(Q(title__icontains=term) | Q(isp__name__icontains=term) | by_id)
    return _page(qs, q.before, q.limit, q.page)


@platform_router.get("/stats")
def inbox_stats(request):
    qs = _visible(request).exclude(status="resolved")
    by_team = dict(qs.values_list("team").annotate(n=Count("id")))
    return {"active": sum(by_team.values()), "by_team": by_team,
            "mine": qs.filter(assignee=request.auth).count(), "unassigned": qs.filter(assignee__isnull=True).count(),
            "role": _role(request), "can_forward": _role(request) in SEES_ALL}


def _get(request, ticket_id) -> PlatformTicket:
    t = _visible(request).select_related("isp", "opened_by", "assignee").filter(pk=ticket_id).first()
    if t is None:
        raise NotFound("No such ticket, or it's with another team.")
    return t


@platform_router.get("/{ticket_id}")
def inbox_ticket(request, ticket_id: int):
    t = _get(request, ticket_id)
    return {**_row(t), "description": t.description, "context": t.context, "notes": _notes(t, internal=True),
            "isp_phone": t.isp.phone, "isp_email": t.isp.email}


class StaffReplyIn(ReplyIn):
    internal: bool = False


@platform_router.post("/{ticket_id}/reply")
def staff_reply(request, ticket_id: int, data: StaffReplyIn):
    t = _get(request, ticket_id)
    kind = PlatformTicketNote.Kind.INTERNAL if data.internal else PlatformTicketNote.Kind.REPLY
    with transaction.atomic():
        PlatformTicketNote.objects.create(ticket=t, author=request.auth, kind=kind, body=data.body.strip())
        if not data.internal and t.status == "open":
            t.status = "in_progress"
        if t.assignee_id is None:
            t.assignee = request.auth  # whoever answers first owns it
        t.save(update_fields=["status", "assignee", "updated_at"])
        if not data.internal:
            transaction.on_commit(lambda: _tell_isp(t, data.body))
    return inbox_ticket(request, ticket_id)


def _tell_isp(t: PlatformTicket, body: str) -> None:
    from apps.mail import services as mail
    from apps.notifications.services import notify

    notify(t.isp_id, kind="support_reply", link=f"/tickets/syltech?t={t.pk}", title=f"Syltech replied: {t.title}"[:140],
           body=body[:280])
    if t.opened_by and t.opened_by.is_active:  # the person who asked hears back directly too
        mail.send(to=t.opened_by.email, kind="support_reply", isp_id=t.isp_id, subject=f"Syltech replied: {t.title}",
                  title=f"Syltech replied: {t.title}", lines=[body],
                  button=("See the conversation", mail.link(f"/tickets/syltech?t={t.pk}")),
                  dedupe=f"ptr:{t.pk}:{t.notes.count()}")


class TicketPatch(Schema):
    status: StatusT | None = None
    team: TeamT | None = None
    priority: PriorityT | None = None
    assign: Literal["me", "nobody"] | None = None


@platform_router.patch("/{ticket_id}")
def update_ticket(request, ticket_id: int, data: TicketPatch):
    t = _get(request, ticket_id)
    role = _role(request)
    events = []
    with transaction.atomic():
        if data.team and data.team != t.team:
            if role not in SEES_ALL and data.team != roles.SUPPORT:
                raise PermissionDenied("Only customer support forwards tickets. You can hand it back to support.")
            events.append(f"Forwarded to {PlatformTicket.Team(data.team).label}")
            t.team, t.assignee = data.team, None
        if data.status and data.status != t.status:
            events.append(f"Status: {PlatformTicket.Status(data.status).label}")
            t.status = data.status
            t.resolved_at = timezone.now() if data.status == "resolved" else None
        if data.priority and data.priority != t.priority:
            events.append(f"Priority: {data.priority}")
            t.priority = data.priority
        if data.assign == "me" and t.assignee_id != request.auth.pk:
            events.append(f"Taken by {_who(request.auth)}")
            t.assignee = request.auth
        elif data.assign == "nobody" and t.assignee_id:
            events.append("Unassigned")
            t.assignee = None
        if not events:
            return inbox_ticket(request, ticket_id)
        t.save()
        PlatformTicketNote.objects.create(ticket=t, author=request.auth, kind=PlatformTicketNote.Kind.EVENT,
                                          body=". ".join(events))
        audit.record("support.platform_ticket_changed", request=request, isp=t.isp, target=t,
                     payload={"events": events})
        if data.team:
            line = f"{_who(request.auth)} forwarded this ticket to {t.get_team_display()}."
            transaction.on_commit(lambda: _email_staff(t, f"Forwarded to you: {t.title}"[:200], line))
        if data.status == "resolved":
            transaction.on_commit(lambda: _tell_isp(t, "We've marked this as resolved. Reply if it isn't."))
    return inbox_ticket(request, ticket_id)


def hand_over_setup(isp, *, staff, message: str, progress: dict) -> PlatformTicket:
    """Syltech set an ISP up part of the way and leaves the rest to them: a request from Syltech (waiting for
    the ISP) listing the steps left, an alert in their dashboard and an email to the owner."""
    from apps.mail import services as mail
    from apps.notifications.services import notify

    left = [s for s in progress["stages"] if not s["done"]]
    todo = [f"{s['title']}: " + "; ".join(c["label"] for c in s["checks"] if not c["done"]) for s in left]
    done = [s["title"] for s in progress["stages"] if s["done"]]
    title = ("Your Syltech setup is ready" if not left
             else f"Finish setting up: {len(left)} step{'s' if len(left) != 1 else ''} left")[:140]
    body = "\n".join([message] * bool(message) + (["Done for you: " + ", ".join(done)] if done else [])
                     + (["Still to do:"] + [f"- {t}" for t in todo] if todo else []))
    with transaction.atomic():
        t = PlatformTicket.objects.create(
            isp=isp, opened_by=staff, title=title, description=body[:4000], category="account",
            team=PlatformTicket.Team.SUPPORT, status=PlatformTicket.Status.WAITING, assignee=staff,
            context={"setup_handover": {"left": [s["key"] for s in left], "done": done}})
        link = f"/tickets/syltech?t={t.pk}"
        transaction.on_commit(lambda: notify(isp.pk, kind="support_reply", link=link, title=title,
                                             body=(message or "Open it to see what's left.")[:280]))
        if isp.owner and isp.owner.is_active:
            transaction.on_commit(lambda: mail.send(
                to=isp.owner.email, kind="support_reply", isp_id=isp.pk, subject=f"Syltech: {title}", title=title,
                lines=[line for line in body.split("\n") if line],
                button=("Continue your setup", mail.link(link)), dedupe=f"handover:{t.pk}"))
    return t


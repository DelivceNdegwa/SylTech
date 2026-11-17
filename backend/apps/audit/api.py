"""Activity log endpoints: an ISP's own (owner and admins) and the whole platform's (super admins).

Lists page by number with a capped count: counting stops at COUNT_CAP rows ("10,000+"), so a log with millions of
rows answers as fast as a small one. Both indexes (isp, -created_at) and (action, -created_at) serve the filters.
"""
from __future__ import annotations

from datetime import date, datetime, time, timedelta
from uuid import UUID

from django.db.models import Q
from django.utils import timezone
from ninja import Field, Query, Schema
from ninja import Router as NinjaRouter

from apps.accounts.auth import get_tenant, jwt_auth, platform_auth

from . import activity
from .models import AuditLog

isp_router = NinjaRouter(tags=["activity"], auth=jwt_auth)
platform_router = NinjaRouter(tags=["platform activity"], auth=platform_auth)

COUNT_CAP = 10_000
ENGINEERING = "Syltech engineering"


class ActivityQ(Schema):
    category: str = Field("", max_length=20)
    actor: UUID | None = None
    isp: UUID | None = None  # platform only
    q: str = Field("", max_length=80)
    since: date | None = None
    until: date | None = None
    page: int = Field(1, ge=1, le=2000)
    page_size: int = Field(50, ge=10, le=100)


def _filtered(qs, f: ActivityQ):
    if f.category in activity.CATEGORIES:
        qs = qs.filter(action__in=activity.actions_in(f.category))
    if f.actor:
        qs = qs.filter(actor_id=f.actor)
    tz = timezone.get_current_timezone()
    if f.since:
        qs = qs.filter(created_at__gte=datetime.combine(f.since, time.min, tz))
    if f.until:
        qs = qs.filter(created_at__lt=datetime.combine(f.until + timedelta(days=1), time.min, tz))
    term = f.q.strip()
    if term:
        qs = qs.filter(Q(target_label__icontains=term) | Q(actor__full_name__icontains=term)
                       | Q(actor__email__icontains=term) | Q(action__icontains=term))
    return qs


def _who(row, viewer) -> str:
    a = row.actor
    if a is None:
        return "Syltech" if row.action.startswith(("security.", "invoice.")) else "System"
    if a.is_superuser and not viewer.is_superuser:
        return ENGINEERING  # internal accounts stay out of sight (accounts/staff_api.py)
    return a.full_name or a.email


def rows(qs, viewer, *, platform: bool) -> list[dict]:
    out = []
    for r in qs:
        who = _who(r, viewer)
        if not platform and r.actor is not None and r.actor.is_platform_admin:
            who = f"{who} (Syltech)" if who != ENGINEERING else ENGINEERING
        out.append({
            "id": r.pk, "at": r.created_at, "who": who, "category": activity.category_of(r.action),
            "action": r.action, "what": activity.sentence(r.action, r.target_label, r.payload),
            "details": activity.details(r.payload), "ip": r.ip_address or "",
            "isp": r.isp.name if platform and r.isp_id else "",
        })
    return out


def page_of(qs, f: ActivityQ, viewer, *, platform: bool) -> dict:
    qs = qs.select_related("actor", *(["isp"] if platform else [])).order_by("-created_at", "-id")
    start = (f.page - 1) * f.page_size
    total = qs[: COUNT_CAP + 1].count()
    return {"items": rows(qs[start:start + f.page_size], viewer, platform=platform), "page": f.page,
            "page_size": f.page_size, "total": min(total, COUNT_CAP), "more": total > COUNT_CAP,
            "categories": activity.CATEGORIES}


def people(qs, viewer) -> list[dict]:
    """Everyone who appears in this log (for the 'who' filter); hidden accounts are left out."""
    ids = list(qs.exclude(actor=None).values_list("actor_id", flat=True).distinct()[:200])
    from apps.accounts.models import User

    users = User.objects.filter(pk__in=ids).order_by("full_name", "email")
    if not viewer.is_superuser:
        users = users.exclude(is_superuser=True)
    return [{"id": str(u.pk), "name": u.full_name or u.email} for u in users]


@isp_router.get("")
def isp_activity(request, f: Query[ActivityQ]):
    ctx = get_tenant(request)
    return page_of(_filtered(AuditLog.objects.filter(isp=ctx.isp), f), f, request.auth, platform=False)


@isp_router.get("/people")
def isp_people(request):
    ctx = get_tenant(request)
    return people(AuditLog.objects.filter(isp=ctx.isp), request.auth)


@platform_router.get("")
def platform_activity(request, f: Query[ActivityQ]):
    qs = AuditLog.objects.all()
    if f.isp:
        qs = qs.filter(isp_id=f.isp)
    return page_of(_filtered(qs, f), f, request.auth, platform=True)


@platform_router.get("/people")
def platform_people(request):
    from apps.accounts.models import User

    staff = AuditLog.objects.filter(actor__in=User.objects.filter(is_platform_admin=True))
    return people(staff, request.auth)

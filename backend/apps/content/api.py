"""Public site content (FAQs, guides) and its editor for platform admins.

Public reads are cached as ready-made JSON bytes (the landing page is the most visited page) and
cleared whenever an admin saves.
"""

import math
from datetime import datetime

import orjson
from django.core.cache import cache
from django.db import IntegrityError, transaction
from django.http import HttpResponse
from django.utils import timezone
from django.utils.text import slugify
from ninja import Field, Schema
from ninja import Router as NinjaRouter

from apps.accounts.auth import platform_auth
from apps.audit import services as audit
from apps.core.errors import ApiError, Conflict, NotFound

from .models import Directory, Faq, Post

public_router = NinjaRouter(tags=["site"])
platform_router = NinjaRouter(tags=["platform content"], auth=platform_auth)
CACHE_TTL = 300


def _cached(key: str, build) -> HttpResponse:
    body = cache.get(key)
    if body is None:
        body = orjson.dumps(build())
        cache.set(key, body, CACHE_TTL)
    return HttpResponse(body, content_type="application/json", headers={"Cache-Control": "public, max-age=60"})


def forget() -> None:
    slugs = Post.objects.values_list("slug", flat=True)
    cache.delete_many(["site:faqs", "site:posts"] + [f"site:post:{s}" for s in slugs])


def _faq(f: Faq) -> dict:
    return {"id": f.id, "question": f.question, "answer": f.answer, "audience": f.audience, "position": f.position,
            "is_published": f.is_published}


def _post_card(p: Post) -> dict:
    return {"slug": p.slug, "title": p.title, "summary": p.summary, "category": p.category,
            "tags": [t.strip() for t in p.tags.split(",") if t.strip()], "reading_minutes": p.reading_minutes,
            "published_at": p.published_at.isoformat() if p.published_at else None}


# ---- public -------------------------------------------------------------------------------------

@public_router.get("/faqs", auth=None)
def faqs(request):
    return _cached("site:faqs", lambda: [_faq(f) for f in Faq.objects.filter(is_published=True)[:200]])


@public_router.get("/posts", auth=None)
def posts(request):
    return _cached("site:posts", lambda: [_post_card(p) for p in Post.objects.filter(is_published=True)[:200]])


@public_router.get("/posts/{slug}", auth=None)
def post(request, slug: str):
    p = Post.objects.filter(slug=slug, is_published=True).select_related("author").first()
    if p is None:
        raise NotFound("Guide not found.")
    return _cached(f"site:post:{slug}", lambda: {**_post_card(p), "body": p.body,
                                                 "author": (p.author.full_name if p.author else "Syltech")})


# ---- platform editor ----------------------------------------------------------------------------

class FaqIn(Schema):
    question: str = Field(min_length=5, max_length=200)
    answer: str = Field(min_length=2, max_length=5000)
    audience: Faq.Audience = Faq.Audience.ISP
    position: int = Field(default=0, ge=0, le=10_000)
    is_published: bool = True


class FaqOut(Schema):
    id: int
    question: str
    answer: str
    audience: str
    position: int
    is_published: bool
    updated_at: datetime


@platform_router.get("/faqs", response=list[FaqOut])
def admin_faqs(request):
    return list(Faq.objects.all()[:500])


@platform_router.post("/faqs", response={201: FaqOut})
def create_faq(request, data: FaqIn):
    f = Faq.objects.create(**data.dict())
    audience_log(request, "content.faq_created", f)
    return 201, f


@platform_router.put("/faqs/{faq_id}", response=FaqOut)
def update_faq(request, faq_id: int, data: FaqIn):
    f = Faq.objects.filter(pk=faq_id).first()
    if f is None:
        raise NotFound("FAQ not found.")
    for k, v in data.dict().items():
        setattr(f, k, v)
    f.save()
    audience_log(request, "content.faq_updated", f)
    return f


@platform_router.delete("/faqs/{faq_id}", response={204: None})
def delete_faq(request, faq_id: int):
    f = Faq.objects.filter(pk=faq_id).first()
    if f:
        audience_log(request, "content.faq_deleted", f)
        f.delete()
    return 204, None


class PostIn(Schema):
    title: str = Field(min_length=5, max_length=160)
    slug: str = Field(default="", max_length=120, pattern=r"^[a-z0-9-]*$")
    summary: str = Field(min_length=10, max_length=300)
    body: str = Field(min_length=10, max_length=100_000)
    category: Post.Category = Post.Category.SETUP
    tags: str = Field(default="", max_length=200)
    is_published: bool = False


class PostOut(Schema):
    id: int
    slug: str
    title: str
    summary: str
    body: str
    category: str
    tags: str
    is_published: bool
    published_at: datetime | None
    reading_minutes: int
    updated_at: datetime


def _save_post(p: Post, data: PostIn, request) -> Post:
    fields = data.dict()
    fields["slug"] = fields["slug"] or slugify(fields["title"])[:120]
    for k, v in fields.items():
        setattr(p, k, v)
    p.reading_minutes = max(1, math.ceil(len(p.body.split()) / 220))
    if p.is_published and p.published_at is None:
        p.published_at = timezone.now()
    if p.author_id is None:
        p.author = request.auth
    try:
        with transaction.atomic():  # savepoint: a duplicate slug mustn't break the surrounding transaction
            p.save()
    except IntegrityError:
        raise Conflict("Another guide already uses this web address (slug).", code="slug_taken",
                       details={"field": "slug"}) from None
    audience_log(request, "content.post_saved", p)
    return p


@platform_router.get("/posts", response=list[PostOut])
def admin_posts(request):
    return list(Post.objects.all()[:500])


@platform_router.post("/posts", response={201: PostOut})
def create_post(request, data: PostIn):
    return 201, _save_post(Post(), data, request)


@platform_router.get("/posts/{post_id}", response=PostOut)
def admin_post(request, post_id: int):
    p = Post.objects.filter(pk=post_id).first()
    if p is None:
        raise NotFound("Guide not found.")
    return p


@platform_router.put("/posts/{post_id}", response=PostOut)
def update_post(request, post_id: int, data: PostIn):
    p = Post.objects.filter(pk=post_id).first()
    if p is None:
        raise NotFound("Guide not found.")
    return _save_post(p, data, request)


@platform_router.delete("/posts/{post_id}", response={204: None})
def delete_post(request, post_id: int):
    p = Post.objects.filter(pk=post_id).first()
    if p:
        audience_log(request, "content.post_deleted", p)
        p.delete()
    return 204, None


def audience_log(request, action: str, obj) -> None:
    audit.record(action, request=request, target=obj, payload={"title": str(obj)[:120]})
    forget()


# ---- provider search ("find your provider" on the public site) ----------------------------------------

class DirectoryIO(Schema):
    show_unhealthy: bool
    list_without_payments: bool = False
    open_signup: bool = True
    trial_minutes: int = Field(default=5 * 24 * 60, ge=0, le=365 * 24 * 60)


FLAGS = ("show_unhealthy", "list_without_payments", "open_signup", "trial_minutes")


class DirectoryPatch(Schema):
    show_unhealthy: bool | None = None
    list_without_payments: bool | None = None
    open_signup: bool | None = None
    trial_minutes: int | None = Field(default=None, ge=0, le=365 * 24 * 60)


@platform_router.get("/directory", response=DirectoryIO)
def get_directory(request):
    d = Directory.get()
    return {f: getattr(d, f) for f in FLAGS}


@public_router.get("/signup", auth=None)
def signup_open(request):
    """Whether the public ISP sign-up is open (Platform → Site content); the sign-up page asks first."""
    d = Directory.get()
    return {"open": d.open_signup, "trial_minutes": d.trial_minutes}


@platform_router.put("/directory", response=DirectoryIO)
def put_directory(request, data: DirectoryPatch):
    """Who is listed publicly, whether sign-up is open, and the free trial. Only the fields sent change."""
    from apps.subscribers.listing import forget_directory
    from apps.subscribers.portal_api import forget_near

    d = Directory.get()
    sent = {k: v for k, v in data.dict(exclude_unset=True).items() if v is not None}
    changed = {f: v for f, v in sent.items() if getattr(d, f) != v}
    if changed:
        for f, v in changed.items():
            setattr(d, f, v)
        d.save(update_fields=[*changed, "updated_at"])
        audit.record("content.directory_changed", request=request, payload=changed)
        if set(changed) - {"trial_minutes"}:
            forget_directory()
            forget_near()
    return {f: getattr(d, f) for f in FLAGS}


# ---- legal pages (privacy notice, terms) -------------------------------------------------------------

def _legal_public(kind: str) -> dict | None:
    from .models import LegalPage

    p = LegalPage.objects.filter(kind=kind, is_published=True).first()
    return None if p is None else {"kind": p.kind, "title": p.title, "body": p.body, "version": p.version,
                                   "updated_at": p.updated_at.isoformat()}


@public_router.get("/legal", auth=None)
def legal_list(request):
    """Which legal pages are published (the footer links to them)."""
    from .models import LegalPage

    return _cached("site:legal", lambda: [{"kind": k, "title": t} for k, t in
                                         LegalPage.objects.filter(is_published=True).values_list("kind", "title")])


@public_router.get("/legal/{kind}", auth=None)
def legal_page(request, kind: str):
    if kind not in ("privacy", "terms"):
        raise NotFound("No such page.")
    body = _cached(f"site:legal:{kind}", lambda: _legal_public(kind))
    if body.content == b"null":
        raise NotFound("Not published yet.")
    return body


class LegalIn(Schema):
    title: str = Field(min_length=2, max_length=120)
    body: str = Field(max_length=60000)
    is_published: bool


class LegalOut(LegalIn):
    kind: str
    version: int
    updated_at: datetime
    updated_by: str = ""


def _legal_out(p) -> dict:
    by = (p.updated_by.full_name or p.updated_by.email) if p.updated_by else ""
    return {"kind": p.kind, "title": p.title, "body": p.body, "is_published": p.is_published, "version": p.version,
            "updated_at": p.updated_at, "updated_by": by}


@platform_router.get("/legal", response=list[LegalOut])
def legal_admin_list(request):
    from .models import LegalPage

    return [_legal_out(p) for p in LegalPage.objects.select_related("updated_by").order_by("kind")]


@platform_router.put("/legal/{kind}", response=LegalOut)
def legal_save(request, kind: str, data: LegalIn):
    from .models import LegalPage

    p = LegalPage.objects.filter(kind=kind).first()
    if p is None:
        raise NotFound("No such page.")
    if data.is_published and "[DRAFT" in data.body:
        raise ApiError("Replace the draft outline (the parts in [brackets]) with your own wording before publishing.",
                       code="draft_text")
    changed = (p.title, p.body, p.is_published) != (data.title, data.body, data.is_published)
    if changed:
        if data.is_published and (p.body != data.body or not p.is_published):
            p.version += 1
        p.title, p.body, p.is_published, p.updated_by = data.title, data.body, data.is_published, request.auth
        p.save()
        audit.record("content.legal_saved", request=request, target=p,
                     payload={"kind": kind, "published": p.is_published, "version": p.version})
        cache.delete_many(["site:legal", f"site:legal:{kind}"])
    return _legal_out(p)

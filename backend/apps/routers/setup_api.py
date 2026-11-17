"""Platform → Settings → Router setup: view, preview, change and restore the router setup templates."""
from __future__ import annotations

from datetime import datetime

from django.db import transaction
from ninja import Field, Schema
from ninja import Router as NinjaRouter

from apps.accounts.auth import platform_auth
from apps.audit import services as audit
from apps.core.errors import ApiError, NotFound

from . import setup_templates as T
from .models import SetupTemplate, SetupTemplateVersion

router = NinjaRouter(tags=["platform router setup"], auth=platform_auth)


class TemplateOut(Schema):
    key: str
    title: str
    help: str
    body: str
    is_default: bool
    placeholders: dict[str, str]
    required: list[str]
    updated_at: datetime | None = None
    updated_by: str = ""


class SaveIn(Schema):
    body: str = Field(max_length=T.MAX_LENGTH)
    note: str = Field("", max_length=200)


class PreviewIn(Schema):
    body: str = Field(max_length=T.MAX_LENGTH)


def _spec(key: str) -> dict:
    if key not in T.TEMPLATES:
        raise NotFound("No such template.")
    return T.TEMPLATES[key]


def _out(key: str) -> dict:
    spec = _spec(key)
    row = SetupTemplate.objects.select_related("updated_by").filter(key=key).first()
    return {"key": key, "title": spec["title"], "help": spec["help"], "body": row.body if row else spec["default"],
            "is_default": row is None or row.body == spec["default"], "placeholders": spec["placeholders"],
            "required": spec["required"], "updated_at": row.updated_at if row else None,
            "updated_by": (row.updated_by.full_name or row.updated_by.email) if row and row.updated_by else ""}


@router.get("", response=list[TemplateOut])
def list_templates(request):
    return [_out(k) for k in T.TEMPLATES]


@router.post("/{key}/preview")
def preview(request, key: str, data: PreviewIn):
    """The template filled with sample values (never real keys), or what's wrong with it."""
    _spec(key)
    try:
        T.validate(key, data.body)
        return {"ok": True, "text": T.fill(data.body, T.SAMPLE)}
    except T.TemplateError as exc:
        return {"ok": False, "error": str(exc)}


def _save(request, key: str, body: str, note: str) -> dict:
    try:
        T.validate(key, body)
    except T.TemplateError as exc:
        raise ApiError(str(exc), code="invalid_template") from exc
    with transaction.atomic():
        SetupTemplate.objects.update_or_create(key=key, defaults={"body": body, "updated_by": request.auth})
        SetupTemplateVersion.objects.create(key=key, body=body, note=note, saved_by=request.auth)
    T.forget(key)  # the next script anywhere uses the new version
    audit.record("platform.router_setup_changed", request=request, payload={"template": key, "note": note})
    return _out(key)


@router.put("/{key}", response=TemplateOut)
def save(request, key: str, data: SaveIn):
    _spec(key)
    return _save(request, key, data.body, data.note.strip())


@router.post("/{key}/reset", response=TemplateOut)
def reset(request, key: str):
    """Back to the built-in default (kept in the history like any save)."""
    return _save(request, key, _spec(key)["default"], "Reset to the default")


@router.get("/{key}/history")
def history(request, key: str):
    _spec(key)
    rows = SetupTemplateVersion.objects.filter(key=key).select_related("saved_by")[:50]
    return [{"id": v.pk, "saved_at": v.saved_at, "note": v.note, "body": v.body,
             "saved_by": (v.saved_by.full_name or v.saved_by.email) if v.saved_by else ""} for v in rows]


@router.post("/{key}/restore/{version_id}", response=TemplateOut)
def restore(request, key: str, version_id: int):
    v = SetupTemplateVersion.objects.filter(key=key, pk=version_id).first()
    if v is None:
        raise NotFound("No such version.")
    return _save(request, key, v.body, f"Restored the version from {v.saved_at:%d %b %Y %H:%M}")

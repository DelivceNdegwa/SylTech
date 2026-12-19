"""Send email: record it, deliver it in the background (retries), never twice for the same dedupe key.

Delivery uses Django's email backend: SMTP in production (any provider: settings EMAIL_HOST...), the console
in development, where the development inbox on /dev/phone shows what was "sent".
"""

from django.conf import settings
from django.db import IntegrityError, transaction

from . import render
from .models import Email


def link(path: str) -> str:
    return settings.SITE_URL.rstrip("/") + path


def send(*, to: str, subject: str, title: str, lines: list[str], kind: str, isp_id=None,
         button: tuple[str, str] | None = None, footer: str = "", dedupe: str = "") -> Email | None:
    if not to or "@" not in to:
        return None
    try:
        with transaction.atomic():
            e = Email.objects.create(
                isp_id=isp_id, to=to.strip().lower(), subject=subject[:200], kind=kind, dedupe=dedupe[:80],
                text=render.text(title=title, lines=lines, button=button, footer=footer)[:8000],
                html=render.html(title=title, lines=lines, button=button, footer=footer)[:40000])
    except IntegrityError:
        return None  # already sent to this person for this event
    if settings.GO_GATEWAY:  # syld sends every queued email within seconds
        return e
    from .tasks import deliver

    transaction.on_commit(lambda: deliver.delay(e.pk))
    return e

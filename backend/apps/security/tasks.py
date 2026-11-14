from celery import shared_task
from django.core.cache import cache

from . import services


@shared_task(name="apps.security.rotate_if_due")
def rotate_if_due():
    if not cache.add("security:rotation-running", "1", timeout=600):
        return "busy"
    try:
        return services.run_if_due()
    finally:
        cache.delete("security:rotation-running")


@shared_task(name="apps.security.rotate_now")
def rotate_now(isp_id: str | None = None, all_owners: bool = False, actor_id: str | None = None):
    from apps.accounts.models import User

    actor = User.objects.filter(pk=actor_id).first() if actor_id else None
    if all_owners:
        return services.rotate_all(trigger="manual", actor=actor)
    services.rotate_owner(isp_id, trigger="manual", actor=actor)
    return "rotated"

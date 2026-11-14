"""Tier limit enforcement.

Each limited resource registers a counter: a function (isp_id) -> current count. Apps register their own
(routers in M2, subscribers in M4) so tenancy never imports them.

`ensure_within_limit` must be called inside `transaction.atomic()` *before* creating the resource: it
locks the ISP row so two concurrent "add router" requests cannot both pass the check.
"""

from collections.abc import Callable

from django.db import transaction

from apps.core.errors import TierLimitReached

from .models import ISP

LIMITED_RESOURCES = ("routers", "subscribers", "staff")
_counters: dict[str, Callable[[object], int]] = {}
# Optional: one query for many ISPs (platform dashboards). Falls back to the per-ISP counter.
_bulk_counters: dict[str, Callable[[list], dict]] = {}


def register_counter(resource: str, counter: Callable[[object], int]) -> None:
    assert resource in LIMITED_RESOURCES, resource
    _counters[resource] = counter


def register_bulk_counter(resource: str, counter: Callable[[list], dict]) -> None:
    assert resource in LIMITED_RESOURCES, resource
    _bulk_counters[resource] = counter


def usage_for_many(resource: str, isp_ids: list) -> dict:
    if resource in _bulk_counters:
        found = _bulk_counters[resource](isp_ids)
        return {i: found.get(i, 0) for i in isp_ids}
    if resource not in _counters:
        return dict.fromkeys(isp_ids, 0)
    return {i: _counters[resource](i) for i in isp_ids}


def current_usage(isp_id) -> dict[str, int]:
    return {resource: (_counters[resource](isp_id) if resource in _counters else 0)
            for resource in LIMITED_RESOURCES}


def ensure_within_limit(isp_id, resource: str, adding: int = 1) -> None:
    if not transaction.get_connection().in_atomic_block:
        raise RuntimeError("ensure_within_limit must run inside transaction.atomic()")
    isp = ISP.objects.select_for_update().select_related("tier").get(pk=isp_id)
    limit = isp.tier.limit_for(resource)
    if limit is None:
        return
    used = _counters[resource](isp_id) if resource in _counters else 0
    if used + adding > limit:
        raise TierLimitReached(
            f"Your {isp.tier.name} plan allows {limit} {resource}. Upgrade to add more.",
            details={"resource": resource, "limit": limit, "used": used, "tier": isp.tier.code},
        )


def _count_staff(isp_id) -> int:
    from .models import Membership

    return Membership.objects.filter(isp_id=isp_id, is_active=True).count()


register_counter("staff", _count_staff)

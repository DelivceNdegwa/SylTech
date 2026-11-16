"""Downtime records for routers (RouterIncident) and the availability numbers built from them.

An outage opens when a router that had been online goes offline or refuses Syltech, and closes when it is
online again. Blips shorter than NOTIFY_AFTER are recorded but never alerted on, so a flaky link doesn't
flood the ISP. Alerts escalate with how long it's been down and how many customers it carries.
"""

from datetime import timedelta

from django.core.cache import cache
from django.db import IntegrityError, transaction
from django.db.models import Count, DurationField, ExpressionWrapper, Max, Q, Sum, Value
from django.db.models.functions import Coalesce, Greatest, Least
from django.utils import timezone

from .models import Router, RouterIncident

NOTIFY_AFTER = timedelta(minutes=3)
LEVELS = ["low", "high", "critical"]
KEEP = timedelta(days=400)


def severity_of(down_for: timedelta, customers: int) -> str:
    """How urgent an outage is: longer, and more customers affected, is worse."""
    if down_for >= timedelta(hours=1) or (down_for >= timedelta(minutes=15) and customers >= 20):
        return "critical"
    if down_for >= timedelta(minutes=15) or customers >= 20:
        return "high"
    return "low"


# --- cache versioning: availability numbers are cached per ISP and dropped whenever an outage opens/closes --


def version(isp_id) -> int:
    return cache.get_or_set(f"avail:ver:{isp_id}", 1, None)


def bump(isp_id) -> None:
    try:
        cache.incr(f"avail:ver:{isp_id}")
    except ValueError:
        cache.set(f"avail:ver:{isp_id}", 2, None)


# --- opening and closing ---------------------------------------------------------------------------------


def _customers_on(router: Router) -> int:
    from apps.subscribers.models import Subscriber

    homes = Subscriber.objects.filter(router=router, is_disabled=False, expires_at__gt=timezone.now()).count()
    hotspot = int(((router.stats or {}).get("clients") or {}).get("hotspot") or 0)
    return homes + hotspot


def opened(router: Router, cause: str) -> None:
    """The router just stopped working. No-op if an outage is already open or monitoring is off."""
    if not router.enabled or router.first_online_at is None:
        return  # never came online yet: that's setup, not downtime
    if RouterIncident.objects.filter(router=router, ended_at__isnull=True).exists():
        return
    try:
        with transaction.atomic():
            RouterIncident.objects.create(isp_id=router.isp_id, router=router, started_at=timezone.now(), cause=cause,
                                          customers=_customers_on(router))
    except IntegrityError:  # opened concurrently
        return
    transaction.on_commit(lambda: bump(router.isp_id))


def closed(router: Router, note: str = "") -> None:
    """The router works again (or was switched off): end its open outage, and say so if we'd raised an alarm."""
    inc = RouterIncident.objects.filter(router=router, ended_at__isnull=True).first()
    if inc is None:
        return
    now = timezone.now()
    done = RouterIncident.objects.filter(pk=inc.pk, ended_at__isnull=True).update(ended_at=now, note=note[:120])
    if not done:
        return
    transaction.on_commit(lambda: bump(router.isp_id))
    if inc.notified and not note:
        from apps.notifications.services import notify

        notify(router.isp_id, kind="router_up", severity="info", link=f"/routers/{router.pk}",
               title=f"{router.name} is back online",
               body=f"It was down for {human(now - inc.started_at)}.")


def reconcile(now=None) -> int:
    """Routers that are down without an open outage (down before records began, or a missed transition): open
    one, dated from when the router was last seen. Cheap: one indexed query that is empty when all is well."""
    from django.db.models import Exists, OuterRef

    now = now or timezone.now()
    missing = (Router.objects.filter(enabled=True, status__in=[Router.Status.OFFLINE, Router.Status.ERROR],
                                     first_online_at__isnull=False)
               .exclude(Exists(RouterIncident.objects.filter(router=OuterRef("pk"), ended_at__isnull=True)))[:500])
    made = 0
    for r in missing:
        try:
            with transaction.atomic():
                RouterIncident.objects.create(isp_id=r.isp_id, router=r, started_at=min(r.last_seen_at or now, now),
                                              cause="error" if r.status == Router.Status.ERROR else "offline",
                                              customers=_customers_on(r))
        except IntegrityError:
            continue
        bump(r.isp_id)
        made += 1
    return made


def escalate(now=None) -> int:
    """Every minute: raise the severity of open outages and alert the ISP when it goes up a level."""
    from apps.notifications.services import notify

    now = now or timezone.now()
    reconcile(now)
    told = 0
    for inc in RouterIncident.objects.filter(ended_at__isnull=True).select_related("router")[:5000]:
        down_for = now - inc.started_at
        level = severity_of(down_for, inc.customers)
        updates = {}
        if LEVELS.index(level) > LEVELS.index(inc.severity):
            updates["severity"] = level
        due = down_for >= NOTIFY_AFTER and (not inc.notified or LEVELS.index(level) > LEVELS.index(inc.notified))
        if due:
            updates["notified"] = level
        if not updates:
            continue
        # Conditional update: two beat runs can't both send the same alert.
        won = RouterIncident.objects.filter(pk=inc.pk, notified=inc.notified, ended_at__isnull=True).update(**updates)
        if won and due:
            r = inc.router
            who = f" {inc.customers} customers affected." if inc.customers else ""
            notify(inc.isp_id, kind="router_down", severity=level, link=f"/routers/{r.pk}",
                   title=f"{r.name} is down" if not inc.notified else f"{r.name} still down ({human(down_for)})",
                   body=f"{r.site + ': ' if r.site else ''}not answering for {human(down_for)}.{who}")
            if level == "critical":
                from apps.sms.services import alert_isp

                alert_isp(inc.isp_id, f"Syltech: {r.name}{' (' + r.site + ')' if r.site else ''} has been down "
                          f"{human(down_for)}.{who}", dedupe=f"inc:{inc.pk}")
            told += 1
    return told


def human(d: timedelta) -> str:
    s = int(d.total_seconds())
    if s < 3600:
        return f"{max(1, s // 60)} min"
    if s < 86400:
        return f"{s // 3600} h {s % 3600 // 60} min"
    return f"{s // 86400} d {s % 86400 // 3600} h"


# --- availability ----------------------------------------------------------------------------------------


def downtime_by_router(isp_id, start, end, router_ids=None) -> dict:
    """{router_id: {down: timedelta, outages: int, longest: timedelta}} for outages overlapping [start, end].
    One grouped query; each outage is clipped to the window."""
    clipped = ExpressionWrapper(
        Least(Coalesce("ended_at", Value(end)), Value(end)) - Greatest("started_at", Value(start)),
        output_field=DurationField())
    qs = RouterIncident.objects.filter(isp_id=isp_id, started_at__lt=end).filter(
        Q(ended_at__isnull=True) | Q(ended_at__gt=start))
    if router_ids is not None:
        qs = qs.filter(router_id__in=router_ids)
    rows = qs.values("router_id").annotate(down=Sum(clipped), outages=Count("id"), longest=Max(clipped))
    return {r["router_id"]: r for r in rows}


def monitored(router_first_online, start, end) -> timedelta:
    """How much of the window the router was being watched (it can't be 'down' before it was set up)."""
    begin = max(start, router_first_online) if router_first_online else end
    return max(end - begin, timedelta(0))


def daily(incidents, start, end, tz) -> list[dict]:
    """Downtime per local day across [start, end], from a bounded list of (started_at, ended_at)."""
    days = {}
    d = timezone.localtime(start, tz).date()
    last = timezone.localtime(end, tz).date()
    while d <= last:
        days[d] = 0
        d += timedelta(days=1)
    for s, e in incidents:
        s, e = max(s, start), min(e or end, end)
        while s < e:
            local = timezone.localtime(s, tz)
            next_midnight = (local + timedelta(days=1)).replace(hour=0, minute=0, second=0, microsecond=0)
            chunk_end = min(e, next_midnight)
            if local.date() in days:
                days[local.date()] += int((chunk_end - s).total_seconds())
            s = chunk_end
    return [{"date": k.isoformat(), "down_s": v} for k, v in days.items()]


def pct(down: timedelta, watched: timedelta) -> float | None:
    if watched.total_seconds() <= 0:
        return None
    return round(max(0.0, 100.0 * (1 - down.total_seconds() / watched.total_seconds())), 3)


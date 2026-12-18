"""Turn one router's readings into live state (Redis) and customer issues (Postgres).

Called once a minute per online router by the collector task. Per call: one query to match sessions to
customers, one for the router's open issues, then at most one bulk insert and two bulk updates. Nothing
here grows with history; raw readings are thrown away once the next reading arrives.

Rules (plain words are in api.py):
  weak_signal   Wi-Fi signal below -75 dBm on 3 readings in a row
  reconnects    a home (PPPoE) session restarted 3+ times within an hour
  no_limit      online with a package but no speed limit (queue) on the router, 2 readings in a row
  over_plan     getting more than 125% of the plan's speed, 3 readings in a row
  after_expiry  still online 5+ minutes after the package ended (or while switched off)
  sharing       the same home login online from two places at once
  paid_offline  (ISP-wide, see paid_offline()) paying home customer not seen for 2 hours
"""

import time
from datetime import timedelta

from django.core.cache import cache
from django.db import IntegrityError, transaction
from django.db.models import Max, Q
from django.utils import timezone

from .models import CustomerIssue
from .names import describe

WEAK_DBM = -75
STATE_TTL = 300
MEM_TTL = 3700
UNSEEN_CLOSE = timedelta(minutes=30)
OFFLINE_AFTER = timedelta(hours=2)

K = CustomerIssue.Kind


def state_key(router_id) -> str:
    return f"live:{router_id}"


def _mem_key(router_id) -> str:
    return f"live:mem:{router_id}"


def _since_key(router_id) -> str:
    return f"live:since:{router_id}"


def states(router_ids) -> list[dict]:
    """The latest live picture of each router (missing = no fresh reading). With GO_GATEWAY, syld collects and keeps
    it in memory; it's read over the Docker network with a token derived from the shared secret."""
    from django.conf import settings

    if not router_ids:
        return []
    if not settings.GO_GATEWAY:
        return list(cache.get_many([state_key(i) for i in router_ids]).values())
    import hashlib
    import json
    import logging
    from urllib.parse import urlencode
    from urllib.request import Request, urlopen

    token = hashlib.sha256(f"syltech-live:{settings.SECRET_KEY}".encode()).hexdigest()
    url = f"{settings.SYLD_LIVE_URL}/live?" + urlencode([("router", str(i)) for i in router_ids])
    try:
        with urlopen(Request(url, headers={"X-Syltech-Token": token}), timeout=3) as res:  # noqa: S310 (fixed URL)
            return list(json.load(res).values())
    except (OSError, ValueError) as exc:  # syld restarting: show nobody rather than fail the page
        logging.getLogger(__name__).warning("live picture unavailable: %s", exc)
        return []


def watched_since(router_ids) -> dict:
    """When the collector started seeing each router (kept while it keeps reporting)."""
    got = cache.get_many([_since_key(r) for r in router_ids])
    return {r: got.get(_since_key(r)) for r in router_ids}


def ingest(router, readings: dict, now=None) -> dict:
    """Match readings to customers, apply the rules, store live state, open and close issues."""
    from apps.subscribers.models import Subscriber

    now = now or timezone.now()
    ts = now.timestamp()
    mem = cache.get(_mem_key(router.pk)) or {"up": {}, "rc": {}, "weak": {}, "over": {}, "nolimit": {}}

    names = [p["name"] for p in readings["ppp"] if p["name"]]
    macs = [h["mac"] for h in readings["hotspot"] if h["mac"]]
    hot_users = [h["user"] for h in readings["hotspot"] if h.get("user")]
    cookies = [c for c in readings.get("cookies", []) if c.get("user") and c.get("mac")]
    hot_users += [c["user"] for c in cookies]
    subs = {}
    if names or macs or hot_users:
        q = Q()
        if names:
            q |= Q(kind=Subscriber.Kind.PPPOE, username__in=names)
        if macs:
            q |= Q(kind=Subscriber.Kind.HOTSPOT, mac_address__in=macs)
        if hot_users:  # signed in with their login code, maybe from another device
            q |= Q(kind=Subscriber.Kind.HOTSPOT, username__in=hot_users)
        for s in (Subscriber.objects.filter(q, isp_id=router.isp_id).select_related("package__bandwidth")
                  .only("id", "isp_id", "router_id", "kind", "full_name", "username", "mac_address", "phone",
                        "expires_at", "is_disabled", "package__id", "package__name",
                        "package__bandwidth__download_kbps")):
            if s.kind == "pppoe":
                subs[("pppoe", s.username)] = s
            else:
                subs[("hotspot", s.mac_address)] = s
                if s.username:
                    subs[("hotspot-user", s.username)] = s

    for c in cookies:  # signed in by name on a phone not yet linked: link it, so rejoining signs straight back in
        sub = subs.get(("hotspot-user", c["user"]))
        if sub is not None and not sub.mac_address:
            from apps.subscribers.services import link_device

            link_device(sub, c["mac"])

    rows, found = [], {}  # found: sub_id -> {kind: evidence}
    ppp_count: dict[str, int] = {}
    for p in readings["ppp"]:
        ppp_count[p["name"]] = ppp_count.get(p["name"], 0) + 1
    sessions = ([("pppoe", p["name"], p) for p in readings["ppp"]]
                + [("hotspot", h["mac"], h) for h in readings["hotspot"]])
    new_mem = {"up": {}, "rc": {}, "weak": {}, "over": {}, "nolimit": {}}
    for kind, login, s in sessions:
        # Hotspot: the login the router signed the session in with wins over the device's MAC (the phone may be
        # remembered under an older account of the same person).
        sub = ((subs.get(("hotspot-user", s.get("user"))) if kind == "hotspot" else None)
               or subs.get((kind, login)))
        mac = s.get("mac", "")
        if kind == "pppoe" and sub is not None and sub.router_id != router.pk:
            # PPPoE logins are on every PPPoE router: remember the one they actually connect through
            Subscriber.objects.filter(pk=sub.pk).update(router=router)
            sub.router_id = router.pk
        if kind == "hotspot" and sub is not None and not sub.mac_address and mac and sub.username == s.get("user"):
            # signed in by name on a phone Syltech hasn't linked yet (e.g. on the router's own page): link it, so
            # rejoining the Wi-Fi later signs this phone straight back in
            from apps.subscribers.services import link_device

            link_device(sub, mac)
        radio = readings["radios"].get(mac, {})
        host = readings["leases"].get(mac, "")
        queue = readings["queues"].get(s.get("name") or s.get("user") or login)
        plan_kbps = getattr(getattr(getattr(sub, "package", None), "bandwidth", None), "download_kbps", None)
        row = {"kind": kind, "login": login, "mac": mac, "ip": s.get("ip", ""), "uptime": s.get("uptime", 0),
               "signal": radio.get("signal"), "ap": radio.get("ap", ""), "down_bps": (queue or {}).get("down_bps", 0),
               "cap_bps": (queue or {}).get("cap_bps", 0), "plan_kbps": plan_kbps,
               "down_bytes": (queue or {}).get("down_bytes", 0), "up_bytes": (queue or {}).get("up_bytes", 0),
               **describe(host, mac),
               "sub": str(sub.pk) if sub else None,
               "name": (sub.full_name or sub.username or sub.phone or "") if sub else "",
               "package": sub.package.name if sub and sub.package_id else "", "issues": []}
        key = f"{kind}:{login}"
        issues: dict = {}

        # reconnects (home customers): the session's uptime went backwards since the last reading
        prev = mem["up"].get(key)
        hits = [t for t in mem["rc"].get(key, []) if ts - t < 3600]
        if kind == "pppoe" and prev and row["uptime"] + 30 < prev[0] + (ts - prev[1]):
            hits.append(ts)
        new_mem["up"][key] = [row["uptime"], ts]
        if hits:
            new_mem["rc"][key] = hits
        if len(hits) >= 3:
            issues[K.RECONNECTS] = {"times": len(hits)}

        # weak Wi-Fi
        weak = mem["weak"].get(key, 0) + 1 if row["signal"] is not None and row["signal"] < WEAK_DBM else 0
        if weak:
            new_mem["weak"][key] = weak
        if weak >= 3:
            issues[K.WEAK_SIGNAL] = {"signal": row["signal"], "ap": row["ap"]}

        if sub is not None:
            # no speed limit on the router
            capless = sub.package_id and (queue is None or not queue.get("cap_bps"))
            nl = mem["nolimit"].get(key, 0) + 1 if capless else 0
            if nl:
                new_mem["nolimit"][key] = nl
            if nl >= 2:
                issues[K.NO_LIMIT] = {"package": row["package"]}
            # more than the plan
            over = (mem["over"].get(key, 0) + 1 if plan_kbps and row["down_bps"] > plan_kbps * 1000 * 1.25 else 0)
            if over:
                new_mem["over"][key] = over
            if over >= 3:
                issues[K.OVER_PLAN] = {"mbps": round(row["down_bps"] / 1e6, 1), "plan_mbps": round(plan_kbps / 1000, 1)}
            # online after expiry / while switched off
            ended = sub.expires_at and sub.expires_at < now - timedelta(minutes=5)
            if sub.is_disabled or ended or not sub.package_id:
                issues[K.AFTER_EXPIRY] = {"ended": sub.expires_at.isoformat() if sub.expires_at else None}
            if kind == "pppoe" and ppp_count.get(login, 0) > 1:
                issues[K.SHARING] = {"sessions": ppp_count[login]}
            device = {k: row[k] for k in ("device", "maker", "signal") if row[k]}
            found.setdefault(sub.pk, {}).update({k: {**v, **device} for k, v in issues.items()})
        row["issues"] = sorted(str(k) for k in issues)
        rows.append(row)

    cache.set(_mem_key(router.pk), new_mem, MEM_TTL)
    since = cache.get(_since_key(router.pk)) or ts  # a gap of over a day starts the clock again
    cache.set(_since_key(router.pk), since, 86400)
    cache.set(state_key(router.pk), {"at": ts, "router": str(router.pk), "router_name": router.name,
                                     "site": router.site, "rows": rows}, STATE_TTL)
    _reconcile(router, found, present={s.pk for s in subs.values()}, now=now)
    _touch(list(found.keys() | {s.pk for s in subs.values()}), now)
    return {"online": len(rows), "matched": len(subs), "issues": sum(len(v) for v in found.values())}


def _touch(sub_ids, now) -> None:
    """Remember when each customer was last online (written at most every 5 minutes per customer)."""
    from apps.subscribers.models import Subscriber

    if sub_ids:
        (Subscriber.objects.filter(pk__in=sub_ids)
         .filter(Q(last_seen_at__isnull=True) | Q(last_seen_at__lt=now - timedelta(minutes=5)))
         .update(last_seen_at=now))


def _reconcile(router, found: dict, present: set, now) -> None:
    """Open new issues, keep ongoing ones fresh, close the ones that cleared."""
    open_ = {(i.subscriber_id, i.kind): i for i in CustomerIssue.objects.filter(
        router=router, ended_at__isnull=True).exclude(kind=K.PAID_OFFLINE).only(
        "id", "subscriber_id", "kind", "last_seen_at")}
    want = {(sid, kind): ev for sid, kinds in found.items() for kind, ev in kinds.items()}
    new = [CustomerIssue(isp_id=router.isp_id, subscriber_id=sid, router=router, kind=kind,
                         anomaly=kind in CustomerIssue.ANOMALIES, started_at=now, last_seen_at=now, evidence=ev)
           for (sid, kind), ev in want.items() if (sid, kind) not in open_]
    if new:
        try:
            with transaction.atomic():
                CustomerIssue.objects.bulk_create(new)
        except IntegrityError:  # the customer moved here from another router with the issue open: keep that one
            for i in new:
                try:
                    with transaction.atomic():
                        i.save()
                except IntegrityError:
                    pass
    ongoing = [i.pk for key, i in open_.items() if key in want]
    if ongoing:
        CustomerIssue.objects.filter(pk__in=ongoing).update(last_seen_at=now)
    cleared = [i.pk for key, i in open_.items() if key not in want and key[0] in present]
    if cleared:  # online now and the problem is gone
        CustomerIssue.objects.filter(pk__in=cleared).update(ended_at=now)
    stale = [i.pk for key, i in open_.items() if key not in want and key[0] not in present
             and i.last_seen_at < now - UNSEEN_CLOSE]
    if stale:  # offline for a while: we can't tell any more, close at the last sighting
        from django.db.models import F

        CustomerIssue.objects.filter(pk__in=stale).update(ended_at=F("last_seen_at"))


def paid_offline(now=None, limit: int = 5000) -> dict:
    """Paying home customers whose router is up but who haven't been online for 2 hours."""
    from apps.routers.models import Router
    from apps.subscribers.models import Subscriber

    now = now or timezone.now()
    cutoff = now - OFFLINE_AFTER
    paying = (Subscriber.objects.filter(kind=Subscriber.Kind.PPPOE, is_disabled=False, package__isnull=False,
                                        expires_at__gt=now, router__enabled=True,
                                        router__status=Router.Status.ONLINE)
              .filter(Q(last_seen_at__lt=cutoff) | Q(last_seen_at__isnull=True)))
    due = paying.annotate(since=Max("subscriptions__starts_at")).filter(since__lt=cutoff)
    candidates = list(due.values_list("id", "isp_id", "router_id", "last_seen_at", "since")[:limit])
    # Only routers the collector has watched for 2 hours: "not seen" must mean "not online", not "not looked yet".
    watched = watched_since({c[2] for c in candidates})
    missing = [c for c in candidates if watched.get(c[2]) and watched[c[2]] < cutoff.timestamp()]
    ids = {m[0] for m in missing}
    have = set(CustomerIssue.objects.filter(kind=K.PAID_OFFLINE, ended_at__isnull=True)
               .values_list("subscriber_id", flat=True))
    CustomerIssue.objects.bulk_create([
        CustomerIssue(isp_id=isp, subscriber_id=sid, router_id=rid, kind=K.PAID_OFFLINE, started_at=now,
                      last_seen_at=now, evidence={"last_seen": seen.isoformat() if seen else None})
        for sid, isp, rid, seen, _ in missing if sid not in have], ignore_conflicts=True)
    CustomerIssue.objects.filter(kind=K.PAID_OFFLINE, ended_at__isnull=True, subscriber_id__in=ids).update(
        last_seen_at=now)
    closed = CustomerIssue.objects.filter(kind=K.PAID_OFFLINE, ended_at__isnull=True).exclude(
        subscriber_id__in=due.values("id")).update(ended_at=now)  # seen again, or no longer paying
    return {"open": len(ids), "closed": closed, "at": time.time()}

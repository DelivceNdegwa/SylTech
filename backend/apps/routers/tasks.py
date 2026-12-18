"""Router work. All of these run on the `router` queue, consumed only by the router-gateway container,
which owns the WireGuard hub and sits inside the tunnel network.
"""

import logging
from contextlib import contextmanager
from datetime import UTC, datetime, timedelta

from celery import shared_task
from django.conf import settings
from django.core.cache import cache
from django.utils import timezone

from . import routeros, services, stats, wireguard
from .models import Router, RouterSample

log = logging.getLogger(__name__)

HANDSHAKE_STALE_AFTER = timedelta(minutes=3)  # WireGuard re-handshakes every ~2 min with traffic/keepalive


@contextmanager
def router_lock(router_id: str, ttl: int = 60):
    """One task at a time per router, across all gateway workers."""
    key = f"router-lock:{router_id}"
    acquired = cache.add(key, "1", timeout=ttl)
    try:
        yield acquired
    finally:
        if acquired:
            cache.delete(key)


# ---- tunnel peers ------------------------------------------------------------------------------

@shared_task(name="apps.routers.add_peer", autoretry_for=(OSError,), retry_backoff=True, max_retries=5)
def add_peer(router_id: str) -> None:
    if settings.GO_GATEWAY:  # syld keeps the hubs in step with the database
        return None
    router = Router.objects.filter(pk=router_id, connection=Router.Connection.VPN).first()
    if router is None:
        return
    if router.tunnel == Router.Tunnel.OPENVPN:
        sync_openvpn()
    elif wireguard.hub_available():
        wireguard.set_peer(router.wg_public_key, router.vpn_ip)


@shared_task(name="apps.routers.sync_openvpn")
def sync_openvpn() -> int:
    """Rewrite the OpenVPN hub's logins and fixed addresses from the database (RouterOS 6 routers)."""
    if settings.GO_GATEWAY:  # syld keeps the hubs in step with the database
        return 0
    from . import openvpn

    if not openvpn.hub_available():
        return 0
    return openvpn.write_state(Router.objects.filter(connection=Router.Connection.VPN, tunnel=Router.Tunnel.OPENVPN)
                               .only("id", "vpn_ip", "ovpn_password_enc"))


@shared_task(name="apps.routers.replace_peer")
def replace_peer(router_id: str, old_public_key: str) -> None:
    if settings.GO_GATEWAY:  # syld keeps the hubs in step with the database
        return None
    if old_public_key and wireguard.hub_available():
        wireguard.remove_peer(old_public_key)
    add_peer(router_id)
    router = Router.objects.filter(pk=router_id).only("id", "tunnel").first()
    if router and router.tunnel == Router.Tunnel.OPENVPN:
        from . import openvpn

        openvpn.kick(router.ovpn_username)  # it reconnects only with the new password


@shared_task(name="apps.routers.remove_peer")
def remove_peer(public_key: str) -> None:
    if settings.GO_GATEWAY:  # syld keeps the hubs in step with the database
        return None
    if wireguard.hub_available():
        wireguard.remove_peer(public_key)


@shared_task(name="apps.routers.sync_peers")
def sync_peers() -> dict:
    """Make wg0's peer list match the database. Runs at gateway start-up and every few minutes."""
    if settings.GO_GATEWAY:  # syld keeps the hubs in step with the database
        return {}
    ovpn = sync_openvpn()
    if not wireguard.hub_available():
        return {"skipped": "no wg0", "openvpn": ovpn}
    wanted = {key: (ip, endpoint) for key, ip, endpoint in
              Router.objects.filter(connection=Router.Connection.VPN, tunnel=Router.Tunnel.WIREGUARD)
              .values_list("wg_public_key", "vpn_ip", "wg_endpoint")}
    present = wireguard.configured_peers()
    for key in present - wanted.keys():
        wireguard.remove_peer(key)
    for key, (ip, _endpoint) in wanted.items():
        wireguard.set_peer(key, ip)  # idempotent; also fixes a changed IP
    return {"peers": len(wanted), "removed": len(present - wanted.keys()), "openvpn": ovpn}


# ---- status ------------------------------------------------------------------------------------

@shared_task(name="apps.routers.poll_handshakes")
def poll_handshakes() -> None:
    """Every few seconds: notice tunnels coming up (-> verify) and going quiet (-> offline)."""
    if settings.GO_GATEWAY:  # syld keeps the hubs in step with the database
        return None
    from . import openvpn

    wg_up, ovpn_up = wireguard.hub_available(), openvpn.hub_available()
    if not wg_up and not ovpn_up:
        return
    states = wireguard.peer_states() if wg_up else {}
    sessions = openvpn.connected() if ovpn_up else {}
    now = timezone.now()
    routers = Router.objects.filter(connection=Router.Connection.VPN, enabled=True).only(
        "id", "status", "wg_public_key", "last_handshake_at", "wg_endpoint", "name", "tunnel")
    for router in routers:
        if router.tunnel == Router.Tunnel.OPENVPN:
            # A TCP session has no handshake clock: connected right now counts as "just seen".
            real = sessions.get(router.ovpn_username)
            last = int(router.last_handshake_at.timestamp()) if router.last_handshake_at else 0
            state = wireguard.PeerState(endpoint=real or "", latest_handshake=int(now.timestamp()) if real else last)
        else:
            state = states.get(router.wg_public_key)
        ts = state.latest_handshake if state else 0
        seen = datetime.fromtimestamp(ts, tz=UTC) if ts else None
        fresh = seen is not None and now - seen < HANDSHAKE_STALE_AFTER
        updates = {}
        if seen and seen != router.last_handshake_at:
            updates["last_handshake_at"] = seen
        if state and state.endpoint and state.endpoint != router.wg_endpoint:
            updates["wg_endpoint"] = state.endpoint
        if updates:
            Router.objects.filter(pk=router.pk).update(**updates)
        # Only a NEW handshake (newer than the one we last recorded) means the router came back.
        # A handshake that is merely still "recent" must not undo an offline verdict.
        advanced = seen is not None and (router.last_handshake_at is None or seen > router.last_handshake_at)
        if fresh and advanced and router.status in (Router.Status.PENDING, Router.Status.OFFLINE,
                                                    Router.Status.ERROR):
            r = Router.objects.get(pk=router.pk)
            services.set_status(r, Router.Status.CONNECTING, "Secure tunnel is up. Checking the router.")
            verify_router.delay(str(router.pk))
        elif not fresh and router.status in (Router.Status.ONLINE, Router.Status.CONNECTING) and seen:
            r = Router.objects.get(pk=router.pk)
            services.set_status(r, Router.Status.OFFLINE,
                                "Tunnel went quiet. The router may be off or offline.")


@shared_task(name="apps.routers.verify_router")
def verify_router(router_id: str) -> str:
    """Log in over the API and record what the router reports. Marks it online on success."""
    with router_lock(router_id) as ok:
        if not ok:
            return "busy"
        router = Router.objects.select_related("isp").filter(pk=router_id).first()
        if router is None:
            return "gone"
        if router.connection == Router.Connection.DEMO:  # no device behind it: stays as seeded
            return "demo"
        try:
            info = routeros.read_info(router)
        except routeros.RouterAuthFailed:
            services.set_status(router, Router.Status.ERROR,
                                "The router refused Syltech's login. Paste the latest setup script again.",
                                last_error="Login rejected by the router")
            return "auth_failed"
        except routeros.RouterUnreachable as exc:
            status = (Router.Status.OFFLINE if router.status == Router.Status.ONLINE
                      else router.status)
            services.set_status(router, status, "Syltech could not reach the router's API.",
                                last_error=f"API unreachable: {exc}"[:255])
            return "unreachable"
        fields = {k: v for k, v in info.__dict__.items() if k != "counters"}
        snap = stats.build_snapshot(info.counters, router.stats or None)
        came_online = router.status != Router.Status.ONLINE
        services.set_status(router, Router.Status.ONLINE, "Router is online and managed by Syltech.",
                            stats=snap, **fields)
        if (came_online and not router.hotspot_state
                and router.mode in (Router.Mode.HOTSPOT, Router.Mode.BOTH)):
            # One paste is all the ISP does: the hotspot is set up from here, once, the first time it's online.
            Router.objects.filter(pk=router.pk).update(hotspot_state="pending")
            setup_hotspot.apply_async((str(router.pk),), countdown=2)
        elif router.hotspot_state == "ready" or (came_online and (
                (router.hotspot_state == "skipped" and "already has a hotspot" in router.hotspot_note)
                or (router.hotspot_state == "failed" and "couldn't reach" in router.hotspot_note))):
            # the server's address, domain, the ISP's link or the sign-in template changed since the hotspot was
            # written (or it's Syltech's own hotspot from an earlier server): point it here again, by itself
            if router.mode in (Router.Mode.HOTSPOT, Router.Mode.BOTH) and \
                    hotspot_target(router)[3] != router.hotspot_target:
                Router.objects.filter(pk=router.pk).update(hotspot_state="pending")
                setup_hotspot.apply_async((str(router.pk),), countdown=2)
        if (came_online and not router.pppoe_state
                and router.mode in (Router.Mode.PPPOE, Router.Mode.BOTH)):
            # home customers need a PPPoE server: added (or the router's own found) the first time it's online
            Router.objects.filter(pk=router.pk).update(pppoe_state="pending")
            setup_pppoe.apply_async((str(router.pk),), countdown=4)
        if came_online and router.package_sync_state == "pending":
            from apps.packages.services import queue_sync

            queue_sync([router.pk])  # its packages go on as soon as it's reachable
        c = snap["clients"]
        RouterSample.objects.create(
            router=router, at=timezone.now(), clients=c["total"], pppoe=c.get("pppoe", 0),
            hotspot=c.get("hotspot", 0), dhcp=c.get("dhcp", 0), wireless=c.get("wireless", 0),
            connections=snap["connections"], rx_bps=snap["rx_bps"], tx_bps=snap["tx_bps"],
            errors_delta=snap["errors_delta"], cpu_load=info.cpu_load)
        return "online"


@shared_task(name="apps.routers.apply_wifi")
def apply_wifi(router_id: str, switch_on: bool = False) -> str:
    """Broadcast the router's Wi-Fi name on its access-point radios (and switch them on if asked)."""
    with router_lock(router_id) as ok:
        if not ok:
            apply_wifi.apply_async((router_id, switch_on), countdown=5)
            return "busy, retrying"
        router = Router.objects.select_related("isp").filter(pk=router_id).first()
        if router is None or router.connection == Router.Connection.DEMO:
            return "skipped"
        name = router.effective_wifi_name
        try:
            radios = routeros.set_wifi_name(router, name, switch_on=switch_on)
        except Exception as exc:  # unreachable, refused, or the router rejected a value: say so on the page
            Router.objects.filter(pk=router.pk).update(wifi_error=f"Couldn't update the Wi-Fi: {exc}"[:255])
            return "failed"
        aps = [r for r in radios if r["mode"] in routeros.AP_MODES]
        error = "" if aps else ("This router's Wi-Fi is in use to connect the router itself, so Syltech left it alone."
                                if radios else "This router has no Wi-Fi radio.")
        Router.objects.filter(pk=router.pk).update(radios=radios, wifi_error=error)
        if aps:
            services.event(router, "wifi", f"Wi-Fi name set to \u201c{name}\u201d"
                           + (" and switched on." if switch_on else "."))
        return "ok" if aps else "no-ap"


def hotspot_target(router) -> tuple[str, str, str, str]:
    """Where this router's hotspot should point now: (portal URL, site host, server IP, fingerprint)."""
    import hashlib
    from urllib.parse import urlparse

    from django.conf import settings

    site = (settings.SITE_URL or settings.PUBLIC_BASE_URL).rstrip("/")
    ip = settings.WG_PUBLIC_ENDPOINT.rpartition(":")[0]
    ip = ip if ip.replace(".", "").isdigit() else ""
    portal, host = f"{site}/portal/{router.isp.slug}", urlparse(site).hostname or ""
    page = routeros._login_html(portal)
    return portal, host, ip, hashlib.sha256(f"{page}|{host}|{ip}".encode()).hexdigest()[:32]


@shared_task(name="apps.routers.setup_hotspot")
def setup_hotspot(router_id: str) -> str:
    """Set up the Syltech hotspot on a router that serves hotspot customers (routeros.setup_hotspot). Runs by itself
    the first time a router comes online, again from the router page's button, and whenever where it should point
    changes (hotspot_target)."""
    if settings.GO_GATEWAY:  # syld runs setups marked pending (its router-setup loop)
        return "skipped"
    with router_lock(router_id) as ok:
        if not ok:
            setup_hotspot.apply_async((router_id,), countdown=10)
            return "busy, retrying"
        router = Router.objects.select_related("isp").filter(pk=router_id).first()
        if router is None or router.connection == Router.Connection.DEMO:
            return "skipped"
        portal, host, ip, target = hotspot_target(router)
        try:
            res = routeros.setup_hotspot(router, router.effective_wifi_name, portal, host, ip)
        except (routeros.RouterUnreachable, routeros.RouterAuthFailed) as exc:
            res = routeros.HotspotResult("failed", f"Syltech couldn't reach the router to set up the hotspot ({exc}).")
        Router.objects.filter(pk=router.pk).update(hotspot_state=res.state, hotspot_note=res.note[:255],
                                                   hotspot_target=target if res.state == "ready" else "")
        services.event(router, "hotspot", res.note[:255])
        if res.state == "ready":
            verify_router.apply_async((router_id,), countdown=3)  # read the new Wi-Fi state onto the page
        return res.state


@shared_task(name="apps.routers.setup_pppoe")
def setup_pppoe(router_id: str) -> str:
    """Set up (or find) the PPPoE server home customers connect to (routeros.setup_pppoe), then re-sync packages so
    their speed profiles hand out its addresses."""
    if settings.GO_GATEWAY:  # syld runs setups marked pending (its router-setup loop)
        return "skipped"
    with router_lock(router_id) as ok:
        if not ok:
            setup_pppoe.apply_async((router_id,), countdown=10)
            return "busy, retrying"
        router = Router.objects.filter(pk=router_id).first()
        if router is None or router.connection == Router.Connection.DEMO:
            return "skipped"
        try:
            res = routeros.setup_pppoe(router)
        except (routeros.RouterUnreachable, routeros.RouterAuthFailed) as exc:
            res = routeros.HotspotResult("failed", f"Syltech couldn't reach the router to set up PPPoE ({exc}).")
        Router.objects.filter(pk=router.pk).update(pppoe_state=res.state, pppoe_note=res.note[:255])
        services.event(router, "pppoe", res.note[:255])
    if res.state in ("ready", "existing"):
        from apps.packages.services import queue_sync

        Router.objects.filter(pk=router_id).update(packages_changed_at=timezone.now())
        queue_sync([router_id])
    return res.state


@shared_task(name="apps.routers.refresh_health")
def refresh_health() -> int:
    """Every minute: refresh CPU/memory/uptime for routers that are up. Fans out one task each."""
    ids = list(Router.objects.filter(status__in=[Router.Status.ONLINE, Router.Status.CONNECTING], enabled=True)
               .values_list("id", flat=True))
    for rid in ids:
        verify_router.delay(str(rid))
    return len(ids)


SAMPLE_RETENTION = timedelta(hours=48)


@shared_task(name="apps.routers.prune_samples")
def prune_samples(batch: int = 5000) -> int:
    """Delete samples older than the retention window, in small batches (no long locks)."""
    cutoff = timezone.now() - SAMPLE_RETENTION
    removed = 0
    while True:
        ids = list(RouterSample.objects.filter(at__lt=cutoff).values_list("id", flat=True)[:batch])
        if not ids:
            return removed
        removed += RouterSample.objects.filter(id__in=ids).delete()[0]


@shared_task(name="apps.routers.escalate_incidents")
def escalate_incidents() -> int:
    """Every minute: raise the urgency of ongoing outages and alert the ISP (see incidents.py)."""
    from . import incidents

    return incidents.escalate()


@shared_task(name="apps.routers.prune_incidents")
def prune_incidents(batch: int = 5000) -> int:
    """Daily: drop outage records older than ~13 months (enough for a year-on-year view)."""
    from .incidents import KEEP
    from .models import RouterIncident

    cutoff, done = timezone.now() - KEEP, 0
    while True:
        ids = list(RouterIncident.objects.filter(ended_at__lt=cutoff).values_list("id", flat=True)[:batch])
        if not ids:
            return done
        done += RouterIncident.objects.filter(id__in=ids).delete()[0]

from django.conf import settings
from django.db import connection, transaction
from django.utils import timezone
from django.utils.crypto import get_random_string

from apps.audit import services as audit
from apps.core import syld
from apps.core.errors import ApiError, Conflict
from apps.tenancy import limits

from . import wireguard
from .models import Router, RouterEvent

PASSWORD_CHARS = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"


def new_api_password() -> str:
    # Letters and digits only: nothing that needs escaping inside a RouterOS quoted string.
    return get_random_string(28, PASSWORD_CHARS)


def _next_vpn_ip() -> str:
    with connection.cursor() as cur:
        cur.execute("SELECT nextval('routers_vpn_host_seq')")
        return wireguard.address_for_host_number(cur.fetchone()[0])


def event(router: Router, kind: str, message: str) -> None:
    RouterEvent.objects.create(router=router, kind=kind, message=message)


def create_router(*, isp, name: str, site: str, mode: str, connection_type: str = "vpn",
                  host: str = "", api_port: int = 8728, api_username: str = "",
                  api_password: str = "", request=None) -> Router:
    if connection_type == Router.Connection.DEMO:  # made only by `manage.py seed_demo`
        raise ApiError("Pick how the router connects: secure tunnel or direct.", code="validation_error",
                       details={"field": "connection"})
    if connection_type == Router.Connection.DIRECT and not settings.ROUTER_ALLOW_DIRECT_CONNECTIONS:
        raise ApiError("Direct connections are disabled on this server.", code="direct_disabled")
    if Router.objects.filter(isp=isp, name__iexact=name.strip()).exists():
        raise Conflict("You already have a router with this name.", code="router_name_taken",
                       details={"field": "name"})

    with transaction.atomic():
        limits.ensure_within_limit(isp.pk, "routers")
        router = Router(isp=isp, name=name.strip(), site=site.strip(), mode=mode,
                        connection=connection_type)
        if connection_type == Router.Connection.VPN:
            keys = wireguard.generate_keypair()
            router.vpn_ip = _next_vpn_ip()
            router.wg_public_key = keys.public
            router.wg_private_key = keys.private
            router.api_password = new_api_password()
        else:
            router.host = host
            router.api_port = api_port
            router.api_username = api_username or "admin"
            router.api_password = api_password
            router.status = Router.Status.CONNECTING
        router.save()
        event(router, "created", "Router added to Syltech.")
        audit.record("router.created", request=request, isp=isp, target=router,
                     payload={"name": router.name, "connection": router.connection})

    from . import tasks

    if router.connection == Router.Connection.VPN:
        transaction.on_commit(lambda: syld.start(tasks.add_peer, str(router.pk)))
    else:
        transaction.on_commit(lambda: syld.start(tasks.verify_router, str(router.pk)))
    return router


def rotate_credentials(router: Router, request=None) -> Router:
    """New WG keys + API password. The ISP must paste the new script."""
    from . import tasks

    old_key = router.wg_public_key
    with transaction.atomic():
        router = Router.objects.select_for_update().get(pk=router.pk)
        keys = wireguard.generate_keypair()
        router.wg_public_key = keys.public
        router.wg_private_key = keys.private
        router.api_password = new_api_password()
        if router.tunnel == Router.Tunnel.OPENVPN:
            router.ovpn_password = new_api_password()  # the old OpenVPN login stops working too
        router.status = Router.Status.PENDING
        router.last_handshake_at = None
        router.save()
        event(router, "rotated", "Credentials replaced. Paste the new setup script.")
        audit.record("router.credentials_rotated", request=request, isp=router.isp, target=router)
    transaction.on_commit(lambda: syld.start(tasks.replace_peer, str(router.pk), old_key))
    return router


def delete_router(router: Router, request=None) -> None:
    from . import tasks

    key = router.wg_public_key
    was_openvpn = router.tunnel == Router.Tunnel.OPENVPN
    audit.record("router.deleted", request=request, isp=router.isp, target=router,
                 payload={"name": router.name})
    router.delete()
    from apps.subscribers.portal_api import forget_near

    transaction.on_commit(forget_near)
    if key:
        transaction.on_commit(lambda: syld.start(tasks.remove_peer, key))
    if was_openvpn:  # its login and address file go, and its session is dropped
        transaction.on_commit(lambda: syld.start(tasks.sync_openvpn))


def set_status(router: Router, status: str, message: str = "", **fields) -> None:
    """Update status (+ fields) and log an event only when the status actually changes. Opens or closes the
    router's downtime record (incidents.py) on the way."""
    from . import incidents

    changed = router.status != status
    router.status = status
    for k, v in fields.items():
        setattr(router, k, v)
    if status == Router.Status.ONLINE:
        router.last_error = ""
        router.last_seen_at = timezone.now()
        router.first_online_at = router.first_online_at or router.last_seen_at
    router.save()
    if changed and message:
        event(router, status, message)
    if changed and status in (Router.Status.OFFLINE, Router.Status.ERROR):
        incidents.opened(router, cause="error" if status == Router.Status.ERROR else "offline")
    elif changed and status == Router.Status.ONLINE:
        incidents.closed(router)
    if changed:  # coming up or going down changes the maps and the public search: drop their cached answers
        from apps.subscribers.portal_api import forget_near

        transaction.on_commit(forget_near)


def set_enabled(router: Router, enabled: bool, request=None) -> Router:
    """Switch monitoring off for a router that's no longer in use (and back on). Off: no health checks, no
    downtime records or alerts, and it leaves the dashboard and the public map."""
    from . import incidents

    if router.enabled == enabled:
        return router
    with transaction.atomic():
        Router.objects.filter(pk=router.pk).update(enabled=enabled)
        router.enabled = enabled
        if not enabled:
            incidents.closed(router, note="Router switched off in Syltech")
        event(router, "enabled" if enabled else "disabled",
              "Monitoring switched on." if enabled else "Switched off: no checks or alerts until it's switched on.")
        audit.record("router.enabled" if enabled else "router.disabled", request=request, isp=router.isp,
                     target=router, payload={"name": router.name})
    from apps.subscribers.portal_api import forget_near

    transaction.on_commit(forget_near)
    if enabled:
        from . import tasks

        transaction.on_commit(lambda: syld.start(tasks.verify_router, str(router.pk)))
    return router

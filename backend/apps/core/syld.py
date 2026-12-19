"""The Go server (syld) during the rewrite: router jobs Django starts go to it when GO_GATEWAY is on.

syld listens inside the Docker network only (SYLD_LIVE_URL) and takes a token derived from the secret both sides
already have. `start(task, *args)` replaces `task.delay(*args)`: the same task names, so syld knows what to run.
"""

import hashlib
import json
import logging
from urllib.request import Request, urlopen

from django.conf import settings

log = logging.getLogger(__name__)

# syld's own loops do these from the database (peers every few seconds, setups and syncs marked pending), so there's
# nothing to send
LOOPS = {"apps.routers.add_peer", "apps.routers.replace_peer", "apps.routers.remove_peer", "apps.routers.sync_openvpn",
         "apps.routers.sync_peers", "apps.routers.setup_hotspot", "apps.routers.setup_pppoe"}


def token() -> str:
    return hashlib.sha256(f"syltech-live:{settings.SECRET_KEY}".encode()).hexdigest()


def start(task, *args) -> None:
    """Run a router job in the background: in syld with GO_GATEWAY, else as the Celery task."""
    if not settings.GO_GATEWAY:
        task.delay(*args)
        return
    if task.name in LOOPS:
        return
    body = json.dumps({"task": task.name, "args": list(args)}).encode()
    req = Request(f"{settings.SYLD_LIVE_URL}/run", data=body, method="POST",
                  headers={"X-Syltech-Token": token(), "Content-Type": "application/json"})
    try:
        with urlopen(req, timeout=3):  # noqa: S310 (fixed internal URL)
            pass
    except OSError as exc:  # syld restarting: the page shows the job didn't happen (e.g. the Wi-Fi isn't updated)
        log.warning("syld didn't take %s: %s", task.name, exc)


def forget(what: str) -> None:
    """Tell syld a cached public answer changed ("portal:<slug>", "near", "directory", "mode"). Sent with
    pg_notify, so it arrives when the current transaction commits (or at once outside one), never before."""
    if not settings.GO_GATEWAY:
        return
    from django.db import connection

    with connection.cursor() as cur:
        cur.execute("SELECT pg_notify('syld_forget', %s)", [what])

# Go rewrite

Goal: the same product on much less hardware. Built and proven on a separate **2 GB** test server
(`infra/terraform/test-server.tf`, 34.232.9.117) against a copy of the staging database. Then it moves to the main
server, which is resized down. The main server keeps its Elastic IP (54.235.246.94, already shared with routers
and Safaricom), because an Elastic IP stays attached through a stop, resize and start.

Work happens on the `go-rewrite` branch, which deploys to the test server. `main` still deploys to staging.

## Not a port of the Python structure

Much of today's stack exists only to work around Python. Those parts are dropped, not translated:

| Today | Why it exists | In Go |
|---|---|---|
| Celery workers (4 processes each) | Python can't do many things at once in one process | goroutines |
| Celery beat | a separate process to say "every 60 s" | tickers in the same program |
| Redis as queue and lock store | to hand work between processes | in-memory channels and locks (one process) |
| Redis cache | each process has its own memory | an in-memory cache |
| pgbouncer | many processes each holding connections | one `pgxpool` |
| `wg` subprocess every 5 s | no WireGuard library | `wgctrl` (netlink) |
| Node or Next server | server-side rendering | static files embedded in the binary |

Work that must survive a restart (a payment to fulfil, an SMS to send) is already a row in Postgres that is
scanned and retried. Go keeps that and drops the queue in front of it. For instant reactions to a change,
Go uses Postgres LISTEN/NOTIFY.

**End state:** Postgres + one binary (`syld`) + Caddy (TLS). The binary runs the OpenVPN hub process for
RouterOS 6 routers itself.

**Kept as they are:** the Postgres schema and the JSON API, so the frontend doesn't change. The pytest cases become
Go tests of the same behaviour.

## Memory today

| | Staging (4 GB) | Test server (2 GB), same Python stack |
|---|---|---|
| router-gateway | 353 MB | 322 MB |
| api | 210 MB | 195 MB |
| worker | 195 MB | 190 MB |
| beat | 102 MB | 100 MB |
| frontend | 14 MB (static since 2026-12-18) | 12 MB |
| server total used | | 1434 of 1905 MB, 470 MB available |

The target is under 300 MB for everything, Postgres included.

## Order

Each step is a whole area in Go. The matching Python service on the test server is switched off once Go covers it.

1. **Base:** config, Postgres pool, Fernet (reads Django's encrypted fields), structured logs, a scheduler,
   the HTTP server, and a health endpoint.
2. **Routers:** the tunnel hubs (WireGuard, OpenVPN), handshakes and router status, events and downtime
   records, a RouterOS API client, verify, the live collector, hotspot/PPPoE/Wi-Fi setup, package sync, and the
   router side of speed tests. Each router gets a goroutine and a lock in memory.
   - In Go now: tunnels and status, verify and the once-a-minute health check, hotspot and PPPoE setup
     (`hotspot_state`/`pppoe_state` = pending is the queue), packages and subscribers on routers
     (`packages_changed_at` newer than `packages_synced_at` is the queue), and the live collector. The live picture
     stays in `syld`'s memory; until the API is in Go, Django reads it from `http://router-gateway:8090/live` with
     a token derived from `DJANGO_SECRET_KEY`.
   - Router jobs Django starts (Wi-Fi name, verify, cutting a session, speed-test watch and login) go to
     `POST /run` on the same port with the Celery task's name (`apps/core/syld.py`); jobs `syld`'s loops already
     do are skipped. The Python `router-worker` is gone. Escalating router outages stays in Python until step 4
     (it sends SMS and email).
3. **API:** sign-in (the same cookies and JWT), then the endpoint groups. Contract tests come from the pytest
   suite.
4. **Money and messages:** M-Pesa and Kopo Kopo, billing, SMS, email, notifications.
5. **Switch-over:** the schema snapshot and migrations go into the binary, the frontend is embedded, and the main
   server runs `syld` and is resized down.

## Checks at every step

- `docker stats` and `free -m` on the test server.
- The test server's database is a copy: its encryption keys are destroyed there, so it can't send real SMS, run
  real payments or sign in to real routers.

# Go rewrite

Goal: the same product on less hardware. The whole stack must run comfortably on a **2 GB** server, tested
first on a separate 2 GB test server (`infra/terraform/test-server.tf`). Then it moves to the main server,
which is resized down. The main server keeps its Elastic IP (54.235.246.94, already shared with routers and
Safaricom), because an Elastic IP stays attached through a stop, resize and start.

Work happens on the `go-rewrite` branch. `main` still auto-deploys to staging.

## Where the memory goes today (staging, 2026-12-18)

| Container | RAM | Becomes |
|---|---|---|
| router-gateway (Celery, 4 processes) | 353 MB | Go gateway, target ≤ 30 MB |
| api (Django) | 210 MB | Go API, target ≤ 60 MB |
| worker (Celery) | 195 MB | goroutines inside the Go server |
| beat (Celery) | 102 MB | a ticker inside the Go server |
| frontend | 57 MB | 13 MB now (static export on Caddy), later embedded in the Go binary |
| postgres, redis, caddy, pgbouncer | ~80 MB | unchanged |

Around 1 GB today, with a target under 300 MB.

## Rules

- **Same database and the same API.** Go reads and writes the existing Postgres schema; Django migrations
  stay the source of truth until the API moves. The JSON contract doesn't change, so the frontend doesn't change.
- **Few dependencies:** pgx (Postgres), go-redis, wgctrl (WireGuard), the standard library (`net/http`,
  `log/slog`). The RouterOS API client is written here (the protocol is small).
- **One binary, several roles:** `syld gateway`, `syld ovpn-auth`, later `syld api`. A static build on
  Alpine, with no Python in the image.
- **Every piece replaces Python only once its tests match.** The pytest cases for that piece become Go tests.

## How it moves over without a big switch-over day

Today Django puts router work on the Celery `router` queue (Redis), and the Python gateway runs it inside the
tunnel network.

1. The Go gateway takes over the container that owns the tunnels (wg0, the OpenVPN hub). It reads Celery
   messages from Redis itself (the kombu JSON format), so Django's `.delay()` calls stay as they are.
2. A ported task is routed to a `router-go` queue in `CELERY_TASK_ROUTES`. Tasks not ported yet stay on
   `router` and are run by a small Python worker that shares the gateway's network
   (`network_mode: service:router-gateway`, concurrency 1).
3. When the `router` queue is empty of task types, the Python router worker is deleted.

The same approach then repeats for the API and the remaining workers.

## Order

1. **Tunnels:** WireGuard peers (`sync_peers`, add/replace/remove), `poll_handshakes` (every 5 s, the busiest
   task), OpenVPN login check and state (`ovpn_auth.py`, `sync_openvpn`).
2. **Collector:** `devices.collect_router`, `refresh_health`, the speed-test watches and sign-in, and
   `disconnect_session`. Routers are polled in parallel with goroutines and a per-router lock.
3. **Router setup:** `verify_router`, `setup_hotspot` (the hotspot pages move into the binary with go:embed),
   `setup_pppoe`, `apply_wifi`, `packages.sync_router`.
4. **API:** endpoint groups one at a time behind Caddy (`/api/v1/<group>` goes to Go when ready), with
   contract tests from the pytest suite.
5. **Workers and schedule:** payments, SMS, mail and the periodic jobs. Celery and beat are removed, and the
   frontend is embedded in the binary.

## Checks at every step

- `docker stats` on the test server, before and after.
- The NeraBand router (Baze Router) stays online on staging throughout. The test server gets its own test router
  or a second tunnel.

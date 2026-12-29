# Syltech Telecom

Multi-tenant ISP management platform: ISPs sign up, register their MikroTik routers, sell packages
(PPPoE / hotspot) and collect payments through M-Pesa.

- How it works (plain language): [docs/HOW_IT_WORKS.md](docs/HOW_IT_WORKS.md)
- The Go server and why it replaced the Python stack: [docs/GO_REWRITE.md](docs/GO_REWRITE.md)
- Deploying and the server: [infra/README.md](infra/README.md)
- Adding a router: [docs/ADD_A_ROUTER.md](docs/ADD_A_ROUTER.md) · MikroTik notes: [docs/MIKROTIK_SETUP.md](docs/MIKROTIK_SETUP.md)
- Original plan and milestones: [docs/PLAN.md](docs/PLAN.md)

## What runs

Three containers, in production and locally:

| Service | Role |
|---|---|
| `syld` | The whole server in one Go program (`server/`): the API, the dashboard (built in), payments, background jobs, the WireGuard and OpenVPN hubs routers connect through, live router status, messages and the Health page. It updates the database schema as it starts |
| `postgres` | PostgreSQL 17 on Alpine (`infra/postgres`), the only data store |
| `caddy` | HTTPS and the only public entry point |

Locally, `frontend` also runs the Next.js dev server so dashboard changes show without a rebuild. In production the
dashboard is built once and served by `syld`.

## Why we moved from Python to Go

The first version was Python: Django, Celery and Redis. It worked, and it is kept on the
[`python`](https://github.com/DelivceNdegwa/SylTech/tree/python) branch. We rewrote the server to run **the same
product on much less hardware**.

- **Memory.** The Python services alone (API, worker, scheduler, router gateway) used about 860 MB on a 4 GB server.
  `syld`, which does all of their work and serves the dashboard too, uses about 13 MB.
- **Fewer moving parts.** Much of the old stack was there to work around Python: Celery workers to do several things at
  once, a separate scheduler, Redis to pass work between processes, and pgbouncer to share database connections. In Go
  these are goroutines, tickers, memory and one connection pool inside a single program.
- **A good fit for the job.** Syltech keeps tunnels and live connections open to many routers at once. A goroutine per
  router is cheap; a Python process per task is not.
- **One binary to ship.** The program is compiled with the dashboard inside it, so production needs no Python or Node.

| | Python | Go |
|---|---|---|
| Long-running containers | 9 | 3 |
| Application memory | about 860 MB (API, worker, scheduler, router gateway) | about 13 MB (`syld`) |
| Server | 4 GB | 2 GB |

The database's data and the JSON API's contract were kept, so the dashboard didn't have to be rewritten. While both
versions ran side by side, the same requests were sent to each and the answers compared before each part moved.
Memory was measured in December 2026; the details are in [docs/GO_REWRITE.md](docs/GO_REWRITE.md).

## Run locally

Requires Docker with Compose v2. **All commands target the local `default` Docker context** through the
Makefile. If you call `docker compose` directly, prefix it with `DOCKER_CONTEXT=default`.

```bash
cp .env.example .env   # then fill in secrets
make up                # build and start everything
make admin             # create admin@syltech.co.ke with DEV_PLATFORM_ADMIN_PASSWORD from .env
make demo              # optional: demo providers and routers to try things with
```

| URL | What |
|---|---|
| http://localhost:8088 | Dashboard |
| http://localhost:8088/api/v1/health | Health check |

Postgres is published on `127.0.0.1:5442` for SQL clients.

## Common tasks

```bash
make syld      # rebuild and restart the Go server after a change
make test      # Go tests against the dev database
make logs
make lab-up    # virtual MikroTik routers for testing (chr1..chr3)
```

Pushing to `main` runs the tests, builds the images on GitHub and deploys them to the server
(`.github/workflows/ci.yml`). The server never builds code and has no git; it only pulls finished images.

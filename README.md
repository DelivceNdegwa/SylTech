# Syltech Telecom

> **This branch is the original Python version**, kept for reference: Django + django-ninja, Celery and Redis, as it
> stood on 2026-12-18, just before the server was rewritten in Go. It is not deployed. The current version is on
> [`main`](https://github.com/DelivceNdegwa/SylTech/tree/main), and
> [the `go-rewrite` branch](https://github.com/DelivceNdegwa/SylTech/tree/go-rewrite#why-we-moved-from-python-to-go)
> explains why we moved.

Multi-tenant ISP management platform: ISPs sign up, register their MikroTik routers, sell packages
(PPPoE / hotspot) and collect payments through M-Pesa.

- Plan and milestones: [docs/PLAN.md](docs/PLAN.md)
- MikroTik notes: [docs/MIKROTIK_SETUP.md](docs/MIKROTIK_SETUP.md)
- How it works (plain language): [docs/HOW_IT_WORKS.md](docs/HOW_IT_WORKS.md)
- Adding a router: [docs/ADD_A_ROUTER.md](docs/ADD_A_ROUTER.md)
- Performance, image size and the hotspot scale design: [docs/PERFORMANCE.md](docs/PERFORMANCE.md)

## Run locally

Requires Docker with Compose v2. **All commands target the local `default` Docker context** through the
Makefile. If you call `docker compose` directly, prefix it with `DOCKER_CONTEXT=default`.

```bash
cp .env.example .env   # then fill in secrets (a dev .env is already generated)
make up                # build and start everything
make superuser         # create a platform admin
```

| URL | What |
|---|---|
| http://localhost:8088 | Dashboard (Next.js) |
| http://localhost:8088/api/v1/docs | API docs (OpenAPI) |
| http://localhost:8088/api/v1/health | Health check |
| http://localhost:8088/django-admin/ | Platform back office |

Postgres is published on `127.0.0.1:5442` for SQL clients. Redis stays internal.

## Services

| Service | Role |
|---|---|
| `caddy` | Reverse proxy; the only public entry point |
| `api` | Django + django-ninja on gunicorn with threaded WSGI workers (dev adds `--reload`). See [docs/PERFORMANCE.md](docs/PERFORMANCE.md) |
| `worker` | Celery on queues `default`, `payments`, `notify` (Redis is the broker) |
| `router-gateway` | WireGuard hub + the only consumer of the `router` queue (talks to MikroTiks) |
| `beat` | Celery scheduler (expiry sweeps, router health) |
| `migrate` | One-shot migrations applied directly to Postgres |
| `pgbouncer` | Connection pooling (transaction mode) |
| `postgres`, `redis` | Data stores |
| `frontend` | Next.js dashboard |

## Common tasks

```bash
make makemigrations   # after model changes
make migrate
make test
make lint
make logs
```

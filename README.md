# Syltech Telecom

Multi-tenant ISP management platform: ISPs sign up, register their MikroTik routers, sell packages
(PPPoE / hotspot) and collect payments through M-Pesa.

- Plan and milestones: [docs/PLAN.md](docs/PLAN.md)
- MikroTik notes: [docs/MIKROTIK_SETUP.md](docs/MIKROTIK_SETUP.md)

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
| `api` | Django + django-ninja (ASGI). Dev runs uvicorn with `--reload`; the image's default CMD is Gunicorn + Uvicorn workers |
| `worker` | Celery on queues `default`, `router`, `payments`, `notify` |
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

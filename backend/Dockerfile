# syntax=docker/dockerfile:1.7
# Three stages:
#   build    - resolves and compiles dependencies with uv (uv itself never reaches production)
#   runtime  - slim Python + the finished virtualenv + app code: api, worker, beat
#   gateway  - runtime + WireGuard tools: only the router-gateway needs them

FROM python:3.13-slim-bookworm AS build
ENV UV_COMPILE_BYTECODE=1 UV_LINK_MODE=copy UV_PROJECT_ENVIRONMENT=/opt/venv UV_PYTHON_DOWNLOADS=never
COPY --from=ghcr.io/astral-sh/uv:0.10.2 /uv /usr/local/bin/uv
WORKDIR /app
ARG UV_GROUPS="--no-dev"
COPY pyproject.toml uv.lock ./
# Then keep English and Swahili translations only (Django ships ~37 MB of locales).
RUN --mount=type=cache,target=/root/.cache/uv \
    uv sync --frozen --no-install-project ${UV_GROUPS} \
    && find /opt/venv/lib/python3.13/site-packages -type d -path "*/locale/*" -prune \
         ! -name en ! -name en_GB ! -name sw -exec rm -rf {} + \
    && find /opt/venv -name "*.pyi" -delete
# Byte-compile the app too, so workers start fast and never write .pyc at runtime.
COPY . .
RUN python -m compileall -q -j 0 apps config

FROM python:3.13-slim-bookworm AS runtime
ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    PATH="/opt/venv/bin:$PATH" \
    MALLOC_ARENA_MAX=2
# MALLOC_ARENA_MAX=2: glibc otherwise keeps one memory arena per thread; with threaded workers that
# inflates resident memory a lot for no speed gain.
RUN useradd --system --uid 1001 --no-create-home app
COPY --from=build /opt/venv /opt/venv
COPY --from=build --chown=app /app /app
# Owned by app so the shared static volume (docker-compose.prod.yml) is writable by collectstatic.
RUN install -d -o app /app/staticfiles
WORKDIR /app
USER app
EXPOSE 8000
# Gunicorn with threaded WSGI workers. The API is synchronous Django (ORM, librouteros); under ASGI,
# Django runs every sync view on one shared thread per worker, so each worker would serve one request
# at a time (measured: gthread ~3.3x the throughput of uvicorn workers here). PgBouncer keeps real
# Postgres connections few. --preload imports Django once before forking: faster start-up and the
# workers share that memory (copy-on-write). Size: WEB_CONCURRENCY ~ vCPUs, WEB_THREADS 8.
CMD ["sh", "-c", "exec gunicorn config.wsgi:application -k gthread --preload --workers ${WEB_CONCURRENCY:-2} --threads ${WEB_THREADS:-8} -b 0.0.0.0:8000 --timeout 30 --graceful-timeout 20 --keep-alive 75 --max-requests 5000 --max-requests-jitter 500 --access-logfile -"]

FROM runtime AS gateway
USER root
RUN apt-get update && apt-get install -y --no-install-recommends wireguard-tools iproute2 openvpn openssl \
    && rm -rf /var/lib/apt/lists/*

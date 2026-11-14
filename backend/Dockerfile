# syntax=docker/dockerfile:1.7
FROM python:3.13-slim-bookworm AS base

ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    UV_COMPILE_BYTECODE=1 \
    UV_LINK_MODE=copy \
    UV_PROJECT_ENVIRONMENT=/opt/venv \
    PATH="/opt/venv/bin:$PATH"

COPY --from=ghcr.io/astral-sh/uv:0.10.2 /uv /usr/local/bin/uv

# wireguard-tools + iproute2: used only by the router-gateway service (WireGuard hub)
RUN apt-get update && apt-get install -y --no-install-recommends wireguard-tools iproute2 \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /app

# Dependencies first so code changes don't bust this layer.
ARG UV_GROUPS="--no-dev"
COPY pyproject.toml uv.lock ./
RUN --mount=type=cache,target=/root/.cache/uv \
    uv sync --frozen --no-install-project ${UV_GROUPS}

COPY . .

RUN useradd --system --uid 1001 app && chown -R app /app
USER app

EXPOSE 8000

# Production: Gunicorn managing Uvicorn (ASGI) workers.
# Tune WEB_CONCURRENCY to ~2 x vCPU.
CMD ["sh", "-c", "gunicorn config.asgi:application -k uvicorn_worker.UvicornWorker -b 0.0.0.0:8000 --workers ${WEB_CONCURRENCY:-2} --timeout 30 --graceful-timeout 20 --max-requests 2000 --max-requests-jitter 200 --access-logfile -"]

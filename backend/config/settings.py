"""Django settings for Syltech Telecom. All deploy-specific values come from the environment."""

import os
import sys
from pathlib import Path

BASE_DIR = Path(__file__).resolve().parent.parent


def env(name: str, default: str | None = None) -> str:
    value = os.environ.get(name, default)
    if value is None:
        raise RuntimeError(f"Missing required environment variable: {name}")
    return value


def env_bool(name: str, default: bool = False) -> bool:
    return env(name, str(default)).lower() in {"1", "true", "yes", "on"}


def env_list(name: str, default: str = "") -> list[str]:
    return [item.strip() for item in env(name, default).split(",") if item.strip()]


SECRET_KEY = env("DJANGO_SECRET_KEY")
DEBUG = env_bool("DJANGO_DEBUG")
ALLOWED_HOSTS = env_list("DJANGO_ALLOWED_HOSTS", "localhost,127.0.0.1")
CSRF_TRUSTED_ORIGINS = env_list("DJANGO_CSRF_TRUSTED_ORIGINS", "http://localhost:8088")

INSTALLED_APPS = [
    "django.contrib.admin",
    "django.contrib.auth",
    "django.contrib.contenttypes",
    "django.contrib.sessions",
    "django.contrib.messages",
    "django.contrib.staticfiles",
    "apps.core",
    "apps.accounts",
    "apps.tenancy",
    "apps.routers",
    "apps.packages",
    "apps.subscribers",
    "apps.payments",
    "apps.security",
    "apps.billing",
    "apps.content",
    "apps.audit",
    "apps.notifications",
    "apps.support",
    "apps.sms",
    "apps.devices",
    "apps.mail",
    "apps.geo",
]

MIDDLEWARE = [
    "django.middleware.security.SecurityMiddleware",
    "django.contrib.sessions.middleware.SessionMiddleware",
    "django.middleware.common.CommonMiddleware",
    "django.middleware.csrf.CsrfViewMiddleware",
    "django.contrib.auth.middleware.AuthenticationMiddleware",
    "django.contrib.messages.middleware.MessageMiddleware",
    "django.middleware.clickjacking.XFrameOptionsMiddleware",
]

ROOT_URLCONF = "config.urls"
ASGI_APPLICATION = "config.asgi.application"
WSGI_APPLICATION = "config.wsgi.application"

TEMPLATES = [
    {
        "BACKEND": "django.template.backends.django.DjangoTemplates",
        "DIRS": [],
        "APP_DIRS": True,
        "OPTIONS": {
            "context_processors": [
                "django.template.context_processors.request",
                "django.contrib.auth.context_processors.auth",
                "django.contrib.messages.context_processors.messages",
            ],
        },
    },
]

# --- Database -------------------------------------------------------------
# The app talks to Postgres through PgBouncer in transaction-pooling mode, so:
#   * no server-side cursors (they don't survive across pooled transactions)
#   * CONN_MAX_AGE can stay short: PgBouncer does the real pooling.
# Migrations run against Postgres directly (DB_HOST_DIRECT) from the `migrate` service.
DATABASES = {
    "default": {
        "ENGINE": "django.db.backends.postgresql",
        "NAME": env("POSTGRES_DB", "syltech"),
        "USER": env("POSTGRES_USER", "syltech"),
        "PASSWORD": env("POSTGRES_PASSWORD", "syltech"),
        "HOST": env("DB_HOST", "pgbouncer"),
        "PORT": env("DB_PORT", "6432"),
        # Keep each worker thread's connection to PgBouncer open across requests (no TCP + auth
        # handshake per request); health checks transparently replace a dead one.
        "CONN_MAX_AGE": int(env("DB_CONN_MAX_AGE", "600")),
        "CONN_HEALTH_CHECKS": True,
        "DISABLE_SERVER_SIDE_CURSORS": True,
        "OPTIONS": {"connect_timeout": 5},
    }
}
DEFAULT_AUTO_FIELD = "django.db.models.BigAutoField"

# --- Cache / Redis --------------------------------------------------------
REDIS_URL = env("REDIS_URL", "redis://redis:6379/0")
TESTING = "pytest" in sys.modules

CACHES = {
    "default": {
        "BACKEND": "apps.core.cache.FastRedisCache",  # reuses one client; see apps/core/cache.py
        # Tests get their own Redis database: they clear the cache, which must never wipe a running dev stack.
        "LOCATION": (env("REDIS_TEST_CACHE_URL", REDIS_URL.rsplit("/", 1)[0] + "/15") if TESTING
                     else env("REDIS_CACHE_URL", "redis://redis:6379/1")),
        "TIMEOUT": 300,
        "OPTIONS": {"socket_connect_timeout": 2, "socket_timeout": 2, "health_check_interval": 30,
                    "max_connections": 64},
    }
}
if not REDIS_URL and not TESTING:  # Go rewrite: no Redis; Django is left with its admin, a cache in memory does
    CACHES = {"default": {"BACKEND": "django.core.cache.backends.locmem.LocMemCache", "TIMEOUT": 300}}

# --- Auth -----------------------------------------------------------------
AUTH_USER_MODEL = "accounts.User"
# Syltech's root account(s): hidden superusers (never listed in the platform console) that nobody can delete, switch
# off, demote or reset (apps/accounts/admin.py, User.delete, the queryset guard below).
ROOT_ACCOUNTS = frozenset(e.strip().lower() for e in os.environ.get(
    "ROOT_ACCOUNTS", "superuser@syltech.co.ke").split(",") if e.strip())
PASSWORD_HASHERS = [
    "django.contrib.auth.hashers.Argon2PasswordHasher",
    "django.contrib.auth.hashers.PBKDF2PasswordHasher",
]
AUTH_PASSWORD_VALIDATORS = [
    {"NAME": "django.contrib.auth.password_validation.UserAttributeSimilarityValidator"},
    {"NAME": "django.contrib.auth.password_validation.MinimumLengthValidator",
     "OPTIONS": {"min_length": 8}},
    {"NAME": "django.contrib.auth.password_validation.CommonPasswordValidator"},
    {"NAME": "django.contrib.auth.password_validation.NumericPasswordValidator"},
]
JWT_SIGNING_KEY = env("JWT_SIGNING_KEY", SECRET_KEY)
JWT_ACCESS_TTL_SECONDS = int(env("JWT_ACCESS_TTL_SECONDS", "900"))
JWT_REFRESH_TTL_SECONDS = int(env("JWT_REFRESH_TTL_SECONDS", str(14 * 24 * 3600)))
# Syltech's own admin console: shorter sessions (and cookies that end with the browser).
PLATFORM_ACCESS_TTL_SECONDS = int(env("PLATFORM_ACCESS_TTL_SECONDS", "600"))
PLATFORM_REFRESH_TTL_SECONDS = int(env("PLATFORM_REFRESH_TTL_SECONDS", str(8 * 3600)))

# Key used to encrypt router API passwords / WireGuard private keys at rest (Fernet).
FIELD_ENCRYPTION_KEY = env("FIELD_ENCRYPTION_KEY", "")

# --- Celery ---------------------------------------------------------------
CELERY_BROKER_URL = env("CELERY_BROKER_URL", REDIS_URL) or "memory://"  # no Redis: no worker either (syld runs every job)
CELERY_RESULT_BACKEND = env("CELERY_RESULT_BACKEND", "redis://redis:6379/2") or None
CELERY_TASK_ACKS_LATE = True
CELERY_WORKER_PREFETCH_MULTIPLIER = 1
CELERY_TASK_TIME_LIMIT = 120
CELERY_TASK_SOFT_TIME_LIMIT = 90
CELERY_TASK_DEFAULT_QUEUE = "default"
# Redis is the broker (no RabbitMQ needed at this scale). With late acks, a task whose worker dies
# mid-run goes back on the queue instead of being lost; tasks are written to be safe to repeat.
CELERY_TASK_REJECT_ON_WORKER_LOST = True
CELERY_BROKER_TRANSPORT_OPTIONS = {"visibility_timeout": 3600, "socket_timeout": 10}
CELERY_WORKER_MAX_TASKS_PER_CHILD = 2000
CELERY_RESULT_EXPIRES = 3600
# Separate queues so a slow/offline router never delays payment processing.
CELERY_TASK_ROUTES = {
    # Anything that talks to routers runs only in the router-gateway container (inside the tunnel).
    "apps.routers.escalate_incidents": {"queue": "default"},  # database only: keep off the router worker
    "apps.routers.prune_incidents": {"queue": "default"},
    "apps.routers.*": {"queue": "router"},
    "apps.packages.sync_router": {"queue": "router"},
    "apps.devices.collect_router": {"queue": "router"},  # talks to the router; the rest is database only
    "apps.devices.*": {"queue": "default"},
    "apps.payments.*": {"queue": "payments"},
    "apps.billing.*": {"queue": "payments"},
    "apps.notifications.*": {"queue": "notify"},
    "apps.sms.*": {"queue": "notify"},
    "apps.mail.*": {"queue": "notify"},
}
CELERY_TIMEZONE = "Africa/Nairobi"

# --- MikroTik -------------------------------------------------------------
# Direct (LAN) router connections are a development convenience only.
ROUTER_ALLOW_DIRECT_CONNECTIONS = env_bool("ROUTER_ALLOW_DIRECT_CONNECTIONS", DEBUG)
ROUTER_CONNECT_TIMEOUT = float(env("ROUTER_CONNECT_TIMEOUT", "5"))
# Go rewrite (test server): syld runs the tunnel hubs and router status, so the Python tunnel tasks stand down.
GO_GATEWAY = env_bool("GO_GATEWAY", False)
# where syld serves the live picture of who is online (inside the Docker network only)
SYLD_LIVE_URL = env("SYLD_LIVE_URL", "http://router-gateway:8090")

# --- Payments ----------------------------------------------------------------
# Public HTTPS address Safaricom calls back (M-Pesa results). Must be reachable from the internet.
PUBLIC_BASE_URL = env("PUBLIC_BASE_URL", "https://example.invalid")
# Where people open Syltech (links in emails). Usually the same as PUBLIC_BASE_URL in production.
SITE_URL = env("SITE_URL", "http://localhost:8088")

# --- Email ------------------------------------------------------------------------------------------------
# Any transactional provider with SMTP (Brevo, Mailgun, SES, ...). Without EMAIL_HOST, emails are printed to the
# worker log (development); every email is also recorded (apps.mail.Email), which the dev inbox shows.
EMAIL_HOST = env("EMAIL_HOST", "")
EMAIL_BACKEND = ("django.core.mail.backends.smtp.EmailBackend" if EMAIL_HOST
                 else "django.core.mail.backends.console.EmailBackend")
EMAIL_PORT = int(env("EMAIL_PORT", "587"))
EMAIL_HOST_USER = env("EMAIL_HOST_USER", "")
EMAIL_HOST_PASSWORD = env("EMAIL_HOST_PASSWORD", "")
EMAIL_USE_TLS = env_bool("EMAIL_USE_TLS", True)
EMAIL_TIMEOUT = 15
DEFAULT_FROM_EMAIL = env("DEFAULT_FROM_EMAIL", "Syltech <no-reply@syltech.co.ke>")

# --- WireGuard hub ----------------------------------------------------------
# Routers dial WG_PUBLIC_ENDPOINT (host:port). In production this is the VPS's public DNS name.
WG_SERVER_PRIVATE_KEY = env("WG_SERVER_PRIVATE_KEY", "")
WG_VPN_SUBNET = env("WG_VPN_SUBNET", "10.66.0.0/16")
WG_PUBLIC_ENDPOINT = env("WG_PUBLIC_ENDPOINT", "10.231.0.10:51820")
# RouterOS 6 has no WireGuard: those routers dial an OpenVPN hub (TCP, in the same gateway container) instead.
# Same host numbers on a sister network: a router at 10.66.0.7 on WireGuard is 10.67.0.7 on OpenVPN.
OVPN_SUBNET = env("OVPN_SUBNET", "10.67.0.0/16")
OVPN_PORT = int(env("OVPN_PORT", "1194"))
# Where the router's one-paste starter downloads its version-specific setup from (https, public).
SETUP_BASE_URL = env("SETUP_BASE_URL", "")

from celery.schedules import crontab  # noqa: E402

CELERY_BEAT_SCHEDULE = {
    "routers-poll-handshakes": {"task": "apps.routers.poll_handshakes", "schedule": 5.0,
                                "options": {"expires": 5}},
    "routers-refresh-health": {"task": "apps.routers.refresh_health", "schedule": 60.0,
                               "options": {"expires": 55}},
    "routers-sync-peers": {"task": "apps.routers.sync_peers", "schedule": crontab(minute="*/5")},
    "packages-pending-syncs": {"task": "apps.packages.pending_syncs", "schedule": 30.0,
                               "options": {"expires": 25}},
    "payments-reconcile-prompts": {"task": "apps.payments.reconcile_prompts", "schedule": 30.0,
                                   "options": {"expires": 25}},
    "security-rotate-keys": {"task": "apps.security.rotate_if_due", "schedule": crontab(minute="*/5")},
    "subscribers-expire-due": {"task": "apps.subscribers.expire_due", "schedule": 30.0, "options": {"expires": 25}},
    "payments-retry-fulfilment": {"task": "apps.payments.retry_fulfilment", "schedule": crontab(minute="*/3")},
    "tenancy-lock-ended-trials": {"task": "apps.tenancy.lock_ended_trials", "schedule": 60.0,
                                  "options": {"expires": 55}},
    "billing-roll-invoices": {"task": "apps.billing.roll_invoices", "schedule": crontab(minute=10)},
    "routers-prune-samples": {"task": "apps.routers.prune_samples", "schedule": crontab(minute=17)},
    "routers-escalate-incidents": {"task": "apps.routers.escalate_incidents", "schedule": 60.0,
                                   "options": {"expires": 55}},
    "routers-prune-incidents": {"task": "apps.routers.prune_incidents", "schedule": crontab(hour=3, minute=40)},
    "notifications-prune": {"task": "apps.notifications.prune", "schedule": crontab(hour=3, minute=50)},
    "sms-expiry-reminders": {"task": "apps.sms.expiry_reminders", "schedule": crontab(minute=5)},
    "sms-prune": {"task": "apps.sms.prune", "schedule": crontab(hour=4, minute=10)},
    "devices-collect": {"task": "apps.devices.collect_all", "schedule": 60.0, "options": {"expires": 55}},
    "devices-prune": {"task": "apps.devices.prune", "schedule": crontab(hour=4, minute=25)},
    "mail-prune": {"task": "apps.mail.prune", "schedule": crontab(hour=4, minute=35)},
}
if GO_GATEWAY:  # syld does these itself (its own loops)
    for _name in ("routers-poll-handshakes", "routers-sync-peers", "routers-refresh-health", "routers-prune-samples",
                  "packages-pending-syncs", "devices-collect", "devices-prune",
                  "sms-expiry-reminders", "sms-prune", "mail-prune", "notifications-prune",
                  "subscribers-expire-due", "routers-escalate-incidents", "routers-prune-incidents",
                  "billing-roll-invoices", "tenancy-lock-ended-trials", "security-rotate-keys",
                  "payments-reconcile-prompts", "payments-retry-fulfilment"):
        del CELERY_BEAT_SCHEDULE[_name]

# --- i18n / static ----------------------------------------------------------
LANGUAGE_CODE = "en-us"
TIME_ZONE = "Africa/Nairobi"
USE_I18N = True
USE_TZ = True

STATIC_URL = "/static/"
STATIC_ROOT = BASE_DIR / "staticfiles"

# Behind Caddy
USE_X_FORWARDED_HOST = True
SECURE_PROXY_SSL_HEADER = ("HTTP_X_FORWARDED_PROTO", "https")

LOGGING = {
    "version": 1,
    "disable_existing_loggers": False,
    "handlers": {"console": {"class": "logging.StreamHandler"}},
    "root": {"handlers": ["console"], "level": env("LOG_LEVEL", "INFO")},
}

# Syltech Telecom — Build Plan

> **History.** The original November 2026 plan. The product scope, API and data model below still hold. The stack in
> §2 (Django, Celery, Redis, PgBouncer, Next.js server) was replaced in December 2026 by one Go program, `syld`,
> with Postgres and Caddy; see [GO_REWRITE.md](GO_REWRITE.md).

Multi-tenant ISP management SaaS (reference: WifiPay / PHPNuxBill-style admin). Scope = proposal Phase 1 + Phase 2.

## 1. Load assumptions → what the stack actually has to handle

| Figure | Value |
|---|---|
| Requests/day | 500k+ |
| Average | ~6 req/s |
| Realistic peak (10× avg, evenings/paydays) | ~60 req/s |
| Design headroom (target) | 300–500 req/s sustained on API tier |
| Users/day | 10k |

The lesson from the two "$12 server" videos: language speed matters far less than **not blocking**,
**pooling DB connections**, and **pushing slow work off the request path**. 60 req/s peak is easy for
any mainstream stack *if* nothing in the request waits on a router or on M-Pesa.

Our genuinely slow/fragile operations:
- **MikroTik API calls** (TCP to routers over VPN, 50 ms–5 s, routers go offline).
- **M-Pesa Daraja** (STK push, callbacks that may arrive twice or late).
- **SMS / email** sending.

All three go through queues, never inline in an HTTP request.

## 2. Recommended stack

| Layer | Choice | Why |
|---|---|---|
| API | **Python 3.13 + Django 5.x + django-ninja**, served by **Gunicorn + Uvicorn workers (ASGI)** | Proposal already commits to Django; you know it. Ninja (Pydantic) is markedly faster than DRF serializers and supports async views. Django admin gives us a free super-admin back office. |
| Background work | **Celery + Redis** (separate queues: `router`, `payments`, `notify`, `default`) | Router ops and payments isolated so a slow router can't starve payment processing. Celery Beat for expiry sweeps. |
| DB | **PostgreSQL 17 + PgBouncer** (transaction pooling) | Many workers × few DB connections. Unique constraints for payment idempotency. |
| Cache / locks / rate limit | **Redis 7** | Per-router locks, idempotency keys, session cache. |
| Frontend | **Next.js 15 (App Router) + TypeScript + Tailwind + shadcn/ui + TanStack Query** | Matches proposal; modern dashboard. |
| Router access | **RouterOS API (`librouteros`) over WireGuard** | Routers never expose 8728 publicly. |
| VPN hub | **WireGuard container** (`linuxserver/wireguard` or wg-easy-style) | Each router gets a peer + /32. |
| Edge | **Caddy** (or Nginx) | Automatic TLS; Caddy is less config. |
| Observability | Sentry + Prometheus/Grafana (later) | |

**Escape hatch, only if measured:** if router fan-out (thousands of routers polled every minute) outgrows
Celery, split a small **Go "router-gateway"** service that holds persistent RouterOS connections. Don't build it now.

Rejected: microservices from day one (ops cost with no benefit at this load); schema-per-tenant
(`django-tenants`) — migrations get slow at thousands of tenants; shared schema + `isp_id` scoping is simpler.

## 3. Repo layout (monorepo)

```
syltech-telecom/
  docker-compose.yml          # default context, all services
  .env.example
  backend/                    # Django project
    config/                   # settings, urls, asgi, celery
    apps/
      accounts/               # users, roles, auth (JWT/session)
      tenancy/                # ISP (tenant), plans/tiers, subscriptions to Syltech
      routers/                # MikroTik registry, WG peers, provisioning, health
      subscribers/            # Phase 1 §2.2
      packages/               # speed/time/data packages, PPPoE & hotspot profiles
      billing/                # M-Pesa, payments, reconciliation
      notifications/          # SMS/email
      audit/
  frontend/                   # Next.js
  infra/  caddy/ wireguard/ pgbouncer/
  docs/
```

## 4. Milestones

| # | Milestone | Proposal ref |
|---|---|---|
| **M0** | Docker compose skeleton (api, worker, beat, postgres, pgbouncer, redis, frontend, caddy), CI lint/test | §2.9 |
| **M1** | **ISP registration + configurable tiers (free tier) + auth/roles** | §2.1 |
| **M2** | **Router registration (one or many per ISP), WireGuard onboarding script, connectivity check** | §2.6 |
| M3 | Packages + PPPoE/Hotspot profile sync to router | §2.3, §2.6 |
| M4 | Subscribers + subscriptions, activation/expiry jobs | §2.2, §2.3 |
| M5 | M-Pesa STK + C2B, idempotent callbacks, auto-activation | §2.7 |
| M6 | Notifications | §2.8 |
| M7 | Branches/equipment, technician jobs | §2.4, §2.5 |
| M8 | Phase 2: monitoring, vouchers, hotspot sessions, analytics, reconciliation | §2.10–2.14 |

---

## 5. Feature plan — M1: ISP registration with configurable free tier

**Goal:** An ISP owner signs up on Syltech, gets an ISP workspace on a tier (default: Free) whose limits
the Syltech super-admin can change without a deploy.

**Model**
- `Tier` — `code` (unique), `name`, `price_monthly` (Decimal), `trial_days`, `max_routers`,
  `max_subscribers`, `max_staff`, `features` (JSONB flags e.g. `{"vouchers": false, "sms": true}`),
  `is_default_signup` (partial unique: only one true), `is_active`.
- `ISP` — `id` (UUIDv7), `name`, `slug` (unique, used for subdomain later), `owner` FK User,
  `phone`, `email`, `country`, `status` (`pending_verification|active|suspended`), `tier` FK,
  `tier_expires_at` (null = no expiry), `created_at`.
- `Membership` — `user`, `isp`, `role` (`owner|admin|support|technician|finance`), unique(user, isp).
- `User` — custom user, email login, phone, `is_platform_admin`.
- `AuditLog` — `isp` (nullable), `actor`, `action`, `target_type/id`, `payload` JSONB, `ip`, `at`. Index (isp, at desc).
- Every tenant-owned model inherits `TenantModel` (`isp` FK, `db_index`) and is queried through a manager
  that requires an ISP — no un-scoped queries from views.

**API (`/api/v1`)**
- `POST /auth/register-isp` — {isp_name, owner_name, email, phone, password} → creates User + ISP on the
  default tier + owner Membership in one transaction; sends verification (OTP SMS/email via Celery). 201.
- `POST /auth/login`, `POST /auth/refresh`, `POST /auth/verify`.
- `GET /isp/me` — current ISP, tier, usage vs limits (`routers: 1/2`).
- Platform admin: `GET/POST/PATCH /platform/tiers`, `GET /platform/isps?status=&q=` (page_size ≤ 100),
  `PATCH /platform/isps/{id}` (change tier, suspend). Also available via Django admin.
- Limits enforced server-side in the service layer (`ensure_within_limit(isp, "routers")`) → 402/403 with code `TIER_LIMIT`.

**Performance**

| Path | Rows | Budget | Bounded by |
|---|---|---|---|
| `POST /auth/register-isp` | 4 inserts | ≤ 6 queries | single txn; OTP send is async |
| `GET /isp/me` | 1 ISP + counts | ≤ 4 queries | counts cached in Redis 60 s (propose) |
| `GET /platform/isps` | thousands | ≤ 3 queries/page | `select_related(tier, owner)`, page_size ≤ 100, index on (status, created_at) |

**Integrity:** unique email/phone; slug uniqueness retried on collision; rate-limit signup per IP (Redis);
limit checks use `select_for_update` on the ISP row so two concurrent "add router" calls can't both pass.

**Tests:** signup happy path; duplicate email; default tier applied; tier change takes effect immediately;
limit exceeded; tenant isolation (ISP A cannot read ISP B — test on every list endpoint); query-count tests.

---

## 6. Feature plan — M2: Router registration & management

**Goal:** An ISP adds one or more MikroTik routers; Syltech gives them a one-paste RouterOS script; the
router joins our WireGuard network; we verify API access and show it online.

**Flow**
1. ISP clicks *Add router* → enters name, site/location, router type (hotspot / PPPoE / both).
2. Backend (limit check) creates `Router` with status `pending`, allocates a VPN IP (e.g. `10.66.x.y/32`),
   generates a WireGuard keypair for the router peer, a random API username/password, and a one-time
   `provision_token`.
3. UI shows a RouterOS script (copy button), roughly:
   ```
   /interface wireguard add name=syltech-wg private-key="<router_priv>" listen-port=13231
   /interface wireguard peers add interface=syltech-wg public-key="<server_pub>" endpoint-address=<vpn.host> endpoint-port=51820 allowed-address=10.66.0.1/32 persistent-keepalive=25
   /ip address add address=10.66.x.y/16 interface=syltech-wg
   /user group add name=syltech policy=read,write,api,test,policy,sensitive,!ftp,!ssh,!winbox,!web,!reboot
   /user add name=syltech-api group=syltech password="<random>" address=10.66.0.0/16
   /ip service set api address=10.66.0.0/16 disabled=no
   /tool fetch url="https://api.<domain>/api/v1/routers/callback/<provision_token>" keep-result=no
   ```
4. Server adds the peer to the WG hub (via a Celery task that writes the peer and runs `wg set`).
5. Router's `fetch` calls back → Celery job connects over VPN on 8728, reads `/system/resource` +
   `/system/routerboard` (model, serial, RouterOS version) → status `online`.
6. Health task every 60 s per router (Beat, batched) updates `last_seen_at`, CPU, uptime.

**Model**
- `Router` (TenantModel) — `name`, `site`, `mode` (`hotspot|pppoe|both`), `status`
  (`pending|online|offline|error`), `vpn_ip` (unique inet), `wg_public_key`, `wg_private_key_enc`,
  `api_username`, `api_password_enc` (encrypted with Fernet/KMS key from env), `api_port` (8728),
  `model`, `serial`, `ros_version`, `last_seen_at`, `last_error`, `provision_token_hash`, `provisioned_at`.
  Index (isp, status).
- `RouterEvent` — status changes / errors for audit & Phase 2 outage detection.

**API**
- `GET /routers` (paged), `POST /routers`, `GET /routers/{id}`, `PATCH /routers/{id}`, `DELETE /routers/{id}`
  (also removes WG peer), `GET /routers/{id}/script`, `POST /routers/{id}/test` (enqueue, returns job id),
  `POST /routers/{id}/rotate-credentials`.
- `GET /routers/callback/{token}` — unauthenticated, token single-use, rate-limited.

**Concurrency rules**
- Never call a router inside a request. Router actions = Celery tasks on the `router` queue with
  connect timeout 5 s, op timeout 15 s, retries with backoff.
- One Redis lock per router so two tasks don't write to the same router at once.
- VPN IP allocation: Postgres sequence / `select_for_update` on an allocator row; unique constraint as the backstop.

**Dev shortcut (before WireGuard is ready):** allow `connection_mode = direct` with a LAN IP
(`192.168.88.1`) so you can develop against the router on your desk. Disabled in production.

**Tests:** limit (free tier = N routers); script contains correct keys/IP; callback token single-use and
tenant-correct; credentials never returned by the API after creation; mocked RouterOS client for
online/offline/timeout; real-router smoke test marked `@pytest.mark.hardware`.

---

## 7. Open questions (need the client)
1. Free tier limits: how many routers / subscribers, and is it time-limited (e.g. 14-day trial) or forever-free?
2. How Syltech charges ISPs after free tier: flat monthly, per active subscriber, or % of M-Pesa volume?
3. Does each ISP use **its own** Paybill/Till (most likely) or collect through Syltech's?
4. Subdomain per ISP (`isp.syltech...`) for captive portal/branding — yes/no?
5. Domain name and VPS provider (needed for WireGuard endpoint).

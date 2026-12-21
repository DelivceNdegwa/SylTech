# Performance, footprint and reliability

> **History.** This page records the tuning of the original Python stack (Django, Celery, Redis, PgBouncer,
> Next.js). That stack was replaced in December 2026 by one Go program, `syld`, plus Postgres and Caddy; see
> [GO_REWRITE.md](GO_REWRITE.md) for what it uses now. The hotspot scale design and the checklist still apply.

What was changed, why, and what it measured. Laptop numbers are from a busy 4-core development
machine (three MikroTik VMs running), so **relative** gains matter more than absolute times; a quiet
VPS will be faster across the board.

## Results

| Area | Before | After | Change |
|---|---|---|---|
| API server under load (50 concurrent, 2 workers) | 31 req/s, median 1409 ms (uvicorn/ASGI) | 102 req/s, median 398 ms (gunicorn gthread) | **3.3x throughput** |
| Redis cache read | 3.3–3.6 ms | 1.1–1.3 ms | **2.8x faster** |
| Tenant/auth lookup on every request | 2 queries, ORM: 13–18 ms | 1 precompiled + prepared query: 8–10 ms | **1 query fewer, ~1.7x faster** |
| Queries for the packages list | 5 | 4 (constant as packages grow) | –1 round trip, no N+1 |
| API image | 353 MB | 212 MB | **–40%** |
| Router-gateway image | 353 MB | 221 MB | –37% |
| Frontend image | 775 MB (dev image) | 153 MB (production) | **–80%** |

## Server and HTTP

- **gunicorn with threaded WSGI workers** (dev and production). Django runs synchronous views under
  ASGI on a single shared thread per worker, so an ASGI worker serves one request at a time. All
  our views are synchronous (ORM, RouterOS API), so WSGI + threads is the faster model. `--preload`
  loads Django once before forking: faster start-up, and workers share that memory.
- **Caddy ↔ app**: Caddy keeps a pool of open keep-alive connections to gunicorn and reuses them, so no
  request pays a TCP handshake inside the server. Caddy drops idle upstream connections at 60 s,
  before gunicorn's 75 s, which avoids the "reused a socket the app just closed" 502 race.
- **HTTP/2 and HTTP/3** are enabled for clients in production (`infra/caddy/Caddyfile.prod`): one
  multiplexed connection per browser and faster set-up on mobile networks (QUIC). That helps hotspot
  customers on phones the most. Between Caddy and the app, plain HTTP/1.1 keep-alive is already
  optimal (same machine; HTTP/2 there adds framing cost and no benefit, and gunicorn doesn't speak it).
- **Compression** (zstd, gzip) only for responses over 1 KB: compressing tiny JSON costs more CPU
  than it saves.
- **Security headers** at the edge (nosniff, frame-deny, referrer policy, HSTS in production), the
  `Server` header removed, and a 2 MB request-body cap on the API.

## Database

- **PgBouncer (transaction pooling)**: hundreds of app threads share a few real Postgres connections.
  Measured overhead of the extra hop: ~0.1 ms.
- **Persistent connections** from each worker thread to PgBouncer (`CONN_MAX_AGE=600`) with health
  checks: no connection set-up per request, and a dead connection is replaced transparently.
- **Guardrails on the app's database role** (migration `core.0001`): `statement_timeout 15s`,
  `lock_timeout 5s`, `idle_in_transaction_session_timeout 30s`. A runaway query or a stuck lock fails
  fast instead of piling up requests and 504s. The `migrate` service lifts these for long migrations.
- **Precompiled queries** (`apps/core/prepared.py`). Django rebuilds a queryset's SQL on every call.
  For a 4-table join that is several milliseconds of Python, about twice the database time. Queries
  on every request path are compiled once from the ORM, then run with fresh **bound parameters**
  (never string formatting, so no injection risk) as **server-side prepared statements**. Postgres
  plans them once per connection (saves ~1.2 ms of database CPU per call). A test checks the result
  is identical to the ORM's.
- **Bounded, constant-query endpoints**: list endpoints have hard caps and `select_related` /
  `prefetch_related`. Query-count tests fail if a change adds an N+1.

## Python libraries (C / Rust where it pays)

| Job | Library | Implemented in |
|---|---|---|
| JSON responses | orjson | Rust |
| Request/response validation | pydantic v2 (pydantic-core) | Rust |
| Redis protocol parsing | hiredis | C |
| Postgres driver | psycopg 3 (binary) | C (libpq) |
| Password hashing | argon2-cffi | C |
| Token signing, field encryption | PyJWT (hmac), cryptography | C / Rust |

## Images

- Backend: multi-stage build. Dependencies compile in a build stage; the runtime gets only the
  virtualenv and app code (no `uv`, no compilers, no tests). Only English/Swahili translations are
  kept. WireGuard tools exist only in the router-gateway image. `MALLOC_ARENA_MAX=2` stops glibc
  inflating memory per thread.
- Frontend: Next.js static export (`output: "export"`) served by Caddy (frontend/Caddyfile): 70 MB image, about 13 MB of RAM, no Node in production. Caddy also does what the Next middleware did (sign-in gate, one shell page per dynamic route, /dev 404). three.js loads only when a 3D scene is on screen.
- The backend uses Debian slim rather than Alpine: Python on Alpine's musl libc is measurably slower,
  and pre-built wheels (psycopg, orjson, cryptography) are glibc-first.

## Why not a single binary (like Go)?

Tools such as Nuitka or PyInstaller can bundle Django into one executable, but the result is still the
CPython runtime plus every module (typically 60–150 MB), not a 15 MB Go binary. Speed gains are small
because our time goes to I/O (database, Redis, routers), not Python bytecode. Django's dynamic
imports also make such builds fragile. The slim container image above is the practical equivalent.
If one hot path ever needs Go- or Rust-level throughput (for example a captive-portal endpoint
serving tens of thousands of phones), that one service gets rewritten. The plan's escape hatch is a
small Go `router-gateway`/portal service; the rest stays Django.

## Hotspot scale design (weeks 2–4)

Hotspot customers are the high-volume path, so it is designed to never touch the ORM per request:

1. **Portal page**: the router's captive portal redirects to Syltech's page for that router. The
   package list per router is pre-rendered to JSON bytes (orjson) in Redis and invalidated when
   packages change. Serving it costs one Redis GET, not database queries.
2. **Payment**: customer picks a package and enters a phone number. The API records a pending
   purchase (unique checkout ID) and queues the M-Pesa STK push on the `payments` queue. The request
   returns in milliseconds.
3. **M-Pesa callback**: verified, stored with a unique constraint on the receipt (duplicate callbacks
   are harmless), acknowledged immediately; activation is queued.
4. **Activation**: a router task creates the hotspot user on the router: login = the device's MAC,
   profile = the package's profile, so the router enforces speed and device limits itself.
   Expiry times go into a Redis sorted set.
5. **Expiry sweep**: every 30 s, due purchases are popped from the sorted set and removed **per
   router in one connection** (batch), and active sessions are kicked. Postgres keeps the record of
   truth (indexed on expiry) so the sweep can rebuild Redis after a restart.
6. **Active users** (client's definition, also the tariff count): PPPoE = subscriptions not expired
   (those within a week of expiry flagged); hotspot = distinct MAC addresses or M-Pesa numbers with a
   purchase in the period. Counted from indexed columns and cached, not per page view.

Redis is both cache and Celery broker, so no RabbitMQ is needed. Separate queues (`router`,
`payments`, `notify`) mean a slow router never delays a payment.

## Checklist

Tick items as they land. Measured numbers go in the Results table above.

### Done
- [x] gunicorn threaded WSGI workers in dev and production (3.3x throughput vs ASGI workers)
- [x] `--preload`, `MALLOC_ARENA_MAX=2`, worker recycling (`--max-requests`)
- [x] orjson (Rust) JSON renderer; Decimal kept exact
- [x] hiredis (C) Redis parser; Redis cache client reused per pool (2.8x faster reads)
- [x] Redis as Celery broker (no RabbitMQ); separate `router` / `payments` / `notify` queues
- [x] Celery: late acks, reject-on-worker-lost, visibility timeout, task recycling
- [x] PgBouncer transaction pooling; persistent app connections (600 s) with health checks
- [x] Database role timeouts: statement 15 s, lock 5 s, idle-in-transaction 30 s
- [x] Auth + tenant lookup: 2 queries -> 1 joined, precompiled query (`apps/core/prepared.py`)
- [x] Server-side prepared statements for precompiled queries (PgBouncer `MAX_PREPARED_STATEMENTS`)
- [x] Constant-query list endpoints with query-count tests (packages, routers)
- [x] Router work never on the request path (Celery `router` queue, per-router locks)
- [x] Package sync is a full, idempotent reconcile, debounced per router
- [x] Caddy: upstream keep-alive pool (no handshake per request, no 502 race), compression only > 1 KB
- [x] Caddy: security headers, 2 MB API body cap; production config with HTTP/2 + HTTP/3 + HSTS
- [x] Backend image multi-stage: API 353 -> 212 MB, gateway 221 MB; only en/sw locales; no uv/tests
- [x] Frontend production image: static export on Caddy, 70 MB (was 153 MB on Alpine + Node)
- [x] Dashboard: in-memory stale-while-revalidate cache (revisited pages paint instantly)
- [x] CI: tests, migration check, frontend build, production image builds

### Benchmarks (after the weeks 3-4 features)
- [ ] Seed command that generates a realistic dataset locally: ~200 ISPs, ~2,000 routers,
      ~500k subscribers (PPPoE + hotspot), ~5M purchases/payments over 12 months, vouchers, samples
- [ ] Load test (k6 or Locust) of the real flows: dashboard reads, hotspot portal, buy -> M-Pesa
      callback -> activation, expiry sweep; target 60 req/s peak with 5x headroom
- [ ] `EXPLAIN (ANALYZE, BUFFERS)` on every list/report query at that data size; fix seq scans
- [ ] Record results in the table above (laptop and staging VPS)

### Staging / production
- [ ] Run the production compose (prod images, `Caddyfile.prod`, no dev servers) on the VPS
- [ ] Measure baseline on the VPS (same load test)
- [ ] `pg_stat_statements` on; slow-query log reviewed weekly
- [ ] Error and latency monitoring (Sentry or similar; Prometheus/Grafana later)
- [ ] Postgres memory settings sized to the VPS (shared_buffers ~25% RAM, effective_cache_size,
      work_mem); gunicorn workers ~ vCPUs, threads 8
- [ ] Backups (and a restore test) before real ISPs use it

### Dashboard
- [ ] Conditional requests (ETag / 304) for polled endpoints: unchanged data costs no body
- [ ] Push live router status with server-sent events instead of 2-10 s polling
- [ ] Load the 3D library only when the 3D view is on screen (~275 KB off first load)
- [ ] Lighthouse pass on the production build (target 90+ performance on mobile)

### Weeks 3-4 features (build them fast from day one)
- [ ] Hotspot portal package list pre-rendered to JSON bytes in Redis, invalidated on package change
- [ ] Precompiled queries for portal, subscriber lookup by MAC/phone, M-Pesa callback lookups
- [ ] Unique constraint on M-Pesa receipt / checkout ID (duplicate callbacks harmless)
- [ ] Partial index on subscription expiry (active only); indexes on MAC and phone
- [ ] Expiry sweep: Redis sorted set, batched per router (one connection removes many users)
- [ ] Rate limits on portal, STK push and callback endpoints
- [ ] Active-user counts (tariff) computed from indexed columns and cached, not per page view
- [ ] Payments table partitioned by month once it grows

### Routers at scale
- [ ] Keep RouterOS API connections open in the gateway instead of a new login per health check
- [ ] Partition or move `RouterSample` to TimescaleDB past ~1,000 routers
- [ ] If the gateway or portal becomes CPU-bound: rewrite that one service in Go (escape hatch)

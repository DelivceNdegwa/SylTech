# Go rewrite

Goal: the same product on much less hardware. Built and proven on a separate **2 GB** test server
(`infra/terraform/test-server.tf`, 34.232.9.117) against a copy of the staging database. Then it moves to the main
server, which is resized down. The main server keeps its Elastic IP (54.235.246.94, already shared with routers
and Safaricom), because an Elastic IP stays attached through a stop, resize and start.

**Status (2026-12-21): done.** The main server runs the Go stack and was resized from 4 GB (c7i-flex.large) to
2 GB (t3.small). With the same data as before the switch, Syltech uses about 127 MB of memory: syld 13 MB,
Postgres 63 MB and Caddy 51 MB. The server has 1.9 GB of memory, with about 520 MB in use, and 3.0 GB of its 28 GB
disk used. The test server is removed, `go-rewrite` is merged into `main`, and only `main` deploys.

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
     do are skipped. The Python `router-worker` is gone. Escalating router outages stays in Python until step 3
     (it sends SMS and email).
3. **Background jobs** (before the API, so the Celery `worker` and `beat` containers go first):
   - In Go now: messages (`internal/messages`). Email goes out by SMTP from `mail_email` rows with status
     `queued`; SMS goes through each ISP's provider template from `sms_message` rows; broadcasts are started from
     `sms_broadcast` rows (a restart resumes them, since dedupe keys skip phones already done). Also hourly expiry
     reminders and the daily pruning of emails, SMS and notifications. Django only records the rows. Retries are
     kept in memory, and the dedupe keys match Python's, so nothing goes out twice during the changeover. Only
     the standard library is used (`net/smtp`, `net/http`); provider requests are dialled to public addresses
     only.
   - `SYLD_OUTBOX=hold` sends nothing at all and marks each message as held. The test server gets it from its
     inventory (`outbox=hold`), because its database is a copy of real data.
   - Also in Go (`internal/subscribers`, `internal/billing`, `routers/incidents.go`): the expiry sweep (every
     5 s; routers re-sync through `packages_changed_at`), outage escalation and its alerts (including the "back
     online" email), monthly invoices (in whole cents, so totals match Python's Decimal exactly), and trial
     warnings and locks. The public hotspot pages re-check the ISP's status on each purchase; their cached
     listing catches up within 5 minutes.
   - Key rotation is in Go too (`keyring/rotate.go`): scheduled and "rotate now" (through `POST /run`), one
     transaction per owner with batched updates, and retired keys destroyed after 24 hours once anything still
     on them has been moved.
   - Payments stay in Python until the API step, deliberately. A payment's result and its fulfilment run the
     same code whether they come from M-Pesa's callback (an API endpoint) or from the reconcile job. Moving only
     the jobs would leave two copies of the money logic running side by side, so payments move as a whole:
     callbacks, prompts, reconcile and fulfilment. Until then, beat runs just `reconcile_prompts` and
     `retry_fulfilment`.
   - Rules for all Go SQL: every value is a `$n` parameter. Spliced column names have their own type
     (`routers.Column`), so only constants compile. Each poll has a partial index of only its waiting rows,
     with the statuses written literally so the planner can use it. Paging is keyset on the primary key.
4. **API** (`server/internal/api`, port 8091): Caddy sends each group to `syld` once it has moved, so both run
   side by side and a group can be moved back by deleting its route. The JSON contract doesn't change.
   - **Sign-in moved first** (`/auth/*` and `/platform-auth/*`, apart from `register-isp`): login, refresh,
     logout, me, tour, invitations, password reset and the password checklist. It uses the same cookies, JWTs,
     CSRF token, signed links and password hashes as Django, so nobody is signed out by the move. Tests check
     this against values made by Django itself (`testdata/django.json`).
   - Standard library only, apart from `golang.org/x/crypto/argon2`. Tokens are HMAC-SHA256: checking one takes
     microseconds. The algorithm is fixed, never read from the token. Every request still reads the user, so
     "sign out everywhere" and removed staff take effect at once.
   - Passwords stay Argon2id at Django's strength (100 MB, 2 passes, 8 lanes). The cost is the protection, so
     it isn't lowered. Instead one hash runs at a time; it already uses every CPU. Older PBKDF2 hashes are
     upgraded at the next sign-in. A sign-in to an unknown email does the same work, so timing reveals nothing.
   - Rate limits live in memory (one process; no Redis) and key on the address Caddy saw. Django keyed on the
     first `X-Forwarded-For` entry, which a client can forge to dodge the limits.
   - Each request has read, header and body limits, and a panic answers 500 instead of killing the server.
   - **Payments moved whole** (`server/internal/payments`): sending prompts (Daraja and Kopo Kopo), the providers'
     callbacks, paybill and till payments (C2B), reconciling quiet prompts, and fulfilment (a customer's package,
     paybill credit and renewals, matching a waiting till payment, ISP invoices and the end of a free trial).
     Django's screens only record a payment row and syld picks it up within a second, so a prompt is never sent
     twice and a payment never delivered twice. **The Celery worker and beat containers are gone.**
     - Each outcome is recorded once, under a row lock, however it arrives (callback, status query, retry).
       Receipts are unique. A delivery that fails keeps its error for staff and is retried every 3 minutes; money
       is never dropped.
     - Prompts go out in parallel (8 at a time), so one slow provider doesn't hold up the others. Decrypted keys
       and access tokens stay in memory only while payments flow (dropped after 15 idle minutes).
     - New safety: a prompt waiting more than 5 minutes is failed instead of sent, so a backlog can never ring a
       customer's phone for an old purchase. With `SYLD_OUTBOX=hold` no provider is contacted at all.
     - Two partial indexes (`mpesatx_awaiting_idx`, `mpesatx_unfulfilled_idx`) keep the polls index-only.
   - **Alerts, places and activity logs moved** (`/notifications`, `/geo`, `/isp/activity`, `/platform/activity`).
     The bell's unread count is read from a partial index instead of a Redis copy, so it is never stale (Django's
     copy wasn't cleared when syld raised an alert). Place searches are cached in syld's memory (capped). The Kenya
     ward map is compressed into the binary and read on first use.
   - **The contract check** (`internal/api/compare_test.go`): the same requests, signed in as the same people, go to
     a running Django and to syld over the same database, and the JSON must match. Every group is checked this way
     before Caddy sends it to syld.
   - **The hotspot portal moved** (`/portal`: the Wi-Fi page, "internet near you", buying, vouchers, sign-in by
     code or receipt). Its pages are ready-made JSON in syld's memory. Whoever changes what they show sends
     `pg_notify('syld_forget', …)` in the same transaction (Django's `apps.core.syld.forget` while it still owns
     those screens), so a page is dropped exactly when the change commits: no Redis, and no stale window. A new
     index on `(isp, upper(username))` serves sign-in by code.
   - **Customers' accounts moved** (`/customer`: sign-in at a provider or anywhere, by password, Wi-Fi code or SMS
     code; the account, a service with its live sessions read straight from syld's collector, buying, vouchers,
     reporting a problem). Sessions keep Django's signed format, so customers stay signed in across the switch.
     Sign-in codes live in syld's memory for 10 minutes. Speed tests stay with Django until they move. Sign-in by
     username now uses an index on `upper(username)`.
   - **Packages and speeds moved** (`/packages`, `/bandwidths`, `/package-sync`). A change marks the ISP's routers
     out of date in the same transaction; syld's sync loop sends the profiles within seconds. Delete rules live in
     Postgres (`ON DELETE SET NULL / CASCADE` on the foreign keys, packages migration 0004), so deleting a package
     is one statement; Django only emulated them in Python.
   - **Tickets moved** (`/tickets`, `/isp/support`, `/platform/inbox`). Staff emails and the ISP's alerts are
     written in the same transaction as the change (Django sent them after commit), so a rolled-back change
     never tells anyone; the inbox update locks the ticket row, so two staff changing it at once can't race.
   - **Vouchers moved** (`/vouchers`). New codes are inserted in one statement with `ON CONFLICT DO NOTHING` on the
     (isp, code) unique index; any clash is redrawn (Django looked each draw up first). Staff redeeming a code is
     recorded as done by them.
   - **Customers moved** (`/subscribers`). Deleting one is a single statement: Postgres takes their history,
     problems and speed tests with them and unlinks tickets, used vouchers and grouped services (subscribers
     migration 0014). Adding a customer with a package is one transaction: a package of the wrong kind is refused
     before anything is made (Django created the customer, then failed). Payment prompts record who sent them.
   - **Routers moved** (`/routers`, `/platform/network`, `/platform/router-setup`, and availability:
     `/analytics/availability`, `/analytics/incidents`, `/analytics/down-now`). Adding, re-keying or deleting a
     router only changes its row: the tunnel hubs pick it up on their next pass, so no job is sent. Setup links keep
     Django's signed format (a link copied before the switch still works). Deleting a router is one statement
     (routers migration 0020: events, samples and outages go with it; customers and tickets are unlinked). A status
     change or a new outage tells the maps and the availability numbers in the same transaction.
   - **Live view and speed tests moved** (`/analytics/live/*`, and the customer's own speed test on their account
     page). The live picture is read straight from the collector's memory in the same process (Django asked syld
     over HTTP, and before that Redis). A speed test's browser numbers and the router watcher's readings are merged
     inside one `UPDATE` (`samples || …`), so neither write can overwrite the other. A package's test login and
     the router watch run as goroutines; a test login is removed by the minute loop, no delayed job.
   - **Payment and customer analytics moved** (`/analytics/payments`, `/analytics/customers`; all of `/analytics`
     is now syld). Each page is a few grouped queries on the (isp, time) indexes, money summed and rounded in
     Postgres, kept a minute per ISP and period in memory (Django used Redis). Ties are ordered by name, so the
     page doesn't reshuffle between loads.
   - **Team and platform staff moved** (`/isp/team`, `/platform/staff`). An invitation, its email and its audit
     record are one transaction (Django queued the email after the fact). Demoting or removing a super admin locks
     the other super admins' rows, so two people can't remove each other at once. Role names now match Django's
     ("Administrator", "Customer support"), which also fixes the invitation page already in syld.
   - **Platform security moved** (`/platform/security/*`). "Rotate now" is a goroutine with a ten-minute
     deadline (no job queue). A payment mode change and its audit record commit together with
     `pg_notify('syld_forget', 'mode')`, so the next payment reads the new mode. The settings row is made on first
     use, as before.
   - **The ISP's own business moved** (`/tiers`, `/tariff`, `/isp/current`, `/isp/qr`, `/isp/setup`, `/isp/listing`).
     The profile change, its audit records, staff losing access when Team is switched off and the hotspot page
     refresh (`pg_notify`) are one transaction. QR codes are drawn by syld (SVG and PNG from `rsc.io/qr`'s grid,
     no image library); the bill uses the same tariff code as the monthly invoice (`billing.LoadTariffs`).
   - **Platform overview, ISPs, plans, tariff and sign-up moved** (`/platform/stats`, `/platform/isps/*`,
     `/platform/tiers/*`, `/platform/tariff`, `/platform/onboarding/*`, `/platform/addon-pricing`,
     `/auth/register-isp`). Opening an account (owner, ISP, membership, audit) is one transaction; a hand-over's
     request, alert and email commit together. A status change now also refreshes the public pages (Django's
     didn't). Where Django failed (a plan code used twice: a 500; marking paid or moving a trial while syld was
     unreachable: a 500) syld answers properly. Django's bare `{"detail": "Not Found"}` becomes the usual error shape.
   - **Billing moved** (`/isp/billing/*`, `/platform/billing/*`): invoices, paying Syltech by prompt or at its
     till/paybill, receivables, a status by hand, staff-recorded payments and reversals, unmatched till money.
     A staff payment uses the same locked ledger code as an M-Pesa one; putting till money on an invoice (the
     entry, the new status, the payment marked matched) is now one transaction (Django's was two steps).
   - **Site content moved** (`/site/*`, `/platform/content/*`): FAQs, guides, legal pages, the provider-search and
     sign-up switches. The public answers are ready JSON in syld's memory (no Redis), dropped by a
     `pg_notify('syld_forget', 'site')` sent in the saving transaction. Errors on a guide's or legal page's text
     now come back under `body`, where the editor shows them (Django filed them under `non_field`).
   - **SMS settings moved** (`/isp/sms/*`, `/platform/sms/*`): provider choice and credentials (encrypted with the
     ISP's own key), the test message, wording, the sent log, usage, broadcasts; provider templates, curl import,
     tests and verification, the fee per unit. On the test server (`SYLD_OUTBOX=hold`) a provider test shows
     the request it would send and sends nothing. Saving settings and its audit record commit together.
   - **Payment settings moved** (`/isp/payments/*`, `/platform/payments/*`): gateway choice, M-Pesa and Kopo Kopo
     settings (keys encrypted with the owner's own key, never returned), key checks, test prompts, the payments
     list, till/paybill payments switched on and tested, Safaricom addresses, a paybill payment given to a customer.
     A save is one transaction (row locked, keys, audit, first-gateway choice, the hotspot page's cache dropped on
     commit); giving a payment to a customer locks both and credits in one transaction. On the test server key checks
     and registration never contact Safaricom; the sandbox test payment is Syltech's pretend one.
   - **Exports moved** (`/exports/<table>`, CSV / Excel / PDF for 13 tables): CSV is byte-for-byte what Django
     wrote. Excel and PDF come from syld's own small writers (`internal/report`, standard library only) instead of
     xlsxwriter and fpdf2: Excel streams (constant memory, 100k-row cap), PDF uses the built-in Helvetica with
     compressed pages (a 120-row report is ~15 KB). Same caps, formula protection, Nairobi dates and audit record.
   - **Health and the development pages moved** (`/health`, `/dev/*`): every API route is now syld's. `/health`
     checks the database (syld's cache is in its own memory). The development stand-ins (the phone, the hotspot,
     the paybill, the SMS and mail inboxes) exist only on a development machine, as before.
     - Live docs for the rewrite: https://claude.ai/artifact/UA2bQ3wP7f96xxNjhxDKQZ
   - **Redis and pgbouncer removed** (test server first): Caddy sends all of `/api/*` to syld; Django is left with
     its admin only (one worker, four threads), straight to Postgres with its small cache in memory, and starts no
     jobs (no worker exists: syld runs them all). Two containers and the Redis volume's work are gone; syld never
     used either. The local development compose file changes with the switch-over (it still runs the old stack).
5. **Switch-over (done on the test server 2026-12-21):** three containers: Postgres, syld, Caddy.
   - **The schema is syld's** (`server/internal/schema`): numbered SQL files built into the binary, applied in order
     (each in one transaction, under an advisory lock) every time syld starts, recorded in `syld_migrations`.
     `0001_baseline.sql` is the schema as Django's 107 migrations left it, with the rows they seeded, dumped once from
     an empty database. A database Django made is adopted only if its Django history matches those 107 exactly
     (anything else: syld refuses to start and says which migrations differ). `0002` drops Django's own tables, its
     15 unused `_like` indexes (three were on the payments table) and adds a partial index for paybill money waiting
     for a customer. A fresh database built from the files has the same schema as an adopted one (checked with
     `pg_dump --schema-only`; the planner uses the same indexes).
   - **The dashboard is inside syld** (`server/internal/web`): the static export is embedded at build time
     (`server/Dockerfile` builds it in a Node stage) and served straight from the binary, never copied into memory
     (syld: ~7 MB RSS with it). Text files are gzipped once at build time; build files are cached a year, pages
     revalidate with an ETag. The sign-in hint, dynamic-route shells, `/dev` 404 and the old `/account/<slug>`
     redirect moved from the frontend's Caddyfile into Go (tested rule by rule).
   - **Gone:** the Django API container (its admin included), the migrate step, the frontend container, Caddy's
     `/static` route and volume, the internal port 8090 (Django's way into syld) and its code.
   - **Kept as commands:** `syld migrate`, `syld account admin|superuser` (the first deploy's two accounts, password in
     `SYLD_PASSWORD`), `syld demo [remove]` (development only: the demo providers that `seed_demo` made, written with
     COPY; the Go tests and CI use them, so CI no longer installs Python).
   - Caddy waits 20 s for syld during a restart; if it's still unreachable, the dashboard shows a plain "back in a
     moment" page (refreshing itself) and the API its usual error shape. syld has a Docker health check.
   - **The main server, later:** its database is behind (9 of this branch's Django migrations not applied), so the
     last Django migrate runs on it once before syld starts there; syld refuses to start until it matches.
   - Signed links and customer sessions keep Django's format (nothing to gain by changing them).

## Observability (built into syld, 2026-12-21)

No separate stack (OpenTelemetry would need a collector, a store and a viewer: hundreds of MB). `server/internal/watch`:

- **Samples every 15 s** from the kernel's files and Go's runtime: the server's CPU, memory, swap, disk and load
  (inside a container `/proc` and the root file system report the whole server), syld's own memory against its
  container limit, Go heap and goroutines, and a Postgres round trip. The last hour stays in memory; one row a minute
  goes to `syld_metrics`, kept 30 days (about 43,000 short rows).
- **Every API call is timed** by its route pattern (never the real path or query: nothing personal): calls, average,
  slowest, over a second, server errors; the last 30 slow and failed calls. Since syld started; resets on restart.
- **Crashes** (`syld_crashes`, kept 90 days, stack included): a panic in a request or a background job (syld
  carries on), and syld stopping without shutting down (each start is a row in `syld_runs`; one never marked
  stopped means it was killed, ran out of memory or crashed). A fatal Go error that can't be recovered is written to
  a file by the runtime (`debug.SetCrashOutput`) and read back at the next start, so its stack isn't lost.
- **Alerts** (`syld_alerts`), checked every 30 s, emailed straight through SMTP (not the queue: the database may be
  what's broken) to active super admins and tech staff, plus `SYLD_ALERT_EMAILS`. One email when it starts, one
  when it clears; an alert still open after a restart isn't sent again. Memory over 85% for a minute, disk over 85%,
  CPU over 90% averaged over 5 minutes, syld over 85% of its memory limit, Postgres not answering, half or more of
  the routers going offline within 5 minutes (at least 3 online before), and crashes (at most one email in 10
  minutes). Each closes below a lower line so it doesn't flap. A holding server (`SYLD_OUTBOX=hold`) sends nothing.
  SMS alerts wait until Syltech has its own SMS account (SMS goes through each ISP's provider today).
- **Platform → Health** (super admins and tech): the server now, 24 hours / 7 days / 30 days of CPU, memory and disk
  with the alert lines, crashes with their stack traces, alerts sent, and the endpoints.
- **Deploys don't touch Postgres**: its image has a fixed tag (`syltech-postgres:17`), so a push restarts only syld
  (a few seconds) and the run is marked stopped cleanly; Postgres restarts only when its own image changes.
- **When syld itself fails**: Docker restarts it (and its health check restarts it if it hangs); Caddy shows a
  "back in a moment" page meanwhile.
- **When the whole server is down**: two CloudWatch alarms in Terraform (free): AWS's host failing moves the
  instance to healthy hardware (same IP and disk); the instance itself not answering reboots it. Still to set up by
  hand: a free outside uptime check on `/api/v1/health` (it needs an account, so it's for a person to create).

## Checks at every step

- `docker stats` and `free -m` on the test server.
- The test server's database is a copy: its encryption keys are destroyed there and its outbox is held, so it
  can't send real SMS or email, run real payments or sign in to real routers.

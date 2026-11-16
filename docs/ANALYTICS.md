# Analytics, alerts and customer care: plan

Goal: an ISP sees at a glance what's broken and who it affects, how reliable each router and area is,
how customers and payments are doing, and can reach customers, without the dashboard ever feeling slow.

Rules for every phase: bounded queries (one grouped query per number, no per-row queries), keyset
pagination for lists that grow, short-lived per-ISP caches dropped on change, heavy work in Celery,
external calls (SMS) never inside a database transaction.

## Phase 1: service availability (done)

- **Downtime log** (`RouterIncident`): one row per outage: start, end, cause, customers on the router,
  peak urgency. About 1 KB per outage, kept 13 months. A year for a 2,000-router fleet is a few MB.
- **Urgency**: grows with time down and customers affected (`incidents.severity_of`). Blips under
  3 minutes are recorded but never alerted.
- **Alerts** (`Notification`): in-app bell, unread count cached. "Down" when it passes 3 minutes,
  again at Urgent and Critical, and "back online" when it recovers. Kept 90 days.
- **Switch off** a router no longer in use: no checks, downtime or alerts, and it leaves the dashboard,
  fleet view and public map. History is kept.
- **Analytics → Service availability**: availability, outages, typical recovery, downtime by day,
  routers least-reliable first, by area and by router model (location vs hardware), and when outages
  start (hour of day). Per router: the same on its page.

## Phase 2: Customers and Payments analytics (done)

- **Payments tab**: collected per day, success rate, why payments fail (cancelled, wrong PIN, no
  funds, timeouts), by package and by gateway. One grouped query over `MpesaTransaction` per period,
  cached a minute.
- **Customers → Statistics**: paying now, expiring in 24 h / 3 days, lapsed, new this week, by area
  (router site) and by package.
- **Customers → Tickets**: an issue log per customer: opened by the ISP (or later by a customer from
  the portal), status open/resolved, notes, linked router. Keyset-paginated.
- **Broadcasts**: send an SMS to a filtered set of customers (area, package, expiring), only for
  packages where broadcasts are switched on. Queued in Celery, sent in batches, delivery tracked.
  Needs phase 4.

## Phase 3: customer devices (Service availability → Customers) (first version done)

Built in Python (`apps/devices`), as planned before a Go collector:
- **Collector**: once a minute, one task per online router reads PPPoE and hotspot sessions, the Wi-Fi
  registration table (signal, access point), DHCP hostnames and simple-queue rates in one API session with
  `.proplist`. It skips the router if a sync holds it. Demo and sample routers get generated readings.
- **Stored**: live state per router in Redis (5 minutes), `Subscriber.last_seen_at` (at most every 5
  minutes), and `CustomerIssue` rows only when something is wrong (one open per customer and kind).
- **Rules**: weak Wi-Fi (< -75 dBm, 3 readings), reconnects (3 in an hour, home customers), no speed
  limit, more than 125% of the plan, online after expiry, one login in two places, paid but not seen for
  2 hours (only once the router has been watched for 2 hours).
- **Screens**: Service availability → Customers (health, needs attention, set up wrong, Wi-Fi signal,
  device makers, by area, everyone online), and "Right now" on each subscriber.
- Later: "Check now" (ping the device), speed vs plan under demand, per-customer baselines, alerts.

### Original plan

Needs the per-customer collector designed in `docs/MONITORING.md`, first in Python in the router
gateway. Hotspot and PPPoE tabs, with the joint numbers at the top: health %, unhealthy, anomalies,
filterable by area and router.

- **Unhealthy**: getting well below their plan while asking for more, weak Wi-Fi, frequent
  reconnects, paid but not connected.
- **Anomalies**: getting more than the plan (missing or wrong queue on the router), or sharing beyond
  their device limit.
- **Devices**: maker (from the MAC), hostname, signal, access point.

Stored as incidents and a per-customer baseline only. Raw readings are never stored.

## Phase 4: SMS providers (platform) and ISP SMS settings (done)

- **Platform → SMS providers**: built-in templates for Celcom Africa, Africa's Talking, HostPinnacle
  and Crossgate, and the option to add more. A template is **data, not code**: method, URL,
  headers, body with `{{placeholders}}` (to, message, sender, api_key...), how to read success and
  the message ID from the response, and an optional delivery-report callback mapping.
  A pasted `curl` command is parsed into this shape. Python is never executed.
  - Safety: placeholders are escaped per field (JSON, form, URL) and are never evaluated. URLs must
    be `https` to a public host: private, loopback and metadata addresses are blocked to stop SSRF.
    Timeouts and response size are capped. Templates are versioned and audited.
- **ISP → Settings → SMS**: pick a provider and enter their own credentials (encrypted like payment
  keys), plus their sender ID. Message templates use the same placeholder rules.

## Done in phases 2 and 4: how it ended up

- **Tickets** are their own sidebar section. "Customer tickets" is built. "Syltech (ISP)" tickets arrive with
  the platform tickets inbox, which will also take "Report issue" from a failed SMS test.
- **SMS**: Settings → SMS (Configuration, Messages, Sent) for ISPs. Platform → SMS: providers as data (curl
  import, test as an ISP, verify), plus the fee per unit that goes on invoices. Broadcasts live under
  Customers → Broadcasts and run in the background. Alerts to the ISP are on by default.
- **Development**: demo providers send SMS to the test phone (/dev/phone); `seed_demo --sample-data
  <workspace>` fills a real development workspace with tagged sample data.

## Still to do (order agreed with the client, 2026-11-16)

1. Live sessions and customer device health (phase 3): who's online on PPPoE and hotspot, devices,
   unhealthy and anomalies. Needs the per-customer collector (docs/MONITORING.md).
1b. Staff profiles and roles (moved up by the client, 2026-11-16): invite staff with a role (Network
   admin, Tech, Customer support, Finance, Super admin) and a dashboard and tour per role.
2. M-Pesa Paybill / C2B: customers paying to the paybill with an account number, matched to them.
3. Email notifications, alongside SMS.
4. Downloadable reports: a CSV download on every table in the ISP dashboard.
5. More than one package per customer at the same time.
6. Router location editor on the router page; restyle /find and /guides.
7. Privacy notice and data-protection text, provided by the client and editable under Platform.
8. Platform tickets inbox: ISP-to-Syltech tickets, and "Report issue" from a failed SMS test.
9. Staging and production deployment, plus a backup and restore guide (when a server is ready).

Skipped for now: technician jobs, branches and equipment records.
Waiting on the client: HostPinnacle and Crossgate SMS API docs.

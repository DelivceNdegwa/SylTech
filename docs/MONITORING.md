# Customer experience monitoring (design)

Goal: notice that a paying customer is having a bad time **before they call**, like "your Wi-Fi has
been slower than usual this week, can we take a look?", and tell that apart from someone who is
simply not using the internet much.

Status: design. Depends on subscribers (weeks 3-4), because every reading must map to a customer.

## 1. What the MikroTik can tell us

All of this is read over the existing tunnel with the RouterOS API (no agent on the router).

| Source on the router | Per | What it gives |
|---|---|---|
| `/ppp/active` | PPPoE customer | online, session uptime (a reset = reconnect), IP, MAC (caller-id) |
| `/queue/simple` (dynamic `<pppoe-user>` queues, hotspot queues) | customer | current rate, bytes, **queued packets and drops** (= demand is being held back), plan cap |
| `/interface` stats on `pppoe-in` / client ports | customer | bytes, errors, drops |
| `/ip/hotspot/active` | hotspot device | user, MAC, IP, uptime, bytes, idle time, time left |
| `/interface/wifi/registration-table` (v7) or `/interface/wireless/registration-table` | Wi-Fi device | **signal (dBm)**, link (PHY) rate, retries, uptime, which access point |
| `/ip/dhcp-server/lease` | device | hostname, MAC (maker from the MAC prefix) |
| `/system/resource`, WAN interface, `/tool/ping` from the router | router | CPU, **uplink usage**, latency and loss to the internet and to Syltech |

On demand only: `/tool/ping` from the router to one customer's device (tests the last hop: Wi-Fi or
cable), and a bandwidth test.

## 2. "Problem" vs "just not using it"

Throughput alone can't tell them apart: low traffic is normal for someone who is idle. So the rules
use **quality signals, which are bad regardless of how much someone uses**, and judge speed only
**while the customer is actually asking for more**.

| Signal | Means a problem when | Independent of usage? |
|---|---|---|
| Wi-Fi signal / link rate | signal weaker than about -75 dBm, link rate far below normal for that AP | yes |
| Session stability | 3+ reconnects in an hour, or the device keeps re-joining | yes |
| Errors / drops on their port | rising | yes |
| Latency from router to their device | high or lossy (on-demand ping) | yes |
| Speed vs plan **under demand** | their queue is full or dropping (they want more) but they get well below their plan | only checked when they're busy |
| Router uplink | above ~90% for 10+ min, or high loss/latency upstream | yes: affects everyone on that router |
| Paid but not online | active subscription, but no session for hours (PPPoE) or repeated failed hotspot logins | yes: the "paid but it doesn't work" case |

Each customer is also compared with **their own normal** (a rolling baseline: typical busy-hour
speed, usual signal, usual reconnects) and with **neighbours on the same access point/router**.
"Slower than usual" = their busy-hour speed dropped well below their own baseline while demand was
there. If all neighbours dropped too, it's the router/uplink (one ISP-level incident, not 200
customer incidents).

## 3. Hotspot: everyone, or on need?

Recommended: **everyone, in two tiers**, which is best for customers and still cheap.

- **Tier 1, always (every 60 s):** the cheap tables above with only the needed fields (RouterOS
  `.proplist`), counters turned into rates at the collector. A few dozen bytes per device.
- **Tier 2, on need:** deeper checks (ping to the device, device details, bandwidth test) only when
  tier 1 flags something, a customer complains, or the ISP clicks "Check this customer".

Hotspot sessions are short and numerous, so hotspot problems are usually read **per access point**
(many devices with weak signal on one AP = move/replace the AP) and per device only when it stands out.

## 4. Store only what matters

As agreed: raw readings are **not** stored. They live in the collector's memory long enough to
compute rates and compare with baselines.

| Kept | Size |
|---|---|
| Live state (latest reading per customer/device) | memory + Redis, overwritten each minute |
| Baseline per customer (a few numbers: busy-hour speed, usual signal, reconnect rate) | 1 row per customer, updated hourly |
| **Incidents**: start, end, kind, severity, evidence (readings around it, device: maker, hostname, signal, AP) | only when something is wrong |
| Router-level health trend (already exists: `RouterSample`, 48 h) | small |

Rough volume at scale: 2,000 routers x 200 customers = 400k readings a minute (~6,700/s). At ~100
bytes each that's ~0.7 MB/s arriving at the collector, fine for one well-written service. Storage
stays small because only baselines and incidents are written.

## 5. Protobuf / gRPC?

Not for this, at least not now:

- **Router to Syltech:** MikroTik doesn't speak gRPC or protobuf. It speaks the RouterOS API (already a
  compact binary protocol), SNMP, NetFlow, or HTTP from scripts. An agent that speaks protobuf
  would need RouterOS containers, which most ISP routers (e.g. RB951, mipsbe) can't run.
- **The real savings are elsewhere:** asking only for the fields we need (`.proplist`), computing
  rates at the collector, sending only changes and incidents onward, batching database writes.
  Those cut the data 10-50x; switching the encoding of what's left would save little.
- **Later, inside Syltech:** if the Go collector sends a high volume of events to other services,
  protobuf (or MessagePack) on that internal link is a reasonable step. The dashboard keeps JSON
  (orjson): it's small and the browser handles it natively.

## 6. Go for the collector

Yes, this is the service to write in Go: thousands of long-lived router connections (one goroutine
each, persistent RouterOS API sessions instead of a new login per poll), steady CPU work, low memory.
It replaces the polling half of today's `router-gateway`.

Plan:
1. First version in Python inside the current gateway, to settle the metrics and the incident rules
   with real ISPs (fast to change).
2. Same contract, rewritten in Go when the fleet passes a few hundred routers: the collector writes
   live state to Redis and incidents to Postgres; Django only reads them. Swapping the collector
   changes nothing for the dashboard.

## 7. What the ISP sees

- **Needs attention** list: customer, what's wrong in plain words ("Wi-Fi signal weak in the
  evenings", "reconnected 9 times today", "paid but hasn't connected since Tuesday"), since when,
  and **Call customer** / **Check now** (runs tier 2).
- Per customer: experience score, speed vs plan when busy, signal, reconnects, device details.
- Per router / access point: how many customers are affected, uplink usage.
- Later: SMS/email alerts and a weekly "customers at risk" report (fits the reports add-on).

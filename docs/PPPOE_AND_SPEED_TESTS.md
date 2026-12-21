# PPPoE, the Live monitor and speed tests

## PPPoE home customers

- **No router to pick.** A PPPoE login goes on every router that serves PPPoE (`mode` pppoe or both), so the customer
  connects through whichever router reaches them. `Subscriber.router` only records the router they were last seen
  online through. The live collector sets it, so analytics, incidents and SMS-by-router keep working.
- **The PPPoE server is set up for you** (`routeros.setup_pppoe`, task `apps.routers.setup_pppoe`). The first time a
  PPPoE router comes online, Syltech adds:
  - the `syltech-pppoe` pool (10.20.0.10–10.20.15.254)
  - a `syltech-pppoe` profile (local and DNS 10.20.0.1)
  - a PPPoE server (service `syltech`) on the LAN bridge, or on the free Ethernet ports
  - NAT masquerade for 10.20.0.0/20
  - DNS for customers, blocked from the internet side
- **When Syltech steps aside:**
  - The router already runs a PPPoE server: it's used as it is (state `existing`).
  - The 10.20.x network is taken, or there is no free LAN port (`skipped`).
  - Any error removes what was added (`failed`).
  - The router page shows the state, with a Set up PPPoE button.
- **Package profiles hand out working addresses.** They take local, remote and DNS from the PPPoE server's default
  profile (`routeros.ppp_defaults`). A package's own `address_pool` still wins for remote.
- **Checked end to end on the lab CHRs.**
  - chr1 runs as the ISP router; chr2 plays the customer's modem, reaching chr1 through an OpenVPN tunnel in
    Ethernet mode, because QEMU user networking has no shared layer 2.
  - Setup gave `ready`. The secret and profile synced with rate limit `2M/4M 4M/8M 1500k/3M 8/8`.
  - The modem dialled in and got 10.20.15.254, with internet through masquerade and a dynamic queue `<pppoe-labhome>`.
  - The collector recorded the router.

## Live monitor (`/monitor`, API `GET /analytics/live/monitor`)

- **What it lists:** every PPPoE or hotspot account, merged with the live sessions syld keeps in memory. Each row has IP, MAC,
  uptime, session bytes, speed now against the plan, package and status. Sessions on a router that aren't Syltech
  customers show as "Not in Syltech".
- **Filters:** online, offline, offline 3+ days, near limit (90% or more of the plan now), expired or off.
- **Other controls:** router tabs, search, CSV and auto-refresh.
- **Disconnect:** `POST /analytics/live/monitor/disconnect` cuts one session (task `apps.routers.disconnect_session`).

## Speed tests (`/speed-test`, and "Test my speed" on the customer account)

- **How it measures:** the browser tests against `speed.cloudflare.com`, Cloudflare's nearest server, the way
  fast.com uses Netflix's.
  1. Ten small requests measure latency and jitter.
  2. Six parallel downloads run for burst + 10 s (12–22 s).
  3. Four parallel uploads run for 9–16 s.
  - Speed is counted every second.
- **Burst peak** is the best second in the opening `burst_seconds + 3`. That's where a MikroTik burst shows; compare
  it with the package's burst.
- **Steady** is the median after `burst_seconds + 1`; compare it with the plan.
- **Router check:** meanwhile `apps.routers.speedtest_watch` finds the router the login is on and reads its
  `<kind-login>` queue every second for 45 s. If the router saw nothing, the device tested wasn't on that connection.
- **Packages and speed profiles:**
  - A speed profile is tested through a package that uses it.
  - The test gets a login `speedtest-xxxxxx` with the package's router profile, and comment `syltech-test:<id>`, which
    the customer sync never touches.
  - The login is added on the routers and removed after 30 minutes. It is never a Subscriber.
- **Results:** stored in `devices.SpeedTest`.
- **Lab check:** the lab CHR's free licence caps traffic near 1 Mbps. The watch still saw the 4M/8M-burst login peak
  at 2.9 Mbps, then settle.

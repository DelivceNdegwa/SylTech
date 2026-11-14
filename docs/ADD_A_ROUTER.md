# Adding a MikroTik to Syltech

How an ISP connects a router, how to confirm it's really registered, and how to test with a
physical router on your desk.

## What happens, in one picture

```
 MikroTik ──(WireGuard, outbound UDP 51820)──▶  Syltech hub (router-gateway)
     ▲                                                │
     └────────(RouterOS API over the tunnel)──────────┘
```

* The router **dials out** to Syltech. Nothing on the router is opened to the internet, and the ISP
  needs no public IP or port forwarding.
* After setup the router doesn't need to be near any particular computer. Syltech watches it over
  the tunnel wherever it is, as long as it has internet.

## Before you start

* RouterOS **7.x** (WireGuard). Check in Winbox: *System → Resources*.
* The router has internet (it must reach the Syltech endpoint on UDP 51820).
* An admin login to the router.

## 1. Create the router in Syltech

Dashboard → **Routers → Add a router** → name, site, what it serves → **Create router and get script**.

## 2. Run the setup script on the router (pick one)

The script is the same in all three methods. It only adds items named or commented "syltech", it
doesn't touch WAN, LAN or other users, and it's safe to run again.

### A. Winbox terminal (Windows or Linux Winbox 4)
1. Connect in Winbox (Neighbors tab → click the MAC address, or type the IP).
2. Click **New Terminal**. If you see a licence or "change your password" prompt, finish it (or press
   `q`, then `Ctrl+C` to skip the password).
3. In Syltech click **Copy script**, then right-click → **Paste** in the terminal and press Enter.

### B. Winbox without the terminal (System → Scripts)
1. Winbox → **System → Scripts → +**.
2. Name: `syltech-setup`. Paste the script into **Source**. Click **Apply**.
3. Click **Run Script**.

### C. WebFig (browser)
1. Open `http://<router-ip>/` and log in.
2. **System → Scripts → Add New**, paste into Source, **Apply**, then **Run Script**.
   (WebFig also has a **Terminal** button at the top right, which works like method A.)

## 3. Confirm it's registered (and that it's real)

In Syltech the router page updates live:

| Stage | What you see | What it proves |
|---|---|---|
| Waiting | dashed line "searching for tunnel" | script not run yet, or UDP 51820 blocked |
| Tunnel up | line turns solid, packets flow, amber | the router dialled in with **its** private key (cryptographic proof it's this router) |
| Online | green, model/serial/RouterOS filled in | Syltech logged in over the tunnel and read the device itself |

Things only the real device can produce: its **model and serial number**, its **exact port count** and
which ports have a cable plugged in, its **uptime**, and its live client counts. Unplug a cable and
watch that port go dark within a minute.

On the router you can also check:
```
/interface wireguard peers print detail     # last-handshake should be a few seconds/minutes
/ping 10.66.0.1 count=3                      # the Syltech hub, through the tunnel
```

## Testing with a physical router on your desk (development)

Your laptop runs the hub, so the router must be able to reach your laptop:

1. Connect the laptop to the router (ethernet into a LAN port, e.g. ether2).
2. Find the laptop's IP on that network: `ip -4 addr` (e.g. `192.168.88.254`).
3. In `.env` set `WG_PUBLIC_ENDPOINT=192.168.88.254:51820`, then `docker compose up -d api` (scripts
   created after this point use the new endpoint).
4. Add the router in the dashboard and run the script (method A, B or C).

Laptop IPs can change; for testing at the client's site use the staging VPS endpoint instead
(`vpn.<domain>:51820`), so the router can be anywhere with internet.

> Only run the script on a router you're allowed to change. It's additive and reversible (see below),
> but it is still a configuration change.

## Removing

Dashboard → router → **Remove** closes the tunnel on Syltech's side. To clean the router too:
```
/interface wireguard remove [find name=syltech-wg]
/ip address remove [find interface=syltech-wg]
/ip firewall filter remove [find comment~"Syltech Telecom"]
/user remove [find name=syltech-api]
/user group remove [find name=syltech]
```

## Troubleshooting

| Symptom | Likely cause | Fix |
|---|---|---|
| Stuck on "searching for tunnel" | outbound UDP 51820 blocked, or wrong endpoint | `/interface wireguard peers print` → check endpoint; try from another network |
| "Needs attention: login rejected" | script changed or an old one was pasted | paste the latest script (Show the setup script again) |
| Online, then offline | router lost internet or power | the tunnel recovers by itself when internet returns |
| `failure: already have` errors | very old RouterOS 7 builds | upgrade RouterOS, then paste again |

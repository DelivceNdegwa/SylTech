# MikroTik dev router — setup guide

You have one MikroTik from the project owner; "port 2" (ether2) is free for you to plug into.

**Dev router: RB951Ui-2HnD (hAP, original)**: 5× 10/100 ethernet (ether1 = WAN by default, ether5 has PoE-out),
2.4 GHz Wi-Fi (b/g/n), one USB-A port (for modems or storage, not for connecting a laptop), 128 MB RAM, MIPSBE CPU, licence level 4
(about 200 active hotspot users). It runs RouterOS v7, so WireGuard is supported.
Default Wi-Fi SSID: `MikroTik-E7006B` (open). Default login: `admin` with no password (this model has no sticker password).
Wireless MAC (for connecting in Winbox by MAC): `C4:AD:34:E7:00:6B`.

> **Status:** the physical RB951 belongs to the owner's live `saininetworks` hotspot. **Do not change it.**
> All development uses the virtual router lab below.

## Virtual router lab (what we develop against)
`make lab-up` starts three RouterOS 7.23.8 CHR routers (`chr1`, `chr2`, `chr3`) as Docker containers using KVM.
- From the backend: `chr1:8728` (API), user `admin`, empty password (fresh lab only).
- In a browser: WebFig at http://localhost:8181, :8182, :8183.
- More routers: copy a `chrN` block in `docker-compose.yml` (each needs about 300 MB RAM).
- Reset one to factory state: `docker compose --profile lab rm -sf chr2 && docker volume rm syltech_chr2data`.

How we test:
1. **Unit tests**: a fake RouterOS client, no network, run on every change (`make test`).
2. **Integration tests**: run against the lab routers (`pytest -m lab`). They cover registration, profile sync,
   PPPoE/hotspot user create, disable and expire, offline handling (stop a container mid-test) and concurrency (many
   jobs across several routers).
3. **Manual end-to-end**: in the dashboard, register ISP A with chr1 and chr2 and ISP B with chr3. Check limits,
   tenant isolation and online status, and watch the changes appear in WebFig.
4. **Real hardware**: read-only smoke test on a physical router only with the owner's permission.

## Prerequisites (physical router; later, with permission)
- Ethernet cable (laptop ↔ router ether2). If your laptop has no RJ45, a USB-C/USB ethernet adapter.
- Router powered on; ether1 ideally connected to an internet source (home router/ISP) — needed later for WireGuard.
- **Winbox 4** — MikroTik now ships a native Linux build: download from https://mikrotik.com/download (Winbox section),
  unzip, `chmod +x WinBox && ./WinBox`. (Winbox 3 needs Wine; avoid it.)
- Router credentials from the project owner. Newer routers have a random password on the sticker; older ones are `admin` / blank.
- Ask the owner whether the current config matters. **Don't reset it** unless they agree.

## Step 1 — Connect
1. Plug the cable into **ether2**.
2. Open Winbox → **Neighbors** tab. The router appears by MAC address even if IPs don't match. Click the MAC, log in.
3. If the router runs the default config, your laptop gets a DHCP address in `192.168.88.0/24` and the router is `192.168.88.1`.
   Check with `ip a` / `ping 192.168.88.1`.
   If ether2 is not in the LAN bridge, add it: *Bridge → Ports → + → interface ether2, bridge=bridge*.

## Step 2 — Record facts (send these to me)
In Winbox *New Terminal*:
```
/system resource print
/system routerboard print
/interface print
/ip address print
/ip service print
/export hide-sensitive file=before-syltech
```
We need: **RouterOS version (must be 7.x for WireGuard)**, model, interfaces, which port is WAN.
Download `before-syltech.rsc` from *Files* — that's your rollback copy.

If on RouterOS 6.x: *System → Packages → Check for updates* → channel `stable` → upgrade (ask the owner first).

## Step 3 — Enable the API for local development
```
/user group add name=syltech policy=read,write,api,test,policy,sensitive,!ftp,!ssh,!winbox,!web,!reboot
/user add name=syltech-dev group=syltech password="<choose-a-strong-one>" address=192.168.88.0/24
/ip service set api disabled=no address=192.168.88.0/24
```
Test from your laptop:
```
nc -vz 192.168.88.1 8728
```
Put the credentials in `backend/.env` (never commit): `DEV_ROUTER_HOST=192.168.88.1`, `DEV_ROUTER_USER`, `DEV_ROUTER_PASSWORD`.
Docker containers reach `192.168.88.1` through the host's NAT by default — no special network config.

## Step 4 — Minimal hotspot + PPPoE for testing (later, M3)
We'll script this from the app, but to verify by hand: *IP → Hotspot → Hotspot Setup* on a spare interface/bridge,
and *PPP → PPPoE Servers*. Plug a phone/second device into another port or Wi-Fi to test logins.

## Step 5 — WireGuard (M2, production path)
Once we have a VPS + domain, the app generates the script (see PLAN.md §6). For local dev we can run the
WireGuard hub in Docker and the router dials your laptop's LAN IP.

## Safety
- Keep Winbox/SSH/API off the WAN: `/ip service print` should show addresses restricted.
- Don't change ether1/WAN config or the firewall without a backup.
- Read-only exploration is always safe; `/system reset-configuration` is not — ask the owner.

# How Syltech connects to a MikroTik (plain-language guide)

This is for anyone new to networking. Read it top to bottom once and you'll be able to explain the
demo to the client.

---

## 1. The pieces, in everyday words

| Thing | What it is | Everyday comparison |
|---|---|---|
| **MikroTik router** | The box at the ISP's site that customers' internet passes through. | The gate of an estate: every car (customer) goes through it. |
| **RouterOS** | The operating system running inside every MikroTik. | Like Windows, but for routers. |
| **WinBox** | A desktop app (Windows / Linux / Mac) for managing a MikroTik. | A remote control for the gate. |
| **WebFig** | The same controls, in a web browser. | The same remote control, opened in Chrome. |
| **Terminal** | A window inside WinBox/WebFig where you type commands for RouterOS. | Typing instructions instead of clicking buttons. |
| **Script** | A list of terminal commands saved together, run in one go. | A recipe: follow all the steps automatically. |
| **RouterOS API** | A way for *software* (Syltech) to talk to the router instead of a person clicking. | Syltech pressing the buttons on the remote for you. |
| **Tunnel (WireGuard)** | A private, encrypted pipe between the router and Syltech, over the normal internet. | A private road that only Syltech and that router can use. |
| **Syltech hub** | The Syltech server the tunnels connect to (`router-gateway` in our code). | The control room every gate's private road leads to. |

---

## 2. The problem we're solving

Syltech must manage routers that are **far away**: on rooftops, in shops, in other towns. Usually:

* the router has **no public address** (you can't "dial" it from the internet), and
* opening it to the internet would be **dangerous** (anyone could try to log in).

So we flip it around: **the router calls Syltech**, not the other way round.

```
  ISP's MikroTik  ── "Hi Syltech, it's me" (encrypted tunnel) ──▶  Syltech hub
        ▲                                                             │
        └──────── Syltech manages it through that same tunnel ◀───────┘
```

Once the tunnel is up, the router can be anywhere with internet and Syltech can still see and manage
it. It doesn't need to be near your laptop or the ISP's computer.

---

## 3. What "registering a router" actually means

Registering = **running our setup script once on the router**. The script teaches the router two things:

1. **How to call Syltech:** create the private tunnel with a secret key only this router has.
2. **How to let Syltech in, through that tunnel only:** a special user (`syltech-api`) that can
   *only* log in from inside the tunnel.

### The script, line by line (simplified)

```
/interface wireguard add name=syltech-wg private-key="…"      ← 1. this router's secret key
/interface wireguard peers add … endpoint-address=<Syltech>    ← 2. "Syltech lives here, call it"
/ip address add address=10.66.0.7/16 interface=syltech-wg      ← 3. the router's address inside the tunnel
/ip firewall filter add … in-interface=syltech-wg … accept     ← 4. let Syltech in via the tunnel only
/user group add name=syltech …                                  ← 5. a limited permission group
/user add name=syltech-api … address=10.66.0.1/32              ← 6. Syltech's login, only from the hub
/ip service set api disabled=no                                 ← 7. switch on the API "socket"
```

What it does **not** touch: the ISP's internet connection, their Wi-Fi, their customers, their own
admin logins. Everything it adds is labelled "syltech", so it can be removed cleanly.

---

## 4. How Syltech knows it's real (not just a database record)

When you click **Add a router**, Syltech creates a record and a script. That part is just data.
What happens next proves there's a real device:

| Stage on screen | What really happened | Why it can't be faked |
|---|---|---|
| **Searching for tunnel** (dashed line) | Syltech is waiting for the router to call. | Nothing yet. |
| **Tunnel up** (solid line, amber) | The router called using **its** secret key. | Only the device that ran the script has that key. |
| **Online** (green) | Syltech logged in over the tunnel and **read the device itself**: model, serial number, RouterOS version, uptime, number of ports, which ports have cables. | Those values come from the hardware. Unplug a cable and that port goes dark on screen. |

---

## 5. The demo: two ways to register

### Demo A: by hand, in WinBox (shows what's happening)

*Goal: the client sees every step and understands it.*

1. Open **WinBox 4.5** → **Neighbors** tab → click the router's MAC address → log in.
2. In Syltech: **Routers → Add a router** → name it (e.g. "Demo – Office") → **Create router and get script**.
3. In WinBox click **New Terminal**. (Or, without the terminal: **System → Scripts → +**.)
4. In Syltech click **Copy script** → paste into WinBox → press Enter (or **Run Script**).
5. Point at the Syltech screen:
   * the dashed line turns **solid**: "the router just called us through its private tunnel",
   * it turns **green** and fills in the model and serial: "Syltech is now reading the real device",
   * the 3D router shows the **real ports**: "this one has your cable in it".
6. Unplug a cable from the router: that port goes dark. Plug it back: it lights up.

**Talking point:** "You did this once. From now on Syltech watches this router 24/7 from anywhere."

### Demo B: automated (shows how easy it is)

*Goal: the same result, with one short line instead of a long script.*

1. In Syltech add another router. The connect screen shows **one short command**, like:
   ```
   /tool fetch url="https://api.syltech.co.ke/r/AbC123xyz.rsc" dst-path=syltech.rsc; /import syltech.rsc
   ```
2. Paste (or even type) that one line in WinBox → Enter.
3. The router **downloads its own setup** from Syltech and runs it. Same result as Demo A.

**Why it's safe:** the link works **once** and expires after ~15 minutes, and it's downloaded over
HTTPS (encrypted).

**Talking point:** "Your technician only needs one line. That's the same on WinBox, the browser (WebFig),
SSH or the MikroTik phone app."

> Status: Demo A works today. Demo B's one-line download is the next thing being built.

---

## 6. Other ways to run the script (no WinBox)

| Tool | Where | Steps |
|---|---|---|
| **WebFig** | Any browser → `http://<router-ip>` | Log in → **Terminal** (top right) → paste. Or **System → Scripts → Add New** → paste → **Run Script** |
| **SSH** | Terminal / PowerShell | `ssh admin@<router-ip>` → paste |
| **MikroTik app** | Android / iOS | Connect → **Terminal** → paste |

---

## 7. Words you'll hear

* **IP address**: a device's number on a network, e.g. `192.168.88.1`.
* **Port (physical)**: the sockets on the front of the router (ether1…ether5) where cables go.
* **Port (network)**: a numbered "door" for a service, e.g. WireGuard uses UDP **51820**, WinBox uses **8291**.
* **UDP / TCP**: two ways of sending data. WireGuard uses UDP.
* **Endpoint**: the address the router calls to reach Syltech (e.g. `vpn.syltech.co.ke:51820`).
* **Handshake**: the tunnel's "hello" message. Fresh handshakes mean the tunnel is alive.
* **PPPoE**: home and office customers with their own username, password and speed.
* **Hotspot**: shared Wi-Fi where customers buy time or data (e.g. via M-Pesa).
* **DHCP**: how the router hands out IP addresses to devices that connect.
* **RouterOS 6 vs 7**: WireGuard exists only in v7. Older v6 routers need a different tunnel type (planned).

---

## 8. Before the client demo, check

- [ ] Syltech is reachable from where the router is. For a demo at the client's site this means the
      **staging server** (VPS + domain), not your laptop.
- [ ] The router runs **RouterOS 7** (WinBox → *System → Resources*).
- [ ] You have the router's admin login and the owner's OK to add the Syltech settings.
- [ ] WinBox 4.5 is installed on the demo laptop.
- [ ] A spare ethernet cable, for the unplug/plug moment.

---

## 9. Questions and answers

### Is the RouterOS API the same as typing commands?
Same commands, different format. The terminal is for **people**: you type `/ip address print` and
get a table of text. The API is for **software**: Syltech sends the same command (`/ip/address/print`)
over a network connection (TCP port 8728) and gets back clean, labelled data it can store and draw.
Anything you can do in the terminal, Syltech can do through the API.

### Tunnel vs API: which way does each one go?
* The **tunnel** is the private road. The router builds it (it "dials" Syltech), but once it exists
  traffic flows **both ways** on it.
* The **API** is the language Syltech speaks on that road: Syltech asks ("how many clients?"), the
  router answers.

Phone-call comparison: the router places the call (tunnel), then Syltech asks questions and the
router answers (API).

### Was WinBox what set up the tunnel?
WinBox is only the keyboard. The **router** builds the tunnel when it runs the script. WinBox,
WebFig, SSH or the phone app are just different ways to hand it the script.

### Does someone need access to the router the first time?
Yes. Someone with the router's admin login has to run the script **once**: usually a technician
on site (WinBox can connect by MAC address, even before the router has an IP), or remotely if the ISP
can already reach it. After that nobody needs to be near it.

### How does `syltech-api` log in? I expected a key
It uses a **username + password**. Syltech generates a long random password per router and stores it
encrypted. Two locks protect it:
1. The router only accepts that login **from 10.66.0.1**, the hub's address inside the tunnel.
2. Only the real hub can send packets from 10.66.0.1 through the tunnel, because WireGuard
   checks every packet against the hub's key.

So the "key" you expected is there, one layer down: the WireGuard key guards the road, and the
password guards the door at the end of it. The API itself is unencrypted, but it only travels inside
the encrypted tunnel.

**Consequence:** the setup script contains secrets (the router's private key and this password).
Treat it like a password: don't post it in WhatsApp groups. If it leaks, use **Replace credentials**.

### "Ports": why did I have to use the second one? Are tunnels attached to ports?
"Port" means two different things:

| | Physical port | Network port |
|---|---|---|
| What | A socket for a cable: ether1…ether5 | A numbered "door" for a program: 8291 WinBox, 8728 API, 51820 WireGuard |
| Example | "plug into ether2" | "WireGuard listens on UDP 51820" |

On a MikroTik with its default setup, **ether1 is the internet side (WAN)** and **ether2–5 are the
office side (LAN)**: they hand your laptop an address (192.168.88.x) and let you manage the router.
That's why you were told to use port 2.

A tunnel is **not** tied to a physical port. `syltech-wg` is a *virtual* interface; its encrypted
packets leave through whichever physical port leads to the internet. A **network** port can only be
used by one program at a time on a device, which is why each service gets its own number (the router
side of our tunnel uses 13231, the hub uses 51820).

### What if Syltech's IP address changes? Can the endpoint be a domain?
Yes, `endpoint-address` can be a domain like `vpn.syltech.co.ke`. In production Syltech runs on a
server (VPS) with a **fixed** IP, so it won't change. The domain gives us room to move servers later.
On your laptop the IP can change, so you'd just create a fresh script.

The **router's** IP changing doesn't matter at all. It calls us, and WireGuard follows it to its new
address automatically. Most ISP routers have changing IPs, and that's fine.

### Can a router have several addresses? Is `/16` a port?
A router has many interfaces and each can have its own IP address. For example:

| Interface | Address | Meaning |
|---|---|---|
| ether1 (internet) | 41.90.x.x | given by its upstream provider |
| bridge (office) | 192.168.88.1 | what your laptop talks to |
| syltech-wg (tunnel) | 10.66.0.7 | its address on the Syltech private road |

`/16` is **not** a port. It says how big the network is: the first 16 bits (`10.66`) are the
"area code" shared by everything on the tunnel network, and the rest (`.0.7`) is this router's own
number. That leaves room for about 65,000 routers. A `/24` like `192.168.88.0/24` has about 250.

**Who picks 10.66.0.7?** Syltech does. When you click *Add a router*, the database hands out the
next free number (a counter that never repeats), saves it on the router, writes it into the script,
and tells the hub "the router with key X lives at 10.66.0.7".

### How does the hub know which router is calling?
Your guess is close. Every router gets its own **key pair** when it's added:

* **private key**: secret, goes into the script, ends up only on that router;
* **public key**: safe to share, kept by the hub in its list: "key X = Demo – Office, 10.66.0.7".

The hub has its own key pair too, and the script gives the router the hub's public key.

When the router "says hi", it does a short cryptographic exchange (the *handshake*) that can only be
completed by someone holding that router's private key. The hub matches it to key X and knows exactly
which router it is. Technically it's a key exchange rather than a signature, but the effect is
the same: the hub can prove who's calling.

Messages from unknown keys get **no reply at all**, so to an outsider scanning the internet the hub
looks like it isn't even there. The two sides refresh their session keys every ~2 minutes.

### WinBox shows no "New Terminal" or "System → Scripts"
Those menus appear **after you log in**. The screen with *Connect to / Login / Password* is the login
window. Enter the password and click **Connect**, and the main window opens with a menu on the left
(including **New Terminal** and **System**).

(For the owner's RB951: logging in and looking is fine, but don't paste the script without their OK.)

### Are tunnels unique? What if I set up the same router twice?
* **Same script twice:** nothing breaks. The script is written to update rather than duplicate.
* **Two different Syltech entries run on one router:** the router can only hold one Syltech tunnel
  (`syltech-wg`), so the second script replaces the first. The first entry stays "searching" forever
  and can be removed. (Planned: warn when two entries report the same serial number.)
* Every entry has its own keys and address, so two routers can never share a tunnel.

### Demo B: is it safe, and does it still need WinBox?
**It still needs one tool**: WinBox, WebFig, SSH or the phone app. Someone has to tell the router
to do the first thing; a brand-new router doesn't know Syltech exists, and nothing can get in without
the admin login (that's what keeps routers safe). Demo B reduces the long script to **one line**,
which a technician can even read out over the phone.

(Fully hands-free setup does exist for **new** routers: the ISP flashes them with MikroTik's
*Netinstall* plus a default script before they go out. That's a later option.)

**Safety of the one-line link:**

| Risk | Protection |
|---|---|
| Someone guesses the link | Long random token, practically impossible to guess |
| Link is reused or leaked later | Works **once**, expires in ~15 min. If in doubt, Replace credentials |
| Someone fakes the Syltech server | Downloaded over HTTPS with certificate checking |
| Injection (sneaking commands into the script) | Syltech writes every line itself. Anything a user typed (like the router name) is stripped down to plain letters and numbers before it goes in. This is tested |

### Where is the connect screen?
*Routers → Add a router → Create router and get script* takes you straight to it: the router's page,
which shows the 5-step walkthrough and the 3D tunnel animation until the router comes online. You can
come back to it any time: *Routers* → click the router → *Show the setup script*.

### Does the tunnel exist on its own? What if the router dies?
A tunnel has two halves: the settings on the router and the matching entry on the hub. It's only
**up** while both exist and are talking.

* **Router off, broken or no internet:** handshakes stop, and within ~3 minutes Syltech marks it
  **Offline** (red). When it comes back, the tunnel reconnects by itself.
* **Router removed in Syltech:** the hub forgets its key. The router keeps knocking, but nobody answers.
* **Router replaced with new hardware:** create a new entry (or Replace credentials) and run the
  script on the new box.

**On/off from Syltech:** *reboot* (planned) is safe because the router comes back by itself.
*Power-off* isn't offered: once off, nobody can turn it back on remotely. We'll also offer
**disabling individual ports** (never the internet port) and **pausing monitoring** of a router.

### What about older routers (RouterOS 6)?
WireGuard only exists in RouterOS 7. Options:
1. **Upgrade to v7** (best). Most MikroTik hardware that runs v6 can run v7, including the RB951.
2. **Fallback tunnel for v6** (planned): SSTP or L2TP/IPsec, which v6 supports. Syltech will detect
   the version and give a matching script. Same idea, different type of road.

### How would this handle many tunnels, even 1 million?
Key facts first:
* **Customer internet never goes through Syltech.** Only small management messages do: a "still here"
  every 25 s and a stats reading every minute or so. That's a few kilobytes per router per minute.
* **Python never touches tunnel packets.** WireGuard runs inside the Linux kernel, which encrypts and
  delivers packets very fast. Python only decides *what to ask* the routers.

How it grows:

| Scale | Approach |
|---|---|
| Up to ~10k routers | One hub server (today's design, with more polling workers) |
| 10k – 1M | **Many hubs.** Each handles ~20–50k routers with its own address range, and new routers are assigned to the least-busy hub (`vpn1`, `vpn2`, … `.syltech.co.ke`). The addressing grows from `10.66.0.0/16` to the whole `10.0.0.0/8` (16 million addresses) |

Keeping Python efficient:
* **Async polling:** one worker can wait on thousands of routers at once instead of one at a time
  (most of the time is spent waiting for the network, not computing).
* **Spread the work:** polls are scheduled evenly through the minute, not all at :00. Routers someone
  is viewing get polled every few seconds, others every 1–5 minutes.
* **Write less:** keep the latest state in memory, write history in batches to a time-series store
  (TimescaleDB), and only save what changed.
* **Push, don't poll, to browsers:** live updates go to dashboards over one stream per viewer.
* **Optionally, routers push:** a small scheduled script on each router sends its stats to Syltech
  over HTTPS. Plain web requests are the easiest thing in the world to scale.
* If one piece ever becomes the bottleneck (most likely the poller), that piece alone can be rewritten
  in Go. The rest stays in Python.

1M routers polled once a minute is ~17,000 polls a second: a cluster's worth of work, but routine for
this design. Realistically the first 10,000 routers fit on one modest server.

---

## 10. The hub, and one stats check step by step

**The hub** is Syltech's own end of every tunnel: a program running on the Syltech server
(`router-gateway` in our code; on your laptop today, on the VPS in production). Every router's
private road ends there. On the tunnel network the hub's address is always **10.66.0.1**. Routers get
10.66.0.2, .3, .4 …

```
 Demo-Office router (10.66.0.7) ══ tunnel ══╗
 Kahawa router      (10.66.0.8) ══ tunnel ══╬══▶  HUB (10.66.0.1)  ── part of the Syltech server
 Ruiru router       (10.66.0.9) ══ tunnel ══╝
```

Estate comparison:
* **Tunnel** = a private road with a boom barrier that only opens for the right key card
  (WireGuard keys). Only two cards fit each road: the router's and the hub's.
* **API** = the router's front door at the end of the road.
* **syltech-api + password** = the door key.
* **"Only from 10.66.0.1"** = the guard at the door who only lets in visitors who came from the
  control room.

What happens every time Syltech checks a router:

1. Syltech (in the hub) wants the stats of Demo-Office, so it knocks on `10.66.0.7`, port 8728 (the API).
2. Because the address starts with 10.66, the server sends the knock **into the tunnel**. It's locked
   with the hub's key and sent over the normal internet to the router.
3. The router unlocks it. That only works if it really came from the hub's key, so the router now
   *knows* it came from 10.66.0.1.
4. Router firewall: "came through syltech-wg, from 10.66.0.1, to port 8728?" Allowed.
5. Login: `syltech-api` + password. The router checks the password **and** that the visitor is
   10.66.0.1. Both match, so Syltech is in.
6. Syltech asks "how many clients, which ports have cables, any errors?" The answers return the same
   way, locked inside the tunnel.

**Why a password and not a key for the API?** The RouterOS API only supports username + password
logins. The keys live one layer down, in the tunnel. Stealing the password alone gets you nothing
(you'd also need to *be* the hub), and getting onto the road alone gets you nothing (you'd also need
the password).

---

## 11. How ISPs reach their routers today, and your own home Wi-Fi

**How an ISP manages routers remotely without Syltech**, from most to least common:

| Way | How it works |
|---|---|
| Their own network | The ISP's cables and radios connect its routers to its office, so staff WinBox to each router's private address. |
| A VPN | The ISP already runs its own tunnels (like ours) to each router. |
| RoMON | A MikroTik feature (the *RoMON* tab you saw in WinBox): jump from router to router across the ISP's network. |
| Public IP + WinBox port | The router has a public address and port 8291 is open, ideally only to the office's IP. Risky if left open to everyone. |
| MikroTik *Back To Home* / IP Cloud | MikroTik's own service that gives the router a name or VPN that reaches it from anywhere. |

**Your home Wi-Fi "just worked"** because the ISP prepared the router before or while installing it.
Either a technician set it up beforehand, or the router configured itself the first time it went
online (many ISPs push settings automatically using a system called TR-069, or by registering the
box's serial number).

**Are you PPPoE?** Maybe. It describes how *your router* logs in to the ISP, not you personally.
Your router's admin page (usually `http://192.168.1.1` or the address on its sticker) has a
*WAN / Internet* section that shows the type:
* **PPPoE**: your router logs in with a username and password from the ISP, invisibly, every time
  it connects. Common for fibre.
* **DHCP / IPoE**: the ISP just hands your router an address. No login.
* **Hotspot**: you'd see a web login or M-Pesa payment page before getting internet.

**WinBox logins:**
* **A customer's or owner's router:** only the owner can give you the login. Newer MikroTiks ship with
  user `admin` and a password printed on the sticker. Older ones (like the RB951) had no password,
  but the owner has almost certainly set one. Don't guess passwords on routers you don't own.
* **Our virtual lab routers:** in WinBox, type `127.0.0.1:8291` (chr1), `:8292` (chr2) or `:8293`
  (chr3), user `admin`, password empty. RouterOS may ask you to set a new password the first time;
  that's fine for the lab. Start them with `make lab-up`.

# Hotspot portal: connecting a MikroTik hotspot to Syltech

When a customer joins the ISP's Wi-Fi, the MikroTik hotspot shows its sign-in page. These steps make
that page send the customer to Syltech's portal (`https://<syltech-domain>/portal/<isp-slug>`), where
they pick a package and pay by M-Pesa (or type a voucher). Once paid, Syltech creates a hotspot user
named after the customer's **login code** (e.g. `K7Q2MX`, the password is the same code), and the portal
signs the device in with it.

The portal has four tabs: **Plans** (buy), **Voucher**, **Reconnect** (type the M-Pesa receipt of a payment
already made: finds the package and signs this device in) and **Login** (type the login code: use the package
on another phone, or after the phone changed its address). A device that bought before is recognised by its
MAC and signed straight back in while its package runs. The ISP's phone number shows as "Need help?".
The login code is in the payment SMS (`{{login}}`), works as the paybill account number, and staff see it
(and can replace it) on the customer's page. Customers made before login codes got one when the update ran;
their router users are renamed on the next sync, and live sessions carry on until they end.

**Customers staff add** (Subscribers → Add a subscriber → Hotspot device) get the **Name** staff type as their
username, and the same value as their password (e.g. `jane.w`; a name already used at that ISP gets the next number:
`jane.w1`, `jane.w2`). No MAC address is needed: the first time they sign in
under **Login** on the Wi-Fi page, the portal sends the device's MAC with the username and Syltech links that device to
them (only if no other customer of that ISP has it; later sign-ins on other phones don't move it). From then on the
device is welcomed back by its MAC like any other. Until it's linked, their customer account (`/account`) shows the
steps to join the Wi-Fi and sign in.

> Status: the portal, payments and router provisioning are built and tested. These router-side steps
> are written from RouterOS documentation but **not yet tried on a live hotspot** (the lab routers have
> no hotspot server). Test on one router before rolling out.

Replace `app.syltech.co.ke` with the real domain and `wema-net` with the ISP's workspace ID
(Settings → General, "Workspace ID").

## 1. Let unpaid devices reach the portal (walled garden)

In WinBox: IP → Hotspot → Walled Garden → +, Dst. Host `app.syltech.co.ke`. Or in a terminal:

```
/ip hotspot walled-garden add dst-host=app.syltech.co.ke comment="Syltech portal"
```

## 2. Let devices sign in with their login code

```
/ip hotspot profile set [find] login-by=mac,http-chap,http-pap,cookie,mac-cookie mac-auth-mode=mac-as-username
```

Syltech creates each customer as a hotspot user named by their login code, with the same code as the password
(no MAC lock: the package's "devices" sets how many phones at once; empty = any number). `http-pap` lets the portal
hand the code back to the router. Syltech's automatic hotspot setup already sets this, and every package sync adds
`mac-cookie` to hotspots that lack it.

**Back in without signing in again.** Each package's profile has `add-mac-cookie=yes mac-cookie-timeout=4w2d`: once
a phone has signed in, the router remembers its MAC for 30 days and lets it straight back in after Wi-Fi was off or
out of range, with no login page. It stops working as soon as the package ends (the user is disabled), and a phone
that hides its MAC (private Wi-Fi address that changes) has to sign in again.

## 3. Send the sign-in page to the portal

Replace the hotspot's `login.html` (WinBox → Files → `hotspot/login.html`, drag in the new file) with:

```html
<html><head><meta http-equiv="refresh"
  content="0; url=https://app.syltech.co.ke/portal/wema-net?mac=$(mac)&ip=$(ip)&login=$(link-login-only)&dst=$(link-orig-esc)">
</head><body></body></html>
```

The router fills in `$(mac)`, `$(ip)`, `$(link-login-only)` and `$(link-orig-esc)`. After payment the
portal sends the device back to `link-login-only` with its login code as username and password, which signs it in, and
then on to the page it originally asked for.

## 3b. Let customers start from the website

Give the hotspot the name every Syltech hotspot uses, so a phone already on this Wi-Fi can open the
sign-in from the Syltech website ("Sign in on this phone" on the provider's page) instead of waiting
for the sign-in pop-up:

```
/ip hotspot profile set [find] dns-name=login.wifi
```

The router answers `login.wifi` only inside its own Wi-Fi, so the same link works for every ISP.

## 4. Check

1. Join the Wi-Fi with a phone: the Syltech portal should open with the ISP's hotspot packages.
2. Pay with a test number (or use a voucher). The router gets the user within seconds
   (Syltech → Routers shows "Up to date"), and the phone goes online.
3. When the package expires, Syltech disables the user and cuts the session automatically.

## Next

Generate these steps per ISP (with their slug and the domain filled in) on the router page, and add
them to the setup script once tested on a live hotspot.

## Try the customer journey locally (no router, no M-Pesa)

`make demo` (development only: it refuses without `DJANGO_DEBUG=1`) creates five dummy providers with
14 demo routers on the map around Nairobi, hotspot and home packages, simulated M-Pesa and 10 voucher
codes each. The providers' dashboard sign-ins and voucher codes go to `.demo-accounts.json`
(git-ignored). Run it again to start them over, or `make demo-remove` to delete them.

1. **Find:** on the landing page, search an area such as Githurai, Roysambu, Umoja or Juja.
2. **Join:** open `/dev/hotspot`, the hotspot simulator. It gives this browser a made-up device address
   (MAC). Pick a provider to land on its sign-in page, as a phone would after joining the Wi-Fi.
3. **Pay:** choose a package and enter any Safaricom-style number. The prompt goes to `/dev/phone`, the
   test phone, instead of a real handset. Answer it with pay, cancel, wrong PIN or not enough money.
   Or use a voucher code from the file instead.
4. **Online:** the sign-in page hands the device back to the "router", which shows whether it lets this
   device online and until when. "New device" on `/dev/hotspot` starts over as a different phone.

Demo routers (`connection = demo`) have no device behind them. Syltech never connects to them, and
syncs count as done. The `/api/v1/dev/*` endpoints exist only with DEBUG on, and `/dev` pages return
404 in a production build.

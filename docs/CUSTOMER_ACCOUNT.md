# Customer account (`/account`)

The customer's own dashboard: one sign-in, every provider they use, every service in one place. Linked as
**Sign in → Internet customer** on the Syltech website, **My account** on a provider's Wi-Fi page and "you're
online" screen (`/account?from=<slug>`, which fills in the Wi-Fi code that phone used), and from the find page.
The old per-provider address `/account/<slug>` redirects here. It is public (its own sign-in), so it also works
inside the hotspot's walled garden.

## One dashboard

- Each provider the customer has is listed with **Network up / Outage near you** (their own router(s) there, else
  the provider's routers as a whole), and each service with its package and time left, or **No active package**
  and **Buy**. Picking a service opens it underneath with the tabs (Home, Buy, Vouchers, History, Support).
- **Add another provider**: sign in with the details from another provider; it joins the same dashboard.
- **Sign out** signs out of everything on this phone. Providers stay listed as "used on this phone before".
- A provider whose session ended (new password, new Wi-Fi code) shows **Signed out** with **Sign in** / **Remove**.

Underneath, the API keeps one session per provider (each provider's data stays its own); the page holds them
together in the phone's storage (`frontend/src/lib/customer.ts`) and asks `POST /accounts` for all of them at once.

## Look

A **Light / Dark** switch sits at the top of the account and the Wi-Fi page; the choice is kept on the phone.

## Signing in

Nobody picks a provider: Syltech looks the login up at every provider. The website leads with this sign-in (header
*My internet*, home page *Sign in to my internet*); finding a provider on the map is the second choice, for people
who aren't customers yet.

| Way | Who | How |
| --- | --- | --- |
| Username + password | Home (PPPoE) | Only the provider(s) where that username has that password. The password box appears when the username is a home one. |
| Wi-Fi username or code | Hotspot | The name staff gave them, or the code from buying on the Wi-Fi page, alone: it is the username and the password. Filled in when they come from a provider's Wi-Fi page. |
| SMS code | Anyone with a phone on their account | **Off by default**: offered only when Syltech turns on Platform → Settings → Security → *Customers can sign in with an SMS code* (every SMS route answers `sms_off` otherwise; the page asks `GET /sign-in-ways`). Sent through one of the phone's providers that has SMS on; signs in to every provider with that phone. 6 digits, 10 minutes, 5 tries. Same reply for every number. |

A home username always needs its password, even when the same text is a Wi-Fi code at another provider, so a
username alone never opens a stranger's Wi-Fi account (a Wi-Fi customer then types their code again as the
password). One sign-in covers the whole customer at each provider (services grouped under one account there). Each
session is a signed token kept on the phone for 30 days; a new PPPoE password or a new Wi-Fi code ends sessions made
with the old one. Sign-ins are rate limited per network address and per username or phone.

## What it shows

- **Your connection** (home) / **Wi-Fi status**: one verdict from what Syltech already watches:
  Healthy (connected, network up), Unstable (keeps reconnecting, or weak signal), Offline (package on, not
  connected), Outage (the provider's equipment near them is down, with since when), Switched off. When it isn't
  healthy: **Call** the provider or **Report it**, which opens Support with the problem picked.
- **Home:** the package, time left (live), a bar of the period remaining, speed / length / data or devices, credit,
  the paybill account to renew from the M-Pesa menu, and **right now**: online or not, each connected device,
  connected for, speed now against the plan, and data used this session (from the router's queue counters; they
  restart when the device reconnects). Refreshes every 20 seconds while open. Hotspot customers also see their
  login. A Wi-Fi customer staff added whose phone isn't linked yet first sees the steps to join the provider's Wi-Fi
  and sign in with their username (that sign-in links the phone).
- **Buy:** packages of the same kind, as cards. Pay by M-Pesa prompt or from the M-Pesa menu (till/paybill), the way
  the ISP allows. The page follows the payment and switches back to Home when the package is on.
- **Vouchers:** type a code, or use one from **Ready to use**: single vouchers staff issued *for* the customer's phone
  number (Vouchers → Issue one voucher → For: a phone). **Used** lists codes already used on their services.
- **History:** past packages with dates, price, how they got it (M-Pesa, voucher, added by the provider) and the
  M-Pesa receipt.
- **Support:** call the ISP, or report a problem (no internet, slow, payment, device, other). It becomes a ticket in
  Tickets → Customers, with the service and its router attached, and rings the bell ("A customer reported a
  problem"). The customer follows its status: received, being worked on, fixed. Staff notes stay internal.

## API

`/api/v1/customer`: `POST /sign-in`, `POST /sms-code`, `POST /sms-code/verify`, `POST /accounts` (any provider), `GET /{slug}`, `POST /{slug}/sign-in`, `POST /{slug}/sms-code`, `POST /{slug}/sms-code/verify`,
then with `Authorization: Bearer <token>`: `GET /me/account`, `GET /me/services/{id}`, `POST /me/services/{id}/buy`,
`GET /me/payments/{id}`, `GET /me/vouchers`, `POST /me/services/{id}/voucher`, `GET|POST /me/tickets`.
Code: `backend/apps/subscribers/customer_api.py`; page `frontend/src/app/account/page.tsx`, one service's tabs
`frontend/src/components/customer/service-panel.tsx`, sessions on the phone `frontend/src/lib/customer.ts`.
The `/{slug}/...` sign-in routes still work (one provider) but the page no longer uses them.

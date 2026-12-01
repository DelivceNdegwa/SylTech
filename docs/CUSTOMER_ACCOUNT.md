# Customer account (`/account/<isp-slug>`)

A customer's own page at their provider: what they have, what's happening right now, and what they can do about it.
Linked as **My account** from the hotspot page header, the "you're online" screen, and the provider search on the
Syltech website. It is public (its own sign-in), so it also works inside the hotspot's walled garden.

## All my providers (`/account`)

**Sign in → Internet customer** on the website. The customer signs in without saying who their provider is:

- **Username or Wi-Fi code** (`POST /sign-in`): Syltech looks the login up at every provider. A home (PPPoE)
  username always needs its password, even if the same text is a Wi-Fi code at another provider, so a username
  alone never opens a stranger's account (a Wi-Fi customer then types their code again as the password).
- **SMS code** (`POST /sms-code`, `/sms-code/verify`): sent through one of the phone's providers that has SMS on;
  signs in to every provider with that phone. The reply is the same for every number.

The answer is one session per provider; the phone keeps them all and the list of providers (also after signing
out, with "Sign in" and "Remove"). For each one the page shows (`POST /accounts`, refreshed every minute):

- **Network up / Outage near you**: the customer's own router(s) at that provider (offline or refusing Syltech =
  outage), else the provider's routers as a whole.
- **Each service**: package and time left, or **No active package** with **Buy a package** (opens that provider's
  Buy tab for that service), or switched off. Plus the provider's support number.

The first sign-in goes straight to that provider's account; "All my providers" leads back.

## Signing in

| Way | Who | How |
| --- | --- | --- |
| Username + password | Home (PPPoE) | The PPPoE login. The page asks for the password only when the username is a PPPoE one. |
| Wi-Fi login code | Hotspot | The code alone: it is the username and the password. Filled in on phones that used the hotspot page. |
| SMS code | Anyone with a phone on their account | Offered only when the ISP has SMS on and ready. 6 digits, 10 minutes, 5 tries. The reply is the same whether the number is a customer's or not. |

One sign-in shows all of that customer's services: the services grouped under one customer account, or everything on
the phone for SMS sign-in. The session is a signed token kept on the phone for 30 days. A new PPPoE password or a new
hotspot login code ends sessions made with the old one. Sign-ins are rate limited per network address and per
username or phone.

## What it shows

- **Your connection** (home) / **Wi-Fi status**: one verdict from what Syltech already watches:
  Healthy (connected, network up), Unstable (keeps reconnecting, or weak signal), Offline (package on, not
  connected), Outage (the provider's equipment near them is down, with since when), Switched off. When it isn't
  healthy: **Call** the provider or **Report it**, which opens Support with the problem picked.
- **Home:** the package, time left (live), a bar of the period remaining, speed / length / data or devices, credit,
  the paybill account to renew from the M-Pesa menu, and **right now**: online or not, each connected device,
  connected for, speed now against the plan, and data used this session (from the router's queue counters; they
  restart when the device reconnects). Refreshes every 20 seconds while open. Hotspot customers also see their
  login code.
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
Code: `backend/apps/subscribers/customer_api.py`, pages: `frontend/src/app/account/page.tsx` (all providers) and
`frontend/src/app/account/[slug]/page.tsx` (one provider); shared `frontend/src/lib/customer.ts`.

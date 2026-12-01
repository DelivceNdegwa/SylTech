# Customer account (`/account/<isp-slug>`)

A customer's own page at their provider: what they have, what's happening right now, and what they can do about it.
Linked as **My account** from the hotspot page header, the "you're online" screen, and the provider search on the
Syltech website. **Sign in → Internet customer** on the website opens `/account`: type the provider's name, then
sign in. A phone that signed in before is offered "Continue with <provider>". It is public (its own sign-in), so it also works inside the hotspot's walled garden.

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

`/api/v1/customer`: `GET /{slug}`, `POST /{slug}/sign-in`, `POST /{slug}/sms-code`, `POST /{slug}/sms-code/verify`,
then with `Authorization: Bearer <token>`: `GET /me/account`, `GET /me/services/{id}`, `POST /me/services/{id}/buy`,
`GET /me/payments/{id}`, `GET /me/vouchers`, `POST /me/services/{id}/voucher`, `GET|POST /me/tickets`.
Code: `backend/apps/subscribers/customer_api.py`, page: `frontend/src/app/account/[slug]/page.tsx`.

# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## Users

- **ISP owners and their staff** in Kenya: small and mid-sized internet providers running MikroTik routers (hotspot Wi-Fi and PPPoE homes), often not deeply technical. They want routers, packages, customers and M-Pesa payments in one place instead of WinBox, spreadsheets and phone calls.
- **Their internet customers**: hotspot buyers on phones and PPPoE households. They want to find a provider near them, pay (M-Pesa or voucher) and get online, usually on a phone, sometimes on a slow connection.
- **Syltech's own team** (platform admins) who run the service, billing and content.

## Product Purpose

Syltech is a multi-tenant ISP management platform. An ISP connects its MikroTik routers, sells hotspot and PPPoE packages it defines itself, and customers switch on when they pay and off when their time runs out, without anyone touching the router by hand. Success: an ISP goes from signup to taking real payments in an afternoon, and its customers get online without calling anyone.

## Positioning

- Routers dial out to Syltech through secure tunnels (WireGuard; OpenVPN fallback for RouterOS 6 planned): no public IP, no port forwarding.
- Packages, customers, expiry and disconnections are pushed to the routers automatically.
- Customer money goes straight to the ISP's own M-Pesa paybill/till (or Kopo Kopo); Syltech never holds it.
- ISPs pay Syltech monthly by active customers (separate PPPoE and hotspot tariffs), with no limits on routers or customers.
- Customers can find ISPs near them (router site pins with a reach per site) and buy or use a voucher on the ISP's hotspot page.

## Operating Context

ISPs use WinBox alongside Syltech; setup is "paste one script into the router". Customers meet Syltech through the ISP's hotspot sign-in page and the public site. Payments: Safaricom Daraja STK push or Kopo Kopo. Market: Kenya (KES, Swahili-speaking customers, M-Pesa first).

## Capabilities and Constraints

- Built today: ISP signup, routers (live status, 3D views), speeds and packages synced to routers, subscribers (PPPoE and hotspot), expiry automation, M-Pesa / Kopo Kopo with sealed per-ISP keys, vouchers, hotspot portal, payments tracking, ISP-to-Syltech invoices, platform tariffs, public guides and FAQs.
- Stack: one Go program (`syld`: API, jobs, payments, router tunnels, the dashboard built in) and Postgres; must stay fast on small servers and cheap phones.
- Open: RouterOS 6 support, customer-experience monitoring, staging deployment.

## Brand Commitments

- Name: Syltech Telecom. Wordmark: three rising signal bars + name (frontend/src/components/ui.tsx `Logo`).
- The ISP dashboard uses a dark "Telemetry Black" instrument look; the public site may differ.
- User preference: nothing that looks template- or AI-generated (no eyebrow pill badges, generic stat rows, glow blobs).

## Evidence on Hand

- Real, demonstrable: live router fleet, the real tariff (public /tariff), the hotspot portal, setup guides written from real router setups.
- **None yet**: named customer ISPs, logos, testimonials, usage numbers. Do not fabricate any. (Assumed from the user's "yes"; confirm before naming a pilot ISP.)

## Product Principles

1. Nobody should have to touch the router by hand after setup.
2. Money goes to the ISP; Syltech shows and tracks it, never holds it.
3. Every screen must work on a cheap phone on a weak connection.
4. Show real things (the real map, the real tariff, the real router) instead of claims.
5. Plain language for non-technical ISP staff and their customers.

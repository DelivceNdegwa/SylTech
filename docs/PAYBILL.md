# Paybill payments (M-Pesa C2B)

Customers can pay from the M-Pesa menu at any time, without a prompt:
**Lipa na M-Pesa → Paybill → the ISP's number → account = their PPPoE username (or the phone on their account) → amount.**
A till works too (Buy Goods, no account number).

## What happens to the money

1. Safaricom posts the payment to `/api/v1/pay/c2b/<token>/confirm` (the token is per ISP and secret; Safaricom
   refuses addresses containing "mpesa", so it isn't under `/payments/mpesa`). The M-Pesa receipt is unique, so a
   payment Safaricom sends twice counts once.
2. The account number is matched to a customer: PPPoE username (case and spaces ignored), then the phone on
   their account. Safaricom now hides the payer's number on C2B, so the account number is what we match on.
3. The amount goes to the customer's **credit**. While the credit covers their package, the package renews from
   the end of the current period (no lost days); paying ahead renews several times (up to 12). The rest stays
   as credit. They get the "payment received" SMS if the ISP uses SMS.
4. No match (a typo): the payment waits under **Payments → Needs a customer**. Assign it once and it's applied
   the same way.

## Switching it on

Settings → Payments (M-Pesa set up) → **Accept paybill payments**. This registers the confirmation address with
Safaricom (Daraja C2B v2, ResponseType "Completed": if Syltech can't be reached for validation, Safaricom still
completes the payment). It needs Syltech to have a public https address (`PUBLIC_BASE_URL`), so it works once
deployed; in development the demo ISPs use the test phone's **Pay bill** form (`/dev/phone`) instead.
Changed keys or number? Press **Register again**.

## Not covered yet

- Kopo Kopo till payments made outside a prompt (their buy-goods webhooks).
- Asking Safaricom to confirm each C2B receipt (Transaction Status API, needs initiator credentials). The secret
  address plus unique receipts are the protection for now; restricting the confirmation address to Safaricom's
  published IP addresses at the proxy is recommended in production.

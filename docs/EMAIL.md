# Email

Every email is recorded (`apps.mail.Email`, kept 90 days), sent in the background on the `notify` queue with
retries, and never sent twice for the same event (a dedupe key per recipient).

## Setting up sending (production)

Any transactional provider with SMTP (Brevo, Mailgun, Amazon SES, ...). Set in `.env`:

```
EMAIL_HOST=smtp-relay.example.com
EMAIL_PORT=587
EMAIL_HOST_USER=...
EMAIL_HOST_PASSWORD=...
EMAIL_USE_TLS=true
DEFAULT_FROM_EMAIL=Syltech <no-reply@your-domain>
SITE_URL=https://app.your-domain        # links in emails
```

Set up SPF and DKIM for the sending domain with the provider, or emails land in spam.
Without `EMAIL_HOST` (development) emails are printed to the worker log and shown in the inbox on `/dev/phone`.

## What is sent

| Email | To | When |
|---|---|---|
| Invitation | New staff (ISP team or Syltech) | Invited, or a new link made |
| Reset your password | The person | "Forgot password?" on either sign-in page (1-hour, single-use link) |
| Router down (urgent) | Owner, admins, technicians | An outage reaches "high" or "critical" |
| Router back online | Same | Off by default |
| Broadcast finished | Owner, admins, support | A broadcast is done |
| Syltech invoice ready / payment received | Owner, admins, finance | Month closes / a payment is recorded |
| Payment received, package ends soon, package ended | Customers with an email address | Same moments as the SMS, in the ISP's wording |

ISPs choose which team alerts come by email, and whether customers get emails, in Settings → Notifications.

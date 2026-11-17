from django.db import migrations
from django.utils import timezone

SLUG = "m-pesa-stk-push-and-paybill-setup"

BODY = """Syltech can take M-Pesa payments for you in two ways, and most ISPs use both:

- **STK push (payment prompts).** The customer picks a package on your hotspot page or portal, a prompt pops up on their phone, they enter their M-Pesa PIN, and the package switches on.
- **Paybill or till (C2B).** The customer pays from the M-Pesa menu (Lipa na M-Pesa) using your paybill or till number. Syltech matches the payment to them and renews their package.

You need a Safaricom paybill or till that your business owns, and the phone of its **M-Pesa business administrator** nearby: Safaricom sends codes and keys to that person.

## 1. Get your Daraja keys

1. Create an account at [developer.safaricom.co.ke](https://developer.safaricom.co.ke) (Daraja) and sign in.
2. Use **Go Live** and choose your paybill or till. Safaricom checks it with a one-time code sent to your M-Pesa business administrator.
3. Ask for **Lipa Na M-Pesa Online** (that's STK push) and **C2B** (paybill payments from the M-Pesa menu).
4. When it's approved you get a **Consumer Key** and **Consumer Secret** for the live app, and Safaricom emails the **Lipa Na M-Pesa Online passkey** to the business administrator.

Keep these private. Anyone with them can request payments in your name.

## 2. Connect them in Syltech

1. Sign in to Syltech and open **Settings → Payments**.
2. Choose **M-Pesa (Daraja)**, then enter:
   - **Paybill**: your paybill number. **Till (Buy Goods)**: your store number and your till number.
   - The Consumer Key, Consumer Secret and passkey from step 1.
   - Environment: **Production** (Sandbox is only for testing with Safaricom's test numbers).
3. Press **Save**, then **Test connection**. Syltech checks the keys with Safaricom without charging anyone.

Your keys are stored encrypted with a key that belongs only to your business, and nobody at Syltech can read them back.

## 3. STK push: nothing to register

Every payment prompt carries its own private callback address, created by Syltech for that one payment. You don't need to give Safaricom a callback URL for STK push. If a form asks for one anyway, use the **Confirmation URL** from step 4.

## 4. Paybill payments (C2B): your own addresses

When a customer pays from the M-Pesa menu, Safaricom tells Syltech through two addresses made only for your paybill or till:

- **Confirmation URL**: where Safaricom reports each payment.
- **Validation URL**: where Safaricom can check a payment before accepting it.

You'll find both, with copy buttons, under **Settings → Payments → Your addresses for Safaricom**.

1. Press **Accept paybill payments** on the same page. Syltech registers both addresses with Safaricom for you.
2. If Safaricom refuses (for example because another system already registered addresses for your number), send Safaricom's API support your paybill or till number with the two addresses and ask them to register them, or [ask us to help](/tickets/syltech?new=payments&from=guide).

Once it shows **Registered**, payments from the M-Pesa menu arrive within seconds.

## 5. Tell customers what to type as the account number

For **paybill** payments the customer types an account number. Use the customer's **PPPoE username** or the **phone number** you have for them. Syltech matches by username first, then by phone number. Anything it can't match waits under **Payments → Needs a customer**, where you assign it in one tap; the package switches on then.

Till payments have no account number, so Syltech matches them by the phone that paid.

## 6. Check it works

1. Pay a small amount to your own account from your phone, once by prompt (buy a package on your hotspot page) and once from the M-Pesa menu.
2. Both should appear under **Payments** within a minute with their M-Pesa receipt numbers.

## Need help?

Daraja's forms change from time to time, and Go Live can get stuck. [Contact Syltech support](/tickets/syltech?new=payments&from=guide): sign in (or create your ISP account first) and a payment request opens for you. Tell us your paybill or till number and where you got stuck. Never send us your keys or passkey; we'll never ask for them.
"""


def add(apps, schema_editor):
    Post = apps.get_model("content", "Post")
    if Post.objects.filter(slug=SLUG).exists():
        return
    Post.objects.create(
        slug=SLUG, title="Get paid with M-Pesa: payment prompts and paybill",
        summary="Connect your Daraja keys, let Syltech send STK push prompts, and register your paybill or till so "
                "payments from the M-Pesa menu renew packages by themselves.",
        body=BODY, category="setup", tags="m-pesa, daraja, stk push, paybill, c2b, till",
        is_published=True, published_at=timezone.now(), reading_minutes=5,
    )


def remove(apps, schema_editor):
    apps.get_model("content", "Post").objects.filter(slug=SLUG).delete()


class Migration(migrations.Migration):
    dependencies = [("content", "0004_legal_pages")]
    operations = [migrations.RunPython(add, remove)]

from django.db import migrations
from django.utils import timezone

SLUG = "routeros-6-or-7"
CONNECT_SLUG = "router-wont-connect-to-syltech"

BODY = """Syltech works with **RouterOS 6 and RouterOS 7**. You don't have to know which one you have: the setup script you paste checks the version and sets up the right connection by itself. This guide is for when you want to check, or when something about an older router gets in the way.

## How to check your RouterOS version

Any one of these works:

- **WinBox, once you're logged in:** the bottom bar shows it, for example `RB951Ui-2HnD / 6.49.18 (long-term)`. The window title shows it too.
- **WinBox login screen:** the **Neighbors** tab has a **Version** column.
- **Terminal** (WinBox → New Terminal): run

```
/system resource print
```

  and read the `version:` line.
- **WebFig** (the router's page in a browser): the version is at the top of the page.

The first number is what matters: **6.**something is RouterOS 6, **7.**something is RouterOS 7.

## What's different on RouterOS 6

RouterOS 6 doesn't have WireGuard, the tunnel Syltech uses on RouterOS 7. On RouterOS 6, Syltech uses **OpenVPN** instead. You don't set anything up differently: the same one-paste script does it. What changes:

- **The port.** RouterOS 6 connects on **outgoing TCP port 1194**; RouterOS 7 on outgoing UDP 51820. Home and business connections allow both. If a router stays on "waiting to dial in", ask whoever runs its internet to allow outgoing TCP 1194.
- **Speed.** Plenty for managing the router (Syltech only sends small commands through the tunnel; your customers' traffic never goes through it).
- **Security.** Each router has its own tunnel password, and Syltech's login on the router only works from inside that tunnel.

## Issues that only affect older RouterOS 6

- **Older than 6.43:** Syltech can't log in to it (the login method changed in 6.43). Upgrade to the latest **6.49 long-term**: in WinBox open **System → Packages → Check For Updates**, choose the **long-term** channel, then **Download & Install**. The router restarts in a couple of minutes and keeps all its settings.
- **The one-paste script says it couldn't download the setup** even though the router is online: some old versions can't download over HTTPS. Under the script on the router page choose **Paste the full script instead → RouterOS 6** and paste that.
- **No internet or no DNS on the router:** same symptom as on RouterOS 7. See [My router won't connect to Syltech](/guides/router-wont-connect-to-syltech), step 1.

## Upgrading from 6 to 7 later

Not needed for Syltech. If you do upgrade (check MikroTik's notes for your model first: it's a bigger step than a 6.49 update), paste the setup script again afterwards. It notices RouterOS 7, switches the router to WireGuard and removes the old OpenVPN connection. The router keeps its place in Syltech: its history, customers and settings stay.

## Still stuck?

[Ask Syltech support](/tickets/syltech?new=routers&from=guide) and tell us your router model and RouterOS version.
"""

OLD_STEP = """## 3. Is it RouterOS 7 or newer?

The version shows at the bottom of WinBox, for example "7.17". If yours starts with 6, [ask support](/tickets/syltech?new=routers&from=guide) and we'll get it connected."""
NEW_STEP = """## 3. Could it download its setup? (RouterOS 6 and 7)

The script checks the router's RouterOS version and downloads the matching setup. If it printed "could not download the setup", the router has no internet or no DNS (step 1), or it runs a very old RouterOS 6: under the script choose **Paste the full script instead** and pick your version. [How to check your version, and what's different on RouterOS 6](/guides/routeros-6-or-7)."""
OLD_PORT = "The tunnel uses **outgoing UDP port 51820**."
NEW_PORT = "RouterOS 7 uses **outgoing UDP port 51820**; RouterOS 6 uses **outgoing TCP port 1194**."


def add(apps, schema_editor):
    Post = apps.get_model("content", "Post")
    if not Post.objects.filter(slug=SLUG).exists():
        Post.objects.create(
            slug=SLUG, title="RouterOS 6 or 7? Checking your version, and what's different on 6",
            summary="Four ways to see your RouterOS version, how Syltech connects RouterOS 6 routers (OpenVPN, TCP 1194), "
                    "the issues only older versions have, and upgrading later.",
            body=BODY, category="setup", tags="mikrotik, routeros 6, routeros 7, openvpn, upgrade, winbox",
            is_published=True, published_at=timezone.now(), reading_minutes=4,
        )
    # Update the connection guide only if nobody has edited it since it was published.
    post = Post.objects.filter(slug=CONNECT_SLUG).first()
    if post and OLD_STEP in post.body:
        post.body = post.body.replace(OLD_STEP, NEW_STEP).replace(OLD_PORT, NEW_PORT)
        post.save(update_fields=["body"])


def remove(apps, schema_editor):
    apps.get_model("content", "Post").objects.filter(slug=SLUG).delete()


class Migration(migrations.Migration):
    dependencies = [("content", "0006_router_connect_guide")]
    operations = [migrations.RunPython(add, remove)]

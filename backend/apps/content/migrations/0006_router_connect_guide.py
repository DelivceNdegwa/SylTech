from django.db import migrations
from django.utils import timezone

SLUG = "router-wont-connect-to-syltech"

BODY = """When you add a router, Syltech gives you a script to paste into its terminal. The router then opens its own secure tunnel to Syltech, usually within a minute. If the router page keeps saying **Waiting for the router to dial in**, work through these checks in order. The first one fixes most cases.

## 1. Does the router itself have internet?

The router has to reach the internet on its own. Being able to open it in WinBox from your laptop over a cable doesn't count: that cable only joins the two of you.

In the router's terminal (WinBox → New Terminal) run:

```
/ping 8.8.8.8 count=3
```

- **Replies with times (e.g. 9 ms):** it's online. Go to step 2.
- **"no route to host" or timeouts:** it isn't online yet.

To get it online:

1. Plug a cable from your internet source (your provider's box or your upstream router, any **LAN** port) into the MikroTik's **ether1**. On MikroTik's default setup ether1 is the internet port; ether2 and up are for your customers.
2. Make sure ether1 asks for an address:

```
/ip dhcp-client print
```

If ether1 isn't listed, add it:

```
/ip dhcp-client add interface=ether1 disabled=no
```

3. After a few seconds `/ip dhcp-client print` should show **bound** with an address, and the ping should get replies.

The router connects to Syltech by itself once it's online. You don't need to paste the script again.

Note: once your cable is in ether1, MikroTik's default firewall may hide the router from WinBox on your home or office network. That's a safety feature. Syltech still reaches it through the tunnel, and you can always plug your laptop back into ether2.

## 2. Did the whole script run?

The last line the script prints starts with **"Syltech:"**. If you see red errors, or it stopped part way, copy the script again from the router page and paste all of it. Pasting it twice is safe; it only touches items named "syltech".

If the last line says the router has **no internet**, go back to step 1.

## 3. Is it RouterOS 7 or newer?

The version shows at the bottom of WinBox, for example "7.17". If yours starts with 6, [ask support](/tickets/syltech?new=routers&from=guide) and we'll get it connected.

## 4. Does your network block the tunnel?

The tunnel uses **outgoing UDP port 51820**. Almost every home and business connection allows it; some office, hotel or campus networks don't. If steps 1 to 3 pass and it still won't connect, ask whoever runs that network to allow outgoing UDP 51820.

## 5. Run the check and send it to us

On the router page, open **Not connecting?** and copy the **check**. Paste it into the router's terminal: it only reads, it changes nothing. It prints the RouterOS version, whether the router is online, whether DNS works, and whether the tunnel has connected.

Then [contact Syltech support](/tickets/syltech?new=routers&from=guide) and paste what it printed. If you're not signed in, you'll sign in (or create your ISP account) first and come straight back to the request.
"""


def add(apps, schema_editor):
    Post = apps.get_model("content", "Post")
    if Post.objects.filter(slug=SLUG).exists():
        return
    Post.objects.create(
        slug=SLUG, title="My router won't connect to Syltech",
        summary="The four checks that fix almost every router that keeps 'waiting to dial in': internet on the router, "
                "the whole script, RouterOS version, and outgoing UDP 51820.",
        body=BODY, category="gotcha", tags="mikrotik, winbox, wireguard, setup, troubleshooting",
        is_published=True, published_at=timezone.now(), reading_minutes=4,
    )


def remove(apps, schema_editor):
    apps.get_model("content", "Post").objects.filter(slug=SLUG).delete()


class Migration(migrations.Migration):
    dependencies = [("content", "0005_mpesa_guide")]
    operations = [migrations.RunPython(add, remove)]

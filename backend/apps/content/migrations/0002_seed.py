from django.db import migrations
from django.utils import timezone

FAQS = [
    ("isp", "Which MikroTik routers work with Syltech?",
     "Any MikroTik running RouterOS 7 connects today through a secure WireGuard tunnel: hAP, RB951, hEX, CCR, CHR and the rest. RouterOS 6 support (through an OpenVPN tunnel, chosen automatically) is on the way."),
    ("isp", "Do I need a public IP address or port forwarding?",
     "No. Your router dials out to Syltech over its normal internet connection. Nothing on your router is opened to the internet."),
    ("isp", "How much does Syltech cost?",
     "You pay monthly by your active customers: one tariff for PPPoE customers and one for hotspot users. A type you don't sell costs nothing, and there is no limit on customers or routers. See the price calculator above."),
    ("isp", "Where does my customers' money go?",
     "Straight into your own M-Pesa paybill or till (or your Kopo Kopo account). Syltech never holds your money."),
    ("isp", "Will Syltech change my existing router setup?",
     "Syltech only adds what it needs (a tunnel, a firewall rule and its own user) and only changes profiles and users it created itself, all tagged \"syltech\". Your WAN, LAN, hotspot setup and your own users stay as they are."),
    ("isp", "What happens when a customer's package expires?",
     "Syltech switches them off on the router within a minute and ends their session. When they pay again, they are back online in seconds."),
    ("customer", "I paid by M-Pesa but I'm not online. What do I do?",
     "Wait a minute and reconnect to the Wi-Fi. If you're still offline, contact your internet provider with your M-Pesa message: they can see your payment and switch you on, or give you a voucher."),
    ("customer", "How do I use a voucher?",
     "Connect to your provider's Wi-Fi, open the sign-in page, choose \"I have a voucher\" and type the code. Each code works once."),
]

POSTS = [
    ("winbox-mac-syn-timeout-linux", "gotcha", "WinBox: \"Could not connect, MacConnection syn timeout\" on Linux",
     "WinBox finds the router in Neighbors but connecting by MAC times out. Usually it's the laptop, not the router.",
     "winbox, linux, mac", """When WinBox lists your MikroTik under **Neighbors** but connecting by its MAC address fails with *MacConnection syn timeout*, the router is reachable but its replies aren't getting back to WinBox.

## 1. The laptop firewall is dropping the replies

WinBox's MAC connection receives its replies on UDP port 20561. On Ubuntu with **ufw** enabled, those are dropped. Allow traffic on the cable's adapter only (find its name with `ip -br link`):

```
sudo ufw allow in on enxec9a0c1a1502
```

Remove it when you're done:

```
sudo ufw delete allow in on enxec9a0c1a1502
```

## 2. The connection keeps restarting

If the router port gives out no IP address, the laptop keeps waiting for one, gives up and restarts the connection, and the router disappears from Neighbors. Tell the laptop not to wait:

```
nmcli con mod "Wired connection 1" ipv4.method link-local ipv6.method link-local
nmcli con up "Wired connection 1"
```

## 3. Two entries with the same MAC

That's one router seen over IPv4 and IPv6. Click the MAC address (the 0.0.0.0 row) and connect.
"""),
    ("add-mikrotik-to-syltech", "setup", "Connect your MikroTik to Syltech in 2 minutes",
     "Add the router in Syltech, paste one script in WinBox, and watch it come online.",
     "setup, winbox, wireguard", """## Before you start

- RouterOS 7 (check **System → Resources** in WinBox).
- The router has internet.
- You can log in to it with WinBox.

## Steps

1. In Syltech: **Routers → Add a router**. Give it a name and choose hotspot, PPPoE or both.
2. Click **Copy script**.
3. In WinBox: **New Terminal**, right-click → **Paste**, press Enter.
4. Back in Syltech, the router page goes from *Waiting* to *Tunnel up* to **Online**, with the model, serial number and ports read from the device.

## If the terminal ignores the paste

Use **System → Scripts → +**, name it `syltech-setup`, paste into **Source**, click **Apply**, then **Run Script**.

## Still waiting after 2 minutes?

- Make sure the router has internet: `/ping 8.8.8.8 count=3`.
- Some networks block outgoing UDP 51820. Try another connection, or contact Syltech support.

## What the script changes

It only adds items named or commented "syltech": a WireGuard interface, a firewall rule and a `syltech-api` user. Your own setup is not touched.
"""),
    ("router-port-has-no-ip", "gotcha", "Plugged into the router but your laptop gets no IP address",
     "The port has no address and no DHCP server. How to tell, and the smallest safe fix.",
     "network, dhcp, routeros", """If your laptop is cabled to a MikroTik but stays on *Getting IP configuration*, that port has no address and hands none out (common on ether1, the WAN port, or on customised routers).

## Check

In WinBox's terminal:

```
/ip address print where interface=ether2
```

No output means no address on that port.

## Options

- Move the cable to a LAN port (usually ether3 to ether5), which normally has DHCP.
- Or give that port a small private link just for your laptop:

```
/ip address add address=10.77.0.1/30 interface=ether2 comment="lab link"
```

and set your laptop to `10.77.0.2/30`. Remove it afterwards:

```
/ip address remove [find comment="lab link"]
```
"""),
]


def seed(apps, schema_editor):
    Faq = apps.get_model("content", "Faq")
    Post = apps.get_model("content", "Post")
    for i, (aud, q, a) in enumerate(FAQS):
        Faq.objects.get_or_create(question=q, defaults={"answer": a, "audience": aud, "position": i * 10})
    now = timezone.now()
    for slug, cat, title, summary, tags, body in POSTS:
        Post.objects.get_or_create(slug=slug, defaults={
            "title": title, "summary": summary, "category": cat, "tags": tags, "body": body.strip(),
            "is_published": True, "published_at": now, "reading_minutes": max(1, len(body.split()) // 220 + 1)})


class Migration(migrations.Migration):
    dependencies = [("content", "0001_initial")]
    operations = [migrations.RunPython(seed, migrations.RunPython.noop)]

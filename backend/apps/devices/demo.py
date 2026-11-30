"""Believable live readings for demo and sample routers (connection "demo": no device behind them).

Built from the customers Syltech has on that router, so the same rules and screens run as for a real
router. Stable per customer (seeded by their id), so the same few people have weak Wi-Fi or keep
reconnecting from one minute to the next, the way real problems persist.
"""

import random

from django.utils import timezone

HOSTS = ["Galaxy-A14", "TECNO-SPARK-10", "iPhone", "Infinix-HOT-30", "itel-A70", "Redmi-Note-12", "HUAWEI-Y9",
         "OPPO-A17", "android-3f2a9c", "DESKTOP-K4H2", "Galaxy-A05s", "TECNO-CAMON-20", "vivo-Y16", "iPad",
         "Nokia-G21", "Smart-TV", "HP-LAPTOP", "realme-C55"]


def readings(router) -> dict:
    from apps.subscribers.models import Subscriber

    now = timezone.now()
    minute = int(now.timestamp() // 60)
    # Hotspot buyers aren't tied to one router: spread the unassigned ones across the ISP's routers.
    from django.db.models import Q

    from apps.routers.models import Router

    peers = sorted(str(i) for i in Router.objects.filter(isp_id=router.isp_id, connection=Router.Connection.DEMO)
                   .values_list("id", flat=True))
    mine = peers.index(str(router.pk)) if str(router.pk) in peers else 0
    subs = [s for s in Subscriber.objects.filter(
                Q(router=router) | Q(router__isnull=True, kind=Subscriber.Kind.HOTSPOT, isp_id=router.isp_id),
                package__isnull=False, expires_at__gt=now, is_disabled=False)
            .select_related("package__bandwidth").only("id", "kind", "username", "mac_address", "router_id",
                                                        "package__bandwidth__download_kbps")[:800]
            if s.router_id or int(str(s.pk).replace("-", "")[:8], 16) % max(1, len(peers)) == mine]
    ppp, hotspot, radios, leases, queues = [], [], {}, {}, {}
    for s in subs:
        rng = random.Random(str(s.pk))
        if rng.random() < (0.12 if s.kind == "pppoe" else 0.35):
            continue  # offline right now (for home customers this becomes "paid but not connected")
        trait = rng.random()
        mac = s.mac_address or "02:" + ":".join(f"{rng.randint(0, 255):02X}" for _ in range(5))
        flaky = s.kind == "pppoe" and trait < 0.06
        # a steady session keeps counting up; a flaky one restarts every few minutes
        uptime = (minute % 3) * 60 + 20 if flaky else rng.randint(600, 9 * 86400) + (minute % 20000) * 60
        signal = rng.randint(-84, -77) if 0.06 <= trait < 0.13 else rng.randint(-71, -48)
        plan = s.package.bandwidth.download_kbps * 1000
        capless = 0.13 <= trait < 0.16
        use = rng.random()
        down = int(plan * (1.4 if capless and use > 0.5 else use * 0.9))
        if s.kind == "pppoe":
            ppp.append({"name": s.username, "mac": mac, "ip": f"10.20.{rng.randint(0, 9)}.{rng.randint(2, 250)}",
                        "uptime": uptime})
        else:
            ip = f"10.5.{rng.randint(50, 60)}.{rng.randint(2, 250)}"
            hotspot.append({"user": s.username or mac, "mac": mac, "ip": ip,
                            "uptime": rng.randint(60, 3 * 3600) + (minute % 180) * 60, "idle": rng.randint(0, 120)})
        radios[mac] = {"signal": signal, "ap": rng.choice(["wifi1", "wifi2", "cap-east", "cap-west"])}
        leases[mac] = rng.choice(HOSTS)
        if not capless:
            used = int(uptime * plan / 8 * rng.uniform(0.02, 0.15))  # bytes this session, roughly
            queues[s.username or mac] = {"down_bps": down, "cap_bps": plan, "down_bytes": used,
                                         "up_bytes": used // rng.randint(6, 12)}
    return {"ppp": ppp, "hotspot": hotspot, "radios": radios, "leases": leases, "queues": queues}

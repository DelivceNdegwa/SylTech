"""Dummy providers for trying the customer journey locally (development only; see apps.core.demo).

    python manage.py seed_demo            create or refresh the demo providers
    python manage.py seed_demo --remove   delete them and everything they own

Each demo provider gets an owner account, hotspot and home packages, routers placed on the map (no
device behind them: they stay "online" and every sync "succeeds"), simulated M-Pesa (prompts are
answered on /dev/phone) and a few voucher codes. The sign-ins and codes are written to
backend/.demo-accounts.json (git-ignored), not printed.
"""

import json
import random
import secrets
import time
from datetime import timedelta
from decimal import Decimal
from pathlib import Path

from django.conf import settings
from django.core.management.base import BaseCommand, CommandError
from django.db import transaction
from django.utils import timezone

from apps.core import demo
from apps.geo import places

# name, [(site, lat, lng, reach_km, board)], hotspot price list, home packages
PROVIDERS = [
    ("Mtaani Wi-Fi", [("Githurai 45", -1.2050, 36.9150, 2.5, "hAP ac²"),
                      ("Kahawa West", -1.1856, 36.9046, 2.5, "hAP ac²"),
                      ("Zimmerman", -1.2117, 36.8941, 2.0, "hAP ax²")], "cheap", False),
    ("Roysambu Net", [("Roysambu", -1.2182, 36.8876, 3.0, "RB4011"),
                      ("Kasarani", -1.2215, 36.8986, 3.0, "RB951Ui-2HnD")],
     "standard", True),
    ("Juja Fibre", [("Juja town", -1.0985, 37.0110, 3.0, "CCR2004"), ("Gachororo", -1.1150, 37.0350, 2.5, "hAP ac²"),
                    ("Ruiru bypass", -1.1550, 36.9800, 2.5, "RB951Ui-2HnD")], "standard", True),
    ("Eastlands Air", [("Umoja", -1.2820, 36.8970, 2.5, "hAP ax³"), ("Kayole", -1.2750, 36.9150, 2.5, "hAP ac²"),
                       ("Donholm", -1.2950, 36.8850, 2.5, "hAP ac²"), ("Utawala", -1.2850, 36.9600, 3.0, "RB4011")],
     "cheap", False),
    ("Westside Wi-Fi", [("Kangemi", -1.2650, 36.7450, 2.5, "hAP ac²"), ("Ruaka", -1.2072, 36.7790, 3.0, "RB4011")],
     "premium", True),
]

HOTSPOT = {  # name, price, validity, unit, Mbps, devices
    "cheap": [("30 Minutes", 10, 30, "minutes", 3, 1), ("1 Hour", 15, 1, "hours", 3, 1),
              ("3 Hours", 30, 3, "hours", 3, 1),
              ("Full Day", 50, 24, "hours", 3, 1), ("Weekly", 250, 7, "days", 3, 2)],
    "standard": [("1 Hour", 20, 1, "hours", 5, 1), ("3 Hours", 40, 3, "hours", 5, 1),
                 ("Full Day", 70, 24, "hours", 5, 1),
                 ("Weekly", 350, 7, "days", 5, 2), ("Monthly", 1000, 30, "days", 5, 2)],
    "premium": [("1 Hour", 30, 1, "hours", 10, 1), ("Full Day", 100, 24, "hours", 10, 2),
                ("Weekly", 500, 7, "days", 10, 3),
                ("Monthly", 1500, 30, "days", 10, 3)],
}
HOME = [("Home 5 Mbps", 1500, 5), ("Home 10 Mbps", 2200, 10), ("Home 20 Mbps", 3500, 20)]

OUT = Path(settings.BASE_DIR) / ".demo-accounts.json"
SAMPLE = demo.SAMPLE


class Command(BaseCommand):
    help = "Create (or --remove) dummy providers with demo routers for trying the customer journey locally."

    def add_arguments(self, parser):
        parser.add_argument("--remove", action="store_true", help="Delete the demo providers and all their data.")
        parser.add_argument("--sample-data", metavar="WORKSPACE",
                            help="Add tagged sample customers, sales and outage history to an existing ISP.")
        parser.add_argument("--remove-sample-data", metavar="WORKSPACE", help="Remove that sample data again.")
        parser.add_argument("--staging", metavar="NAME", help=(
            "On a staging server (no DEBUG): create or refresh ONE test ISP for demos, with routers that need no "
            "device, packages, customers and history. M-Pesa and SMS are left for the owner to set up. Prints "
            "the sign-ins as JSON (redirect it to a private file)."))

    def handle(self, *args, remove=False, **opts):
        if opts.get("staging"):
            self._staging(opts["staging"])
            return
        if not demo.enabled():
            raise CommandError("Demo providers exist only in development (DJANGO_DEBUG=1).")
        if opts.get("sample_data") or opts.get("remove_sample_data"):
            self._sample(opts.get("sample_data") or opts["remove_sample_data"], add=bool(opts.get("sample_data")))
            return
        if remove:
            self._remove()
            return
        accounts = {}
        for name, sites, tier, homes in PROVIDERS:
            accounts[name] = self._provider(name, sites, tier, homes)
        OUT.write_text(json.dumps(accounts, indent=2))
        from apps.routers.models import Router

        for r in Router.objects.filter(latitude__isnull=False, county=""):  # county / sub-county / ward from the pin
            places.fill(r)
            Router.objects.filter(pk=r.pk).update(county=r.county, subcounty=r.subcounty, ward=r.ward)
        try:
            from apps.subscribers.portal_api import forget_near

            forget_near()
        except Exception:
            pass
        n_sites = sum(len(s) for _, s, _, _ in PROVIDERS)
        self.stdout.write(self.style.SUCCESS(
            f"{len(PROVIDERS)} demo providers with {n_sites} routers are ready. "
            f"Sign-ins and voucher codes: {OUT.name}"))
        self.stdout.write("Try it: /dev/hotspot (join a provider's Wi-Fi) and /dev/phone (answer M-Pesa prompts).")

    # -------------------------------------------------------------------------------------------

    def _staging(self, name):
        """One demo ISP on staging. Its workspace ID starts with "demo-" (so `--remove` would clear it on a
        development machine), but with DEBUG off it is an ordinary ISP: payments and SMS are real."""
        from django.conf import settings as dj

        if dj.DEBUG:
            raise CommandError("--staging is for a staging server; in development use plain seed_demo.")
        sites = [("Roysambu", -1.2182, 36.8876, 3.0, "RB4011"), ("Kasarani", -1.2215, 36.8986, 3.0, "hAP ac²"),
                 ("Githurai 45", -1.2050, 36.9150, 2.5, "hAP ax²")]
        out = self._provider(name, sites, "standard", True, staging=True)
        self.stdout.write(json.dumps(out, indent=2))

    def _remove(self):
        from apps.accounts.models import User
        from apps.tenancy.models import ISP

        isps = list(ISP.objects.filter(slug__startswith=demo.PREFIX))
        owners = [i.owner_id for i in isps]
        for isp in isps:
            self._wipe(isp)
        User.objects.filter(pk__in=owners, email__endswith=".demo.example.com").delete()
        OUT.unlink(missing_ok=True)
        self.stdout.write(self.style.SUCCESS(f"Removed {len(isps)} demo providers."))

    def _sample(self, slug, add):
        """Sample data inside a real (development) workspace, tagged so it can be removed without touching
        anything else: customers' notes, payments' meta and outages' note all say SAMPLE."""
        from apps.payments.models import MpesaTransaction
        from apps.routers import incidents
        from apps.routers.models import Router, RouterIncident
        from apps.subscribers.models import Subscriber
        from apps.tenancy.models import ISP

        isp = ISP.objects.filter(slug=slug).first()
        if isp is None:
            raise CommandError(f"No workspace {slug!r}.")
        from apps.packages.models import Bandwidth, Package

        sample_routers = Router.objects.filter(isp=isp, connection=Router.Connection.DEMO, name__startswith="Sample · ")
        with transaction.atomic():
            MpesaTransaction.objects.filter(isp=isp, meta__sample=True).delete()
            Subscriber.objects.filter(isp=isp, notes=SAMPLE).delete()  # their periods go with them
            RouterIncident.objects.filter(isp=isp, note=SAMPLE).delete()
            Package.objects.filter(isp=isp, description=SAMPLE).delete()
            Bandwidth.objects.filter(isp=isp, name__startswith="Sample ", packages__isnull=True).delete()
            sample_routers.delete()
        if add:
            rng = random.Random(f"sample-{slug}")
            for r in Router.objects.filter(isp=isp, enabled=True):
                self._history(r, rng, tag=SAMPLE)
            routers, packages = self._sample_network(isp)
            for r in routers:
                self._history(r, rng, tag=SAMPLE)
            self._customers(isp, rng, tag=SAMPLE, routers=routers, packages=packages)
        incidents.bump(isp.pk)
        from django.core.cache import cache

        for d in (7, 30, 90):
            cache.delete_many([f"an:pay:{isp.pk}:{d}", f"an:cust:{isp.pk}:{d}"])
        self.stdout.write(self.style.SUCCESS(f"Sample data {'added to' if add else 'removed from'} {isp.name}."))

    def _sample_network(self, isp):
        """Two sample routers in nearby areas (never contacted: connection "demo") and a few sample packages
        sold only on them, so "where customers are" and "what they're on" have something to show."""
        from apps.packages.models import Bandwidth, Package
        from apps.routers.models import Router
        from apps.routers.services import new_api_password

        now = timezone.now()
        routers = []
        for i, (site, lat, lng) in enumerate([("Githurai 45", -1.2003, 36.9126), ("Kahawa Wendani", -1.1937, 36.9268)]):
            r = Router(isp=isp, name=f"Sample · {site}", site=site,
                       latitude=Decimal(str(lat)), longitude=Decimal(str(lng)),
                       reach_km=Decimal("1.2"), mode=Router.Mode.BOTH, status=Router.Status.ONLINE,
                       connection=Router.Connection.DEMO, identity=f"sample-{isp.slug}-{i + 1}", board_name="hAP ac²",
                       model="hAP ac²", ros_version="7.16.2 (stable)", architecture="arm", uptime=f"{6 + i}d3h",
                       cpu_load=6 + i * 4, memory_total=268435456, memory_free=150000000,
                       ports=[{"name": f"ether{n}", "running": n <= 3} for n in range(1, 6)],
                       stats={"sampled_at": time.time(), "clients": {"hotspot": 0, "pppoe": 0, "dhcp": 0, "wireless": 0,
                              "total": 0}, "connections": 0, "rx_bps": 0, "tx_bps": 0, "errors_total": 0,
                              "errors_delta": 0, "tunnel_errors_delta": 0, "interfaces": []},
                       packages_synced_at=now, packages_changed_at=now,
                       first_online_at=now - timedelta(days=120), last_seen_at=now)
            r.api_password = new_api_password()
            r.save()
            routers.append(r)
        made = []
        for name, kind, price, value, unit, mbps in [
            ("Sample · 3 Hours", "hotspot", 30, 3, "hours", 3), ("Sample · 1 Day", "hotspot", 50, 1, "days", 3),
            ("Sample · 1 Week", "hotspot", 250, 7, "days", 5), ("Sample · Home 5 Mbps", "pppoe", 1500, 1, "months", 5),
            ("Sample · Home 10 Mbps", "pppoe", 2500, 1, "months", 10),
        ]:
            bw, _ = Bandwidth.objects.get_or_create(isp=isp, name=f"Sample {mbps} Mbps", defaults={
                "download_kbps": mbps * 1000, "upload_kbps": max(1, mbps // 2) * 1000})
            pkg = Package.objects.create(isp=isp, kind=kind, name=name, bandwidth=bw, price=Decimal(price),
                                         validity_value=value, validity_unit=unit, description=SAMPLE,
                                         all_routers=False, allow_broadcasts=True)
            pkg.routers.set(routers)
            made.append(pkg)
        return routers, made

    def _history(self, r, rng, flaky=False, tag=""):
        """A believable 90 days of outages: mostly short evening blips (power), now and then a long one.
        The last router of "Eastlands Air" is down right now, so the dashboard has something urgent."""
        from datetime import timedelta

        from apps.routers.models import Router, RouterIncident

        now = timezone.now()
        rows = []
        open_since = RouterIncident.objects.filter(router=r, ended_at__isnull=True).values_list(
            "started_at", flat=True).first()
        for _ in range(rng.randint(4, 9) * (3 if flaky else 1)):
            start = now - timedelta(days=rng.uniform(0.5, 89))
            start = start.replace(hour=rng.choice([6, 7, 18, 19, 19, 20, 21, 2, 13]), minute=rng.randint(0, 59))
            if start >= now - timedelta(hours=2):
                continue
            mins = rng.choice([2, 4, 6, 9, 14, 22, 35, 50, 95, 240]) if rng.random() < 0.9 else rng.randint(300, 900)
            sev = "critical" if mins >= 60 else "high" if mins >= 15 else "low"
            if open_since and start + timedelta(minutes=mins) >= open_since:
                continue  # never overlap a real ongoing outage
            rows.append(RouterIncident(isp_id=r.isp_id, router=r, cause="offline", started_at=start,
                                       ended_at=start + timedelta(minutes=mins), customers=rng.randint(0, 40),
                                       severity=sev, notified=sev if mins >= 3 else "", note=tag))
        RouterIncident.objects.bulk_create(rows)
        if flaky and r.isp.slug == "demo-eastlands-air":
            Router.objects.filter(pk=r.pk).update(status=Router.Status.OFFLINE)
            RouterIncident.objects.create(isp_id=r.isp_id, router=r, cause="offline", customers=34,
                                          started_at=now - timedelta(minutes=25))

    def _customers(self, isp, rng, tag="", routers=None, packages=None):
        """Customers and 45 days of sales, so the Customers and Payments pages have something to show:
        hotspot phones buying hours and days (mostly evenings), some failed prompts, and home customers
        on monthly packages, a few about to run out."""
        from apps.packages.models import Package
        from apps.payments.models import MpesaTransaction
        from apps.routers.models import Router
        from apps.subscribers.models import Subscriber, Subscription

        now = timezone.now()
        if packages is None:
            packages = list(Package.objects.filter(isp=isp))
        hot = sorted([p for p in packages if p.kind == "hotspot"], key=lambda p: p.price)
        homes = [p for p in packages if p.kind == "pppoe"]
        routers = routers or list(Router.objects.filter(isp=isp))
        subs, periods, txs = [], [], []
        units = {"minutes": 60, "hours": 3600, "days": 86400, "months": 30 * 86400}
        from apps.subscribers.models import LOGIN_CODE_LENGTH, VOUCHER_ALPHABET

        codes = set(Subscriber.objects.filter(isp=isp).values_list("username", flat=True))
        for _ in range(rng.randint(40, 90)):
            mac = "02:" + ":".join(f"{rng.randint(0, 255):02X}" for _ in range(5))
            code = ""
            while not code or code in codes:  # bulk_create skips save(), which would give the login code
                code = "".join(rng.choice(VOUCHER_ALPHABET) for _ in range(LOGIN_CODE_LENGTH))
            codes.add(code)
            sub = Subscriber(isp=isp, kind="hotspot", mac_address=mac, phone=f"2547{rng.randint(10000000, 99999999)}",
                             username=code, notes=tag, router=rng.choice(routers) if tag else None)
            sub.created_at_seed = now - timedelta(days=rng.uniform(0, 45))
            subs.append(sub)
        for n in range(rng.randint(5, 18) if homes else 0):
            r = rng.choice(routers)
            sub = Subscriber(isp=isp, kind="pppoe", username=f"{'sample' if tag else 'home'}{n + 1}",
                             full_name=f"{'Sample' if tag else 'Home'} customer {n + 1}", notes=tag,
                             phone=f"2547{rng.randint(10000000, 99999999)}", router=r, location=r.site)
            if r.latitude is not None and rng.random() < 0.7:  # most homes have a pin, near their router
                sub.latitude = (r.latitude + Decimal(str(round(rng.uniform(-0.008, 0.008), 5))))
                sub.longitude = (r.longitude + Decimal(str(round(rng.uniform(-0.008, 0.008), 5))))
                places.fill(sub)
                sub.located_at = now
            sub.created_at_seed = now - timedelta(days=rng.uniform(5, 90))
            subs.append(sub)
        Subscriber.objects.bulk_create(subs)
        for sub in subs:
            Subscriber.objects.filter(pk=sub.pk).update(created_at=sub.created_at_seed)
            pool = hot if sub.kind == "hotspot" else homes
            t = sub.created_at_seed
            last = None
            while t < now:
                pkg = rng.choice(pool[:3] if sub.kind == "hotspot" and rng.random() < 0.7 else pool)
                start = t.replace(hour=rng.choice([7, 12, 17, 18, 19, 20, 21, 22]), minute=rng.randint(0, 59))
                if start > now:
                    break
                end = start + timedelta(seconds=pkg.validity_value * units[pkg.validity_unit])
                for _ in range(1 if rng.random() < 0.8 else 2):  # some customers cancel or mistype first
                    if rng.random() < 0.2:
                        code = rng.choice(["1032", "1032", "1037", "2001", "1"])
                        txs.append(MpesaTransaction(isp=isp, purpose="subscriber", phone=sub.phone, amount=pkg.price,
                                                    charged_amount=pkg.price, status="failed", result_code=code,
                                                    reference=pkg.name[:12], meta={"sample": True} if tag else {}))
                        txs[-1].created_at_seed = start - timedelta(minutes=2)
                source = "voucher" if sub.kind == "hotspot" and rng.random() < 0.15 else "payment"
                tx = None
                if source == "payment":
                    tx = MpesaTransaction(isp=isp, purpose="subscriber", phone=sub.phone, amount=pkg.price,
                                          charged_amount=pkg.price, status="paid", result_code="0", paid_at=start,
                                          fulfilled_at=start, reference=pkg.name[:12],
                                          meta={"sample": True} if tag else {},
                                          receipt="SIM" + "".join(rng.choice("ABCDEFGHJKLMNPQRSTUVWXYZ23456789")
                                                                  for _ in range(7)))
                    tx.created_at_seed = start
                    txs.append(tx)
                periods.append(Subscription(isp=isp, subscriber=sub, package=pkg, package_name=pkg.name,
                                            price=pkg.price, starts_at=start, expires_at=end, source=source))
                last = (pkg, end)
                gap = rng.expovariate(1 / (3 if sub.kind == "hotspot" else 0.5))  # days until they buy again
                t = end + timedelta(days=gap)
                if sub.kind == "hotspot" and rng.random() < 0.25:
                    break  # one-off visitors
            if (last is None or last[1] < now) and rng.random() < (0.5 if sub.kind == "pppoe" else 0.3):
                # paying right now: bought recently enough that it hasn't run out
                pkg = rng.choice(pool)
                length = timedelta(seconds=pkg.validity_value * units[pkg.validity_unit])
                start = now - length * rng.uniform(0.05, 0.85)
                if last is None or start > last[1]:
                    tx = MpesaTransaction(isp=isp, purpose="subscriber", phone=sub.phone, amount=pkg.price,
                                          charged_amount=pkg.price, status="paid", result_code="0", paid_at=start,
                                          fulfilled_at=start, reference=pkg.name[:12],
                                          meta={"sample": True} if tag else {},
                                          receipt="SIM" + "".join(rng.choice("ABCDEFGHJKLMNPQRSTUVWXYZ23456789")
                                                                  for _ in range(7)))
                    tx.created_at_seed = start
                    txs.append(tx)
                    periods.append(Subscription(isp=isp, subscriber=sub, package=pkg, package_name=pkg.name,
                                                price=pkg.price, starts_at=start, expires_at=start + length,
                                                source="payment"))
                    last = (pkg, start + length)
            if last:
                Subscriber.objects.filter(pk=sub.pk).update(
                    package=last[0], expires_at=last[1],
                    expired_handled_at=now if last[1] <= now else None)
        MpesaTransaction.objects.bulk_create(txs, batch_size=500)
        for tx in txs:  # created_at is auto_now_add: set the real time afterwards
            MpesaTransaction.objects.filter(pk=tx.pk).update(created_at=tx.created_at_seed)
        Subscription.objects.bulk_create(periods, batch_size=500)

    def _sms(self, isp):
        """SMS for demo providers goes to the test phone (/dev/phone): a provider that never leaves the machine."""
        from apps.sms import services as sms
        from apps.sms.models import Provider

        p, _ = Provider.objects.get_or_create(name=sms.DEMO_PROVIDER, defaults={
            "url": "https://sms.example.com/send", "params": {"to": "{{to}}", "message": "{{message}}"},
            "secret_fields": [{"key": "api_key", "label": "API key (anything)"}], "status": "verified",
            "notes": "Development only: messages appear on the test phone page."})
        isp.addons = {**(isp.addons or {}), "sms": True}
        isp.save(update_fields=["addons"])
        sms.save_config(isp, provider=p, secrets={"api_key": "demo"}, sender_id=isp.name.upper().replace(" ", "")[:11],
                        enabled=True, system_alerts=True, alert_phone="254700000001")

    def _wipe(self, isp):
        """Delete a demo ISP's rows. Order matters: several relations PROTECT their targets."""
        from apps.audit.models import AuditLog
        from apps.billing.models import Invoice
        from apps.packages.models import Bandwidth, Package
        from apps.payments.models import MpesaTransaction
        from apps.routers.models import Router
        from apps.subscribers.models import Subscriber, Subscription, Voucher, VoucherBatch

        with transaction.atomic():
            Invoice.objects.filter(isp=isp).delete()
            MpesaTransaction.objects.filter(isp=isp).delete()
            Voucher.objects.filter(isp=isp).delete()
            VoucherBatch.objects.filter(isp=isp).delete()
            Subscription.objects.filter(subscriber__isp=isp).delete()
            Subscriber.objects.filter(isp=isp).delete()
            Router.objects.filter(isp=isp).delete()
            Package.objects.filter(isp=isp).delete()
            Bandwidth.objects.filter(isp=isp).delete()
            AuditLog.objects.filter(isp=isp).delete()
            isp.delete()

    def _provider(self, name, sites, tier, homes, staging=False):
        from apps.accounts.models import User
        from apps.packages.models import Bandwidth, Package
        from apps.payments import services as payments
        from apps.routers.models import Router
        from apps.routers.services import new_api_password
        from apps.subscribers import services as subscribers
        from apps.subscribers.models import Voucher
        from apps.tenancy.models import ISP, Membership
        from apps.tenancy.services import default_signup_tier

        slug = demo.PREFIX + name.lower().replace(" ", "-").replace("é", "e").replace("--", "-")
        slug = "".join(c for c in slug if c.isalnum() or c == "-")
        email = f"owner@{slug.removeprefix(demo.PREFIX)}.demo.example.com"
        password = secrets.token_urlsafe(12)
        now = timezone.now()
        old = ISP.objects.filter(slug=slug).first()
        if old is not None:  # refresh: start this provider over
            owner_id = old.owner_id
            self._wipe(old)
            User.objects.filter(pk=owner_id).delete()

        with transaction.atomic():
            user = User.objects.create_user(email=email, password=password, full_name=f"{name} owner",
                                            phone="+254700000000")
            isp = ISP.objects.create(name=name, slug=slug, owner=user, email=email, phone="+254700000000",
                                     tier=default_signup_tier(), tier_started_at=now,
                                     addons={"sms": False, "reports": True, "vouchers": True})
            Membership.objects.create(user=user, isp=isp, role=Membership.Role.OWNER)

            # packages
            made = {}
            for pname, price, value, unit, mbps, devices in HOTSPOT[tier]:
                bw, _ = Bandwidth.objects.get_or_create(isp=isp, name=f"{mbps} Mbps", defaults={
                    "download_kbps": mbps * 1000, "upload_kbps": max(1, mbps // 2) * 1000})
                made[pname] = Package.objects.create(isp=isp, kind=Package.Kind.HOTSPOT, name=pname, bandwidth=bw,
                                                     price=Decimal(price), validity_value=value, validity_unit=unit,
                                                     shared_users=devices)
            if homes:
                for pname, price, mbps in HOME:
                    bw, _ = Bandwidth.objects.get_or_create(isp=isp, name=f"{mbps} Mbps", defaults={
                        "download_kbps": mbps * 1000, "upload_kbps": max(1, mbps // 2) * 1000})
                    Package.objects.create(isp=isp, kind=Package.Kind.PPPOE, name=pname, bandwidth=bw,
                                           price=Decimal(price), validity_value=1, validity_unit="months")

            # routers: on the map, "online", with nothing behind them
            for i, (site, lat, lng, reach, board) in enumerate(sites):
                r = Router(isp=isp, name=f"{site} {'POP' if i == 0 else 'Tower'}", site=site,
                           latitude=Decimal(str(lat)), longitude=Decimal(str(lng)), reach_km=Decimal(str(reach)),
                           mode=Router.Mode.BOTH if homes else Router.Mode.HOTSPOT, status=Router.Status.ONLINE,
                           connection=Router.Connection.DEMO, identity=f"{slug}-{i + 1}", board_name=board,
                           model=board, ros_version="7.16.2 (stable)", architecture="arm",
                           uptime=f"{3 + i * 5}d{i + 2}h", cpu_load=4 + i * 3, memory_total=268435456,
                           memory_free=150000000 - i * 9000000,
                           ports=[{"name": f"ether{n}", "running": n <= 2 + i % 2} for n in range(1, 6)],
                           stats={"sampled_at": time.time(), "clients": {"hotspot": 0, "pppoe": 0, "dhcp": 0,
                                  "wireless": 0, "total": 0}, "connections": 0, "rx_bps": 0, "tx_bps": 0,
                                  "errors_total": 0, "errors_delta": 0, "tunnel_errors_delta": 0, "interfaces": []},
                           packages_synced_at=now, packages_changed_at=now,
                           first_online_at=now - timedelta(days=120), last_seen_at=now)
                r.api_password = new_api_password()
                r.save()
                self._history(r, rng=random.Random(f"{slug}-{i}"), flaky=(i == len(sites) - 1))

        if not staging:
            # simulated M-Pesa: the keys are placeholders; prompts never leave this machine (apps.core.demo)
            payments.save_config(isp=isp, data={"environment": "sandbox", "kind": "paybill", "shortcode": "174379"},
                                 secrets={k: "demo-not-a-real-key" for k in ("consumer_key", "consumer_secret",
                                                                              "passkey")})

        self._customers(isp, rng=random.Random(slug))
        if not staging:
            self._sms(isp)
        showcase = self._showcase(isp)
        first = made[next(iter(made))]
        batch = subscribers.create_batch(isp=isp, package=first, count=10, name="Demo cards")
        codes = list(Voucher.objects.filter(batch=batch).values_list("code", flat=True))
        return {"workspace": slug, "dashboard_email": email, "dashboard_password": password,
                "vouchers": {first.name: codes}, "customers": showcase}

    def _showcase(self, isp):
        """Two named customers to sign in as in a demo: a home (PPPoE) customer with a password, and a Wi-Fi
        customer whose name is also their password. Both have a package running."""
        from apps.packages.models import Package
        from apps.subscribers import services as subscribers
        from apps.subscribers.models import Subscriber

        made = []
        home = Package.objects.filter(isp=isp, kind="pppoe").order_by("price").first()
        if home is not None:
            pw = secrets.token_urlsafe(8)
            s = Subscriber(isp=isp, kind="pppoe", username="jane.home", full_name="Jane Wanjiru",
                           phone="254711000001", location="Roysambu, Lumumba Drive")
            subscribers.save(s, password=pw, creating=True)
            subscribers.assign_package(s, home)
            made.append({"kind": "pppoe", "username": s.username, "password": pw, "package": home.name})
        wifi = Package.objects.filter(isp=isp, kind="hotspot", validity_unit="days").order_by("price").first()
        if wifi is not None:
            s = Subscriber(isp=isp, kind="hotspot", username="brian", full_name="Brian Otieno", phone="254711000002")
            subscribers.save(s, creating=True)
            subscribers.assign_package(s, wifi)
            made.append({"kind": "hotspot", "username": s.username, "password": s.username, "package": wifi.name})
        return made

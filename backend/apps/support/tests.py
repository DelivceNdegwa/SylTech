"""Tickets, and the Customers/Payments analytics numbers."""

from datetime import timedelta
from decimal import Decimal

import pytest
from django.db import connection
from django.test.utils import CaptureQueriesContext
from django.utils import timezone

from apps.packages.models import Bandwidth, Package
from apps.payments.models import MpesaTransaction
from apps.routers.tests import call, make_isp
from apps.subscribers.analytics_api import customers_for, payments_for
from apps.subscribers.models import Subscriber, Subscription
from apps.support.models import Ticket


@pytest.fixture
def setup(free_tier):
    return make_isp(free_tier)


def _pkg(isp, kind="hotspot", price=20):
    bw = Bandwidth.objects.create(isp=isp, name=f"bw{price}{kind}", download_kbps=5000, upload_kbps=2000)
    return Package.objects.create(isp=isp, kind=kind, name=f"P{price}", bandwidth=bw, price=Decimal(price),
                                  validity_value=1, validity_unit="hours")


def test_ticket_lifecycle_and_isolation(client, setup, free_tier):
    user, isp = setup
    sub = Subscriber.objects.create(isp=isp, kind="pppoe", username="grace", full_name="Grace")
    res = call(client, "post", "/tickets", user, {"title": "No internet since morning", "category": "no_internet",
                                                  "subscriber_id": str(sub.pk), "priority": "high"})
    assert res.status_code == 201, res.content
    tid = res.json()["id"]
    assert res.json()["subscriber"] == "Grace"
    t = call(client, "patch", f"/tickets/{tid}", user, {"status": "resolved", "note": "Replaced the cable"}).json()
    assert t["status"] == "resolved" and t["resolved_at"] and t["notes"][-1]["body"] == "Resolved: Replaced the cable"
    reopened = call(client, "patch", f"/tickets/{tid}", user, {"status": "open"}).json()
    assert reopened["resolved_at"] is None
    other, _ = make_isp(free_tier, email="b@other.co.ke", name="Other Net")
    assert call(client, "get", f"/tickets/{tid}", other).status_code == 404
    assert call(client, "post", "/tickets", other, {"title": "x x x", "subscriber_id": str(sub.pk)}).status_code == 400


def test_ticket_list_pages_with_flat_query_count(client, setup):
    user, isp = setup

    def page(**kw):
        qs = "&".join(f"{k}={v}" for k, v in kw.items())
        with CaptureQueriesContext(connection) as ctx:
            res = call(client, "get", f"/tickets?{qs}", user)
        assert res.status_code == 200, res.content
        return res.json(), len(ctx.captured_queries)

    sub = Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="02:00:00:00:00:01")
    Ticket.objects.create(isp=isp, title="one", subscriber=sub)
    _, one = page(limit=10)
    Ticket.objects.bulk_create([Ticket(isp=isp, title=f"t{i}", subscriber=sub) for i in range(14)])
    first, many = page(limit=10)
    assert many == one and len(first["items"]) == 10 and first["next"]
    rest, _ = page(limit=10, before=first["next"])
    assert len(rest["items"]) == 5 and rest["next"] is None


def test_payments_numbers(setup):
    _, isp = setup
    now = timezone.now()
    pkg = _pkg(isp)
    sub = Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="02:00:00:00:00:02")
    for src, price in (("payment", 20), ("payment", 20), ("voucher", 50)):
        Subscription.objects.create(isp=isp, subscriber=sub, package=pkg, package_name=pkg.name, price=Decimal(price),
                                    starts_at=now - timedelta(hours=1), expires_at=now, source=src)
    for status, code in (("paid", "0"), ("paid", "0"), ("failed", "1032"), ("failed", "1032"), ("failed", "2001")):
        MpesaTransaction.objects.create(isp=isp, purpose="subscriber", phone="254712345678", amount=Decimal(20),
                                        status=status, result_code=code, fulfilled_at=now if status == "paid" else None)
    d = payments_for(isp.pk, 7)
    assert d["revenue"]["total"] == "90.00" and d["revenue"]["vouchers"] == "50.00" and d["revenue"]["sales"] == 3
    assert d["payments"]["paid"] == 2 and d["payments"]["success_rate"] == 40.0 and d["payments"]["collected"] == "40.00"
    assert d["failures"][0]["code"] == "1032" and d["failures"][0]["n"] == 2


def test_customer_numbers(setup):
    _, isp = setup
    now = timezone.now()
    Subscriber.objects.create(isp=isp, kind="pppoe", username="a", expires_at=now + timedelta(hours=5))
    Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="02:00:00:00:00:03", expires_at=now + timedelta(days=9))
    Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="02:00:00:00:00:04", expires_at=now - timedelta(days=2))
    Subscriber.objects.create(isp=isp, kind="pppoe", username="b")
    c = customers_for(isp.pk, 30)["counts"]
    assert (c["active"], c["active_pppoe"], c["expiring_24h"], c["lapsed_7d"], c["never"]) == (2, 1, 1, 1, 1)


def test_analytics_endpoints_over_http(client, setup):
    user, _ = setup
    for path in ("/analytics/payments?days=30", "/analytics/customers?days=7", "/tickets/stats", "/tickets/team/members"):
        res = call(client, "get", path, user)
        assert res.status_code == 200, (path, res.content)

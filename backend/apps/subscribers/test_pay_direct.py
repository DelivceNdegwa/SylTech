"""Hotspot customers paying the till/paybill themselves (no prompt): setup without a passkey, the sign-in page,
matching Safaricom's confirmation to the waiting customer, expiry, and the settings test."""
import json
from datetime import timedelta
from unittest import mock

import pytest
from django.utils import timezone

from apps.packages.models import Bandwidth, Package
from apps.payments import daraja
from apps.payments import services as payments
from apps.payments import tasks as pay_tasks
from apps.payments.models import MpesaConfig, MpesaTransaction
from apps.routers.models import Router
from apps.routers.tests import call, make_isp
from apps.subscribers.models import Subscriber

pytestmark = pytest.mark.django_db
API = "/api/v1"
MAC = "02:AA:BB:CC:DD:EE"


@pytest.fixture(autouse=True)
def _run_after_commit(monkeypatch):
    monkeypatch.setattr("django.db.transaction.on_commit", lambda fn, using=None, robust=False: fn())
    monkeypatch.setattr("apps.subscribers.services.queue_sync", mock.Mock())


def hotspot(free_tier, settings, client, *, kind, prompts=False):
    settings.PUBLIC_BASE_URL = "https://app.syltech.example"
    owner, isp = make_isp(free_tier)
    body = {"environment": "sandbox", "kind": kind, "use_prompts": prompts, "use_direct": True,
            "consumer_key": "a-realistic-key-value", "consumer_secret": "a-realistic-secret-value"}
    body.update({"till_number": "5551234"} if kind == "till" else {"shortcode": "600123"})
    res = call(client, "put", "/isp/payments/mpesa", owner, body)
    assert res.status_code == 200, res.content  # no passkey needed when prompts are off
    with mock.patch.object(daraja, "register_c2b"):
        payments.enable_c2b(isp)
    Router.objects.create(isp=isp, name="Tower", mode="hotspot", status="online", connection="direct",
                          host="10.0.0.1", api_password="x")
    bw = Bandwidth.objects.create(isp=isp, name="5M", download_kbps=5000, upload_kbps=2000)
    pkg = Package.objects.create(isp=isp, kind="hotspot", name="1 Hour", bandwidth=bw, price=20,
                                 validity_value=1, validity_unit="hours")
    return owner, isp, MpesaConfig.objects.get(isp=isp), pkg


def confirm(client, cfg, *, receipt, amount="20", account="", msisdn="f1e2d3c4" * 8):
    body = {"TransactionType": "Buy Goods" if cfg.kind == "till" else "Pay Bill", "TransID": receipt,
            "TransTime": "20261122101500", "TransAmount": amount, "BusinessShortCode": cfg.party_b,
            "BillRefNumber": account, "MSISDN": msisdn, "FirstName": "AMINA"}
    r = client.post(f"{API}/pay/c2b/{cfg.c2b_token}/confirm", json.dumps(body), content_type="application/json")
    assert r.status_code == 200


def start(client, isp, pkg, phone="0712345678"):
    res = client.post(f"{API}/portal/{isp.slug}/pay-direct", json.dumps({"mac": MAC, "phone": phone,
                                                                          "package_id": str(pkg.pk)}),
                      content_type="application/json")
    assert res.status_code == 202, res.content
    return res.json()


def status(client, isp, d):
    return client.get(f"{API}/portal/{isp.slug}/payments/{d['id']}?token={d['token']}").json()


def test_paybill_customer_pays_with_the_account_code_and_goes_online(client, free_tier, settings):
    owner, isp, cfg, pkg = hotspot(free_tier, settings, client, kind="paybill")
    page = client.get(f"{API}/portal/{isp.slug}").json()
    assert page["payments"] is True
    assert page["ways"] == {"prompt": False, "direct": {"kind": "paybill", "number": "600123"}}
    d = start(client, isp, pkg)
    assert d["kind"] == "paybill" and d["number"] == "600123" and len(d["account"]) == 6
    assert status(client, isp, d)["status"] == "awaiting"
    confirm(client, cfg, receipt="UKA1", account=d["account"].lower())  # typed in lower case: still matches
    s = status(client, isp, d)
    assert s["status"] == "paid" and s["online"] is True and s["package"] == "1 Hour"
    sub = Subscriber.objects.get(isp=isp, mac_address=MAC)
    assert sub.expires_at > timezone.now()
    paid = MpesaTransaction.objects.get(receipt="UKA1")  # one row carries the receipt: the customer's payment
    assert str(paid.pk) == d["id"] and paid.status == "paid"
    merged = MpesaTransaction.objects.get(purpose="c2b", meta__for_payment=d["id"])
    assert merged.status == "merged" and merged.receipt is None
    confirm(client, cfg, receipt="UKA1", account=d["account"])  # Safaricom retries: still recorded once
    assert MpesaTransaction.objects.filter(purpose="c2b").count() == 1
    # the STK endpoint refuses on a till/paybill-only hotspot
    body = json.dumps({"mac": MAC, "phone": "0712345678", "package_id": str(pkg.pk)})
    res = client.post(f"{API}/portal/{isp.slug}/buy", body, content_type="application/json")
    assert res.status_code == 400


def test_till_payment_matches_the_phone_given_or_the_only_waiting_amount(client, free_tier, settings):
    owner, isp, cfg, pkg = hotspot(free_tier, settings, client, kind="till")
    assert cfg.shortcode == "5551234"  # no store number given: the till itself
    d = start(client, isp, pkg, phone="0712345678")
    assert d["account"] == "" and d["number"] == "5551234"
    confirm(client, cfg, receipt="UKB1", msisdn="254799999999")  # someone else's 20 bob: not this customer
    assert status(client, isp, d)["status"] == "awaiting"
    confirm(client, cfg, receipt="UKB2", msisdn="254712345678")
    assert status(client, isp, d)["status"] == "paid"
    # Safaricom hiding the number: the only waiting payment of that amount
    other = start(client, isp, pkg, phone="0722000000")
    confirm(client, cfg, receipt="UKB3")
    assert status(client, isp, other)["status"] == "paid"


def test_too_little_or_too_late_never_activates(client, free_tier, settings):
    owner, isp, cfg, pkg = hotspot(free_tier, settings, client, kind="paybill")
    d = start(client, isp, pkg)
    confirm(client, cfg, receipt="UKC1", account=d["account"], amount="10")  # short: goes to Payments, not online
    assert status(client, isp, d)["status"] == "awaiting"
    MpesaTransaction.objects.filter(pk=d["id"]).update(created_at=timezone.now() - timedelta(minutes=31))
    pay_tasks.reconcile_prompts()
    s = status(client, isp, d)
    assert s["status"] == "failed" and "in time" in s["failure_reason"]


def test_settings_test_payment_is_simulated_in_sandbox_and_never_credited(client, free_tier, settings):
    owner, isp, cfg, pkg = hotspot(free_tier, settings, client, kind="paybill")
    with mock.patch.object(daraja, "_post", return_value={"ResponseCode": "0"}) as post:
        t = call(client, "post", "/isp/payments/c2b/test", owner).json()
    assert t["simulated"] is True and post.call_args.args[1] == "/mpesa/c2b/v1/simulate"
    assert post.call_args.args[2]["BillRefNumber"] == "SYLTECHTEST"
    confirm(client, cfg, receipt="UKD1", amount="1", account="SYLTECHTEST")  # what Safaricom then sends
    got = call(client, "get", f"/isp/payments/c2b/test?since={t['started_at'].replace('+', '%2B')}", owner).json()
    assert got["received"]["receipt"] == "UKD1" and got["received"]["test"] is True
    assert not MpesaTransaction.objects.get(receipt="UKD1").meta.get("needs_customer")

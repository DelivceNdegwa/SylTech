"""Paybill payments without a prompt (Daraja C2B): matching, credit, renewals, duplicates, assigning."""

import json
from datetime import timedelta
from decimal import Decimal
from unittest import mock

import pytest
from django.utils import timezone

from apps.payments import daraja
from apps.payments import services as payments
from apps.payments.models import MpesaTransaction
from apps.routers.models import Router
from apps.routers.tests import call, make_isp
from apps.subscribers.models import Subscriber

pytestmark = pytest.mark.django_db
API = "/api/v1"


@pytest.fixture(autouse=True)
def _run_after_commit(monkeypatch):
    """Fulfilment runs "after commit"; tests run inside one transaction, so run those callbacks at once."""
    monkeypatch.setattr("django.db.transaction.on_commit", lambda fn, using=None, robust=False: fn())


@pytest.fixture
def shop(free_tier, settings):
    from apps.packages.models import Bandwidth, Package

    settings.PUBLIC_BASE_URL = "https://app.syltech.example"
    user, isp = make_isp(free_tier)
    payments.save_config(isp=isp, data={"environment": "sandbox", "kind": "paybill", "shortcode": "600123"},
                         secrets=dict.fromkeys(("consumer_key", "consumer_secret", "passkey"), "a-realistic-value"))
    r = Router.objects.create(isp=isp, name="Tower", mode="both", status="online", connection="direct",
                              host="10.0.0.1", api_password="x")
    bw = Bandwidth.objects.create(isp=isp, name="5M", download_kbps=5000, upload_kbps=2000)
    home = Package.objects.create(isp=isp, kind="pppoe", name="Home 5M", bandwidth=bw, price=1500,
                                  validity_value=1, validity_unit="months")
    jane = Subscriber.objects.create(isp=isp, kind="pppoe", username="jane.w", full_name="Jane W", router=r,
                                     phone="254712345678", package=home,
                                     expires_at=timezone.now() + timedelta(days=2))
    with mock.patch.object(daraja, "register_c2b") as reg:
        cfg = payments.enable_c2b(isp)
    reg.assert_called_once()
    assert reg.call_args.kwargs["confirmation_url"].startswith("https://app.syltech.example/api/v1/pay/c2b/")
    return user, isp, cfg, jane, home


def pay(client, cfg, *, receipt="QKX12AB34C", amount="1500", account="jane.w"):
    body = {"TransactionType": "Pay Bill", "TransID": receipt, "TransTime": "20261117101500", "TransAmount": amount,
            "BusinessShortCode": "600123", "BillRefNumber": account, "MSISDN": "f1e2d3c4b5a6" * 5,
            "FirstName": "JANE", "LastName": "W"}
    r = client.post(f"{API}/pay/c2b/{cfg.c2b_token}/confirm", json.dumps(body), content_type="application/json")
    assert r.status_code == 200 and r.json()["ResultCode"] == 0
    return MpesaTransaction.objects.filter(receipt=receipt).first()


def test_safaricom_refuses_words_in_callback_addresses():
    with pytest.raises(daraja.DarajaError):
        daraja.register_c2b(mock.Mock(menu_number="600123"), confirmation_url="https://x.example/mpesa/confirm",
                            validation_url="https://x.example/v")


def test_a_full_payment_renews_from_the_end_of_the_current_period(client, shop):
    _, _, cfg, jane, _ = shop
    before = jane.expires_at
    tx = pay(client, cfg)
    jane.refresh_from_db()
    assert tx.status == "paid" and tx.purpose == "c2b" and tx.phone == ""  # the hashed MSISDN isn't kept as a phone
    assert jane.expires_at > before + timedelta(days=27) and jane.credit == 0
    assert tx.meta["renewed"] == 1 and tx.meta["payer"] == "JANE W"


def test_part_payments_build_credit_then_renew(client, shop):
    _, _, cfg, jane, _ = shop
    pay(client, cfg, receipt="R1", amount="1000")
    jane.refresh_from_db()
    assert jane.credit == Decimal("1000") and jane.subscriptions.count() == 0
    tx = pay(client, cfg, receipt="R2", amount="800", account="  JANE.W ")  # case and spaces don't matter
    jane.refresh_from_db()
    assert tx.meta["renewed"] == 1 and jane.credit == Decimal("300")


def test_paying_ahead_renews_several_times(client, shop):
    _, _, cfg, jane, _ = shop
    pay(client, cfg, receipt="R3", amount="4600")
    jane.refresh_from_db()
    assert jane.subscriptions.count() == 3 and jane.credit == Decimal("100")


def test_the_phone_on_the_account_works_as_the_account_number(client, shop):
    _, _, cfg, jane, _ = shop
    tx = pay(client, cfg, receipt="R4", account="0712 345 678")
    assert tx.meta["subscriber_id"] == str(jane.pk)


def test_safaricom_retries_count_once(client, shop):
    _, _, cfg, jane, _ = shop
    pay(client, cfg, receipt="R5")
    pay(client, cfg, receipt="R5")
    assert MpesaTransaction.objects.filter(receipt="R5").count() == 1
    assert jane.subscriptions.count() == 1


def test_unknown_token_or_junk_is_ignored(client, shop):
    r = client.post(f"{API}/pay/c2b/not-a-token/confirm", json.dumps({"TransID": "X", "TransAmount": "10"}),
                    content_type="application/json")
    assert r.status_code == 200 and not MpesaTransaction.objects.filter(receipt="X").exists()


def test_unmatched_payments_wait_and_can_be_assigned(client, shop):
    user, isp, cfg, jane, _ = shop
    tx = pay(client, cfg, receipt="R6", account="jaen")
    assert tx.meta["needs_customer"] is True
    page = call(client, "get", "/isp/payments/transactions?needs_customer=true", user).json()
    assert page["summary"]["needs_customer"] == 1 and page["items"][0]["paybill"]["account"] == "jaen"
    r = call(client, "post", f"/isp/payments/transactions/{tx.pk}/assign", user, {"subscriber_id": str(jane.pk)})
    assert r.status_code == 200
    jane.refresh_from_db()
    assert jane.subscriptions.count() == 1
    again = call(client, "post", f"/isp/payments/transactions/{tx.pk}/assign", user, {"subscriber_id": str(jane.pk)})
    assert again.status_code == 400  # can't be used twice
    assert call(client, "get", "/isp/payments/transactions?needs_customer=true", user).json()["total"] == 0


def test_subscriber_page_shows_credit_and_how_to_pay(client, shop):
    user, _, cfg, jane, _ = shop
    pay(client, cfg, receipt="R7", amount="200")
    d = call(client, "get", f"/subscribers/{jane.pk}", user).json()
    assert Decimal(d["credit"]) == Decimal("200")
    assert d["paybill"] == {"number": "600123", "kind": "paybill", "account": "jane.w"}

"""ISPs paying their Syltech invoices at Syltech's own till/paybill from the M-Pesa menu: the invoice number as
the paybill account, a waiting "pay at till" request matched by phone, and staff assigning what matched nothing."""
import json
from decimal import Decimal
from unittest import mock

import pytest

from apps.billing import services as billing
from apps.billing.models import Invoice
from apps.payments import daraja
from apps.payments import services as payments
from apps.payments.models import MpesaConfig, MpesaTransaction
from apps.routers.tests import call, make_isp

pytestmark = pytest.mark.django_db
API = "/api/v1"


@pytest.fixture(autouse=True)
def _run_after_commit(monkeypatch):
    monkeypatch.setattr("django.db.transaction.on_commit", lambda fn, using=None, robust=False: fn())


def syltech_number(client, platform_admin, settings, kind):
    settings.PUBLIC_BASE_URL = "https://app.syltech.example"
    body = {"environment": "sandbox", "kind": kind, "use_prompts": False, "use_direct": True,
            "consumer_key": "a-realistic-key-value", "consumer_secret": "a-realistic-secret-value"}
    body.update({"till_number": "5559876"} if kind == "till" else {"shortcode": "600999"})
    assert call(client, "put", "/platform/payments/mpesa", platform_admin, body).status_code == 200
    with mock.patch.object(daraja, "register_c2b"):
        assert call(client, "post", "/platform/payments/c2b", platform_admin).status_code == 200
    return MpesaConfig.objects.get(isp__isnull=True)


def due_invoice(isp, amount="1500"):
    inv = billing.current_invoice(isp)
    Invoice.objects.filter(pk=inv.pk).update(status=Invoice.Status.DUE, amount=Decimal(amount))
    inv.refresh_from_db()
    return inv


def confirm(client, cfg, *, receipt, amount, account="", msisdn="f1e2d3c4" * 8):
    body = {"TransactionType": "Pay Bill", "TransID": receipt, "TransTime": "20261122101500", "TransAmount": amount,
            "BusinessShortCode": cfg.party_b, "BillRefNumber": account, "MSISDN": msisdn, "FirstName": "AMINA"}
    r = client.post(f"{API}/pay/c2b/{cfg.c2b_token}/confirm", json.dumps(body), content_type="application/json")
    assert r.status_code == 200


def test_paybill_with_the_invoice_number_pays_the_invoice(client, platform_admin, free_tier, settings):
    cfg = syltech_number(client, platform_admin, settings, "paybill")
    owner, isp = make_isp(free_tier)
    inv = due_invoice(isp)
    ways = call(client, "get", "/isp/billing", owner).json()["ways"]
    assert ways == {"prompt": False, "direct": {"kind": "paybill", "number": "600999"}}
    confirm(client, cfg, receipt="SYL1AAA001", amount="1500", account=inv.number.lower())  # dashes, any case
    inv.refresh_from_db()
    assert inv.status == Invoice.Status.PAID and inv.amount_paid == Decimal("1500")
    confirm(client, cfg, receipt="SYL1AAA001", amount="1500", account=inv.number)  # Safaricom retries: once
    inv.refresh_from_db()
    assert inv.amount_paid == Decimal("1500")


def test_till_payment_announced_on_the_invoice_is_matched_by_phone(client, platform_admin, free_tier, settings):
    cfg = syltech_number(client, platform_admin, settings, "till")
    owner, isp = make_isp(free_tier)
    inv = due_invoice(isp, "800")
    res = call(client, "post", f"/isp/billing/invoices/{inv.pk}/pay-direct", owner, {"phone": "0712345678"})
    assert res.status_code == 202, res.content
    d = res.json()
    assert d["kind"] == "till" and d["number"] == "5559876" and d["account"] == ""
    assert call(client, "get", f"/isp/billing/payments/{d['id']}", owner).json()["status"] == "awaiting"
    confirm(client, cfg, receipt="SYL2BBB002", amount="1000", msisdn="254712345678")  # paid a bit more
    assert call(client, "get", f"/isp/billing/payments/{d['id']}", owner).json()["status"] == "paid"
    inv.refresh_from_db()
    assert inv.status == Invoice.Status.PAID and inv.amount_paid == Decimal("1000")  # what arrived is recorded


def test_unmatched_payments_wait_for_staff_and_tests_are_never_credited(client, platform_admin, free_tier, settings):
    cfg = syltech_number(client, platform_admin, settings, "paybill")
    _, isp = make_isp(free_tier)
    inv = due_invoice(isp, "500")
    confirm(client, cfg, receipt="SYL3CCC003", amount="1", account="SYLTECHTEST")
    confirm(client, cfg, receipt="SYL3CCC004", amount="500", account="kahawa")
    rows = call(client, "get", "/platform/billing/unmatched", platform_admin).json()
    assert [r["receipt"] for r in rows] == ["SYL3CCC004"]  # the test payment isn't waiting for anyone
    res = call(client, "post", f"/platform/billing/unmatched/{rows[0]['id']}/assign", platform_admin,
               {"invoice_id": str(inv.pk)})
    assert res.status_code == 200 and res.json()["status"] == "paid"
    assert call(client, "get", "/platform/billing/unmatched", platform_admin).json() == []
    assert MpesaTransaction.objects.get(receipt="SYL3CCC003").meta["test"] is True
    assert payments.payment_ways(None)["direct"] == {"kind": "paybill", "number": "600999"}


def test_registering_tries_both_safaricom_versions_and_explains_the_sandbox_shortcode():
    cfg = mock.Mock(menu_number="174379", environment="sandbox")
    seen = []

    def post(_cfg, path, payload):
        seen.append(path)
        raise daraja.DarajaError("Service is currently unreachable. Please try again later.")

    with mock.patch.object(daraja, "_post", side_effect=post), pytest.raises(daraja.DarajaError) as err:
        daraja.register_c2b(cfg, confirmation_url="https://x.example/pay/c2b/t/confirm",
                            validation_url="https://x.example/pay/c2b/t/validate")
    assert seen == ["/mpesa/c2b/v1/registerurl", "/mpesa/c2b/v2/registerurl"] and "600xxx" in err.value.message
    seen.clear()
    with mock.patch.object(daraja, "_post", side_effect=[daraja.DarajaError("nope"), {"ResponseCode": "0"}]) as p:
        daraja.register_c2b(mock.Mock(menu_number="600999", environment="production"),
                            confirmation_url="https://x.example/a", validation_url="https://x.example/b")
    assert [c.args[1] for c in p.call_args_list] == ["/mpesa/c2b/v2/registerurl", "/mpesa/c2b/v1/registerurl"]


def test_sandbox_turns_on_when_safaricom_is_down_and_tests_with_a_pretend_payment(client, platform_admin, settings):
    settings.PUBLIC_BASE_URL = "https://app.syltech.example"
    body = {"environment": "sandbox", "kind": "paybill", "use_prompts": False, "use_direct": True,
            "consumer_key": "a-realistic-key-value", "consumer_secret": "a-realistic-secret-value",
            "shortcode": "174379"}
    assert call(client, "put", "/platform/payments/mpesa", platform_admin, body).status_code == 200
    down = daraja.DarajaError("Service is currently unreachable. Please try again later.")
    with mock.patch.object(daraja, "register_c2b", side_effect=down):
        assert call(client, "post", "/platform/payments/c2b", platform_admin).status_code == 200
    cfg = MpesaConfig.objects.get(isp__isnull=True)
    assert cfg.c2b_registered_at and cfg.c2b_error.startswith("Sandbox:")
    with mock.patch.object(daraja, "c2b_simulate") as sim:
        r = call(client, "post", "/platform/payments/c2b/test", platform_admin).json()
    assert not sim.called and r["simulated"] and "Syltech sent" in r["instructions"]
    got = call(client, "get", f"/platform/payments/c2b/test?since={r['started_at']}".replace("+", "%2B"),
               platform_admin).json()["received"]
    assert got["amount"] == "1.00" and got["receipt"].startswith("SYLT")
    cfg.environment = MpesaConfig.Environment.PRODUCTION
    cfg.save(update_fields=["environment"])
    with mock.patch.object(daraja, "register_c2b", side_effect=down):  # live numbers must really register
        assert call(client, "post", "/platform/payments/c2b", platform_admin).status_code == 400


def test_a_separate_menu_number_is_registered_shown_and_changing_it_needs_registering_again(
        client, platform_admin, free_tier, settings):
    settings.PUBLIC_BASE_URL = "https://app.syltech.example"
    body = {"environment": "sandbox", "kind": "paybill", "use_prompts": True, "use_direct": True,
            "consumer_key": "a-realistic-key-value", "consumer_secret": "a-realistic-secret-value",
            "passkey": "a-realistic-passkey-value", "shortcode": "174379", "c2b_shortcode": "600981"}
    assert call(client, "put", "/platform/payments/mpesa", platform_admin, body).status_code == 200
    with mock.patch.object(daraja, "_post", return_value={"ResponseCode": "0"}) as post:
        assert call(client, "post", "/platform/payments/c2b", platform_admin).status_code == 200
    assert post.call_args.args[2]["ShortCode"] == "600981"
    cfg = MpesaConfig.objects.get(isp__isnull=True)
    assert cfg.c2b_registered_at and cfg.party_b == "174379"  # prompts still use 174379
    owner, isp = make_isp(free_tier)
    assert call(client, "get", "/isp/billing", owner).json()["ways"]["direct"]["number"] == "600981"
    body = {k: v for k, v in body.items() if k not in ("consumer_key", "consumer_secret", "passkey")}
    assert call(client, "put", "/platform/payments/mpesa", platform_admin,
                {**body, "c2b_shortcode": "600982"}).status_code == 200
    cfg.refresh_from_db()
    assert cfg.c2b_registered_at is None  # Safaricom only knows the old number

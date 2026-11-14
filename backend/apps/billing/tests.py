from datetime import date, timedelta
from decimal import Decimal
from unittest import mock

import pytest

from apps.billing import services
from apps.billing.models import Invoice, InvoiceEntry
from apps.payments import services as pay
from apps.payments import tasks as pay_tasks
from apps.payments.models import MpesaTransaction
from apps.routers.tests import call, make_isp
from apps.tenancy.tests import _customers

ADMIN_KEYS = {"consumer_key": "k" * 10, "consumer_secret": "s" * 10, "passkey": "p" * 10}


@pytest.fixture
def billed(free_tier, demo_tariff, monkeypatch):
    monkeypatch.setattr(pay_tasks.send_prompt, "delay", mock.Mock())
    user, isp = make_isp(free_tier)
    _customers(isp, pppoe=3, hotspot=2)
    pay.save_config(isp=None, data={"environment": "sandbox", "kind": "paybill", "shortcode": "600000"},
                    secrets=ADMIN_KEYS)  # Syltech's own account
    return user, isp


def _pay(tx, amount=None, receipt="SYLRC1"):
    from contextlib import contextmanager

    @contextmanager
    def hooks():
        with mock.patch("django.db.transaction.on_commit", side_effect=lambda fn, *a, **k: fn()):
            yield

    MpesaTransaction.objects.filter(pk=tx.pk).update(status="prompted", checkout_request_id=f"ws_{receipt}")
    with hooks():
        return pay.apply_result(tx.pk, code="0", desc="", meta={"MpesaReceiptNumber": receipt,
                                                                "Amount": amount if amount is not None else tx.charge})


@pytest.mark.django_db
def test_accrues_then_closes_with_both_tariffs(billed):
    _, isp = billed
    inv = services.current_invoice(isp)
    assert inv.status == "accruing" and (inv.pppoe_count, inv.hotspot_count) == (3, 2)
    assert inv.amount == Decimal("800.00") and inv.number.startswith("SYL-")
    next_month = inv.period_end + timedelta(days=1)
    assert services.roll(next_month) == {"opened": 1, "closed": 1}
    inv.refresh_from_db()
    assert inv.status == "due" and inv.closed_at and inv.due_date == inv.period_end + timedelta(days=7)
    assert inv.entries.get().to_status == "due"
    assert services.roll(next_month) == {"opened": 0, "closed": 0}  # idempotent


@pytest.mark.django_db
def test_isp_pays_by_mpesa_partial_then_full_and_failure_reason(client, billed):
    user, isp = billed
    inv = services.close(services.current_invoice(isp))
    res = call(client, "post", f"/isp/billing/invoices/{inv.pk}/pay", user, {"phone": "0712345678"})
    assert res.status_code == 202
    tx = MpesaTransaction.objects.get(pk=res.json()["id"])
    assert tx.isp_id is None and tx.purpose == "isp_invoice" and tx.amount == Decimal("800.00")  # into Syltech's account
    # a failed attempt marks the invoice failed with the reason
    MpesaTransaction.objects.filter(pk=tx.pk).update(status="prompted", checkout_request_id="ws_F")
    with mock.patch("django.db.transaction.on_commit", side_effect=lambda fn, *a, **k: fn()):
        pay.apply_result(tx.pk, code="2001", desc="wrong pin")
    inv.refresh_from_db()
    assert inv.status == "failed" and inv.status_reason == "Wrong M-Pesa PIN."
    # partial payment (customer paid less), then the rest
    tx2 = services.start_payment(inv, phone="254712345678", amount=Decimal("300"))
    _pay(tx2, receipt="SYLRC2")
    inv.refresh_from_db()
    assert inv.status == "partially_paid" and inv.amount_paid == Decimal("300") and inv.balance == Decimal("500")
    tx3 = services.start_payment(inv, phone="254712345678")
    assert tx3.amount == Decimal("500.00")
    _pay(tx3, receipt="SYLRC3")
    inv.refresh_from_db()
    assert inv.status == "paid" and inv.paid_at
    detail = call(client, "get", f"/isp/billing/invoices/{inv.pk}", user).json()
    kinds = [e["kind"] for e in detail["entries"]]
    assert kinds.count("payment") == 2 and "payment_failed" in kinds
    assert call(client, "get", f"/isp/billing/payments/{tx3.pk}", user).json()["status"] == "paid"
    other, _ = make_isp(isp.tier, email="o@o.co.ke", name="Other")
    assert call(client, "get", f"/isp/billing/invoices/{inv.pk}", other).status_code == 404
    assert call(client, "get", f"/isp/billing/payments/{tx3.pk}", other).status_code == 404


@pytest.mark.django_db
def test_admin_override_manual_payment_and_reversal(client, billed, platform_admin):
    _, isp = billed
    inv = services.close(services.current_invoice(isp))
    base = f"/platform/billing/invoices/{inv.pk}"
    assert call(client, "post", f"{base}/status", platform_admin, {"status": "paid", "reason": ""}).status_code == 422
    body = call(client, "post", f"{base}/payments", platform_admin,
                {"amount": "800", "method": "bank", "reference": "EQ-77812"}).json()
    assert body["status"] == "paid" and body["entries"][0]["reversible"] is True
    entry_id = body["entries"][0]["id"]
    body = call(client, "post", f"/platform/billing/entries/{entry_id}/reverse", platform_admin,
                {"reason": "Bank transfer bounced"}).json()
    assert body["status"] == "due" and Decimal(body["amount_paid"]) == 0
    assert call(client, "post", f"/platform/billing/entries/{entry_id}/reverse", platform_admin,
                {"reason": "again"}).status_code == 400  # only once
    body = call(client, "post", f"{base}/status", platform_admin,
                {"status": "reversed", "reason": "Billed in error: ISP was on a free month"}).json()
    assert body["status"] == "reversed" and body["status_reason"].startswith("Billed in error")
    assert InvoiceEntry.objects.filter(invoice=inv, kind="status", to_status="reversed").exists()
    page = call(client, "get", "/platform/billing/invoices", platform_admin).json()
    assert page["total"] == 1 and "outstanding" in page["summary"]


@pytest.mark.django_db
def test_isp_billing_overview(client, billed):
    user, isp = billed
    body = call(client, "get", "/isp/billing", user).json()
    assert body["current"]["status"] == "accruing" and Decimal(body["current"]["amount"]) == 800
    assert body["invoices"] == [] and Decimal(body["outstanding"]) == 0
    old = Invoice.objects.create(isp=isp, number="SYL-2026-01-0001", period_start=date(2026, 1, 1),
                                 period_end=date(2026, 1, 31), due_date=date(2026, 2, 7), status="due",
                                 amount=Decimal("500"))
    body = call(client, "get", "/isp/billing", user).json()
    assert Decimal(body["outstanding"]) == 500 and body["invoices"][0]["overdue"] is True
    assert body["invoices"][0]["number"] == old.number

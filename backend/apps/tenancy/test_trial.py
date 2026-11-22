"""The free trial: new ISPs get one (platform default, or what staff set); unpaid ISPs are locked when it ends."""
import json
from datetime import timedelta
from decimal import Decimal
from unittest import mock

import pytest
from django.utils import timezone

from apps.billing import services as billing
from apps.billing.models import Invoice
from apps.content.models import Directory
from apps.routers.tests import call
from apps.tenancy import services
from apps.tenancy.models import ISP

pytestmark = pytest.mark.django_db
API = "/api/v1"
SIGNUP = {"isp_name": "Juja Net", "owner_name": "Owner", "email": "o@juja.co.ke", "phone": "0712345679",
          "password": "Str0ng-pass-2026"}


def _owner(isp):
    return isp.owner


def test_signup_gets_the_platform_trial_and_is_locked_when_it_ends(client, free_tier):
    Directory.objects.update_or_create(pk=1, defaults={"trial_minutes": 2})
    res = client.post(f"{API}/auth/register-isp", json.dumps(SIGNUP), content_type="application/json")
    assert res.status_code == 201, res.content
    isp = ISP.objects.get(name="Juja Net")
    assert isp.paid_at is None and timedelta(minutes=1) < isp.trial_ends_at - timezone.now() <= timedelta(minutes=2)
    owner = isp.owner
    assert call(client, "get", "/subscribers", owner).status_code == 200

    ISP.objects.filter(pk=isp.pk).update(trial_ends_at=timezone.now() - timedelta(seconds=1))
    blocked = call(client, "get", "/subscribers", owner)
    assert blocked.status_code == 403 and blocked.json()["error"]["code"] == "trial_ended"
    me = call(client, "get", "/isp/current", owner)  # still sees who they are, and can pay
    assert me.status_code == 200 and me.json()["trial"]["over"] is True
    assert call(client, "get", "/isp/billing/invoices", owner).status_code != 403

    assert services.lock_ended_trials() == 1
    isp.refresh_from_db()
    assert isp.status == ISP.Status.EXPIRED  # off the map and the hotspot page
    assert client.get(f"{API}/portal/{isp.slug}").status_code == 404

    inv = billing.current_invoice(isp)
    Invoice.objects.filter(pk=inv.pk).update(status=Invoice.Status.DUE, amount=Decimal("500"))
    billing.record_payment(inv, amount=Decimal("500"), method="cash")  # the first payment ends the trial
    isp.refresh_from_db()
    assert isp.paid_at and isp.status == ISP.Status.ACTIVE
    assert call(client, "get", "/subscribers", owner).status_code == 200


def test_staff_add_paid_or_with_their_own_trial_then_mark_paid_or_extend(client, platform_admin, free_tier):
    base = {"owner_name": "Amina", "phone": "0712 345 678"}
    paid = call(client, "post", "/platform/isps", platform_admin,
                {**base, "isp_name": "Paid Net", "email": "a@paid.co.ke", "paid": True}).json()["isp"]
    assert paid["paid_at"] and paid["trial_ends_at"] is None

    trial = call(client, "post", "/platform/isps", platform_admin,
                 {**base, "isp_name": "Trial Net", "email": "a@trial.co.ke", "trial_minutes": 30}).json()["isp"]
    isp = ISP.objects.get(pk=trial["id"])
    assert isp.paid_at is None and timedelta(minutes=29) < isp.trial_ends_at - timezone.now() <= timedelta(minutes=30)

    ISP.objects.filter(pk=isp.pk).update(trial_ends_at=timezone.now() - timedelta(minutes=1))
    services.lock_ended_trials()
    later = (timezone.now() + timedelta(days=2)).isoformat()
    row = call(client, "patch", f"/platform/isps/{isp.pk}", platform_admin, {"trial_ends_at": later}).json()
    assert row["status"] == "active" and row["trial_over"] is False  # extending lifts the lock

    row = call(client, "patch", f"/platform/isps/{isp.pk}", platform_admin, {"paid": True}).json()
    assert row["paid_at"] and row["trial_over"] is False


def test_trial_length_is_a_platform_setting_and_zero_means_no_trial(client, platform_admin, free_tier):
    got = call(client, "get", "/platform/content/directory", platform_admin).json()
    assert got["trial_minutes"] == 5 * 24 * 60 and got["open_signup"] is True
    call(client, "put", "/platform/content/directory", platform_admin, {"trial_minutes": 0})
    assert call(client, "get", "/platform/content/directory", platform_admin).json()["open_signup"] is True  # untouched
    client.post(f"{API}/auth/register-isp", json.dumps(SIGNUP), content_type="application/json")
    assert ISP.objects.get(name="Juja Net").trial_ends_at is None


def test_a_trial_isp_can_pay_this_months_bill_early_and_it_counts_at_month_end(free_tier):
    from apps.routers.tests import make_isp

    _, isp = make_isp(free_tier)
    ISP.objects.filter(pk=isp.pk).update(trial_ends_at=timezone.now() - timedelta(minutes=1))
    isp.refresh_from_db()
    inv = billing.current_invoice(isp)
    Invoice.objects.filter(pk=inv.pk).update(amount=Decimal("300"))
    inv.refresh_from_db()
    assert inv.status == Invoice.Status.ACCRUING and billing.payable(inv)
    billing.record_payment(inv, amount=Decimal("300"), method="cash")
    inv.refresh_from_db()
    isp.refresh_from_db()
    assert inv.status == Invoice.Status.ACCRUING and isp.paid_at and not isp.trial_over
    assert not billing.payable(inv)  # paid ISPs pay at month end as usual
    with mock.patch.object(billing, "_price"):  # month closes at the same amount
        billing.close(inv)
    inv.refresh_from_db()
    assert inv.status == Invoice.Status.PAID

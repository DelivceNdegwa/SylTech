import json
from datetime import timedelta
from unittest import mock

import pytest
from django.core import mail as outbox
from django.utils import timezone

from apps.accounts.models import User
from apps.mail.models import Email
from apps.notifications.services import notify
from apps.routers.tests import call, make_isp
from apps.tenancy.models import Membership

pytestmark = pytest.mark.django_db
API = "/api/v1"


@pytest.fixture(autouse=True)
def _now(monkeypatch):
    """Run after-commit work and the delivery task at once (tests run inside one transaction, no broker)."""
    monkeypatch.setattr("django.db.transaction.on_commit", lambda fn, using=None, robust=False: fn())
    from apps.mail import tasks

    monkeypatch.setattr(tasks.deliver, "delay", lambda pk: tasks.deliver.run(pk))


@pytest.fixture
def team(free_tier):
    owner, isp = make_isp(free_tier)
    def add(email, role):
        u = User.objects.create_user(email=email, password="Str0ng-pass-2026", full_name=role.title())
        Membership.objects.create(user=u, isp=isp, role=role)
        return u
    return owner, isp, add("tech@kahawa.co.ke", "technician"), add("money@kahawa.co.ke", "finance")


def to(kind):
    return sorted(Email.objects.filter(kind=kind).values_list("to", flat=True))


def test_alerts_go_to_the_roles_they_concern(team):
    owner, isp, tech, fin = team
    notify(isp.pk, kind="router_down", severity="high", title="Tower is down", body="Kahawa: not answering",
           link="/routers/1")
    assert to("router_down") == sorted([owner.email, tech.email])
    sent = outbox.outbox[-1]
    assert "Tower is down" in sent.subject and "http://localhost:8088/routers/1" in sent.body
    notify(isp.pk, kind="invoice_due", title="Invoice ready", body="KES 500")
    assert to("invoice_due") == sorted([owner.email, fin.email])


def test_small_blips_and_switched_off_alerts_dont_email(client, team):
    owner, isp, *_ = team
    notify(isp.pk, kind="router_down", severity="low", title="Blip")
    notify(isp.pk, kind="router_up", title="Back")  # off by default
    assert not Email.objects.exists()
    r = call(client, "put", "/notifications/prefs", owner, {"email": {"router_up": True, "broadcast_done": False}})
    assert r.status_code == 200
    assert {e["key"]: e["email"] for e in r.json()["events"]}["router_up"] is True
    notify(isp.pk, kind="router_up", title="Back again")
    notify(isp.pk, kind="broadcast_done", title="Sent")
    assert to("router_up") and not to("broadcast_done")


def test_only_managers_change_preferences_but_everyone_reads_the_bell(client, team):
    owner, isp, tech, _ = team
    assert call(client, "put", "/notifications/prefs", tech, {"email": {"router_up": True}}).status_code == 403
    assert call(client, "post", "/notifications/read", tech, {}).status_code in (200, 422)


def test_the_same_alert_is_emailed_once(team):
    from apps.mail import services as mail

    _, isp, tech, _ = team
    for _ in range(2):
        mail.send(to=tech.email, subject="x", title="x", lines=["y"], kind="t", dedupe="same")
    assert Email.objects.count() == 1


def test_customers_with_an_email_get_receipts_without_sms(team):
    from apps.sms import services as sms
    from apps.subscribers.models import Subscriber

    _, isp, *_ = team
    sub = Subscriber.objects.create(isp=isp, kind="pppoe", username="jane", full_name="Jane W", email="jane@mail.example",
                                    expires_at=timezone.now() + timedelta(days=30))
    sms.send_action(sub, "payment_received", dedupe="pay:1", amount="1,500", receipt="QKX1")
    e = Email.objects.get(kind="customer_payment_received")
    assert e.to == "jane@mail.example" and "Kahawa Net" in e.subject and "1,500" in e.text
    isp.notify_prefs = {"customer_email": False}
    isp.save()
    sms.send_action(sub, "payment_received", dedupe="pay:2", amount="1,500", receipt="QKX2")
    assert Email.objects.filter(kind="customer_payment_received").count() == 1


def test_forgot_and_reset_password(client, team):
    owner, *_ = team
    post = lambda path, body: client.post(API + path, json.dumps(body), content_type="application/json")  # noqa: E731
    assert post("/auth/password/forgot", {"email": "nobody@kahawa.co.ke"}).status_code == 200  # same answer
    assert not Email.objects.exists()
    assert post("/auth/password/forgot", {"email": owner.email}).status_code == 200
    e = Email.objects.get(kind="password_reset")
    token = e.text.split("/reset?t=")[1].split()[0]
    assert post("/platform-auth/password/reset", {"token": token, "password": "N3w-pass-2026!"}).status_code == 400
    r = post("/auth/password/reset", {"token": token, "password": "N3w-pass-2026!"})
    assert r.status_code == 200
    owner.refresh_from_db()
    assert owner.check_password("N3w-pass-2026!")
    assert post("/auth/password/reset", {"token": token, "password": "An0ther-pass-2026"}).status_code == 400  # once


def test_invitations_are_emailed(client, team, platform_admin):
    owner, isp, *_ = team
    isp.addons = {**isp.addons, "team": True}
    isp.save()
    r = call(client, "post", "/isp/team", owner, {"email": "sam@kahawa.co.ke", "full_name": "Sam K", "role": "support"})
    assert r.status_code == 201
    e = Email.objects.get(kind="invite", to="sam@kahawa.co.ke")
    assert f"/join?t={r.json()['token']}" in e.text and "Kahawa Net" in e.subject
    with mock.patch("apps.accounts.invites.send_invite_email") as send:
        call(client, "post", "/platform/staff", platform_admin, {"email": "n@syltech.example.com", "full_name": "Neema N",
                                                                 "role": "tech"})
    send.assert_called_once()


def test_closing_an_invoice_tells_finance(team, demo_tariff):
    from apps.billing import services as billing
    from apps.billing.models import Invoice

    owner, isp, _, fin = team
    last_month = (timezone.localdate().replace(day=1) - timedelta(days=1))
    inv = billing.current_invoice(isp, today=last_month)
    Invoice.objects.filter(pk=inv.pk).update(amount=500)
    with mock.patch("apps.billing.services._price", lambda inv, counts=None: setattr(inv, "amount", 500)):
        billing.close(inv)
    assert fin.email in to("invoice_due")

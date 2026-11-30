"""The customer's own account: signing in three ways, the dashboard, buying, vouchers and support."""

import re
from datetime import timedelta

import pytest
from django.utils import timezone

from apps.payments.models import MpesaTransaction
from apps.subscribers import services
from apps.subscribers.models import Subscriber, Voucher
from apps.support.models import Ticket

from .tests import _pay, paying, setup  # noqa: F401, F811 (fixtures)

pytestmark = pytest.mark.django_db
A = "/api/v1/customer"
J = "application/json"


def _post(client, path, body, token=None):
    kw = {"HTTP_AUTHORIZATION": f"Bearer {token}"} if token else {}
    return client.post(A + path, data=body, content_type=J, **kw)


def _get(client, path, token):
    return client.get(A + path, HTTP_AUTHORIZATION=f"Bearer {token}")


def _home(isp, r, home, **kw):
    s = Subscriber(isp=isp, kind="pppoe", username="jane.w", full_name="Jane Wanjiku", phone="254712345678",
                   router=r, package=home, expires_at=timezone.now() + timedelta(days=10), **kw)
    s.password = "pw-123456"
    s.save()
    return s


def test_sign_in_with_username_password_or_hotspot_code(client, setup):  # noqa: F811
    _, isp, r, home, hour = setup
    jane = _home(isp, r, home)
    dev = Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="AA:00:00:00:00:01", package=hour)
    assert client.get(f"{A}/{isp.slug}").json()["isp"]["name"] == isp.name

    assert _post(client, f"/{isp.slug}/sign-in", {"username": "jane.w"}).json()["error"]["code"] == "password_required"
    assert _post(client, f"/{isp.slug}/sign-in", {"username": "jane.w", "password": "nope"}).status_code == 400
    tok = _post(client, f"/{isp.slug}/sign-in", {"username": "JANE.W", "password": "pw-123456"}).json()["token"]
    body = _get(client, "/me/account", tok).json()
    assert body["name"] == "Jane Wanjiku" and [s["username"] for s in body["services"]] == ["jane.w"]

    code_tok = _post(client, f"/{isp.slug}/sign-in", {"username": dev.username.lower()}).json()["token"]
    assert [s["id"] for s in _get(client, "/me/account", code_tok).json()["services"]] == [str(dev.pk)]

    # a new password ends sessions that used the old one; no token, no account
    services.save(jane, password="new-pass-999")
    assert _get(client, "/me/account", tok).status_code == 401
    assert client.get(f"{A}/me/account").status_code == 401
    assert _get(client, "/me/account", "forged").status_code == 401


def test_sign_in_by_sms_code_covers_every_service_on_the_phone(client, setup, django_capture_on_commit_callbacks):  # noqa: F811
    from apps.sms import services as sms
    from apps.sms.models import Message
    from apps.sms.tests import celcom

    _, isp, r, home, hour = setup
    assert client.get(f"{A}/{isp.slug}").json()["sms_sign_in"] is False
    assert _post(client, f"/{isp.slug}/sms-code", {"phone": "0712345678"}).json()["error"]["code"] == "sms_off"
    isp.addons = {"sms": True}
    isp.save()
    sms.save_config(isp, provider=celcom(status="verified"), secrets={"api_key": "K" * 12, "partner_id": "P"},
                    sender_id="KAHAWA", enabled=True, system_alerts=False, alert_phone="")
    _home(isp, r, home)
    Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="AA:00:00:00:00:01", phone="254712345678")

    assert _post(client, f"/{isp.slug}/sms-code", {"phone": "0799000000"}).json()["sent"] is True  # nobody: no SMS
    assert not Message.objects.exists()
    _post(client, f"/{isp.slug}/sms-code", {"phone": "0712 345 678"})
    code = re.match(r"(\d{6})", Message.objects.get().body).group(1)
    wrong = "000000" if code != "000000" else "111111"
    verify = f"/{isp.slug}/sms-code/verify"
    assert _post(client, verify, {"phone": "0712345678", "code": wrong}).json()["error"]["code"] == "code_wrong"
    tok = _post(client, verify, {"phone": "0712345678", "code": code}).json()["token"]
    assert len(_get(client, "/me/account", tok).json()["services"]) == 2
    # used once
    assert _post(client, f"/{isp.slug}/sms-code/verify", {"phone": "0712345678", "code": code}).status_code == 400


def test_service_detail_buy_and_follow_payment(client, paying):  # noqa: F811
    _, isp, r, home, hour = paying
    jane = _home(isp, r, home)
    tok = _post(client, f"/{isp.slug}/sign-in", {"username": "jane.w", "password": "pw-123456"}).json()["token"]
    d = _get(client, f"/me/services/{jane.pk}", tok).json()
    assert d["service"]["package"]["name"] == "Home 5M" and d["online"] is False
    assert [p["name"] for p in d["packages"]] == ["Home 5M"]  # same kind only
    res = _post(client, f"/me/services/{jane.pk}/buy", {"package_id": str(home.pk), "phone": "0712345678"}, tok)
    assert res.status_code == 200, res.content
    tx = res.json()["id"]
    assert _get(client, f"/me/payments/{tx}", tok).json()["status"] == "queued"
    before = Subscriber.objects.get(pk=jane.pk).expires_at
    _pay(tx, receipt="QAC1234567")
    st = _get(client, f"/me/payments/{tx}", tok).json()
    assert st["status"] == "paid" and st["done"] is True
    assert Subscriber.objects.get(pk=jane.pk).expires_at > before
    hist = _get(client, f"/me/services/{jane.pk}", tok).json()["history"]
    assert hist[0]["receipt"] == "QAC1234567" and hist[0]["source"] == "payment"
    # someone else's service or payment: not found
    other = Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="AA:00:00:00:00:09")
    assert _get(client, f"/me/services/{other.pk}", tok).status_code == 404
    otx = MpesaTransaction.objects.create(isp=isp, purpose="subscriber", phone="254700000000", amount=1,
                                          meta={"subscriber_id": str(other.pk)})
    assert _get(client, f"/me/payments/{otx.pk}", tok).status_code == 404


def test_vouchers_given_to_my_phone_and_used(client, setup):  # noqa: F811
    _, isp, r, home, hour = setup
    isp.addons = {"vouchers": True}
    isp.save()
    dev = Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="AA:00:00:00:00:01", phone="254712345678")
    mine = services.create_batch(isp=isp, package=hour, count=1, name="x", purpose="goodwill", issued_to="0712 345678")
    services.create_batch(isp=isp, package=hour, count=1, name="y", purpose="cash", issued_to="0799 000000")
    code = Voucher.objects.get(batch=mine).code
    tok = _post(client, f"/{isp.slug}/sign-in", {"username": dev.username}).json()["token"]
    v = _get(client, "/me/vouchers", tok).json()
    assert [x["code"] for x in v["available"]] == [code] and v["used"] == []
    res = _post(client, f"/me/services/{dev.pk}/voucher", {"code": code}, tok)
    assert res.status_code == 200 and res.json()["package"] == "1 Hour"
    v = _get(client, "/me/vouchers", tok).json()
    assert v["available"] == [] and v["used"][0]["code"] == code and v["used"][0]["used_on"] == dev.username


def test_contact_support_opens_a_ticket_for_the_isp(client, setup):  # noqa: F811
    from apps.notifications.models import Notification

    _, isp, r, home, hour = setup
    jane = _home(isp, r, home)
    tok = _post(client, f"/{isp.slug}/sign-in", {"username": "jane.w", "password": "pw-123456"}).json()["token"]
    body = {"service_id": str(jane.pk), "category": "no_internet", "description": "Red light on the router since 8am"}
    res = _post(client, "/me/tickets", body, tok)
    assert res.status_code == 200 and res.json()["status"] == "open"
    t = Ticket.objects.get()
    assert t.subscriber_id == jane.pk and t.contact == "254712345678" and t.router_id == r.pk
    assert Notification.objects.filter(isp=isp, kind="customer_ticket").exists()
    assert _post(client, "/me/tickets", body, tok).json()["error"]["code"] == "duplicate"
    assert [x["id"] for x in _get(client, "/me/tickets", tok).json()] == [t.pk]

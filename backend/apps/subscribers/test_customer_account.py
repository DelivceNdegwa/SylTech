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


def _sms_on(on=True):
    from apps.security.services import settings_row

    s = settings_row()
    s.customer_sms_sign_in = on
    s.save()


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
    _sms_on()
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


# ---- /account: signing in without naming the provider -------------------------------------------------------

def _second_isp(free_tier):
    from apps.routers.models import Router
    from apps.routers.tests import make_isp

    _, other = make_isp(free_tier, email="owner@mtaa.co.ke", name="Mtaa Fibre")
    r2 = Router.objects.create(isp=other, name="Mast", mode="both", status="online", connection="direct",
                               host="10.0.0.2", api_password="x")
    return other, r2


def test_sign_in_anywhere_finds_the_provider(client, setup, free_tier):  # noqa: F811
    _, isp, r, home, hour = setup
    other, _ = _second_isp(free_tier)
    _home(isp, r, home)
    wifi = Subscriber.objects.create(isp=other, kind="hotspot", mac_address="AA:00:00:00:00:02")

    assert _post(client, "/sign-in", {"username": "jane.w"}).json()["error"]["code"] == "password_required"
    assert _post(client, "/sign-in", {"username": "jane.w", "password": "nope"}).status_code == 400
    acc = _post(client, "/sign-in", {"username": "jane.w", "password": "pw-123456"}).json()["accounts"]
    assert [a["isp"]["slug"] for a in acc] == [isp.slug]
    assert _get(client, "/me/account", acc[0]["token"]).json()["name"] == "Jane Wanjiku"

    acc = _post(client, "/sign-in", {"username": wifi.username.lower()}).json()["accounts"]
    assert [a["isp"]["slug"] for a in acc] == [other.slug]


def test_a_home_username_never_opens_someone_elses_wifi_code(client, setup, free_tier):  # noqa: F811
    _, isp, r, home, hour = setup
    other, _ = _second_isp(free_tier)
    wifi = Subscriber.objects.create(isp=other, kind="hotspot", mac_address="AA:00:00:00:00:02")
    s = Subscriber(isp=isp, kind="pppoe", username=wifi.username, router=r, package=home)
    s.password = "secret-99"
    s.save()
    # the same text is a home username at one provider and a Wi-Fi code at another: the password is required
    assert _post(client, "/sign-in", {"username": wifi.username}).json()["error"]["code"] == "password_required"
    acc = _post(client, "/sign-in", {"username": wifi.username, "password": "secret-99"}).json()["accounts"]
    assert [a["isp"]["slug"] for a in acc] == [isp.slug]
    # the Wi-Fi customer types the code again as the password
    acc = _post(client, "/sign-in", {"username": wifi.username, "password": wifi.username.lower()}).json()["accounts"]
    assert [a["isp"]["slug"] for a in acc] == [other.slug]


def test_sms_sign_in_anywhere_covers_every_provider(client, setup, free_tier):  # noqa: F811
    from apps.sms import services as sms
    from apps.sms.models import Message
    from apps.sms.tests import celcom

    _, isp, r, home, hour = setup
    other, _ = _second_isp(free_tier)
    _sms_on()
    assert _post(client, "/sms-code", {"phone": "0712345678"}).json()["sent"] is True  # nobody has SMS: no text
    assert not Message.objects.exists()
    _home(isp, r, home)
    Subscriber.objects.create(isp=other, kind="hotspot", mac_address="AA:00:00:00:00:02", phone="254712345678")
    other.addons = {"sms": True}
    other.save()
    sms.save_config(other, provider=celcom(status="verified"), secrets={"api_key": "K" * 12, "partner_id": "P"},
                    sender_id="MTAA", enabled=True, system_alerts=False, alert_phone="")
    _post(client, "/sms-code", {"phone": "0712 345 678"})
    msg = Message.objects.get()
    assert msg.isp_id == other.pk
    code = re.match(r"(\d{6})", msg.body).group(1)
    acc = _post(client, "/sms-code/verify", {"phone": "0712345678", "code": code}).json()["accounts"]
    assert sorted(a["isp"]["slug"] for a in acc) == sorted([isp.slug, other.slug])


def test_accounts_overview_and_connection_health(client, setup):  # noqa: F811
    from apps.devices.models import CustomerIssue
    from apps.routers.models import RouterIncident

    _, isp, r, home, hour = setup
    jane = _home(isp, r, home)
    tok = _post(client, f"/{isp.slug}/sign-in", {"username": "jane.w", "password": "pw-123456"}).json()["token"]
    rows = _post(client, "/accounts", {"tokens": [tok, "forged"]}).json()
    assert rows[1] == {"ok": False}
    assert rows[0]["network"]["state"] == "online" and rows[0]["services"][0]["state"] == "active"
    assert rows[0]["services"][0]["package"] == "Home 5M"

    h = _get(client, f"/me/services/{jane.pk}", tok).json()["health"]
    assert h["state"] == "offline"  # active package, router up, the home router isn't connected

    now = timezone.now()
    CustomerIssue.objects.create(isp=isp, subscriber=jane, router=r, kind="reconnects", started_at=now,
                                 last_seen_at=now)
    assert _get(client, f"/me/services/{jane.pk}", tok).json()["health"]["state"] == "unstable"

    r.status = "offline"
    r.save()
    RouterIncident.objects.create(isp=isp, router=r, started_at=now, cause="offline")
    assert _post(client, "/accounts", {"tokens": [tok]}).json()[0]["network"]["state"] == "outage"
    h = _get(client, f"/me/services/{jane.pk}", tok).json()["health"]
    assert h["state"] == "outage" and h["since"]

    Subscriber.objects.filter(pk=jane.pk).update(expires_at=now - timedelta(hours=1))
    assert _post(client, "/accounts", {"tokens": [tok]}).json()[0]["services"][0]["state"] == "expired"
    assert _get(client, f"/me/services/{jane.pk}", tok).json()["health"]["state"] == "no_package"


def test_sms_sign_in_is_off_until_the_platform_turns_it_on(client, setup):  # noqa: F811
    from apps.sms import services as sms
    from apps.sms.models import Message
    from apps.sms.tests import celcom

    _, isp, r, home, hour = setup
    isp.addons = {"sms": True}
    isp.save()
    sms.save_config(isp, provider=celcom(status="verified"), secrets={"api_key": "K" * 12, "partner_id": "P"},
                    sender_id="KAHAWA", enabled=True, system_alerts=False, alert_phone="")
    _home(isp, r, home)
    # off by default: not offered, and every SMS route refuses
    assert client.get(f"{A}/sign-in-ways").json() == {"sms": False}
    assert client.get(f"{A}/{isp.slug}").json()["sms_sign_in"] is False
    for path in ("/sms-code", f"/{isp.slug}/sms-code"):
        assert _post(client, path, {"phone": "0712345678"}).json()["error"]["code"] == "sms_off"
    for path in ("/sms-code/verify", f"/{isp.slug}/sms-code/verify"):
        assert _post(client, path, {"phone": "0712345678", "code": "123456"}).json()["error"]["code"] == "sms_off"
    assert not Message.objects.exists()
    _sms_on()
    assert client.get(f"{A}/sign-in-ways").json() == {"sms": True}
    assert client.get(f"{A}/{isp.slug}").json()["sms_sign_in"] is True

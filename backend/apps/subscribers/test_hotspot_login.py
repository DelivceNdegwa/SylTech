"""Hotspot login codes: username = password on the router, sign-in on any device (Login), finding a package from
its M-Pesa receipt (Reconnect), and a returning device signed straight back in."""

from datetime import timedelta

import pytest
from django.utils import timezone

from apps.packages.tests import FakeApi
from apps.payments.models import MpesaTransaction
from apps.subscribers import mikrotik, paybill
from apps.subscribers.models import LOGIN_CODE_LENGTH, VOUCHER_ALPHABET, Subscriber

from .tests import _pay, paying, setup  # noqa: F401, F811 (fixtures)

pytestmark = pytest.mark.django_db
J = "application/json"


def _post(client, isp, path, body):
    return client.post(f"/api/v1/portal/{isp.slug}/{path}", data=body, content_type=J)


def _buy(client, isp, hour):
    body = {"mac": "a4:5e:60:00:00:09", "phone": "0712345678", "package_id": str(hour.pk)}
    return _post(client, isp, "buy", body).json()


def test_hotspot_customers_get_a_unique_readable_code(setup):  # noqa: F811
    _, isp, *_ = setup
    a = Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="AA:00:00:00:00:01")
    b = Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="AA:00:00:00:00:02")
    assert len(a.username) == LOGIN_CODE_LENGTH and set(a.username) <= set(VOUCHER_ALPHABET)
    assert a.username != b.username and a.login_name == a.username
    a.save(update_fields=["phone"])  # saving again keeps the code
    a.refresh_from_db()
    assert Subscriber.objects.get(pk=a.pk).username == a.username


def test_portal_shows_support_number_and_payment_returns_login_code(client, paying):  # noqa: F811
    _, isp, _, _, hour = paying
    assert client.get(f"/api/v1/portal/{isp.slug}").json()["isp"]["support"] == isp.phone
    started = _buy(client, isp, hour)
    _pay(started["id"], receipt="QJI5HNTXYZ")
    st = client.get(f"/api/v1/portal/{isp.slug}/payments/{started['id']}?token={started['token']}").json()
    dev = Subscriber.objects.get(mac_address="A4:5E:60:00:00:09")
    assert st["online"] is True and st["username"] == dev.username


def test_login_with_code_on_another_device(client, paying):  # noqa: F811
    _, isp, _, _, hour = paying
    now = timezone.now()
    sub = Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="AA:00:00:00:00:01", package=hour,
                                    expires_at=now + timedelta(hours=1))
    res = _post(client, isp, "login", {"username": f" {sub.username.lower()} "})
    assert res.status_code == 200 and res.json()["username"] == sub.username and res.json()["online"] is True
    assert _post(client, isp, "login", {"username": "NOPE99"}).json()["error"]["code"] == "login_unknown"
    Subscriber.objects.filter(pk=sub.pk).update(expires_at=now - timedelta(minutes=1))
    assert _post(client, isp, "login", {"username": sub.username}).json()["error"]["code"] == "login_expired"
    Subscriber.objects.filter(pk=sub.pk).update(expires_at=now + timedelta(hours=1), is_disabled=True)
    assert _post(client, isp, "login", {"username": sub.username}).json()["error"]["code"] == "login_disabled"
    codes = [_post(client, isp, "login", {"username": "ZZZZZZ"}).status_code for _ in range(14)]
    assert codes[-1] == 429  # guessing is rate limited


def test_reconnect_with_mpesa_receipt(client, paying):  # noqa: F811
    _, isp, _, _, hour = paying
    started = _buy(client, isp, hour)
    _pay(started["id"], receipt="QJI5HNTXYZ")
    dev = Subscriber.objects.get(mac_address="A4:5E:60:00:00:09")
    res = _post(client, isp, "reconnect", {"receipt": "qji5 hntxyz"})
    assert res.status_code == 200 and res.json()["username"] == dev.username and res.json()["package"] == "1 Hour"
    assert _post(client, isp, "reconnect", {"receipt": "QAAAAAAAAA"}).json()["error"]["code"] == "receipt_unknown"
    # paid to the till with an account nobody matches: money is safe, support assigns it
    MpesaTransaction.objects.create(isp=isp, purpose="c2b", phone="254700000000", amount=20, status="paid",
                                    receipt="QBBBBBBBBB", meta={"needs_customer": True})
    assert _post(client, isp, "reconnect", {"receipt": "QBBBBBBBBB"}).json()["error"]["code"] == "receipt_unmatched"
    # the package has ended since
    Subscriber.objects.filter(pk=dev.pk).update(expires_at=timezone.now() - timedelta(minutes=1))
    assert _post(client, isp, "reconnect", {"receipt": "QJI5HNTXYZ"}).json()["error"]["code"] == "login_expired"


def test_returning_device_is_recognised(client, paying):  # noqa: F811
    _, isp, _, _, hour = paying
    url = f"/api/v1/portal/{isp.slug}/device?mac=aa-00-00-00-00-01"
    assert client.get(url).json()["known"] is False
    sub = Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="AA:00:00:00:00:01", package=hour,
                                    expires_at=timezone.now() + timedelta(hours=1))
    body = client.get(url).json()
    assert body["online"] is True and body["username"] == sub.username
    Subscriber.objects.filter(pk=sub.pk).update(expires_at=timezone.now() - timedelta(hours=1))
    body = client.get(url).json()
    assert body["known"] is True and body["online"] is False and body["username"] == "" and body["ended_at"]


def test_router_sync_moves_old_mac_users_to_codes(setup):  # noqa: F811
    _, isp, r, _, hour = setup
    sub = Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="AA:00:00:00:00:01", package=hour,
                                    expires_at=timezone.now() + timedelta(hours=1))
    api = FakeApi()
    api.menus[("ppp", "secret")] = []
    mac = "AA:00:00:00:00:01"
    api.menus[("ip", "hotspot", "user")] = [{".id": "*1", "name": mac, "mac-address": mac, "profile": "1 Hour",
                                             "comment": f"syltech:{sub.pk}", "disabled": "no"}]
    assert mikrotik.sync(r, api) == []
    row = api.menus[("ip", "hotspot", "user")][0]
    assert row["name"] == row["password"] == sub.username and "mac-address" not in row  # MAC lock lifted


def test_paybill_account_can_be_the_login_code(setup):  # noqa: F811
    _, isp, *_ = setup
    sub = Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="AA:00:00:00:00:01")
    assert paybill.find(isp.pk, sub.username.lower()) == sub


def test_staff_can_give_a_new_code(client, setup):  # noqa: F811
    from apps.routers.tests import call

    user, isp, *_ = setup
    sub = Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="AA:00:00:00:00:01")
    old = sub.username
    res = call(client, "post", f"/subscribers/{sub.pk}/new-code", user)
    assert res.status_code == 200 and res.json()["username"] not in ("", old)


def test_staff_add_a_named_customer_and_their_first_sign_in_links_the_device(client, setup):  # noqa: F811
    from apps.routers.tests import call

    user, isp, r, _, hour = setup
    res = call(client, "post", "/subscribers", user,
               {"kind": "hotspot", "username": "Tester", "full_name": "Test Person", "package_id": str(hour.pk)})
    assert res.status_code == 201 and res.json()["username"] == "Tester" and res.json()["mac_address"] == ""
    sub = Subscriber.objects.get(pk=res.json()["id"])
    # a second customer without a device is fine (no MAC yet is not a duplicate)
    assert call(client, "post", "/subscribers", user, {"kind": "hotspot", "username": "other"}).status_code == 201
    api = FakeApi()
    mikrotik.sync(r, api)
    row = next(x for x in api.menus[("ip", "hotspot", "user")] if x["name"] == "Tester")
    assert row["password"] == "Tester" and "mac-address" not in row  # same value, any device
    # first sign-in on the Wi-Fi: the name in any case, and this device becomes theirs
    body = _post(client, isp, "login", {"username": "tester", "mac": "a4:5e:60:00:00:42"}).json()
    assert body["online"] is True and body["username"] == "Tester"
    sub.refresh_from_db()
    assert sub.mac_address == "A4:5E:60:00:00:42"
    # later sign-ins on another phone don't move it, and no one else can take that device
    _post(client, isp, "login", {"username": "Tester", "mac": "a4:5e:60:00:00:43"})
    sub.refresh_from_db()
    assert sub.mac_address == "A4:5E:60:00:00:42"
    # an older account of this phone whose package ended gives the device up; a live one keeps it
    old = Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="A4:5E:60:00:00:50")
    fresh = Subscriber.objects.get(username="other")
    _post(client, isp, "login", {"username": "other", "mac": "a4:5e:60:00:00:50"})
    old.refresh_from_db()
    fresh.refresh_from_db()
    assert old.mac_address == "" and fresh.mac_address == "A4:5E:60:00:00:50"
    Subscriber.objects.filter(pk=fresh.pk).update(mac_address="")
    other = Subscriber.objects.get(username="other")
    _post(client, isp, "login", {"username": "other", "mac": "a4:5e:60:00:00:42"})
    other.refresh_from_db()
    assert other.mac_address == ""
    # the Wi-Fi now welcomes this device back
    assert client.get(f"/api/v1/portal/{isp.slug}/device?mac=a4:5e:60:00:00:42").json()["username"] == "Tester"

from contextlib import contextmanager
from datetime import timedelta
from unittest import mock

import pytest
from django.db import connection
from django.test.utils import CaptureQueriesContext
from django.utils import timezone

from apps.audit.models import AuditLog
from apps.packages.models import Bandwidth, Package
from apps.packages.tests import FakeApi
from apps.routers import routeros
from apps.routers.models import Router
from apps.routers.tests import call, make_isp
from apps.security import keyring
from apps.subscribers import mikrotik, services, tasks
from apps.subscribers.models import Subscriber, normalize_mac
from apps.tenancy import limits


@pytest.fixture(autouse=True)
def _no_sync(monkeypatch):
    monkeypatch.setattr(services, "queue_sync", mock.Mock())
    monkeypatch.setattr(tasks, "queue_sync", mock.Mock())


@contextmanager
def commit_hooks():
    with mock.patch("django.db.transaction.on_commit", side_effect=lambda fn, *a, **k: fn()):
        yield


@pytest.fixture
def setup(free_tier):
    user, isp = make_isp(free_tier)
    r = Router.objects.create(isp=isp, name="Tower", mode="both", status="online", connection="direct",
                              host="10.0.0.1", api_password="x")
    bw = Bandwidth.objects.create(isp=isp, name="5M", download_kbps=5000, upload_kbps=2000)
    home = Package.objects.create(isp=isp, kind="pppoe", name="Home 5M", bandwidth=bw, price=1500,
                                  validity_value=1, validity_unit="months")
    hour = Package.objects.create(isp=isp, kind="hotspot", name="1 Hour", bandwidth=bw, price=20,
                                  validity_value=1, validity_unit="hours", data_limit_mb=1024)
    return user, isp, r, home, hour


def pppoe(r, home, **kw):
    body = {"kind": "pppoe", "full_name": "Jane Wanjiku", "phone": "0712 345 678", "router_id": str(r.pk),
            "username": "jane.w", "package_id": str(home.pk)}
    body.update(kw)
    return body


def test_mac_normalization():
    assert normalize_mac("aa-bb-cc-dd-ee-ff") == "AA:BB:CC:DD:EE:FF"
    assert normalize_mac("aabbccddeeff") == "AA:BB:CC:DD:EE:FF"
    assert normalize_mac("aabb.ccdd.eeff") == "AA:BB:CC:DD:EE:FF"
    assert normalize_mac("not-a-mac") is None


@pytest.mark.django_db
def test_create_pppoe_with_package(client, setup):
    user, isp, r, home, _ = setup
    with commit_hooks():
        res = call(client, "post", "/subscribers", user, pppoe(r, home))
    assert res.status_code == 201, res.content
    body = res.json()
    assert body["state"] == "active" and body["phone"] == "254712345678" and body["package"]["name"] == "Home 5M"
    assert len(body["history"]) == 1 and body["history"][0]["source"] == "manual"
    assert "password" not in body
    sub = Subscriber.objects.get()
    assert len(sub.password) == 10 and keyring.key_id_of(sub.password_enc) == keyring.active_key(isp.pk).pk
    services.queue_sync.assert_called_with([r.pk])  # the router gets the customer straight away
    assert sub.router_id is None  # PPPoE logins go on every PPPoE router; the router is recorded when they're seen
    other = Router.objects.create(isp=isp, name="Second", mode="pppoe", status="online", connection="direct",
                                  host="10.0.0.9", api_password="x")
    assert set(services.routers_for(sub)) == {r.pk, other.pk}
    res = call(client, "post", "/subscribers", user, pppoe(r, home, username="x1y", router_id=str(r.pk)))
    assert res.status_code == 201 and res.json()["router"] is None  # a router sent for PPPoE is ignored
    assert call(client, "post", "/subscribers", user, {"kind": "hotspot"}).status_code == 400  # a name is required
    taken = call(client, "post", "/subscribers", user, {"kind": "hotspot", "username": "JANE.W"})
    assert taken.status_code == 201 and taken.json()["username"] == "JANE.W1"  # a taken name gets the next number
    assert call(client, "post", "/subscribers", user, {"kind": "hotspot", "username": "jane.w"}).json()["username"] == "jane.w2"
    assert call(client, "post", "/subscribers", user, pppoe(r, home, username="ab")).status_code == 400


@pytest.mark.django_db
def test_hotspot_and_package_kind_must_match(client, setup):
    user, isp, r, home, hour = setup
    res = call(client, "post", "/subscribers", user, {"kind": "hotspot", "username": "mary", "mac_address": "aa-bb-cc-dd-ee-01",
                                                     "package_id": str(hour.pk)})
    assert res.status_code == 201 and res.json()["mac_address"] == "AA:BB:CC:DD:EE:01"
    assert res.json()["state"] == "active"  # hotspot: no "expiring" warning
    assert call(client, "post", "/subscribers", user,
                {"kind": "hotspot", "username": "mary2", "mac_address": "AABBCCDDEE01"}).status_code == 409
    sid = res.json()["id"]
    assert call(client, "post", f"/subscribers/{sid}/package", user, {"package_id": str(home.pk)}).status_code == 400


@pytest.mark.django_db
def test_renewing_early_adds_time_and_expiring_state(client, setup):
    user, isp, r, home, _ = setup
    sid = call(client, "post", "/subscribers", user, pppoe(r, home)).json()["id"]
    sub = Subscriber.objects.get(pk=sid)
    first_end = sub.expires_at
    body = call(client, "post", f"/subscribers/{sid}/package", user, {"package_id": str(home.pk), "price": "1400"}).json()
    sub.refresh_from_db()
    assert sub.expires_at > first_end + timedelta(days=27)  # a month on top of the remaining month
    assert body["history"][0]["price"] == "1400.00"
    Subscriber.objects.filter(pk=sid).update(expires_at=timezone.now() + timedelta(days=3))
    assert call(client, "get", f"/subscribers/{sid}", user).json()["state"] == "expiring"


@pytest.mark.django_db
def test_list_filters_counts_search_and_query_budget(client, setup):
    user, isp, r, home, hour = setup
    now = timezone.now()
    for i in range(6):
        s = Subscriber.objects.create(isp=isp, kind="pppoe", username=f"u{i}", router=r, package=home,
                                      phone=f"25471234560{i}", expires_at=now + timedelta(days=[30, 30, 2, -1, 30, 30][i]))
        if i == 5:
            Subscriber.objects.filter(pk=s.pk).update(is_disabled=True)
    Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="AA:BB:CC:DD:EE:FF")
    body = call(client, "get", "/subscribers", user).json()
    assert body["counts"] == {"total": 7, "active": 3, "expiring": 1, "expired": 1, "never": 1, "disabled": 1,
                                  "today": 0}
    assert call(client, "get", "/subscribers?state=expiring", user).json()["items"][0]["username"] == "u2"
    assert call(client, "get", "/subscribers?q=0712345603", user).json()["items"][0]["username"] == "u3"
    assert call(client, "get", "/subscribers?q=aa-bb-cc-dd-ee-ff", user).json()["total"] == 1
    assert call(client, "get", "/subscribers?kind=hotspot", user).json()["counts"]["total"] == 1
    with CaptureQueriesContext(connection) as q:
        call(client, "get", "/subscribers", user)
    assert len(q) <= 4  # auth, counts, page (count reused) — constant however many customers


@pytest.mark.django_db
def test_password_reveal_is_audited_and_isolated(client, setup):
    user, isp, r, home, _ = setup
    sid = call(client, "post", "/subscribers", user, pppoe(r, home, password="Secret-123")).json()["id"]
    res = call(client, "post", f"/subscribers/{sid}/password", user)
    assert res.json() == {"username": "jane.w", "password": "Secret-123"}
    assert AuditLog.objects.filter(action="subscriber.password_viewed").count() == 1
    new = call(client, "post", f"/subscribers/{sid}/password?reset=true", user).json()["password"]
    assert new != "Secret-123" and Subscriber.objects.get(pk=sid).password == new
    rival, _ = make_isp(isp.tier, email="r@r.co.ke", name="Rival")
    assert call(client, "get", f"/subscribers/{sid}", rival).status_code == 404
    assert call(client, "post", f"/subscribers/{sid}/password", rival).status_code == 404


@pytest.mark.django_db
def test_expiry_sweep(setup):
    _, isp, r, home, _ = setup
    now = timezone.now()
    gone = Subscriber.objects.create(isp=isp, kind="pppoe", username="gone", router=r, package=home,
                                     expires_at=now - timedelta(minutes=1))
    Subscriber.objects.create(isp=isp, kind="pppoe", username="fine", router=r, package=home,
                              expires_at=now + timedelta(days=1))
    with commit_hooks():
        assert tasks.expire_due() == 1
    tasks.queue_sync.assert_called_once_with([r.pk])
    gone.refresh_from_db()
    assert gone.expired_handled_at and gone.state() == "expired"
    assert tasks.expire_due() == 0  # handled once


@pytest.mark.django_db
def test_active_user_count_for_the_tariff(setup):
    _, isp, r, home, hour = setup
    now = timezone.now()
    Subscriber.objects.create(isp=isp, kind="pppoe", username="a", router=r, package=home, expires_at=now + timedelta(days=9))
    Subscriber.objects.create(isp=isp, kind="pppoe", username="b", router=r, package=home, expires_at=now - timedelta(days=1))
    buyer = Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="AA:AA:AA:AA:AA:01")
    services.assign_package(buyer, hour)
    services.assign_package(buyer, hour)  # two purchases, still one user
    Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="AA:AA:AA:AA:AA:02")  # never bought
    assert limits.current_usage(isp.pk)["subscribers"] == 2
    assert limits.usage_for_many("subscribers", [isp.pk]) == {isp.pk: 2}


# ---- on the router ------------------------------------------------------------------------------

@pytest.mark.django_db
def test_router_sync_adds_disables_kicks_and_removes(setup):
    _, isp, r, home, hour = setup
    api = FakeApi()
    api.menus[("ppp", "secret")] = [{".id": "*9", "name": "isp-own-user"}]
    api.menus[("ip", "hotspot", "user")] = []
    api.menus[("ppp", "active")] = [{".id": "*A1", "name": "jane.w"}]
    api.menus[("ip", "hotspot", "active")] = []
    now = timezone.now()
    jane = Subscriber(isp=isp, kind="pppoe", username="jane.w", router=r, package=home, mac_address="AA:BB:CC:00:00:01",
                      expires_at=now + timedelta(days=5))
    jane.password = "pw-123456"
    jane.save()
    dev = Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="AA:BB:CC:00:00:02", package=hour,
                                    expires_at=now + timedelta(hours=1))
    clash = Subscriber(isp=isp, kind="pppoe", username="isp-own-user", router=r, package=home,
                       expires_at=now + timedelta(days=5))
    clash.password = "x"
    clash.save()

    problems = mikrotik.sync(r, api)
    assert len(problems) == 1 and "isn't managed by Syltech" in problems[0]
    secret = next(x for x in api.menus[("ppp", "secret")] if x["name"] == "jane.w")
    assert secret["password"] == "pw-123456" and secret["profile"] == "Home 5M" and secret["disabled"] == "no"
    assert secret["caller-id"] == "AA:BB:CC:00:00:01" and secret["comment"] == f"syltech:{jane.pk}"
    user = api.menus[("ip", "hotspot", "user")][0]
    assert user["name"] == user["password"] == dev.username and "mac-address" not in user  # login code, any device
    assert user["limit-bytes-total"] == str(1024 * 1024 * 1024)

    # expiry: disabled on the router and the live session is cut
    Subscriber.objects.filter(pk=jane.pk).update(expires_at=now - timedelta(seconds=1))
    mikrotik.sync(r, api)
    secret = next(x for x in api.menus[("ppp", "secret")] if x["name"] == "jane.w")
    assert secret["disabled"] == "yes" and api.menus[("ppp", "active")] == []

    # deleted in Syltech: removed from the router; the ISP's own entries are untouched
    dev.delete()
    mikrotik.sync(r, api)
    assert api.menus[("ip", "hotspot", "user")] == []
    assert any(x["name"] == "isp-own-user" and "comment" not in x for x in api.menus[("ppp", "secret")])


@pytest.mark.django_db
def test_sync_task_runs_packages_then_subscribers(setup, monkeypatch):
    from apps.packages import tasks as pkg_tasks

    _, isp, r, home, _ = setup
    api = FakeApi()
    for menu in (("ppp", "secret"), ("ip", "hotspot", "user"), ("ppp", "active"), ("ip", "hotspot", "active")):
        api.menus[menu] = []

    @contextmanager
    def session(router):
        yield api

    monkeypatch.setattr(routeros, "session", session)
    s = Subscriber(isp=isp, kind="pppoe", username="z", router=r, package=home, expires_at=timezone.now() + timedelta(days=1))
    s.password = "pw"
    s.save()
    assert pkg_tasks.sync_router.run(str(r.pk)) == "synced"
    assert any(x["name"] == "Home 5M" for x in api.menus[("ppp", "profile")])
    assert any(x["name"] == "z" and x["profile"] == "Home 5M" for x in api.menus[("ppp", "secret")])


# ---- paying, vouchers, hotspot portal -----------------------------------------------------------

@pytest.fixture
def paying(setup, monkeypatch):
    """ISP with M-Pesa ready (prompts are not actually sent)."""
    from apps.payments import services as pay
    from apps.payments import tasks as pay_tasks

    user, isp, r, home, hour = setup
    monkeypatch.setattr(pay_tasks.send_prompt, "delay", mock.Mock())
    pay.save_config(isp=isp, data={"environment": "sandbox", "kind": "paybill", "shortcode": "174379"},
                    secrets={"consumer_key": "k" * 10, "consumer_secret": "s" * 10, "passkey": "p" * 10})
    return setup


def _pay(tx_id, receipt="RCPT0001"):
    from apps.payments import services as pay
    from apps.payments.models import MpesaTransaction

    MpesaTransaction.objects.filter(pk=tx_id).update(status="prompted", checkout_request_id=f"ws_{receipt}")
    tx = MpesaTransaction.objects.get(pk=tx_id)
    with commit_hooks():
        return pay.apply_result(tx.pk, code="0", desc="", meta={"MpesaReceiptNumber": receipt, "Amount": tx.charge})


@pytest.mark.django_db
def test_staff_prompt_activates_on_payment_exactly_once(client, paying):
    from apps.payments import services as pay

    user, isp, r, home, _ = paying
    sid = call(client, "post", "/subscribers", user, pppoe(r, home, package_id=None)).json()["id"]
    res = call(client, "post", f"/subscribers/{sid}/pay", user, {"package_id": str(home.pk)})
    assert res.status_code == 202, res.content
    tx_id = res.json()["id"]
    _pay(tx_id)
    sub = Subscriber.objects.get(pk=sid)
    assert sub.package_id == home.pk and sub.state() == "active"
    period = sub.subscriptions.get()
    assert period.source == "payment" and str(period.payment_id) == tx_id
    pay.fulfil(tx_id)  # a second delivery attempt changes nothing
    assert sub.subscriptions.count() == 1


@pytest.mark.django_db
def test_vouchers_batch_redeem_once_and_addon_gate(client, setup):
    from apps.subscribers.models import Voucher

    user, isp, r, home, hour = setup
    assert call(client, "post", "/vouchers/batches", user, {"package_id": str(hour.pk), "count": 5}).status_code == 400
    isp.addons = {"vouchers": True}
    isp.save()
    res = call(client, "post", "/vouchers/batches", user, {"package_id": str(hour.pk), "count": 25})
    assert res.status_code == 201 and res.json()["unused"] == 25
    codes = list(Voucher.objects.values_list("code", flat=True))
    assert len(set(codes)) == 25 and all(len(c) == 8 and not set(c) & set("0O1IL") for c in codes)
    dev = Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="AA:00:00:00:00:01")
    code = codes[0]
    res = call(client, "post", "/vouchers/redeem", user, {"code": f"{code[:4]}-{code[4:].lower()}", "subscriber_id": str(dev.pk)})
    assert res.status_code == 200 and res.json()["package"] == "1 Hour"
    assert call(client, "post", "/vouchers/redeem", user, {"code": code, "subscriber_id": str(dev.pk)}).json()["error"]["code"] == "voucher_used"
    bid = res and Voucher.objects.get(code=code).batch_id
    body = call(client, "post", f"/vouchers/batches/{bid}/void", user).json()
    assert body["used"] == 1 and body["void"] == 24 and body["unused"] == 0
    csv = call(client, "get", f"/vouchers/batches/{bid}/codes.csv", user)
    assert csv.status_code == 200 and f"{code[:4]}-{code[4:]}" in csv.content.decode()


@pytest.mark.django_db
def test_hotspot_portal_buy_and_voucher(client, paying):
    from apps.subscribers.models import Voucher

    user, isp, r, home, hour = paying
    body = client.get(f"/api/v1/portal/{isp.slug}").json()
    assert body["isp"]["name"] == isp.name and body["payments"] is True
    assert [p["name"] for p in body["packages"]] == ["1 Hour"]  # hotspot packages only
    assert client.get("/api/v1/portal/no-such-isp").status_code == 404

    res = client.post(f"/api/v1/portal/{isp.slug}/buy", data={"mac": "a4:5e:60:00:00:09", "phone": "0712345678",
                                                             "package_id": str(hour.pk)}, content_type="application/json")
    assert res.status_code == 202, res.content
    started = res.json()
    url = f"/api/v1/portal/{isp.slug}/payments/{started['id']}"
    assert client.get(url + "?token=wrong").status_code == 404
    assert client.get(url + f"?token={started['token']}").json()["status"] == "queued"
    _pay(started["id"], receipt="RCPT0002")
    st = client.get(url + f"?token={started['token']}").json()
    assert st["online"] is True and st["package"] == "1 Hour"
    dev = Subscriber.objects.get(mac_address="A4:5E:60:00:00:09")
    assert dev.kind == "hotspot" and dev.phone == "254712345678"

    # voucher at the portal; guessing is rate limited
    isp.addons = {"vouchers": True}
    isp.save()
    services.create_batch(isp=isp, package=hour, count=1, name="b")
    code = Voucher.objects.get().code
    res = client.post(f"/api/v1/portal/{isp.slug}/voucher", data={"mac": "a4:5e:60:00:00:10", "code": code},
                      content_type="application/json")
    assert res.status_code == 200 and res.json()["online"] is True
    statuses = [client.post(f"/api/v1/portal/{isp.slug}/voucher", data={"mac": "a4:5e:60:00:00:11", "code": "ZZZZZZZZ"},
                            content_type="application/json").status_code for _ in range(8)]
    assert statuses[:6] == [400] * 6 and statuses[-1] == 429


@pytest.mark.django_db
def test_isp_payments_list(client, paying):
    user, isp, r, home, hour = paying
    sid = call(client, "post", "/subscribers", user, pppoe(r, home, package_id=None)).json()["id"]
    tx = call(client, "post", f"/subscribers/{sid}/pay", user, {"package_id": str(home.pk)}).json()
    _pay(tx["id"], receipt="RCPTLIST1")
    body = call(client, "get", "/isp/payments/transactions", user).json()
    row = body["items"][0]
    assert row["customer"]["name"] == "Jane Wanjiku" and row["package"] == "Home 5M" and row["receipt"] == "RCPTLIST1"
    assert body["summary"]["month_count"] == 1 and body["summary"]["today_amount"] == "1500.00"
    assert call(client, "get", "/isp/payments/transactions?q=RCPTLIST1", user).json()["total"] == 1
    assert call(client, "get", "/isp/payments/transactions?status=failed", user).json()["total"] == 0
    rival, _ = make_isp(isp.tier, email="z@z.co.ke", name="Zed Net")
    assert call(client, "get", "/isp/payments/transactions", rival).json()["total"] == 0


@pytest.mark.django_db
def test_issue_single_voucher_for_cash_or_mpesa_problem(client, setup):
    from apps.subscribers.models import Subscription

    user, isp, r, home, hour = setup
    isp.addons = {"vouchers": True}
    isp.save()
    res = call(client, "post", "/vouchers/issue", user, {"package_id": str(hour.pk), "purpose": "cash",
                                                        "amount_received": "20", "issued_to": "0712 000 111"})
    assert res.status_code == 201, res.content
    body = res.json()
    assert len(body["code"]) == 8 and body["batch"]["count"] == 1 and body["batch"]["purpose"] == "cash"
    assert body["batch"]["unit_price"] == "20.00" and body["batch"]["issued_to"] == "0712 000 111"
    # an M-Pesa problem needs a note, and is recorded at KES 0 (the money was already sent once)
    assert call(client, "post", "/vouchers/issue", user, {"package_id": str(hour.pk), "purpose": "mpesa_issue"}).status_code == 400
    fix = call(client, "post", "/vouchers/issue", user, {"package_id": str(hour.pk), "purpose": "mpesa_issue",
                                                        "note": "Paid QKX12AB but not activated"}).json()
    dev = Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="AA:00:00:00:00:07")
    call(client, "post", "/vouchers/redeem", user, {"code": fix["code"], "subscriber_id": str(dev.pk)})
    assert Subscription.objects.get(subscriber=dev).price == 0
    # use-by must be in the future
    past = (timezone.now() - timedelta(hours=1)).isoformat()
    assert call(client, "post", "/vouchers/issue", user, {"package_id": str(hour.pk), "purpose": "cash",
                                                         "valid_until": past}).status_code == 400


def can_take_payments(isp, environment="production"):
    from apps.payments import services as payments

    payments.save_config(isp=isp, data={"environment": environment, "kind": "paybill", "shortcode": "600000"},
                         secrets={k: "a-realistic-secret-value" for k in ("consumer_key", "consumer_secret", "passkey")})


@pytest.mark.django_db
def test_find_provider(client, setup):
    _, isp, *_ = setup
    assert client.get("/api/v1/portal?q=k").json() == []  # too short
    assert client.get(f"/api/v1/portal?q={isp.name[:4]}").json() == []  # can't take payments yet
    can_take_payments(isp)
    assert client.get(f"/api/v1/portal?q={isp.name[:4]}").json() == [{"name": isp.name, "slug": isp.slug}]


@pytest.mark.django_db
def test_public_search_lists_only_isps_customers_can_buy_from(client, setup, settings):
    from django.core.cache import cache

    from apps.content.models import Directory
    from apps.subscribers.listing import listable

    _, isp, r, *_ = setup
    cache.clear()
    can_take_payments(isp, "sandbox")
    from apps.security import mode
    from apps.security.models import SecuritySettings

    settings.DEBUG = False
    SecuritySettings.objects.update_or_create(pk=1, defaults={"mode_mpesa": "live"})
    mode.forget()
    assert listable([isp.pk]) == set()  # live payments need a live payment account
    SecuritySettings.objects.filter(pk=1).update(mode_mpesa="dev")
    mode.forget()
    assert listable([isp.pk]) == {isp.pk}  # test mode (staging, pilots): a sandbox account is enough
    settings.DEBUG = True
    assert listable([isp.pk]) == {isp.pk}  # development lists sandbox accounts
    Router.objects.filter(pk=r.pk).update(status="offline")
    assert listable([isp.pk]) == set()  # every router down: hidden by default
    Directory.objects.update_or_create(pk=1, defaults={"show_unhealthy": True})
    cache.clear()
    assert listable([isp.pk]) == {isp.pk}
    Router.objects.filter(pk=r.pk).update(enabled=False)
    assert listable([isp.pk]) == set()  # no router switched on: never listed


@pytest.mark.django_db
def test_isps_near_a_location(client, setup):
    from apps.routers.models import Router

    user, isp, r, home, hour = setup
    can_take_payments(isp)
    assert client.get("/api/v1/portal/near?lat=-1.15&lng=36.96").json() == []  # no router pinned yet
    res = call(client, "patch", f"/routers/{r.pk}", user, {"latitude": -1.1466, "longitude": 36.9609})
    assert res.status_code == 200 and res.json()["latitude"] == -1.1466
    far = Router.objects.create(isp=isp, name="Mombasa", mode="both", connection="direct", host="10.0.0.2",
                                api_password="x", latitude=-4.04, longitude=39.66)
    assert client.get("/api/v1/portal/near?lat=-1.18&lng=36.93").json() == []  # 5 km away, reach is 3 km
    call(client, "patch", f"/routers/{r.pk}", user, {"reach_km": 8})
    near = client.get("/api/v1/portal/near?lat=-1.18&lng=36.93").json()
    assert len(near) == 1 and near[0]["slug"] == isp.slug and near[0]["distance_km"] < 6
    assert near[0]["sites"][0]["reach_km"] == 8
    assert near[0]["cheapest_hotspot"] == "20.00" and near[0]["cheapest_home"] == "1500.00"
    assert len(near[0]["sites"]) == 1  # Mombasa is out of range
    assert client.get("/api/v1/portal/near?lat=51.5&lng=0.1").json() == []  # outside Kenya
    del far


# ---- one customer, several services -------------------------------------------------------------------

@pytest.mark.django_db
def test_a_customer_can_have_several_services(client, setup):
    user, isp, r, home, hour = setup
    first = call(client, "post", "/subscribers", user, pppoe(r, home)).json()
    second = call(client, "post", "/subscribers", user, {
        "kind": "pppoe", "full_name": "Jane Wanjiku", "phone": "0712 345 678", "router_id": str(r.pk),
        "username": "jane.shop", "package_id": str(home.pk), "same_customer_as": first["id"]})
    assert second.status_code == 201, second.content
    phone = call(client, "post", "/subscribers", user, {
        "kind": "hotspot", "username": "jane.phone", "mac_address": "02:11:22:33:44:55", "package_id": str(hour.pk), "same_customer_as": first["id"]})
    assert phone.status_code == 201
    d = call(client, "get", f"/subscribers/{first['id']}", user).json()
    code = Subscriber.objects.get(pk=phone.json()["id"]).username
    assert d["services"] == 3 and {s["login"] for s in d["siblings"]} == {"jane.shop", f"{code} · 02:11:22:33:44:55"}
    assert d["account"]["name"] == "Jane Wanjiku"
    page = call(client, "get", "/subscribers?q=jane", user).json()
    assert {i["services"] for i in page["items"]} == {3}
    # each keeps its own package and expiry
    assert Subscriber.objects.get(pk=second.json()["id"]).package_id == home.pk
    assert Subscriber.objects.get(pk=phone.json()["id"]).package_id == hour.pk
    # separating: the group shrinks; a group of one disappears
    call(client, "post", f"/subscribers/{phone.json()['id']}/separate", user)
    assert call(client, "get", f"/subscribers/{first['id']}", user).json()["services"] == 2
    call(client, "post", f"/subscribers/{second.json()['id']}/separate", user)
    last = call(client, "get", f"/subscribers/{first['id']}", user).json()
    assert last["services"] == 1 and last["account"] is None


@pytest.mark.django_db
def test_isp_sees_why_it_is_not_listed_and_public_coverage_updates_at_once(client, setup):
    user, isp, r, home, hour = setup
    st = call(client, "get", "/isp/listing", user).json()
    assert st["listed"] is False
    missing = {c["key"] for c in st["checks"] if not c["ok"]}
    assert {"pin", "payments"} <= missing
    assert client.get("/api/v1/portal/coverage").json() == []
    can_take_payments(isp)
    call(client, "patch", f"/routers/{r.pk}", user, {"latitude": -1.2888, "longitude": 36.7468})
    assert call(client, "get", "/isp/listing", user).json()["listed"] is True
    cov = client.get("/api/v1/portal/coverage").json()  # the router move cleared the cached answer
    assert len(cov) == 1 and cov[0]["slug"] == isp.slug and cov[0]["lat"] == -1.2888


@pytest.mark.django_db
def test_public_place_search_is_kenya_only_and_quiet_when_photon_is_down(client):
    from unittest import mock

    import httpx

    feats = [{"properties": {"name": "Kawangware", "type": "district", "city": "Nairobi", "countrycode": "KE"},
              "geometry": {"coordinates": [36.7468, -1.2888]}}]
    resp = mock.Mock(**{"json.return_value": {"features": feats}, "raise_for_status.return_value": None})
    with mock.patch("apps.geo.api.httpx.get", return_value=resp):
        got = client.get("/api/v1/portal/places?q=kawangware").json()
    assert got[0]["name"] == "Kawangware" and got[0]["lat"] == -1.2888
    with mock.patch("apps.geo.api.httpx.get", side_effect=httpx.ConnectError("down")):
        assert client.get("/api/v1/portal/places?q=chiefs road").json() == []
    assert client.get("/api/v1/portal/places?q=k").json() == []


@pytest.mark.django_db
def test_staff_can_set_exactly_when_service_ends(client, setup):
    from apps.accounts.models import User
    from apps.audit.models import AuditLog
    from apps.subscribers.models import Subscription
    from apps.tenancy.models import Membership

    user, isp, r, home, _ = setup
    sid = call(client, "post", "/subscribers", user, pppoe(r, home)).json()["id"]
    support = User.objects.create_user(email="s@k.co.ke", password="x" * 12, full_name="S")
    Membership.objects.create(user=support, isp=isp, role="support")
    later = (timezone.now() + timedelta(days=45)).replace(microsecond=0)
    body = {"expires_at": later.isoformat(), "reason": "Goodwill: outage last week"}
    assert call(client, "put", f"/subscribers/{sid}/expiry", support, body).status_code == 403  # owner/admin only
    d = call(client, "put", f"/subscribers/{sid}/expiry", user, body).json()
    sub = Subscriber.objects.get(pk=sid)
    assert sub.expires_at == later and d["state"] in ("active", "expiring")
    assert Subscription.objects.filter(subscriber=sub).order_by("-starts_at").first().expires_at == later
    log = AuditLog.objects.filter(action="subscriber.expiry_changed").latest("id")
    assert log.payload["reason"] == "Goodwill: outage last week"
    # a time in the past ends the service now (the expiry sweep runs and marks it handled)
    with mock.patch("apps.subscribers.tasks.expire_due.delay") as sweep:
        call(client, "put", f"/subscribers/{sid}/expiry", user, {"expires_at": timezone.now().isoformat()})
    sub.refresh_from_db()
    assert sub.expires_at <= timezone.now() and sub.expired_handled_at is None
    too_far = {"expires_at": (timezone.now() + timedelta(days=900)).isoformat()}
    assert call(client, "put", f"/subscribers/{sid}/expiry", user, too_far).status_code == 400
    del sweep


@pytest.mark.django_db
def test_pppoe_expiring_today_filter(client, setup):
    user, isp, r, home, _ = setup
    now = timezone.localtime()
    start = now.replace(hour=0, minute=0, second=0, microsecond=0)
    mk = lambda name, at, kind="pppoe": Subscriber.objects.create(isp=isp, kind=kind, username=name,  # noqa: E731
                                                                  package=home, expires_at=at)
    mk("ended.today", start + timedelta(minutes=1))
    mk("ends.today", start + timedelta(hours=23, minutes=59))
    mk("tomorrow", start + timedelta(days=1, minutes=1))
    mk("yesterday", start - timedelta(minutes=1))
    mk("hotspot.today", start + timedelta(hours=23), kind="hotspot")
    body = call(client, "get", "/subscribers?kind=pppoe&state=today", user).json()
    assert {s["username"] for s in body["items"]} == {"ended.today", "ends.today"} and body["counts"]["today"] == 2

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
    # PPPoE needs a router; hotspot needs a MAC; duplicates are refused
    assert call(client, "post", "/subscribers", user, pppoe(r, home, username="x1y", router_id=None)).status_code == 400
    assert call(client, "post", "/subscribers", user, pppoe(r, home)).status_code == 409
    assert call(client, "post", "/subscribers", user, {"kind": "hotspot"}).status_code == 400
    assert call(client, "post", "/subscribers", user, pppoe(r, home, username="ab")).status_code == 400


@pytest.mark.django_db
def test_hotspot_and_package_kind_must_match(client, setup):
    user, isp, r, home, hour = setup
    res = call(client, "post", "/subscribers", user, {"kind": "hotspot", "mac_address": "aa-bb-cc-dd-ee-01",
                                                     "package_id": str(hour.pk)})
    assert res.status_code == 201 and res.json()["mac_address"] == "AA:BB:CC:DD:EE:01"
    assert res.json()["state"] == "active"  # hotspot: no "expiring" warning
    assert call(client, "post", "/subscribers", user, {"kind": "hotspot", "mac_address": "AABBCCDDEE01"}).status_code == 409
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
    assert body["counts"] == {"total": 7, "active": 3, "expiring": 1, "expired": 1, "never": 1, "disabled": 1}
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
    assert user["name"] == user["mac-address"] == "AA:BB:CC:00:00:02"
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

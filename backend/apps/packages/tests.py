from contextlib import contextmanager
from datetime import datetime
from unittest import mock
from zoneinfo import ZoneInfo

import pytest
from django.db import connection
from django.test.utils import CaptureQueriesContext
from django.utils import timezone
from librouteros.exceptions import TrapError

from apps.packages import mikrotik, services, tasks
from apps.packages.models import Bandwidth, Package, add_months
from apps.routers import routeros
from apps.routers.models import Router
from apps.routers.tests import call, make_isp

NBO = ZoneInfo("Africa/Nairobi")


@pytest.fixture(autouse=True)
def _no_celery(monkeypatch):
    monkeypatch.setattr(tasks.sync_router, "delay", mock.Mock())


@pytest.fixture
def owner(free_tier):
    return make_isp(free_tier)


def mk_router(isp, name="Tower", mode="both", status="online"):
    return Router.objects.create(isp=isp, name=name, mode=mode, status=status, connection="direct",
                                 host="10.0.0.1", api_password="x")


def mk_bw(isp, name="5 Mbps", down=5000, up=2000, **kw):
    return Bandwidth.objects.create(isp=isp, name=name, download_kbps=down, upload_kbps=up, **kw)


def pkg_body(bw, **kw):
    body = {"kind": "hotspot", "name": "1 Hour", "bandwidth_id": str(bw.pk), "price": "20",
            "validity_value": 1, "validity_unit": "hours"}
    body.update(kw)
    return body


# ---- model rules ------------------------------------------------------------------------------

def test_rate_limit_strings():
    assert Bandwidth(download_kbps=5000, upload_kbps=2000).rate_limit() == "2M/5M"
    assert Bandwidth(download_kbps=512, upload_kbps=256).rate_limit() == "256k/512k"
    bw = Bandwidth(download_kbps=4000, upload_kbps=2000, burst_download_kbps=8000,
                   burst_upload_kbps=4000, burst_seconds=10)
    assert bw.rate_limit() == "2M/4M 4M/8M 1500k/3M 10/10"


def test_expiry_units():
    start = datetime(2026, 1, 31, 18, 0, tzinfo=NBO)
    p = Package(validity_value=1, validity_unit="months")
    assert p.expires_at(start) == datetime(2026, 2, 28, 18, 0, tzinfo=NBO)
    p.validity_value = 12
    assert p.expires_at(start) == datetime(2027, 1, 31, 18, 0, tzinfo=NBO)
    assert Package(validity_value=30, validity_unit="minutes").expires_at(start).minute == 30
    assert Package(validity_value=7, validity_unit="days").expires_at(start).day == 7
    assert add_months(datetime(2028, 1, 31), 1).day == 29  # leap year


# ---- API ----------------------------------------------------------------------------------------

@pytest.mark.django_db
def test_bandwidth_crud_and_validation(client, owner):
    user, isp = owner
    res = call(client, "post", "/bandwidths", user,
               {"name": "10 Mbps", "download_kbps": 10000, "upload_kbps": 5000})
    assert res.status_code == 201, res.content
    assert res.json()["rate_limit"] == "5M/10M"
    assert call(client, "post", "/bandwidths", user,
                {"name": "10 Mbps", "download_kbps": 1, "upload_kbps": 1}).status_code == 422
    assert call(client, "post", "/bandwidths", user,
                {"name": "10 Mbps", "download_kbps": 9000, "upload_kbps": 1000}).status_code == 409
    bad_burst = {"name": "B", "download_kbps": 5000, "upload_kbps": 2000, "burst_download_kbps": 4000,
                 "burst_upload_kbps": 3000, "burst_seconds": 8}
    assert call(client, "post", "/bandwidths", user, bad_burst).status_code == 422
    assert call(client, "post", "/bandwidths", user, {"name": 'x"; /system reset', "download_kbps": 9000,
                                                     "upload_kbps": 1000}).status_code == 422


@pytest.mark.django_db
def test_create_package_marks_routers_and_queues_online_ones(client, owner):
    user, isp = owner
    online, offline = mk_router(isp, "A"), mk_router(isp, "B", status="offline")
    Router.objects.update(packages_synced_at=timezone.now())
    bw = mk_bw(isp)
    with mock.patch.object(services, "queue_sync") as queue:
        with client_commit():
            res = call(client, "post", "/packages", user, pkg_body(bw, data_limit_mb=500, shared_users=2))
    assert res.status_code == 201, res.content
    body = res.json()
    assert body["bandwidth"]["rate_limit"] == "2M/5M" and body["shared_users"] == 2
    queue.assert_called_once_with([online.pk])
    states = {r.name: r.package_sync_state for r in Router.objects.all()}
    assert states == {"A": "pending", "B": "pending"}
    del offline


@contextmanager
def client_commit():
    """Run on_commit callbacks inside a non-transactional test."""
    with mock.patch("django.db.transaction.on_commit", side_effect=lambda fn, *a, **k: fn()):
        yield


@pytest.mark.django_db
def test_package_rules(client, owner):
    user, isp = owner
    bw = mk_bw(isp)
    pppoe_only = mk_router(isp, "Home", mode="pppoe")
    assert call(client, "post", "/packages", user, pkg_body(bw)).status_code == 201
    # same name, same kind -> conflict; same name as PPPoE is fine
    assert call(client, "post", "/packages", user, pkg_body(bw)).status_code == 409
    res = call(client, "post", "/packages", user, pkg_body(bw, kind="pppoe", validity_value=1,
                                                           validity_unit="months", address_pool="pool1",
                                                           shared_users=5))
    assert res.status_code == 201 and res.json()["shared_users"] == 1  # hotspot-only field ignored
    # a hotspot package only on a PPPoE-only router makes no sense
    res = call(client, "post", "/packages", user, pkg_body(bw, name="Daily", all_routers=False,
                                                           router_ids=[str(pppoe_only.pk)]))
    assert res.status_code == 400 and res.json()["error"]["details"]["field"] == "router_ids"
    # another ISP's bandwidth can't be used
    _, other = make_isp(isp.tier, email="o@b.co.ke", name="Other Net")
    res = call(client, "post", "/packages", user, pkg_body(mk_bw(other), name="Weekly"))
    assert res.status_code == 400
    # can't switch kind on edit
    pid = Package.objects.get(kind="hotspot").pk
    assert call(client, "put", f"/packages/{pid}", user, pkg_body(bw, kind="pppoe")).status_code == 400
    # bandwidth in use can't be deleted
    assert call(client, "delete", f"/bandwidths/{bw.pk}", user).status_code == 409


@pytest.mark.django_db
def test_isolation_and_roles(client, owner):
    user, isp = owner
    p = Package.objects.create(isp=isp, kind="hotspot", name="1 Hour", bandwidth=mk_bw(isp), price=20,
                               validity_value=1, validity_unit="hours")
    intruder, _ = make_isp(isp.tier, email="x@y.co.ke", name="Rival Net")
    assert call(client, "get", f"/packages/{p.pk}", intruder).status_code == 404
    assert call(client, "get", "/packages", intruder).json()["items"] == []
    from apps.accounts.models import User
    from apps.tenancy.models import Membership

    support = User.objects.create_user(email="s@k.co.ke", password="x" * 12, full_name="S")
    Membership.objects.create(user=support, isp=isp, role="support")
    assert call(client, "get", "/packages", support).status_code == 200
    assert call(client, "delete", f"/packages/{p.pk}", support).status_code == 403


def test_delete_refuses_a_package_customers_are_using(client, owner):
    from datetime import timedelta

    from apps.subscribers.models import Subscriber

    user, isp = owner
    p = Package.objects.create(isp=isp, kind="hotspot", name="1 Hour", bandwidth=mk_bw(isp), price=20,
                               validity_value=1, validity_unit="hours")
    sub = Subscriber.objects.create(isp=isp, kind="hotspot", username="mwas", package=p,
                                    expires_at=timezone.now() + timedelta(minutes=30))
    res = call(client, "delete", f"/packages/{p.pk}", user)
    assert res.status_code == 409 and "1 customer is using" in res.json()["error"]["message"]
    Subscriber.objects.filter(pk=sub.pk).update(expires_at=timezone.now() - timedelta(minutes=1))
    assert call(client, "delete", f"/packages/{p.pk}", user).status_code == 204
    sub.refresh_from_db()
    assert sub.package_id is None


@pytest.mark.django_db
def test_list_query_count_is_constant(client, owner, django_assert_max_num_queries):
    user, isp = owner
    routers = [mk_router(isp, f"R{i}") for i in range(3)]

    def add(n):
        for _i in range(n):
            bw = mk_bw(isp, name=f"bw{Package.objects.count()}")
            p = Package.objects.create(isp=isp, kind="hotspot", name=f"P{Package.objects.count()}",
                                       bandwidth=bw, price=10, validity_value=1, validity_unit="days",
                                       all_routers=False)
            p.routers.set(routers)

    add(2)
    with CaptureQueriesContext(connection) as small:
        assert call(client, "get", "/packages", user).status_code == 200
    add(20)
    with CaptureQueriesContext(connection) as big:
        res = call(client, "get", "/packages", user)
    assert len(res.json()["items"]) == 22
    # membership+user (1, joined in auth), counts (1), packages+speeds (1), routers prefetch (1)
    assert len(big) == len(small) == 4, [q["sql"][:60] for q in big]


# ---- router sync --------------------------------------------------------------------------------

class FakePath:
    def __init__(self, rows):
        self.rows = rows
        self.n = 100

    def __iter__(self):
        return iter([dict(r) for r in self.rows])

    def add(self, **kw):
        if any(r["name"] == kw["name"] for r in self.rows):
            raise TrapError(message="failure: already have profile with such name")
        self.n += 1
        self.rows.append({".id": f"*{self.n}", **kw})

    def update(self, **kw):
        row = next(r for r in self.rows if r[".id"] == kw[".id"])
        row.update(kw)

    def remove(self, rid):
        row = next(r for r in self.rows if r[".id"] == rid)
        if row.get("in-use"):
            raise TrapError(message="profile is in use")
        self.rows.remove(row)


class FakeApi:
    def __call__(self, cmd, **kw):
        assert cmd.endswith("/unset")
        menu = tuple(cmd.strip("/").split("/")[:-1])
        row = next(r for r in self.menus[menu] if r[".id"] == kw[".id"])
        row.pop(kw["value-name"], None)
        return iter(())

    def __init__(self):
        self.menus = {("ip", "hotspot", "user", "profile"): [{".id": "*1", "name": "default"},
                                                              {".id": "*2", "name": "Taken"}],
                      ("ppp", "profile"): [{".id": "*1", "name": "default"}]}
        self.paths = {}

    def path(self, *menu):
        return self.paths.setdefault(menu, FakePath(self.menus.setdefault(menu, [])))


@pytest.fixture
def fake_router(monkeypatch):
    api = FakeApi()

    @contextmanager
    def session(router):
        yield api

    monkeypatch.setattr(routeros, "session", session)
    return api


@pytest.mark.django_db
def test_sync_reconciles_profiles(owner, fake_router):
    _, isp = owner
    router = mk_router(isp)
    bw = mk_bw(isp)
    hs = Package.objects.create(isp=isp, kind="hotspot", name="1 Hour", bandwidth=bw, price=20,
                                validity_value=1, validity_unit="hours", shared_users=3)
    pp = Package.objects.create(isp=isp, kind="pppoe", name="Home 5M", bandwidth=bw, price=1500,
                                validity_value=1, validity_unit="months", address_pool="pppoe-pool")
    managed = {}
    assert mikrotik.sync(router, services.packages_for(router), managed) == []
    hotspot = fake_router.menus[("ip", "hotspot", "user", "profile")]
    ppp = fake_router.menus[("ppp", "profile")]
    mine = next(r for r in hotspot if r["name"] == "1 Hour")
    assert mine["rate-limit"] == "2M/5M" and mine["shared-users"] == "3"
    assert managed == {"hotspot": {str(hs.pk): "1 Hour"}, "pppoe": {str(pp.pk): "Home 5M"}}
    home = next(r for r in ppp if r["name"] == "Home 5M")
    assert home["remote-address"] == "pppoe-pool" and home["only-one"] == "yes"

    # rename + speed change updates in place; ISP's own profiles untouched; delete removes
    hs.name = "60 Minutes"
    hs.save()
    bw.download_kbps = 10000
    bw.save()
    pp.delete()
    assert mikrotik.sync(router, services.packages_for(router), managed) == []
    assert managed == {"hotspot": {str(hs.pk): "60 Minutes"}, "pppoe": {}}
    assert [r["name"] for r in hotspot] == ["default", "Taken", "60 Minutes"]
    assert hotspot[2]["rate-limit"] == "2M/10M"
    assert [r["name"] for r in ppp] == ["default"]


@pytest.mark.django_db
def test_clearing_pool_unsets_it_on_the_router(owner, fake_router):
    _, isp = owner
    router = mk_router(isp)
    pp = Package.objects.create(isp=isp, kind="pppoe", name="Home", bandwidth=mk_bw(isp), price=1500,
                                validity_value=1, validity_unit="months", address_pool="pool1")
    managed = {}
    mikrotik.sync(router, services.packages_for(router), managed)
    pp.address_pool = ""
    pp.save()
    assert mikrotik.sync(router, services.packages_for(router), managed) == []
    home = next(r for r in fake_router.menus[("ppp", "profile")] if r["name"] == "Home")
    assert "remote-address" not in home


@pytest.mark.django_db
def test_sync_respects_mode_scope_and_conflicts(owner, fake_router):
    _, isp = owner
    router = mk_router(isp, mode="pppoe")
    other = mk_router(isp, "Elsewhere")
    bw = mk_bw(isp)
    Package.objects.create(isp=isp, kind="hotspot", name="Hourly", bandwidth=bw, price=20,
                           validity_value=1, validity_unit="hours")
    scoped = Package.objects.create(isp=isp, kind="pppoe", name="Biz", bandwidth=bw, price=5000,
                                    validity_value=1, validity_unit="months", all_routers=False)
    scoped.routers.set([other])
    managed = {}
    assert mikrotik.sync(router, services.packages_for(router), managed) == []
    assert len(fake_router.menus[("ip", "hotspot", "user", "profile")]) == 2  # PPPoE-only router
    assert len(fake_router.menus[("ppp", "profile")]) == 1  # Biz is only for "Elsewhere"

    router.mode = "both"
    Package.objects.create(isp=isp, kind="hotspot", name="Taken", bandwidth=bw, price=1,
                           validity_value=1, validity_unit="days")
    problems = mikrotik.sync(router, services.packages_for(router), managed)
    assert len(problems) == 1 and "already has its own profile" in problems[0]
    taken = fake_router.menus[("ip", "hotspot", "user", "profile")][1]
    assert taken == {".id": "*2", "name": "Taken"}  # the ISP's own profile is untouched

    # a profile Syltech made that someone deleted in WinBox comes back
    hourly = fake_router.menus[("ip", "hotspot", "user", "profile")].pop()
    assert hourly["name"] == "Hourly"
    assert mikrotik.sync(router, services.packages_for(router), managed)  # still the "Taken" problem
    assert any(r["name"] == "Hourly" for r in fake_router.menus[("ip", "hotspot", "user", "profile")])


@pytest.mark.django_db
def test_sync_task_records_state(owner, fake_router):
    _, isp = owner
    router = mk_router(isp)
    assert router.package_sync_state == "pending"  # new routers get the packages
    assert tasks.sync_router.run(str(router.pk)) == "synced"
    router.refresh_from_db()
    assert router.package_sync_state == "synced"
    assert router.package_profiles == {"hotspot": {}, "pppoe": {}}
    assert tasks.pending_router_ids() == []

    services.packages_changed(isp.pk)
    assert tasks.pending_router_ids() == [router.pk]

    offline = mk_router(isp, "Down", status="offline")
    assert tasks.sync_router.run(str(offline.pk)) == "skipped"

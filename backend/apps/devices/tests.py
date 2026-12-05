from datetime import timedelta
from unittest import mock

import pytest
from django.core.cache import cache
from django.utils import timezone

from apps.devices import live
from apps.devices.api import words
from apps.devices.models import CustomerIssue
from apps.devices.names import describe
from apps.devices.reader import dbm, rate_pair, seconds
from apps.routers.models import Router
from apps.routers.tests import call, make_isp
from apps.subscribers.models import Subscriber, Subscription

pytestmark = pytest.mark.django_db
K = CustomerIssue.Kind


@pytest.fixture(autouse=True)
def _clean_cache():
    cache.clear()


@pytest.fixture
def net(free_tier):
    from apps.packages.models import Bandwidth, Package

    user, isp = make_isp(free_tier)
    r = Router.objects.create(isp=isp, name="Tower", site="Kahawa", mode="both", status="online", connection="direct",
                              host="10.0.0.1", api_password="x")
    bw = Bandwidth.objects.create(isp=isp, name="5M", download_kbps=5000, upload_kbps=2000)
    home = Package.objects.create(isp=isp, kind="pppoe", name="Home 5M", bandwidth=bw, price=1500, validity_value=1,
                                  validity_unit="months")
    now = timezone.now()
    jane = Subscriber.objects.create(isp=isp, kind="pppoe", username="jane", full_name="Jane W", router=r,
                                     package=home, expires_at=now + timedelta(days=20), phone="254712345678")
    Subscription.objects.create(isp=isp, subscriber=jane, package=home, package_name=home.name, price=1500,
                                starts_at=now - timedelta(days=10), expires_at=jane.expires_at)
    return user, isp, r, home, jane


def reading(*, name="jane", uptime=3600, signal=-60, down=2_000_000, cap=5_000_000, sessions=1, queue=True):
    return {"ppp": [{"name": name, "mac": "00:1A:CC:00:00:01", "ip": "10.20.0.5", "uptime": uptime}] * sessions,
            "hotspot": [], "radios": {"00:1A:CC:00:00:01": {"signal": signal, "ap": "wifi1"}},
            "leases": {"00:1A:CC:00:00:01": "Galaxy-A14"},
            "queues": {name: {"down_bps": down, "cap_bps": cap}} if queue else {}}


def open_kinds(sub):
    return set(CustomerIssue.objects.filter(subscriber=sub, ended_at__isnull=True).values_list("kind", flat=True))


def test_parsers_and_names():
    assert seconds("1w2d3h4m5s") == 7 * 86400 + 2 * 86400 + 3 * 3600 + 4 * 60 + 5
    assert seconds("00:12:30") == 750
    assert dbm("-63dBm@6Mbps") == -63 and dbm("-70,-72") == -70 and dbm("") is None
    assert rate_pair("120k/2.4M") == (120_000, 2_400_000)
    assert describe("TECNO-SPARK-10", "00:1A:CC:00:00:01") == {"device": "TECNO SPARK 10", "maker": "Tecno",
                                                                 "private_mac": False}
    assert describe("", "DA:11:22:33:44:55")["private_mac"] is True


def test_a_healthy_session_is_live_state_only(net):
    _, _, r, _, jane = net
    out = live.ingest(r, reading())
    assert out == {"online": 1, "matched": 1, "issues": 0}
    row = cache.get(live.state_key(r.pk))["rows"][0]
    assert row["sub"] == str(jane.pk) and row["maker"] == "Samsung" and row["signal"] == -60
    assert not CustomerIssue.objects.exists()
    jane.refresh_from_db()
    assert jane.last_seen_at is not None


def test_weak_signal_opens_after_three_readings_and_clears(net):
    _, _, r, _, jane = net
    for _ in range(2):
        live.ingest(r, reading(signal=-80))
    assert open_kinds(jane) == set()
    live.ingest(r, reading(signal=-80))
    assert open_kinds(jane) == {K.WEAK_SIGNAL}
    live.ingest(r, reading(signal=-60))
    assert open_kinds(jane) == set()
    assert CustomerIssue.objects.get(kind=K.WEAK_SIGNAL).ended_at is not None


def test_reconnects_counted_from_uptime_going_backwards(net):
    _, _, r, _, jane = net
    t = timezone.now()
    live.ingest(r, reading(uptime=900), now=t)
    for n in range(1, 4):
        live.ingest(r, reading(uptime=20), now=t + timedelta(minutes=n * 5))
        live.ingest(r, reading(uptime=200), now=t + timedelta(minutes=n * 5 + 3))
    assert K.RECONNECTS in open_kinds(jane)
    issue = CustomerIssue.objects.get(kind=K.RECONNECTS)
    assert "Reconnected" in words(issue.kind, issue.evidence)


def test_anomalies_no_limit_over_plan_sharing_and_after_expiry(net):
    _, _, r, _, jane = net
    for _ in range(3):
        live.ingest(r, reading(down=8_000_000, sessions=2))
    assert {K.OVER_PLAN, K.SHARING} <= open_kinds(jane)
    for _ in range(2):
        live.ingest(r, reading(queue=False))
    assert K.NO_LIMIT in open_kinds(jane)
    assert K.OVER_PLAN not in open_kinds(jane)  # cleared while online
    Subscriber.objects.filter(pk=jane.pk).update(expires_at=timezone.now() - timedelta(hours=1))
    live.ingest(r, reading())
    assert K.AFTER_EXPIRY in open_kinds(jane)
    assert CustomerIssue.objects.filter(kind=K.AFTER_EXPIRY).get().anomaly


def test_paid_offline_waits_until_the_router_has_been_watched(net):
    _, _, r, _, jane = net
    assert live.paid_offline()["open"] == 0  # never collected: we don't know yet
    cache.set(live._since_key(r.pk), timezone.now().timestamp() - 3 * 3600, 3600)
    assert live.paid_offline()["open"] == 1
    assert open_kinds(jane) == {K.PAID_OFFLINE}
    live.ingest(r, reading())
    assert live.paid_offline()["closed"] == 1
    assert open_kinds(jane) == set()


def test_issues_offline_customers_close_after_a_while(net):
    _, _, r, _, jane = net
    t = timezone.now()
    for n in range(3):
        live.ingest(r, reading(signal=-82), now=t + timedelta(minutes=n))
    live.ingest(r, {**reading(), "ppp": []}, now=t + timedelta(minutes=10))
    assert open_kinds(jane) == {K.WEAK_SIGNAL}  # offline: can't tell yet
    live.ingest(r, {**reading(), "ppp": []}, now=t + timedelta(minutes=40))
    assert open_kinds(jane) == set()


def test_api_summary_issues_devices_and_subscriber(client, net):
    user, isp, r, _, jane = net
    for _ in range(3):
        live.ingest(r, reading(signal=-81))
    s = call(client, "get", "/analytics/live", user).json()
    assert s["online"] == 1 and s["unhealthy"] == 1 and s["paying"] == 1 and s["health"] == 0
    assert s["makers"] == [{"name": "Samsung", "n": 1}] and s["signal"]["weak"] == 1
    items = call(client, "get", "/analytics/live/issues?group=unhealthy", user).json()["items"]
    assert items[0]["text"].startswith("Weak Wi-Fi signal (-81 dBm)") and items[0]["customer"] == "Jane W"
    d = call(client, "get", "/analytics/live/devices?q=galaxy", user).json()
    assert d["total"] == 1 and d["items"][0]["issues"] == ["weak_signal"]
    one = call(client, "get", f"/analytics/live/subscriber/{jane.pk}", user).json()
    assert one["online"] and one["issues"][0]["kind"] == "weak_signal"


def test_other_isps_never_see_each_others_live_data(client, net, free_tier):
    _, _, r, _, _ = net
    live.ingest(r, reading())
    other, _ = make_isp(free_tier, email="other@example.com", name="Other Net")
    assert call(client, "get", "/analytics/live", other).json()["routers"] == 0
    assert call(client, "get", "/analytics/live/devices", other).json()["total"] == 0


def test_collector_skips_a_busy_router_and_demo_routers_need_no_device(net):
    from apps.devices import tasks

    _, isp, r, _, _ = net
    with mock.patch("apps.devices.tasks.routeros.session") as session, \
            mock.patch("apps.devices.tasks.router_lock") as lock:
        lock.return_value.__enter__.return_value = False
        with mock.patch.object(tasks.collect_router, "retry", side_effect=RuntimeError("retry")) as retry:
            with pytest.raises(RuntimeError):
                tasks.collect_router(str(r.pk))  # busy: tries again in a few seconds, not next minute
            assert retry.call_args.kwargs == {"countdown": 7}
        session.assert_not_called()
    d = Router.objects.create(isp=isp, name="Demo", site="X", mode="both", status="online", connection="demo")
    assert tasks.collect_router(str(d.pk)) == "demo"


def test_a_hotspot_session_counts_for_its_login_and_links_an_unlinked_phone(net):
    _, isp, r, _, _ = net
    old = Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="66:4C:FE:00:00:01")  # bought before, ended
    mwas = Subscriber.objects.create(isp=isp, kind="hotspot", username="Mwas", expires_at=timezone.now() + timedelta(hours=1))
    rd = {"ppp": [], "hotspot": [{"user": "Mwas", "mac": "66:4C:FE:00:00:01", "ip": "10.5.50.9", "uptime": 60, "idle": 0}],
          "radios": {}, "leases": {}, "queues": {}}
    live.ingest(r, rd)
    rows = cache.get(live.state_key(r.pk))["rows"]
    assert rows[0]["sub"] == str(mwas.pk)  # the router's login wins over the phone's older account
    mwas.refresh_from_db()
    old.refresh_from_db()
    assert mwas.mac_address == "66:4C:FE:00:00:01" and old.mac_address == ""  # rejoining now signs it back in


def test_the_routers_sign_in_cookies_link_a_phone_whose_session_already_ended(net):
    _, isp, r, _, _ = net
    mwas = Subscriber.objects.create(isp=isp, kind="hotspot", username="Mwas", expires_at=timezone.now() + timedelta(hours=1))
    rd = {"ppp": [], "hotspot": [], "radios": {}, "leases": {}, "queues": {},
          "cookies": [{"user": "Mwas", "mac": "66:4C:FE:00:00:02"}]}
    live.ingest(r, rd)
    mwas.refresh_from_db()
    assert mwas.mac_address == "66:4C:FE:00:00:02"

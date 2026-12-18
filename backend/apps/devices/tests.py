import json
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


def test_live_monitor_lists_everyone_online_and_offline(client, net):
    user, isp, r, home, jane = net
    old = Subscriber.objects.create(isp=isp, kind="pppoe", username="omar", package=home,
                                    expires_at=timezone.now() + timedelta(days=5),
                                    last_seen_at=timezone.now() - timedelta(days=4))
    live.ingest(r, reading(down=4_800_000))  # jane at 96% of 5M
    m = call(client, "get", "/analytics/live/monitor?kind=pppoe", user).json()
    s = m["summary"]
    assert s["accounts"] == 2 and s["online"] == 1 and s["offline"] == 1 and s["offline3d"] == 1 and s["near"] == 1
    assert [x["login"] for x in m["items"]] == ["jane", "omar"]  # online first
    assert m["items"][0]["ip"] == "10.20.0.5" and m["items"][0]["plan_kbps"] == 5000
    assert call(client, "get", "/analytics/live/monitor?kind=pppoe&status=offline3d", user).json()["items"][0]["sub"] \
        == str(old.pk)
    with mock.patch("apps.devices.speedtest.disconnect.delay") as cut:
        res = call(client, "post", "/analytics/live/monitor/disconnect", user,
                   {"router_id": str(r.pk), "kind": "pppoe", "login": "jane"})
    assert res.status_code == 200 and cut.call_args.args == (str(r.pk), "pppoe", "jane")
    cafe = Subscriber.objects.create(isp=isp, kind="hotspot", username="cafe1", package=home,
                                     expires_at=timezone.now() + timedelta(hours=2))
    every = call(client, "get", "/analytics/live/monitor", user).json()  # everyone, by default
    assert {x["login"]: x["kind"] for x in every["items"]} == {"jane": "pppoe", "omar": "pppoe", "cafe1": "hotspot"}
    assert every["items"][0]["login"] == "jane"
    hs = call(client, "get", "/analytics/live/monitor?kind=hotspot", user).json()
    assert [x["sub"] for x in hs["items"]] == [str(cafe.pk)]


def test_speed_test_for_a_customer_and_a_package(client, net):
    from apps.devices.models import SpeedTest
    from apps.packages.models import Bandwidth

    user, isp, r, home, jane = net
    Bandwidth.objects.filter(pk=home.bandwidth_id).update(burst_download_kbps=10000, burst_seconds=8)
    with mock.patch("apps.devices.speedtest.watch.delay") as watch:
        t = call(client, "post", "/analytics/live/speed-tests", user,
                 {"target": "customer", "subscriber_id": str(jane.pk)}).json()
    watch.assert_called_once_with(t["id"])
    assert t["login"] == "jane" and t["plan"]["down_kbps"] == 5000 and t["plan"]["burst_down_kbps"] == 10000
    SpeedTest.objects.filter(pk=t["id"]).update(router_peak_down_kbps=9800, router_down_kbps=4900)
    body = {"down_kbps": 4850, "up_kbps": 1900, "peak_down_kbps": 9700, "peak_up_kbps": 2100, "latency_ms": 18,
            "jitter_ms": 3, "server": "Nairobi (NBO)", "down_samples": [9700, 9500, 4900, 4850], "up_samples": [1900]}
    done = call(client, "post", f"/analytics/live/speed-tests/{t['id']}/result", user, body).json()
    assert done["status"] == "done" and done["down_kbps"] == 4850 and "9.8 Mbps" in done["router_check"]
    assert call(client, "get", f"/analytics/live/speed-tests?subscriber={jane.pk}", user).json()["items"][0]["id"] \
        == t["id"]
    with mock.patch("apps.devices.speedtest.add_test_login.delay") as add:
        p = call(client, "post", "/analytics/live/speed-tests", user,
                 {"target": "profile", "bandwidth_id": str(home.bandwidth_id)}).json()
    assert p["login"].startswith("speedtest-") and p["package"]["name"] == "Home 5M" and len(p["password"]) == 8
    assert add.call_args.args == (p["id"], p["password"]) and p["valid_minutes"] == 30
    assert not Subscriber.objects.filter(username=p["login"]).exists()  # a test login is never a customer


def test_speed_test_knows_whether_the_device_is_on_the_isps_network(client, net):
    from apps.devices.models import SpeedTest

    user, isp, r, home, jane = net
    Router.objects.filter(pk=r.pk).update(wg_endpoint="102.68.1.20:51820")
    from conftest import bearer

    kw = {"HTTP_AUTHORIZATION": bearer(user)["Authorization"],
          "content_type": "application/json", "data": json.dumps({"target": "customer", "subscriber_id": str(jane.pk)})}
    with mock.patch("apps.devices.speedtest.watch.delay"):
        on = client.post("/api/v1/analytics/live/speed-tests", HTTP_X_FORWARDED_FOR="102.68.1.20", **kw).json()
        off = client.post("/api/v1/analytics/live/speed-tests", HTTP_X_FORWARDED_FOR="41.90.5.5", **kw).json()
        v6 = client.post("/api/v1/analytics/live/speed-tests", HTTP_X_FORWARDED_FOR="2c0f:fe38::1", **kw).json()
    assert on["network"]["on"] is True and off["network"]["on"] is False and v6["network"]["on"] is None
    SpeedTest.objects.filter(pk=off["id"]).update(router_peak_down_kbps=5000)
    body = {"down_kbps": 29000, "up_kbps": 16000, "peak_down_kbps": 30000, "peak_up_kbps": 32000, "latency_ms": 80,
            "jitter_ms": 3, "server": "", "down_samples": [29000], "up_samples": [16000]}
    done = call(client, "post", f"/analytics/live/speed-tests/{off['id']}/result", user, body).json()
    assert done["network"]["on"] is False and "wasn't on your network" in done["router_check"]


def test_the_watch_reads_the_logins_queue_and_test_logins_go_on_with_the_packages_profile(net, monkeypatch):
    from contextlib import contextmanager

    from apps.devices import speedtest
    from apps.devices.models import SpeedTest
    from apps.routers import routeros

    user, isp, r, home, jane = net
    rows = {("ppp", "active"): [{".id": "*1", "name": "jane"}], ("ppp", "secret"): []}

    class Path(list):
        def __init__(self, key):
            super().__init__(rows.setdefault(key, []))
            self.key = key

        def add(self, **kw):
            rows[self.key].append({".id": "*9", **kw})

        def remove(self, i):
            rows[self.key][:] = [x for x in rows[self.key] if x[".id"] != i]

    class Api:
        def path(self, *key):
            return Path(key)

    @contextmanager
    def session(router):
        yield Api()

    monkeypatch.setattr(routeros, "session", session)
    rates = iter([(9_000_000, 1_000_000), (5_000_000, 900_000), (4_900_000, 800_000)])
    monkeypatch.setattr(speedtest, "_queue_rate", lambda api, kind, login: next(rates, None))
    monkeypatch.setattr(speedtest.time, "sleep", lambda s: None)
    monkeypatch.setattr(speedtest, "WATCH_SECONDS", 1000)
    t = SpeedTest.objects.create(isp=isp, target="customer", subscriber=jane, kind="pppoe", login="jane",
                                 router=r, plan_down_kbps=5000)
    assert speedtest.watch(t.pk) == "ok"
    t.refresh_from_db()
    assert t.router_peak_down_kbps == 9000 and t.router_down_kbps == 5000 and t.samples["router_down"][0] == 9000

    Router.objects.filter(pk=r.pk).update(package_profiles={"pppoe": {str(home.pk): "Home 5M"}})
    p = SpeedTest.objects.create(isp=isp, target="package", package=home, kind="pppoe", login="speedtest-abc")
    with mock.patch.object(speedtest.remove_test_login, "apply_async") as later:
        assert speedtest.add_test_login(p.pk, "12345678") == "added on 1"
    secret = rows[("ppp", "secret")][0]
    assert secret["profile"] == "Home 5M" and secret["comment"] == f"syltech-test:{p.pk}" and secret["service"] == "pppoe"
    assert later.call_args.kwargs["countdown"] == 1800
    assert speedtest.remove_test_login(p.pk) == 1 and rows[("ppp", "secret")] == []


def test_pppoe_customers_are_on_every_pppoe_router_and_remember_where_they_were_seen(net):
    from apps.subscribers import mikrotik

    user, isp, r, home, jane = net
    other = Router.objects.create(isp=isp, name="Second", mode="pppoe", status="online", connection="direct",
                                  host="10.0.0.2", api_password="x")
    assert jane in mikrotik.desired(other)["pppoe"]
    live.ingest(other, reading())
    jane.refresh_from_db()
    assert jane.router_id == other.pk


def test_a_speed_test_on_demo_routers_says_there_is_no_router_to_check(net):
    from apps.devices import speedtest
    from apps.devices.models import SpeedTest

    user, isp, r, home, jane = net
    Router.objects.filter(pk=r.pk).update(connection=Router.Connection.DEMO)
    t = SpeedTest.objects.create(isp=isp, target="customer", subscriber=jane, kind="pppoe", login="jane", router=r)
    assert speedtest.watch(t.pk) == "no device"
    t.refresh_from_db()
    assert "this device's own internet" in speedtest.router_check(t)


def test_with_the_go_gateway_the_live_picture_comes_from_syld(client, net, settings):
    import hashlib
    import io

    user, _, r, _, jane = net
    settings.GO_GATEWAY, settings.SYLD_LIVE_URL = True, "http://syld.test:8090"
    row = {"kind": "pppoe", "login": "jane", "mac": "", "ip": "", "uptime": 60, "signal": None, "ap": "", "down_bps": 0,
           "cap_bps": 5_000_000, "plan_kbps": 5000, "down_bytes": 0, "up_bytes": 0, "device": "", "maker": "",
           "private_mac": False, "sub": str(jane.pk), "name": "Jane W", "package": "Home 5M", "issues": []}
    body = json.dumps({str(r.pk): {"at": 1.0, "router": str(r.pk), "router_name": "Tower", "site": "Kahawa", "rows": [row]}})
    with mock.patch("urllib.request.urlopen", return_value=io.BytesIO(body.encode())) as get:
        s = call(client, "get", "/analytics/live", user).json()
    req = get.call_args.args[0]
    assert req.full_url == f"http://syld.test:8090/live?router={r.pk}"
    assert req.get_header("X-syltech-token") == hashlib.sha256(f"syltech-live:{settings.SECRET_KEY}".encode()).hexdigest()
    assert s["online"] == 1
    with mock.patch("urllib.request.urlopen", side_effect=OSError("down")):
        assert live.states([r.pk]) == []  # syld restarting: nobody shown, the page still works

"""Wi-Fi name: what gets renamed on the router, what never does, and the dashboard endpoints."""
from contextlib import contextmanager
from unittest import mock

import pytest

from apps.routers import routeros, services, tasks
from apps.routers.models import Router, wifi_name_or_default
from apps.routers.tests import call, make_isp

pytestmark = pytest.mark.django_db


class FakePath(list):
    def __init__(self, rows):
        super().__init__(rows)
        self.updates = []

    def update(self, **kw):
        self.updates.append(kw)
        row = next(r for r in self if r[".id"] == kw[".id"])
        row.update({k: v for k, v in kw.items() if k != ".id"})


class FakeApi:
    def __init__(self, wireless, wifi=None):
        self.menus = {"wireless": FakePath(wireless), "wifi": FakePath(wifi or [])}

    def path(self, *parts):
        return self.menus[parts[-1]]


def fake_session(api):
    @contextmanager
    def s(router):
        yield api
    return s


def test_only_access_point_radios_are_renamed_and_only_switched_on_when_asked():
    api = FakeApi(
        wireless=[{".id": "*1", "name": "wlan1", "ssid": "MikroTik", "mode": "ap-bridge", "disabled": True},
                  {".id": "*2", "name": "wlan2", "ssid": "HomeUplink", "mode": "station", "disabled": False}],
        wifi=[{".id": "*3", "name": "wifi1", "configuration.ssid": "old", "configuration.mode": "ap",
               "disabled": False}])
    with mock.patch.object(routeros, "session", fake_session(api)):
        routeros.set_wifi_name(Router(), "NeraBand Internet")
    wl, wf = api.menus["wireless"], api.menus["wifi"]
    assert wl[0]["ssid"] == "NeraBand Internet" and wl[0]["disabled"] is True  # renamed, still off
    assert wl[1]["ssid"] == "HomeUplink" and not any(u[".id"] == "*2" for u in wl.updates)  # uplink untouched
    assert wf[0]["configuration.ssid"] == "NeraBand Internet"
    with mock.patch.object(routeros, "session", fake_session(api)):
        radios = routeros.set_wifi_name(Router(), "NeraBand Internet", switch_on=True)
    assert wl[0]["disabled"] is False and {r["name"] for r in radios} == {"wlan1", "wlan2", "wifi1"}


def test_wifi_names_are_kept_valid():
    assert wifi_name_or_default("  NeraBand   Internet\n") == "NeraBand Internet"
    assert len(wifi_name_or_default("Kawangware Chiefs Road Community Wi-Fi Network").encode()) <= 32
    assert wifi_name_or_default("\x00\x01") == "Wi-Fi"


def test_dashboard_sets_a_name_and_the_router_gets_it(client, free_tier):
    owner, isp = make_isp(free_tier, name="NeraBand Internet")
    with mock.patch("apps.routers.tasks.add_peer.delay"):
        r = services.create_router(isp=isp, name="Soko", site="Kawangware", mode="both")
    with mock.patch("apps.routers.tasks.apply_wifi.delay") as push:
        d = call(client, "post", f"/routers/{r.pk}/wifi", owner, {"name": "", "switch_on": True}).json()
    assert push.call_args.args == (str(r.pk), True)
    assert d["wifi_name"] == "" and d["wifi_default"] == "NeraBand Internet"
    api = FakeApi(wireless=[{".id": "*1", "name": "wlan1", "ssid": "MikroTik", "mode": "ap-bridge", "disabled": True}])
    with mock.patch.object(routeros, "session", fake_session(api)):
        assert tasks.apply_wifi(str(r.pk), True) == "ok"
    r.refresh_from_db()
    assert r.radios[0]["ssid"] == "NeraBand Internet" and r.wifi_error == ""
    # its own name; and a business-wide rename only reaches routers without one
    with mock.patch("apps.routers.tasks.apply_wifi.delay"):
        call(client, "post", f"/routers/{r.pk}/wifi", owner, {"name": "NeraBand Kawangware"})
    r.refresh_from_db()
    assert r.effective_wifi_name == "NeraBand Kawangware"
    call(client, "patch", "/isp/current", owner, {"wifi_name": "NeraBand Free Wi-Fi"})
    with mock.patch("apps.routers.tasks.apply_wifi.delay") as push:
        call(client, "post", "/routers/wifi/apply-all", owner)
    assert push.call_count == 0  # Soko has its own name


def test_router_without_an_access_point_says_so(free_tier):
    owner, isp = make_isp(free_tier)
    with mock.patch("apps.routers.tasks.add_peer.delay"):
        r = services.create_router(isp=isp, name="Core", site="", mode="pppoe")
    api = FakeApi(wireless=[])
    with mock.patch.object(routeros, "session", fake_session(api)):
        assert tasks.apply_wifi(str(r.pk)) == "no-ap"
    r.refresh_from_db()
    assert "no Wi-Fi radio" in r.wifi_error


def test_a_spare_radio_in_station_mode_becomes_customer_wifi_only_when_switching_on():
    api = FakeApi(wireless=[{".id": "*1", "name": "wlan1", "ssid": "MikroTik", "mode": "station", "disabled": True,
                             "running": False}])
    with mock.patch.object(routeros, "session", fake_session(api)):
        routeros.set_wifi_name(Router(), "NeraBand Internet")  # just renaming: left alone
    assert api.menus["wireless"][0]["mode"] == "station" and not api.menus["wireless"].updates
    with mock.patch.object(routeros, "session", fake_session(api)):
        routeros.set_wifi_name(Router(), "NeraBand Internet", switch_on=True)
    w = api.menus["wireless"][0]
    assert (w["mode"], w["ssid"], w["disabled"]) == ("ap-bridge", "NeraBand Internet", False)

"""Automatic hotspot: set up on a free wlan1, steps aside when anything is in use, undoes itself on failure."""
from contextlib import contextmanager
from unittest import mock

import pytest
from librouteros.exceptions import TrapError

from apps.routers import routeros
from apps.routers.models import Router

pytestmark = pytest.mark.django_db  # the sign-in page comes from the editable template


class Menu(list):
    def __init__(self, rows=(), fail_on_add=False):
        super().__init__(dict(r) for r in rows)
        self.n, self.fail_on_add = 100, fail_on_add

    def add(self, **kw):
        if self.fail_on_add:
            raise TrapError(message="simulated failure")
        self.n += 1
        self.append({".id": f"*{self.n}", **kw})
        return f"*{self.n}"

    def update(self, **kw):
        row = next((r for r in self if r.get(".id") == kw.get(".id")), None)
        if row is None:  # singleton menus (ip dns)
            self.append({}) if not self else None
            row = self[0]
        row.update({k: v for k, v in kw.items() if k != ".id"})

    def remove(self, *ids):
        for i in ids:
            self[:] = [r for r in self if r.get(".id") != i]


class Router6or7:
    def __init__(self, **menus):
        base = {
            "interface/wireless": [{".id": "*1", "name": "wlan1", "mode": "station", "ssid": "MikroTik",
                                    "disabled": True, "running": False}],
            "interface/wireless/security-profiles": [], "interface/bridge/port": [], "ip/address": [],
            "ip/dhcp-client": [{".id": "*2", "interface": "ether1"}], "ip/hotspot": [], "ip/hotspot/profile": [],
            "ip/pool": [], "ip/dhcp-server": [], "ip/dhcp-server/network": [], "ip/dns": [{}],
            "ip/firewall/filter": [], "ip/firewall/nat": [], "ip/hotspot/walled-garden": [],
            "ip/hotspot/walled-garden/ip": [], "file": [{".id": "*f", "name": "hotspot/login.html", "contents": "x"}],
        }
        base.update(menus)
        self.m = {k: v if isinstance(v, Menu) else Menu(v) for k, v in base.items()}

    def path(self, *parts):
        key = "/".join(parts)
        if key not in self.m:
            raise TrapError(message="no such command")
        return self.m[key]


def run(api):
    @contextmanager
    def s(router):
        yield api
    with mock.patch.object(routeros, "session", s):
        return routeros.setup_hotspot(Router(), "NeraBand Internet", "https://syl.example/portal/neraband",
                                      "syl.example", "50.16.18.94")


def test_free_wlan1_becomes_an_open_hotspot_with_syltechs_sign_in_page():
    api = Router6or7()
    res = run(api)
    assert res.state == "ready" and "NeraBand Internet" in res.note
    w = api.m["interface/wireless"][0]
    assert (w["mode"], w["ssid"], w["disabled"]) == ("ap-bridge", "NeraBand Internet", False)
    assert w["security-profile"] == "syltech-open"
    assert api.m["ip/hotspot"][0]["interface"] == "wlan1"
    prof = api.m["ip/hotspot/profile"][0]
    assert prof["dns-name"] == "login.wifi" and prof["mac-auth-mode"] == "mac-as-username"
    page = api.m["file"][0]["contents"]
    assert "https://syl.example/portal/neraband?mac=$(mac)" in page and "$(link-login-only)" in page
    drops = [f for f in api.m["ip/firewall/filter"] if f["dst-port"] == "53"]
    assert {(f["in-interface"], f["protocol"]) for f in drops} == {("ether1", "udp"), ("ether1", "tcp")}  # no open DNS
    assert api.m["ip/hotspot/walled-garden/ip"][0]["dst-address"] == "50.16.18.94"


@pytest.mark.parametrize("menus, why", [
    ({"ip/hotspot": [{".id": "*9", "name": "theirs"}]}, "already has a hotspot"),
    ({"interface/bridge/port": [{".id": "*9", "interface": "wlan1", "bridge": "bridge"}]}, "part of a bridge"),
    ({"ip/address": [{".id": "*9", "interface": "wlan1", "address": "192.168.88.1/24"}]}, "already has an address"),
    ({"ip/dhcp-client": [{".id": "*9", "interface": "wlan1"}]}, "connects to the internet"),
    ({"interface/wireless": [{".id": "*1", "name": "wlan1", "mode": "station", "disabled": False, "running": True}]},
     "connects to the internet"),
    ({"ip/address": [{".id": "*9", "interface": "ether3", "address": "10.5.50.1/24"}]}, "10.5.50.x"),
    ({"interface/wireless": []}, "no Wi-Fi radio"),
])
def test_steps_aside_without_changing_anything(menus, why):
    api = Router6or7(**menus)
    before = {k: [dict(r) for r in v] for k, v in api.m.items()}
    res = run(api)
    assert res.state == "skipped" and why in res.note
    assert {k: [dict(r) for r in v] for k, v in api.m.items()} == before


def test_a_failure_halfway_removes_everything_it_added():
    api = Router6or7(**{"ip/hotspot": Menu(fail_on_add=True)})
    res = run(api)
    assert res.state == "failed" and "nothing was changed" in res.note
    w = api.m["interface/wireless"][0]
    assert (w["mode"], w["disabled"], w["ssid"]) == ("station", True, "MikroTik")  # wlan1 as it was
    assert not api.m["interface/wireless/security-profiles"]
    for k in ("ip/address", "ip/pool", "ip/dhcp-server", "ip/dhcp-server/network", "ip/firewall/nat",
              "ip/firewall/filter", "ip/hotspot/profile"):
        left = [r for r in api.m[k] if r.get("comment") == routeros.HS_COMMENT or "syltech" in str(r.get("name"))]
        assert not left, k

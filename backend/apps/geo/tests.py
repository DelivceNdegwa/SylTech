from unittest import mock

import pytest

from apps.accounts.models import User
from apps.geo import kenya
from apps.routers.tests import call, make_isp
from apps.subscribers.models import Subscriber
from apps.tenancy.models import Membership

pytestmark = pytest.mark.django_db


def test_offline_lookup_knows_counties_wards_and_borders():
    assert kenya.locate(-1.1840, 36.9060).county == "Nairobi"  # Kahawa West, near the Kiambu border
    assert kenya.locate(-1.1018, 37.0136) == kenya.Area("Kiambu", "Juja", "Juja")
    assert kenya.locate(-4.0435, 39.6682).county == "Mombasa"
    assert kenya.locate(0.3476, 32.5825) is None  # Kampala
    assert len(kenya.counties()) == 47


def test_router_pin_fills_its_county_and_ward(client, free_tier):
    owner, isp = make_isp(free_tier)
    res = call(client, "post", "/routers", owner, {"name": "Juja tower", "latitude": -1.1018,
                                                   "longitude": 37.0136})
    assert res.status_code == 201, res.content
    assert (res.json()["county"], res.json()["ward"]) == ("Kiambu", "Juja")
    rid = res.json()["id"]
    res = call(client, "patch", f"/routers/{rid}", owner, {"latitude": -1.2190, "longitude": 36.8920})
    assert res.json()["county"] == "Nairobi" and res.json()["subcounty"] == "Roysambu"


def test_installer_can_pin_a_customer_on_site_but_finance_cant(client, free_tier):
    owner, isp = make_isp(free_tier)
    sub = Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="02:00:00:00:00:01")
    tech = User.objects.create_user(email="t@kahawa.co.ke", password="x" * 12, full_name="Tech")
    Membership.objects.create(user=tech, isp=isp, role="technician")
    fin = User.objects.create_user(email="f@kahawa.co.ke", password="x" * 12, full_name="Fin")
    Membership.objects.create(user=fin, isp=isp, role="finance")
    body = {"latitude": -1.0905, "longitude": 37.005, "location": "Gachororo, blue gate"}
    assert call(client, "put", f"/subscribers/{sub.pk}/location", fin, body).status_code == 403
    res = call(client, "put", f"/subscribers/{sub.pk}/location", tech, body)
    assert res.status_code == 200, res.content
    d = res.json()
    assert (d["county"], d["ward"], d["location"]) == ("Kiambu", "Juja", "Gachororo, blue gate") and d["located_at"]
    assert call(client, "patch", f"/subscribers/{sub.pk}", tech, {"notes": "x"}).status_code == 403  # only location
    res = call(client, "put", f"/subscribers/{sub.pk}/location", owner, {"latitude": None, "longitude": None})
    assert res.json()["county"] == "" and res.json()["latitude"] is None


def _fake(features):
    resp = mock.Mock()
    resp.json.return_value = {"features": features}
    resp.raise_for_status.return_value = None
    return resp


def test_place_search_and_reverse_are_cached_and_kenya_only(client, free_tier):
    owner, _ = make_isp(free_tier)
    feats = [{"properties": {"name": "Gachororo", "type": "locality", "city": "Juja", "county": "Kiambu",
                             "countrycode": "KE"}, "geometry": {"coordinates": [37.02, -1.0893]}},
             {"properties": {"name": "Gachororo", "countrycode": "UG"}, "geometry": {"coordinates": [32.5, 0.3]}}]
    with mock.patch("apps.geo.api.httpx.get", return_value=_fake(feats)) as get:
        res = call(client, "get", "/geo/search?q=gachororo", owner)
        assert [p["name"] for p in res.json()] == ["Gachororo"] and res.json()[0]["county"] == "Kiambu"
        call(client, "get", "/geo/search?q=Gachororo", owner)
        assert get.call_count == 1  # cached
    rev = [{"properties": {"name": "Joe Apartments", "type": "house", "locality": "Kiairia"},
            "geometry": {"coordinates": [37.005, -1.0905]}}]
    with mock.patch("apps.geo.api.httpx.get", return_value=_fake(rev)):
        res = call(client, "get", "/geo/reverse?lat=-1.0905&lng=37.005", owner).json()
    assert res["name"] == "Kiairia" and res["ward"] == "Juja"
    import httpx
    with mock.patch("apps.geo.api.httpx.get", side_effect=httpx.ConnectError("down")):
        res = call(client, "get", "/geo/reverse?lat=-1.2190&lng=36.8920", owner).json()
    assert res["county"] == "Nairobi" and res["name"]  # still useful offline


def test_outlines_for_both_sides(client, free_tier, platform_admin):
    owner, _ = make_isp(free_tier)
    res = call(client, "get", "/geo/counties.geojson", owner)
    assert res.status_code == 200 and len(res.json()["features"]) == 47
    res = call(client, "get", "/geo/counties/Kiambu/wards.geojson", platform_admin)  # platform token
    assert res.status_code == 200 and {f["properties"]["name"] for f in res.json()["features"]} >= {"Juja"}
    assert call(client, "get", "/geo/counties/Atlantis/wards.geojson", owner).status_code == 404

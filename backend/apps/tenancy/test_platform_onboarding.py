"""Syltech staff adding ISPs (sign-up can be invitation-only), the setup checklist, and map listing switches."""
import json

import pytest

from apps.accounts import invites, tokens
from apps.accounts.models import User
from apps.content.models import Directory
from apps.routers.models import Router
from apps.routers.tests import call, make_isp
from apps.subscribers import listing
from apps.tenancy.models import ISP

pytestmark = pytest.mark.django_db
API = "/api/v1"


def test_staff_add_an_isp_and_the_owner_joins_by_invitation(client, platform_admin, free_tier):
    body = {"isp_name": "Kawangware Wi-Fi", "owner_name": "Amina Otieno", "email": "amina@kw.co.ke",
            "phone": "0712 345 678", "addons": ["vouchers"]}
    res = call(client, "post", "/platform/isps", platform_admin, body)
    assert res.status_code == 201, res.content
    d = res.json()
    assert d["isp"]["owner_joined"] is False and d["token"]
    owner = User.objects.get(email="amina@kw.co.ke")
    assert not owner.has_usable_password()
    steps = {s["key"]: s["done"] for s in call(client, "get", f"/platform/isps/{d['isp']['id']}/setup",
                                                 platform_admin).json()["steps"]}
    assert steps == {"joined": False, "router": False, "online": False, "hotspot": False, "packages": False,
                     "payments": False, "listed": False}
    again = call(client, "post", f"/platform/isps/{d['isp']['id']}/invite", platform_admin).json()
    assert again["token"] != d["token"] and invites.read(d["token"], tokens.ISP) is None  # the old link dies
    ok = client.post(f"{API}/auth/join", json.dumps({"token": again["token"], "password": "Str0ng-pass-2026"}),
                     content_type="application/json")
    assert ok.status_code == 200, ok.content
    assert call(client, "get", f"/platform/isps/{d['isp']['id']}/setup", platform_admin).json()["steps"][0]["done"]
    assert call(client, "post", "/platform/isps", platform_admin, body).status_code == 409  # same email


def test_signup_can_be_invitation_only(client, free_tier):
    body = {"isp_name": "Juja Net", "owner_name": "Owner", "email": "o@juja.co.ke", "phone": "0712345679",
            "password": "Str0ng-pass-2026"}
    assert client.get(f"{API}/site/signup").json()["open"] is True
    Directory.objects.update_or_create(pk=1, defaults={"open_signup": False})
    assert client.get(f"{API}/site/signup").json()["open"] is False
    res = client.post(f"{API}/auth/register-isp", json.dumps(body), content_type="application/json")
    assert res.status_code == 403 and res.json()["error"]["code"] == "signup_closed"
    assert not ISP.objects.filter(name="Juja Net").exists()


def test_isps_can_be_listed_before_they_connect_mpesa(free_tier):
    from django.core.cache import cache

    _, isp = make_isp(free_tier)
    Router.objects.create(isp=isp, name="Tower", mode="hotspot", status="online", connection="direct",
                          host="10.0.0.1", api_password="x", latitude=-1.28, longitude=36.75)
    cache.delete(listing.DIRECTORY_KEY)
    assert listing.listable([isp.pk]) == set() and listing.status(isp)["listed"] is False
    Directory.objects.update_or_create(pk=1, defaults={"list_without_payments": True})
    listing.forget_directory()
    assert listing.listable([isp.pk]) == {isp.pk} and listing.status(isp)["listed"] is True


def test_qr_codes_for_the_packages_page_and_the_wifi(client, free_tier):
    owner, isp = make_isp(free_tier)
    svg = call(client, "get", "/isp/qr?target=packages", owner)
    assert svg.status_code == 200 and svg["Content-Type"] == "image/svg+xml" and b"<svg" in svg.content
    png = call(client, "get", "/isp/qr?target=wifi&fmt=png&download=true", owner)
    assert png.content.startswith(b"\x89PNG") and "kahawa-net-wifi-qr.png" in png["Content-Disposition"]

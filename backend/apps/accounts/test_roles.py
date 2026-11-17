"""Roles on both sides: who may reach what, staff invitations, and the paid Team add-on."""

import json
from decimal import Decimal

import pytest

from apps.accounts import invites, roles, tokens
from apps.accounts.models import User
from apps.routers.tests import make_isp
from apps.tenancy.models import Membership
from conftest import bearer

pytestmark = pytest.mark.django_db
API = "/api/v1"


def get(client, path, user):
    return client.get(API + path, HTTP_AUTHORIZATION=bearer(user)["Authorization"])


def send(client, method, path, user, body=None):
    return getattr(client, method)(API + path, data=json.dumps(body or {}), content_type="application/json",
                                   HTTP_AUTHORIZATION=bearer(user)["Authorization"])


def staff(role, email=None):
    u = User.objects.create_user(email=email or f"{role}@syltech.co.ke", password="Str0ng-pass-2026",
                                 full_name=role.title(), is_platform_admin=True, platform_role=role)
    return u


# ---- the tables ------------------------------------------------------------------------------------

def test_platform_table():
    assert roles.platform_allowed("finance", "GET", "/platform/billing/invoices")
    assert roles.platform_allowed("finance", "PUT", "/platform/sms/pricing")
    assert not roles.platform_allowed("finance", "PUT", "/platform/sms/providers/1")
    assert roles.platform_allowed("tech", "PUT", "/platform/sms/providers/1")
    assert not roles.platform_allowed("tech", "GET", "/platform/billing/invoices")
    assert roles.platform_allowed("support", "GET", "/platform/security/payment-mode")  # the banner
    assert not roles.platform_allowed("support", "PUT", "/platform/security/payment-mode")
    assert not roles.platform_allowed("network_admin", "GET", "/platform/staff")
    assert not roles.platform_allowed("tech", "GET", "/platform/something-new")  # unlisted: super admins only
    assert roles.platform_allowed("super_admin", "DELETE", "/platform/something-new")


def test_isp_table():
    assert roles.isp_allowed("finance", "GET", "/isp/billing/invoices")
    assert not roles.isp_allowed("finance", "POST", "/routers")
    assert roles.isp_allowed("technician", "POST", "/routers/abc/sync")
    assert not roles.isp_allowed("technician", "GET", "/analytics/payments")
    assert roles.isp_allowed("support", "POST", "/subscribers")
    assert not roles.isp_allowed("support", "GET", "/isp/team")
    assert roles.isp_allowed("owner", "DELETE", "/anything")


# ---- platform ------------------------------------------------------------------------------------

def test_platform_roles_are_enforced_on_requests(client, platform_admin):
    finance, tech = staff("finance"), staff("tech")
    assert get(client, "/platform/billing/invoices", finance).status_code == 200
    r = get(client, "/platform/billing/invoices", tech)
    assert r.status_code == 403 and r.json()["error"]["code"] == "role_forbidden"
    assert get(client, "/platform/sms/providers", tech).status_code == 200
    assert get(client, "/platform/staff", finance).status_code == 403
    me = get(client, "/platform-auth/me", finance).json()
    assert me["platform_role"] == "finance" and me["platform_access"]["billing"] == "write"
    assert "staff" not in me["platform_access"] and me["platform_access"]["isps"] == "write"
    assert get(client, "/platform-auth/me", platform_admin).json()["platform_access"]["staff"] == "write"


def test_inviting_platform_staff_and_joining(client, platform_admin):
    res = send(client, "post", "/platform/staff", platform_admin,
               {"email": "Amina@Syltech.co.ke", "full_name": "Amina  Otieno", "role": "network_admin"})
    assert res.status_code == 201, res.content
    token = res.json()["token"]
    amina = User.objects.get(email="amina@syltech.co.ke")
    assert amina.is_platform_admin and not amina.has_usable_password()
    info = client.get(f"{API}/platform-auth/join", {"t": token}).json()
    assert info == {"email": "amina@syltech.co.ke", "full_name": "Amina Otieno", "workspace": "Syltech",
                    "role": "Network admin"}
    assert client.post(f"{API}/auth/join", json.dumps({"token": token, "password": "Str0ng-pass-2026"}),
                       content_type="application/json").status_code == 400  # wrong side
    weak = client.post(f"{API}/platform-auth/join", json.dumps({"token": token, "password": "password"}),
                       content_type="application/json")
    assert weak.status_code == 400 and weak.json()["error"]["code"] == "weak_password"
    ok = client.post(f"{API}/platform-auth/join", json.dumps({"token": token, "password": "Str0ng-pass-2026"}),
                     content_type="application/json")
    assert ok.status_code == 200 and ok.json()["user"]["platform_role"] == "network_admin"
    again = client.post(f"{API}/platform-auth/join", json.dumps({"token": token, "password": "Str0ng-pass-2027"}),
                        content_type="application/json")
    assert again.status_code == 400  # a link works once


def test_keeping_a_super_admin_and_changing_roles(client, platform_admin):
    boss = staff("super_admin", "boss@syltech.co.ke")
    res = send(client, "patch", f"/platform/staff/{boss.pk}", platform_admin, {"role": "finance"})
    assert res.status_code == 400 and res.json()["error"]["code"] == "last_super_admin"
    other = staff("support")
    before = other.token_version
    res = send(client, "patch", f"/platform/staff/{other.pk}", platform_admin, {"role": "finance"})
    assert res.json()["role"] == "finance"
    other.refresh_from_db()
    assert other.token_version == before + 1  # signed out, so the new menu applies at once
    assert send(client, "patch", f"/platform/staff/{other.pk}", platform_admin, {"is_active": False}).json()[
        "is_active"] is False
    assert send(client, "post", "/platform/staff", platform_admin,
                {"email": "owner@kahawa.co.ke", "full_name": "X Y", "role": "tech"}).status_code in (201, 409)


# ---- ISP team (paid add-on) ----------------------------------------------------------------------

@pytest.fixture
def isp(free_tier):
    user, isp = make_isp(free_tier)
    return user, isp


def test_team_needs_the_addon_and_a_yes_to_the_rate(client, isp):
    from apps.billing.models import AddonPricing

    owner, shop = isp
    AddonPricing.objects.update_or_create(pk=1, defaults={"staff_monthly_fee": Decimal("150.00")})
    res = send(client, "post", "/isp/team", owner, {"email": "s@kahawa.co.ke", "full_name": "Sam", "role": "support"})
    assert res.status_code == 400 and res.json()["error"]["code"] == "addon_off"
    res = send(client, "patch", "/isp/current", owner, {"addons": {"team": True}})
    assert res.json()["error"]["details"]["prices"]["team"]["rate"] == "150.00"
    res = send(client, "patch", "/isp/current", owner, {"addons": {"team": True}, "accept_charges": ["team"]})
    assert res.json()["addons"]["team"] is True


def test_team_invite_roles_and_billing(client, isp):
    from apps.billing.models import AddonPricing
    from apps.billing.services import current_invoice

    owner, shop = isp
    AddonPricing.objects.update_or_create(pk=1, defaults={"staff_monthly_fee": Decimal("150.00")})
    shop.addons = {**shop.addons, "team": True}
    shop.save()
    sam_in = {"email": "sam@kahawa.co.ke", "full_name": "Sam K", "role": "finance"}
    res = send(client, "post", "/isp/team", owner, sam_in)
    assert res.status_code == 201 and res.json()["token"]
    sam = User.objects.get(email="sam@kahawa.co.ke")
    assert invites.read(res.json()["token"], tokens.ISP) == sam
    inv = current_invoice(shop)
    assert (inv.staff_count, inv.staff_rate, inv.staff_fee) == (1, Decimal("150.00"), Decimal("150.00"))
    # Sam (finance) sees money, not routers; the menu says the same
    me = get(client, "/isp/current", sam).json()
    assert me["access"]["billing"] == "write" and "routers" not in me["access"]
    assert get(client, "/isp/billing", sam).status_code == 200
    assert get(client, "/routers", sam).status_code == 403
    # Switching Team off removes staff access and the charge
    send(client, "patch", "/isp/current", owner, {"addons": {"team": False}})
    assert not Membership.objects.get(user=sam).is_active
    assert current_invoice(shop).staff_fee == 0
    assert get(client, "/isp/current", sam).status_code == 403


def test_only_the_owner_manages_admins(client, isp):
    owner, shop = isp
    shop.addons = {**shop.addons, "team": True}
    shop.save()
    send(client, "post", "/isp/team", owner, {"email": "ann@kahawa.co.ke", "full_name": "Ann", "role": "admin"})
    ann = User.objects.get(email="ann@kahawa.co.ke")
    ann.set_password("Str0ng-pass-2026")
    ann.save()
    res = send(client, "post", "/isp/team", ann, {"email": "bo@kahawa.co.ke", "full_name": "Bo", "role": "admin"})
    assert res.status_code == 403
    res = send(client, "post", "/isp/team", ann, {"email": "bo@kahawa.co.ke", "full_name": "Bo", "role": "support"})
    assert res.status_code == 201
    assert send(client, "patch", f"/isp/team/{owner.pk}", ann, {"is_active": False}).status_code == 403


def test_someone_working_for_another_isp_cant_be_added_yet(client, isp, free_tier):
    owner, shop = isp
    shop.addons = {**shop.addons, "team": True}
    shop.save()
    make_isp(free_tier, email="mary@other.co.ke", name="Other Net")
    mary = {"email": "mary@other.co.ke", "full_name": "Mary", "role": "support"}
    res = send(client, "post", "/isp/team", owner, mary)
    assert res.status_code == 409 and res.json()["error"]["code"] == "other_workspace"


def test_removed_staff_can_be_given_access_again(client, isp):
    owner, shop = isp
    shop.addons = {**shop.addons, "team": True}
    shop.save()
    send(client, "post", "/isp/team", owner, {"email": "sam@kahawa.co.ke", "full_name": "Sam", "role": "support"})
    sam = User.objects.get(email="sam@kahawa.co.ke")
    send(client, "patch", f"/isp/team/{sam.pk}", owner, {"is_active": False})
    res = send(client, "post", "/isp/team", owner, {"email": "sam@kahawa.co.ke", "full_name": "Sam", "role": "finance"})
    assert res.status_code == 201
    assert Membership.objects.get(user=sam, isp=shop).role == "finance"


def test_platform_accounts_cant_join_an_isp_team(client, isp, platform_admin):
    owner, shop = isp
    shop.addons = {**shop.addons, "team": True}
    shop.save()
    body = {"email": platform_admin.email, "full_name": "Xavier", "role": "support"}
    res = send(client, "post", "/isp/team", owner, body)
    assert res.status_code == 409


@pytest.mark.django_db
def test_superusers_are_invisible_and_untouchable_from_the_console(client, platform_admin):
    boss = staff("super_admin", "boss@syltech.co.ke")
    listed = [s["email"] for s in get(client, "/platform/staff", boss).json()]
    assert "boss@syltech.co.ke" in listed and platform_admin.email not in listed
    for body in ({"role": "tech"}, {"is_active": False}):
        assert send(client, "patch", f"/platform/staff/{platform_admin.pk}", boss, body).status_code == 404
    assert send(client, "post", f"/platform/staff/{platform_admin.pk}/link", boss).status_code == 404
    # the visible team still needs its own super admin: the hidden superuser doesn't count
    res = send(client, "patch", f"/platform/staff/{boss.pk}", boss, {"role": "tech"})
    assert res.status_code == 400 and res.json()["error"]["code"] == "last_super_admin"
    platform_admin.refresh_from_db()
    assert platform_admin.is_active and platform_admin.is_superuser


@pytest.mark.django_db
def test_nobody_changes_their_own_role(client, platform_admin):
    boss = staff("super_admin", "boss@syltech.co.ke")
    staff("super_admin", "other@syltech.co.ke")
    res = send(client, "patch", f"/platform/staff/{boss.pk}", boss, {"role": "tech"})
    assert res.status_code == 400 and res.json()["error"]["code"] == "self"
    client.force_login(platform_admin)  # Django admin: even a superuser can't edit their own access there
    page = client.get(f"/django-admin/accounts/user/{platform_admin.pk}/change/").content.decode()
    assert 'name="platform_role"' not in page and 'name="is_superuser"' not in page
    other = client.get(f"/django-admin/accounts/user/{boss.pk}/change/").content.decode()
    assert 'name="platform_role"' in other

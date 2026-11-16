import json
import uuid
from datetime import timedelta

import pytest
from django.core.cache import cache
from django.db import connection, transaction
from django.test.utils import CaptureQueriesContext
from django.utils import timezone

from apps.accounts.models import User
from apps.audit.models import AuditLog
from apps.core.errors import TierLimitReached
from apps.tenancy import limits
from apps.tenancy.models import ISP, Membership, Tier
from conftest import bearer

API = "/api/v1"
SIGNUP = {
    "isp_name": "Kahawa Net",
    "owner_name": "Jane Wanjiku",
    "email": "Jane@Kahawa.co.ke",
    "phone": "0712345678",
    "password": "Str0ng-pass-2026",
}


def post(client, path, body, **headers):
    return client.post(API + path, data=json.dumps(body), content_type="application/json",
                       **headers)


def patch(client, path, body, **headers):
    return client.patch(API + path, data=json.dumps(body), content_type="application/json",
                        **headers)


def hdr(user):
    return {"HTTP_AUTHORIZATION": bearer(user)["Authorization"]}


# ---- registration ----------------------------------------------------------------------------

@pytest.mark.django_db
def test_register_isp_creates_owner_isp_on_default_tier(client, free_tier):
    res = post(client, "/auth/register-isp", SIGNUP)
    assert res.status_code == 201, res.content
    body = res.json()
    assert body["user"]["email"] == "jane@kahawa.co.ke"
    assert body["user"]["memberships"][0]["role"] == "owner"
    isp = ISP.objects.get()
    assert isp.tier == free_tier
    assert isp.phone == "+254712345678"
    assert isp.slug == "kahawa-net"
    assert isp.tier_expires_at is None  # Free tier has no trial_days
    assert Membership.objects.filter(isp=isp, user__email="jane@kahawa.co.ke", role="owner").exists()
    assert AuditLog.objects.filter(action="isp.registered", isp=isp).exists()
    # Browser session cookies are set and httpOnly
    assert res.cookies["syl_access"]["httponly"]
    assert res.cookies["syl_refresh"]["path"] == "/api/v1/auth"


@pytest.mark.django_db
def test_register_duplicate_email_is_rejected(client, free_tier):
    assert post(client, "/auth/register-isp", SIGNUP).status_code == 201
    res = post(client, "/auth/register-isp", {**SIGNUP, "isp_name": "Other"})
    assert res.status_code == 409
    assert res.json()["error"]["code"] == "email_taken"
    assert ISP.objects.count() == 1


@pytest.mark.django_db
@pytest.mark.parametrize("field,value,code", [
    ("phone", "12345", "validation_error"),
    ("email", "not-an-email", "validation_error"),
    ("password", "password1", "weak_password"),
])
def test_register_validation(client, free_tier, field, value, code):
    res = post(client, "/auth/register-isp", {**SIGNUP, field: value})
    assert res.status_code in (400, 422)
    assert res.json()["error"]["code"] == code
    assert not ISP.objects.exists()


@pytest.mark.django_db
def test_register_uses_whichever_tier_is_default(client, free_tier):
    trial = Tier.objects.create(code="trial", name="Trial", trial_days=14, max_routers=3)
    Tier.objects.filter(pk=free_tier.pk).update(is_default_signup=False)
    Tier.objects.filter(pk=trial.pk).update(is_default_signup=True)
    assert post(client, "/auth/register-isp", SIGNUP).status_code == 201
    isp = ISP.objects.get()
    assert isp.tier.code == "trial"
    assert (isp.tier_expires_at - isp.tier_started_at).days == 14


@pytest.mark.django_db
def test_register_is_rate_limited(client, free_tier):
    for i in range(10):
        post(client, "/auth/register-isp", {**SIGNUP, "email": f"u{i}@x.co.ke"})
    res = post(client, "/auth/register-isp", {**SIGNUP, "email": "late@x.co.ke"})
    assert res.status_code == 429


# ---- login / session -------------------------------------------------------------------------

@pytest.mark.django_db
def test_login_and_cookie_session(client, free_tier):
    post(client, "/auth/register-isp", SIGNUP)
    client.cookies.clear()
    bad = post(client, "/auth/login", {"email": SIGNUP["email"], "password": "wrong"})
    assert bad.status_code == 401
    ok = post(client, "/auth/login", {"email": SIGNUP["email"], "password": SIGNUP["password"]})
    assert ok.status_code == 200
    # Cookie-authenticated GET works without any header
    current = client.get(API + "/isp/current")
    assert current.status_code == 200, current.content
    data = current.json()
    assert data["tier"]["code"] == "free"
    assert data["usage"]["staff"] == {"used": 1, "limit": 2}
    assert data["usage"]["routers"]["limit"] is None  # routers are unlimited; pricing is per subscriber


@pytest.mark.django_db
def test_cookie_writes_require_csrf(client, platform_admin, free_tier):
    post(client, "/platform-auth/login", {"email": platform_admin.email, "password": "Adm1n-pass-123"})
    no_csrf = patch(client, f"/platform/tiers/{free_tier.pk}", {"max_routers": 2})
    assert no_csrf.status_code == 403
    assert no_csrf.json()["error"]["code"] == "csrf_failed"
    token = client.cookies["csrftoken"].value
    with_csrf = patch(client, f"/platform/tiers/{free_tier.pk}", {"max_routers": 2},
                      HTTP_X_CSRFTOKEN=token)
    assert with_csrf.status_code == 200, with_csrf.content


@pytest.mark.django_db
def test_refresh_rotates_and_logout_clears(client, free_tier):
    post(client, "/auth/register-isp", SIGNUP)
    assert post(client, "/auth/refresh", {}).status_code == 200
    post(client, "/auth/logout", {})
    assert client.cookies["syl_access"].value == ""
    assert client.get(API + "/isp/current").status_code == 401


@pytest.mark.django_db
def test_token_version_bump_revokes_sessions(client, free_tier):
    post(client, "/auth/register-isp", SIGNUP)
    User.objects.update(token_version=2)
    assert client.get(API + "/isp/current").status_code == 401


# ---- tenant isolation ------------------------------------------------------------------------

@pytest.mark.django_db
def test_user_cannot_act_on_another_isp(client, free_tier):
    post(client, "/auth/register-isp", SIGNUP)
    post(client, "/auth/register-isp", {**SIGNUP, "email": "b@other.co.ke", "isp_name": "Other"})
    a = User.objects.get(email="jane@kahawa.co.ke")
    other = ISP.objects.get(name="Other")
    res = client.get(API + "/isp/current", HTTP_X_ISP_ID=str(other.pk), **hdr(a))
    assert res.status_code == 403
    assert res.json()["error"]["code"] == "no_isp_access"


@pytest.mark.django_db
def test_suspended_isp_is_blocked(client, free_tier):
    post(client, "/auth/register-isp", SIGNUP)
    ISP.objects.update(status=ISP.Status.SUSPENDED)
    user = User.objects.get()
    res = client.get(API + "/isp/current", **hdr(user))
    assert res.status_code == 403
    assert res.json()["error"]["code"] == "isp_suspended"


# ---- tier limits -----------------------------------------------------------------------------

@pytest.mark.django_db
def test_tier_limit_enforced_and_changeable_at_runtime(free_tier):
    owner = User.objects.create_user(email="o@x.co.ke", password="x" * 12, full_name="O")
    from django.utils import timezone

    isp = ISP.objects.create(name="X", slug="x", owner=owner, email="o@x.co.ke", phone="+254700000000",
                             tier=free_tier, tier_started_at=timezone.now())
    Membership.objects.create(user=owner, isp=isp, role="owner")
    Membership.objects.create(
        user=User.objects.create_user(email="s@x.co.ke", password="x" * 12, full_name="S"),
        isp=isp, role="support")
    with pytest.raises(TierLimitReached) as exc, transaction.atomic():
        limits.ensure_within_limit(isp.pk, "staff")  # Free: max_staff=2, used=2
    assert exc.value.details == {"resource": "staff", "limit": 2, "used": 2, "tier": "free"}
    Tier.objects.filter(pk=free_tier.pk).update(max_staff=None)  # unlimited
    with transaction.atomic():
        limits.ensure_within_limit(isp.pk, "staff")


@pytest.mark.django_db(transaction=True)
def test_limit_check_requires_transaction():
    with pytest.raises(RuntimeError):
        limits.ensure_within_limit("00000000-0000-0000-0000-000000000000", "staff")


# ---- platform admin --------------------------------------------------------------------------

@pytest.mark.django_db
def test_platform_endpoints_require_platform_admin(client, free_tier):
    post(client, "/auth/register-isp", SIGNUP)
    owner = User.objects.get()
    # An ISP session isn't a platform session at all: the platform API doesn't recognise it.
    assert client.get(API + "/platform/isps", **hdr(owner)).status_code == 401


@pytest.mark.django_db
def test_platform_admin_changes_tier_and_status(client, platform_admin, free_tier):
    post(client, "/auth/register-isp", SIGNUP)
    isp = ISP.objects.get()
    pro = Tier.objects.create(code="pro", name="Pro", max_routers=None, trial_days=30)
    res = patch(client, f"/platform/isps/{isp.pk}", {"tier_id": pro.pk}, **hdr(platform_admin))
    assert res.status_code == 200, res.content
    assert res.json()["tier_code"] == "pro"
    res = patch(client, f"/platform/isps/{isp.pk}", {"status": "suspended"},
                **hdr(platform_admin))
    assert res.json()["status"] == "suspended"
    assert AuditLog.objects.filter(action="isp.tier_changed").exists()


@pytest.mark.django_db
def test_only_one_default_signup_tier(client, platform_admin, free_tier):
    pro = Tier.objects.create(code="pro", name="Pro")
    res = patch(client, f"/platform/tiers/{pro.pk}", {"is_default_signup": True},
                **hdr(platform_admin))
    assert res.status_code == 200
    assert list(Tier.objects.filter(is_default_signup=True).values_list("code", flat=True)) == ["pro"]


@pytest.mark.django_db
def test_isp_list_query_count_is_constant(client, platform_admin, free_tier):
    def count_queries():
        with CaptureQueriesContext(connection) as ctx:
            res = client.get(API + "/platform/isps?page_size=100", **hdr(platform_admin))
            assert res.status_code == 200
        return len(ctx)

    post(client, "/auth/register-isp", SIGNUP)
    one = count_queries()
    for i in range(15):
        cache.clear()  # stay under the sign-up rate limit
        post(client, "/auth/register-isp", {**SIGNUP, "email": f"x{i}@isp.co.ke",
                                            "isp_name": f"ISP {i}"})
    assert ISP.objects.count() == 16
    assert count_queries() == one


@pytest.mark.django_db
def test_public_tiers_lists_only_public_active(client, free_tier):
    Tier.objects.create(code="hidden", name="Hidden", is_public=False)
    codes = [t["code"] for t in client.get(API + "/tiers").json()]
    assert codes == ["free"]


# ---- ISP profile -------------------------------------------------------------------------------

def _register(client, isp_name="Kahawa Net", email="o@kahawa.co.ke"):
    post(client, "/auth/register-isp", {**SIGNUP, "isp_name": isp_name, "email": email})
    owner = User.objects.get(email=email)
    return owner, ISP.objects.get(owner=owner)


@pytest.mark.django_db
def test_owner_can_rename_isp_and_it_is_audited(client, free_tier):
    owner, isp = _register(client)
    res = patch(client, "/isp/current", {"name": "  Kahawa   Fibre  ", "phone": "0711000111"}, **hdr(owner))
    assert res.status_code == 200, res.content
    body = res.json()
    assert body["name"] == "Kahawa Fibre"
    assert body["phone"] == "+254711000111"
    isp.refresh_from_db()
    assert (isp.name, isp.slug) == ("Kahawa Fibre", "kahawa-net")  # slug is a stable id
    log = AuditLog.objects.get(action="isp.profile_updated")
    assert log.payload["name"] == {"from": "Kahawa Net", "to": "Kahawa Fibre"}


@pytest.mark.django_db
def test_isp_profile_validation(client, free_tier):
    owner, _ = _register(client)
    assert patch(client, "/isp/current", {"name": " a "}, **hdr(owner)).status_code == 422
    assert patch(client, "/isp/current", {"phone": "12345"}, **hdr(owner)).status_code == 422
    assert patch(client, "/isp/current", {"email": "nope"}, **hdr(owner)).status_code == 422


@pytest.mark.django_db
def test_support_staff_cannot_edit_isp_profile(client, free_tier):
    _, isp = _register(client)
    staff = User.objects.create_user(email="s@kahawa.co.ke", password="x" * 12, full_name="S")
    Membership.objects.create(user=staff, isp=isp, role="support")
    assert patch(client, "/isp/current", {"name": "Hijacked"}, **hdr(staff)).status_code == 403
    isp.refresh_from_db()
    assert isp.name == "Kahawa Net"


@pytest.mark.django_db
def test_signup_records_chosen_extras(client, free_tier):
    res = post(client, "/auth/register-isp", {**SIGNUP, "addons": ["sms", "reports"]})
    assert res.status_code == 201, res.content
    isp = ISP.objects.get()
    assert isp.addons == {"sms": True, "vouchers": False, "reports": True, "team": False}
    owner = User.objects.get(email="jane@kahawa.co.ke")
    assert client.get(API + "/isp/current", **hdr(owner)).json()["addons"]["sms"] is True


@pytest.mark.django_db
def test_signup_rejects_unknown_extra(client, free_tier):
    assert post(client, "/auth/register-isp", {**SIGNUP, "addons": ["bitcoin"]}).status_code == 422


@pytest.mark.django_db
def test_extras_can_be_switched_later(client, free_tier):
    owner, isp = _register(client)
    res = patch(client, "/isp/current", {"addons": {"vouchers": True}}, **hdr(owner))
    assert res.json()["addons"] == {"sms": False, "vouchers": True, "reports": False, "team": False}
    # SMS is billed: switching it on needs a yes to the rate, which is recorded
    res = patch(client, "/isp/current", {"addons": {"vouchers": False, "sms": True}}, **hdr(owner))
    assert res.status_code == 400 and res.json()["error"]["code"] == "confirm_charges"
    assert "per SMS unit" in res.json()["error"]["details"]["prices"]["sms"]["unit"]
    res = patch(client, "/isp/current", {"addons": {"vouchers": False, "sms": True}, "accept_charges": ["sms"]},
                **hdr(owner))
    assert res.json()["addons"] == {"sms": True, "vouchers": False, "reports": False, "team": False}
    from apps.audit.models import AuditLog

    assert AuditLog.objects.filter(action="isp.charges_accepted").exists()


# ---- tariff ------------------------------------------------------------------------------------

from decimal import Decimal  # noqa: E402

from apps.tenancy import tariff  # noqa: E402


def put(client, path, body, **headers):
    return client.put(API + path, data=json.dumps(body), content_type="application/json", **headers)


def _customers(isp, pppoe=0, hotspot=0):
    """Active customers of each type, the way the tariff counts them."""
    from apps.packages.models import Bandwidth, Package
    from apps.routers.models import Router
    from apps.subscribers import services as sub_services
    from apps.subscribers.models import Subscriber

    r = Router.objects.create(isp=isp, name=f"R{Router.objects.count()}", mode="both", connection="direct",
                              host="10.0.0.1", api_password="x")
    bw = Bandwidth.objects.create(isp=isp, name=f"bw{Bandwidth.objects.count()}", download_kbps=1000, upload_kbps=500)
    hs = Package.objects.create(isp=isp, kind="hotspot", name=f"h{Package.objects.count()}", bandwidth=bw, price=10,
                                validity_value=1, validity_unit="hours")
    for i in range(pppoe):
        Subscriber.objects.create(isp=isp, kind="pppoe", username=f"u{i}-{r.pk.hex[:6]}", router=r,
                                  expires_at=timezone.now() + timedelta(days=10))
    for i in range(hotspot):
        dev = Subscriber.objects.create(isp=isp, kind="hotspot", mac_address=f"AA:BB:CC:00:{i // 256:02X}:{i % 256:02X}")
        sub_services.assign_package(dev, hs)


@pytest.mark.django_db
def test_demo_tariff_is_seeded_and_priced(client, free_tier, demo_tariff):
    pppoe = tariff.bands("pppoe")
    assert [(b.start, b.up_to, b.monthly_fee) for b in pppoe] == [(0, 50, Decimal("500.00"))]
    assert tariff.band_for(10_000, pppoe).monthly_fee == Decimal("500.00")  # above the last band: last band applies
    assert tariff.bands("hotspot")[0].monthly_fee == Decimal("300.00")
    owner, _ = _register(client)
    billing = client.get(API + "/isp/current", **hdr(owner)).json()["billing"]
    assert billing["subscribers"] == 0 and Decimal(billing["monthly_fee"]) == 0  # no customers yet: nothing to pay
    body = client.get(API + "/tariff").json()  # public, for the sign-up page
    assert set(body) == {"pppoe", "hotspot"}


@pytest.mark.django_db
def test_isp_pays_both_tariffs(client, free_tier, demo_tariff):
    owner, _ = _register(client)
    isp = ISP.objects.get()
    _customers(isp, pppoe=3, hotspot=2)
    billing = client.get(API + "/isp/current", **hdr(owner)).json()["billing"]
    assert billing["pppoe"]["subscribers"] == 3 and Decimal(billing["pppoe"]["fee"]) == 500
    assert billing["hotspot"]["subscribers"] == 2 and Decimal(billing["hotspot"]["fee"]) == 300
    assert Decimal(billing["monthly_fee"]) == 800 and billing["subscribers"] == 5
    # hotspot-only ISP pays no PPPoE base fee
    b = tariff.bill({"pppoe": 0, "hotspot": 4})
    assert b["pppoe"]["fee"] == 0 and b["monthly_fee"] == Decimal("300.00")


@pytest.mark.django_db
def test_platform_admin_replaces_one_tariff(client, free_tier, demo_tariff, platform_admin):
    bands = [{"up_to": 50, "monthly_fee": 500}, {"up_to": 200, "monthly_fee": 1500},
             {"up_to": None, "monthly_fee": 4000}]
    res = put(client, "/platform/tariff", {"kind": "pppoe", "bands": bands}, **hdr(platform_admin))
    assert res.status_code == 200, res.content
    assert [(b["start"], b["up_to"]) for b in res.json()["pppoe"]] == [(0, 50), (51, 200), (201, None)]
    assert [b["up_to"] for b in res.json()["hotspot"]] == [50]  # the other tariff is untouched
    table = tariff.bands("pppoe")
    assert tariff.band_for(51, table).monthly_fee == Decimal("1500.00")
    assert tariff.band_for(9999, table).monthly_fee == Decimal("4000.00")
    assert AuditLog.objects.filter(action="tariff.updated", payload__kind="pppoe").exists()


@pytest.mark.django_db
@pytest.mark.parametrize("bands", [
    [{"up_to": 100, "monthly_fee": 500}, {"up_to": 50, "monthly_fee": 900}],    # not increasing
    [{"up_to": None, "monthly_fee": 500}, {"up_to": 50, "monthly_fee": 900}],   # open band not last
    [{"up_to": 50, "monthly_fee": -1}],                                          # negative fee
    [],
])
def test_invalid_tariff_is_rejected_and_old_one_kept(client, free_tier, demo_tariff, platform_admin, bands):
    res = put(client, "/platform/tariff", {"kind": "hotspot", "bands": bands}, **hdr(platform_admin))
    assert res.status_code in (400, 422)
    assert [b.up_to for b in tariff.bands("hotspot")] == [50]


@pytest.mark.django_db
def test_isp_owner_cannot_change_tariff(client, free_tier, demo_tariff):
    owner, _ = _register(client)
    res = put(client, "/platform/tariff", {"kind": "pppoe", "bands": [{"up_to": None, "monthly_fee": 0}]},
              **hdr(owner))
    assert res.status_code == 401


@pytest.mark.django_db
def test_platform_stats_revenue(client, free_tier, demo_tariff, platform_admin):
    _register(client)
    _register(client, isp_name="Ruiru Net", email="o@ruiru.co.ke")
    a, b = ISP.objects.order_by("created_at")
    _customers(a, pppoe=2, hotspot=1)
    _customers(b, pppoe=1)
    body = client.get(API + "/platform/stats", **hdr(platform_admin)).json()
    assert body["isps_active"] == 2 and body["subscribers_total"] == 4
    assert Decimal(body["monthly_revenue"]) == Decimal("1300")  # (500 + 300) + 500
    assert body["by_band"]["pppoe"][0]["isps"] == 2 and body["by_band"]["hotspot"][0]["isps"] == 1
    assert len(body["signups_30d"]) == 30 and body["signups_30d"][-1] == 2


@pytest.mark.django_db
def test_per_subscriber_rate_is_added_to_base(client, free_tier, demo_tariff, platform_admin):
    bands = [{"up_to": 100, "monthly_fee": 0, "per_subscriber": 5},
             {"up_to": None, "monthly_fee": 200, "per_subscriber": 3}]
    assert put(client, "/platform/tariff", {"kind": "pppoe", "bands": bands}, **hdr(platform_admin)).status_code == 200
    assert tariff.bill({"pppoe": 40})["pppoe"]["fee"] == Decimal("200.00")      # 40 x 5
    assert tariff.bill({"pppoe": 150})["pppoe"]["fee"] == Decimal("650.00")     # 200 + 150 x 3
    bad = [{"up_to": None, "monthly_fee": 0, "per_subscriber": -1}]
    assert put(client, "/platform/tariff", {"kind": "pppoe", "bands": bad}, **hdr(platform_admin)).status_code in (400, 422)


# ---- separate platform sign-in -----------------------------------------------------------------

ADMIN = {"email": "admin@syltech.co.ke", "password": "Adm1n-pass-123"}


@pytest.mark.django_db
def test_platform_admin_cannot_use_isp_login(client, platform_admin):
    res = post(client, "/auth/login", ADMIN)
    assert res.status_code == 403 and res.json()["error"]["code"] == "use_platform_login"
    assert "syl_access" not in res.cookies


@pytest.mark.django_db
def test_isp_owner_cannot_use_platform_login(client, free_tier):
    post(client, "/auth/register-isp", SIGNUP)
    client.cookies.clear()
    res = post(client, "/platform-auth/login", {"email": SIGNUP["email"], "password": SIGNUP["password"]})
    assert res.status_code == 401
    assert res.json()["error"]["message"] == "Incorrect email or password."  # reveals nothing


@pytest.mark.django_db
def test_platform_session_is_separate_and_browser_scoped(client, free_tier, platform_admin):
    res = post(client, "/platform-auth/login", ADMIN)
    assert res.status_code == 200
    assert "syl_padmin_access" in res.cookies and "syl_access" not in res.cookies
    for name in ("syl_padmin_access", "syl_padmin_refresh", "syl_padmin_session"):
        assert res.cookies[name]["max-age"] == ""  # ends when the browser closes
    assert res.cookies["syl_padmin_refresh"]["path"] == "/api/v1/platform-auth"
    assert client.get(API + "/platform/stats").status_code == 200
    assert client.get(API + "/platform-auth/me").json()["is_platform_admin"] is True
    # ...but it's not an ISP session
    assert client.get(API + "/auth/me").status_code == 401
    assert client.get(API + "/isp/current").status_code == 401


@pytest.mark.django_db
def test_platform_refresh_and_logout(client, free_tier, platform_admin):
    post(client, "/platform-auth/login", ADMIN)
    token = client.cookies["csrftoken"].value
    assert post(client, "/platform-auth/refresh", {}, HTTP_X_CSRFTOKEN=token).status_code == 200
    post(client, "/platform-auth/logout", {}, HTTP_X_CSRFTOKEN=token)
    assert client.get(API + "/platform/stats").status_code == 401
    assert post(client, "/platform-auth/refresh", {}).status_code == 401


@pytest.mark.django_db
def test_precompiled_tenant_lookup_matches_the_orm(free_tier):
    """The auth path's precompiled join must return exactly what the ORM would."""
    from django.test import RequestFactory

    from apps.accounts.auth import _memberships

    user = User.objects.create_user(email="p@q.co.ke", password="x" * 12, full_name="P")
    isp = ISP.objects.create(name="Prep Net", slug="prep-net", owner=user, email="p@q.co.ke",
                             phone="+254700000000", tier=free_tier, tier_started_at=timezone.now(),
                             addons={"sms": True, "vouchers": False, "reports": False})
    Membership.objects.create(user=user, isp=isp, role="owner")
    rf = RequestFactory()
    fast = _memberships(rf.get("/"), user.pk)
    assert len(fast) == 1
    orm = Membership.objects.select_related("user", "isp", "isp__tier").get(user=user)
    m = fast[0]
    assert (m.pk, m.role, m.user.email, m.user.token_version) == (orm.pk, orm.role, orm.user.email,
                                                                  orm.user.token_version)
    assert m.isp.addons == {"sms": True, "vouchers": False, "reports": False}  # JSON decoded
    assert m.isp.tier.features == orm.isp.tier.features and m.isp.tier.pk == free_tier.pk
    assert m.isp.created_at == orm.isp.created_at and m.isp.pk == isp.pk
    # with X-ISP-ID: right ISP matches, wrong or malformed ones match nothing
    assert len(_memberships(rf.get("/", HTTP_X_ISP_ID=str(isp.pk)), user.pk)) == 1
    assert _memberships(rf.get("/", HTTP_X_ISP_ID=str(uuid.uuid4())), user.pk) == []
    assert _memberships(rf.get("/", HTTP_X_ISP_ID="' OR 1=1 --"), user.pk) == []
    user.is_active = False
    user.save()
    assert _memberships(rf.get("/"), user.pk) == []

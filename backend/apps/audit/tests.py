import pytest

from apps.accounts.models import User
from apps.audit import activity
from apps.audit import services as audit
from apps.audit.models import AuditLog
from apps.routers.tests import call, make_isp
from apps.tenancy.models import Membership

pytestmark = pytest.mark.django_db


def test_owner_sees_their_workspace_as_sentences_and_nobody_elses(client, free_tier):
    owner, isp = make_isp(free_tier)
    other_owner, other = make_isp(free_tier, email="b@b.co.ke", name="Bee Net")
    res = call(client, "post", "/routers", owner, {"name": "Juja tower"})
    assert res.status_code == 201
    audit.record("router.created", actor=other_owner, isp=other, payload={"name": "Not yours"})
    data = call(client, "get", "/isp/activity", owner).json()
    whats = [r["what"] for r in data["items"]]
    assert "added the router Juja tower" in whats and not any("Not yours" in w for w in whats)
    row = next(r for r in data["items"] if r["action"] == "router.created")
    assert row["who"] == "Owner" and row["category"] == "network"
    assert call(client, "get", "/isp/activity?category=network", owner).json()["total"] == 1
    assert call(client, "get", "/isp/activity?category=sign_in", owner).json()["total"] == 0
    assert call(client, "get", "/isp/activity?q=juja", owner).json()["total"] == 1


def test_only_managers_see_the_isp_log(client, free_tier):
    owner, isp = make_isp(free_tier)
    for role, code in (("admin", 200), ("support", 403), ("technician", 403), ("finance", 403)):
        u = User.objects.create_user(email=f"{role}@k.co.ke", password="x" * 12, full_name=role)
        Membership.objects.create(user=u, isp=isp, role=role)
        assert call(client, "get", "/isp/activity", u).status_code == code, role


def test_platform_log_hides_superusers_from_super_admins(client, free_tier, platform_admin):
    owner, isp = make_isp(free_tier)
    boss = User.objects.create_user(email="boss@syltech.co.ke", password="x" * 12, full_name="Boss",
                                    is_platform_admin=True, platform_role="super_admin")
    audit.record("isp.status_changed", actor=platform_admin, isp=isp, target=isp)
    seen_by_boss = call(client, "get", "/platform/activity", boss).json()["items"][0]
    assert seen_by_boss["who"] == "Syltech engineering" and seen_by_boss["isp"] == "Kahawa Net"
    assert call(client, "get", "/platform/activity", platform_admin).json()["items"][0]["who"] == "Platform Admin"
    assert platform_admin.email not in str(call(client, "get", "/platform/activity/people", boss).json())
    # the ISP sees Syltech acted on its account, without the internal person
    mine = call(client, "get", "/isp/activity", owner).json()["items"][0]
    assert mine["who"] == "Syltech engineering" and "Kahawa Net" in mine["what"]
    tech = User.objects.create_user(email="t@syltech.co.ke", password="x" * 12, full_name="T",
                                    is_platform_admin=True, platform_role="tech")
    assert call(client, "get", "/platform/activity", tech).status_code == 403


def test_details_never_show_secrets_and_unknown_actions_still_show():
    assert "passkey" not in activity.details({"passkey": "abc", "shortcode": "174379", "token": "t"})
    assert activity.details({"from": "0.00", "to": "0.2"}) == "from: 0.00; to: 0.2"
    assert activity.details({"role": ["support", "admin"]}) == "role: support → admin"
    assert activity.sentence("something.new", "", {}) == "something.new"
    for action in activity.ACTIONS:
        assert activity.ACTIONS[action][0] in activity.CATEGORIES, action


def test_activity_downloads(client, free_tier):
    owner, isp = make_isp(free_tier)
    call(client, "post", "/routers", owner, {"name": "Juja tower"})
    res = call(client, "get", "/exports/activity?format=csv&category=network", owner)
    body = b"".join(res.streaming_content).decode("utf-8-sig")
    assert res.status_code == 200 and "added the router Juja tower" in body and "Routers" in body
    assert AuditLog.objects.filter(action="isp.export", isp=isp).exists()

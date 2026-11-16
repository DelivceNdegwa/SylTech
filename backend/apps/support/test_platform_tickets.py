import json

import pytest

from apps.accounts.models import User
from apps.mail.models import Email
from apps.routers.tests import call, make_isp
from apps.support.models import PlatformTicket
from conftest import bearer

pytestmark = pytest.mark.django_db
API = "/api/v1"


@pytest.fixture(autouse=True)
def _now(monkeypatch):
    monkeypatch.setattr("django.db.transaction.on_commit", lambda fn, using=None, robust=False: fn())
    from apps.mail import tasks

    monkeypatch.setattr(tasks.deliver, "delay", lambda pk: None)


def staff(role):
    return User.objects.create_user(email=f"{role}@syltech.example.com", password="Str0ng-pass-2026",
                                    full_name=role.title(), is_platform_admin=True, platform_role=role)


def p(client, method, path, user, body=None):
    kw = {"HTTP_AUTHORIZATION": bearer(user)["Authorization"]}
    if body is not None:
        kw.update(data=json.dumps(body), content_type="application/json")
    return getattr(client, method)(API + path, **kw)


def test_isp_asks_support_triages_forwards_and_replies(client, free_tier):
    owner, isp = make_isp(free_tier)
    sup, tech, net = staff("support"), staff("tech"), staff("network_admin")
    r = call(client, "post", "/isp/support", owner, {"title": "SMS test fails", "description": "Error 401",
                                                     "category": "sms", "context": {"sms_test": {"ok": False}}})
    assert r.status_code == 201
    tid = r.json()["id"]
    assert r.json()["team"] == "tech"  # SMS goes to tech first
    assert {e.to for e in Email.objects.filter(kind="platform_ticket")} >= {tech.email, sup.email}
    assert net.email not in {e.to for e in Email.objects.filter(kind="platform_ticket")}
    # network admins don't see tech's queue; support and tech do
    assert p(client, "get", "/platform/inbox", net).json()["items"] == []
    assert [i["id"] for i in p(client, "get", "/platform/inbox", tech).json()["items"]] == [tid]
    assert p(client, "get", f"/platform/inbox/{tid}", net).status_code == 404
    # tech can't forward to network, only back to support; support can forward anywhere
    assert p(client, "patch", f"/platform/inbox/{tid}", tech, {"team": "network_admin"}).status_code == 403
    forwarded = p(client, "patch", f"/platform/inbox/{tid}", sup, {"team": "network_admin"}).json()
    assert forwarded["team"] == "network_admin"
    assert p(client, "get", f"/platform/inbox/{tid}", net).status_code == 200
    # an internal note stays internal; a reply reaches the ISP (bell) and moves the ticket on
    p(client, "post", f"/platform/inbox/{tid}/reply", net, {"body": "Their key is wrong", "internal": True})
    d = p(client, "post", f"/platform/inbox/{tid}/reply", net, {"body": "Re-enter the API key and test again."}).json()
    assert d["status"] == "in_progress" and d["assignee"] == "Network_Admin"
    mine = call(client, "get", f"/isp/support/{tid}", owner).json()
    bodies = [n["body"] for n in mine["notes"]]
    assert "Re-enter the API key and test again." in bodies and "Their key is wrong" not in bodies
    from apps.notifications.models import Notification

    assert Notification.objects.filter(isp=isp, kind="support_reply").exists()
    # resolved, then the ISP replies: it opens again
    p(client, "patch", f"/platform/inbox/{tid}", net, {"status": "resolved"})
    assert PlatformTicket.objects.get(pk=tid).resolved_at is not None
    call(client, "post", f"/isp/support/{tid}/reply", owner, {"body": "Still failing"})
    assert PlatformTicket.objects.get(pk=tid).status == "open"


def test_isps_see_only_their_own_requests(client, free_tier):
    owner, _ = make_isp(free_tier)
    other, _ = make_isp(free_tier, email="o@other.co.ke", name="Other Net")
    tid = call(client, "post", "/isp/support", owner, {"title": "Help please", "category": "other"}).json()["id"]
    assert call(client, "get", f"/isp/support/{tid}", other).status_code == 404
    assert call(client, "get", "/isp/support", other).json()["items"] == []

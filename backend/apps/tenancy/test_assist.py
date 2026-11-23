"""Syltech staff setting an ISP up for them (X-Assist-ISP): routers, packages and payments through the ISP's own
routes, with an admin's rights, audited as the staff member "via Syltech"; and the setup steps both sides see."""
from unittest import mock

import pytest

from apps.accounts.models import User
from apps.audit.models import AuditLog
from apps.routers.models import Router
from apps.routers.tests import API, bearer, call, make_isp

pytestmark = pytest.mark.django_db


def assist(client, method, path, staff, isp, body=None):
    import json
    kwargs = {"HTTP_AUTHORIZATION": bearer(staff)["Authorization"], "HTTP_X_ASSIST_ISP": str(isp.pk)}
    if body is not None:
        kwargs.update(data=json.dumps(body), content_type="application/json")
    return getattr(client, method)(API + path, **kwargs)


def test_staff_add_a_router_and_a_package_for_an_isp(client, platform_admin, free_tier):
    owner, isp = make_isp(free_tier)
    with mock.patch("apps.routers.tasks.add_peer.delay"):
        res = assist(client, "post", "/routers", platform_admin, isp, {"name": "Juja tower", "mode": "both"})
    assert res.status_code == 201, res.content
    r = Router.objects.get(pk=res.json()["id"])
    assert r.isp_id == isp.pk
    log = AuditLog.objects.get(action="router.created")
    assert log.actor_id == platform_admin.pk and log.isp_id == isp.pk and log.payload["via"] == "Syltech"
    assert "script" in assist(client, "get", f"/routers/{r.pk}/setup-script", platform_admin, isp).json()

    bw = assist(client, "post", "/bandwidths", platform_admin, isp,
                {"name": "5 Mbps", "download_kbps": 5000, "upload_kbps": 5000}).json()
    pkg = assist(client, "post", "/packages", platform_admin, isp,
                 {"kind": "hotspot", "name": "1 hour", "bandwidth_id": bw["id"], "price": "10",
                  "validity_value": 1, "validity_unit": "hours"})
    assert pkg.status_code == 201, pkg.content

    setup = call(client, "get", "/isp/setup", owner).json()  # the ISP sees the same progress
    done = {c["key"]: c["done"] for s in setup["stages"] for c in s["checks"]}
    assert done["router_added"] and not done["router_online"] and done["packages"] and setup["current"] == "router"
    # Team and ownership stay with the ISP; another ISP's data isn't reachable this way either.
    assert assist(client, "get", "/isp/team", platform_admin, isp).status_code == 403


def test_only_some_platform_roles_assist_and_isp_users_cannot(client, platform_admin, free_tier):
    owner, isp = make_isp(free_tier)
    finance = User.objects.create_user(email="fin@syltech.co.ke", password="x" * 12, full_name="Fin",
                                       is_platform_admin=True, platform_role="finance")
    assert assist(client, "get", "/routers", finance, isp).status_code == 403
    other, _ = make_isp(free_tier, email="o@other.co.ke", name="Other Net")
    assert assist(client, "get", "/routers", other, isp).status_code == 401  # an ISP session isn't staff
    assert assist(client, "get", "/routers", platform_admin, isp).status_code == 200


def test_staff_leave_the_rest_to_the_isp_as_a_support_conversation_and_email(client, platform_admin, free_tier,
                                                                              monkeypatch):
    from apps.mail.models import Email
    from apps.support.models import PlatformTicket

    monkeypatch.setattr("django.db.transaction.on_commit", lambda fn, using=None, robust=False: fn())
    monkeypatch.setattr("apps.mail.tasks.deliver.delay", lambda *a, **k: None)
    owner, isp = make_isp(free_tier)
    with mock.patch("apps.routers.tasks.add_peer.delay"):
        assist(client, "post", "/routers", platform_admin, isp, {"name": "Juja tower", "mode": "both"})
    res = call(client, "post", f"/platform/onboarding/{isp.pk}/handover", platform_admin,
               {"message": "Your router is added. Please add your M-Pesa keys and prices."})
    assert res.status_code == 200, res.content
    t = PlatformTicket.objects.get(pk=res.json()["ticket_id"])
    assert t.isp_id == isp.pk and t.status == "waiting" and t.title.startswith("Finish setting up")
    assert "M-Pesa keys" in t.description and "Payments" in t.description and "Packages" in t.description
    mine = call(client, "get", "/isp/support", owner).json()  # the ISP sees it with their support requests
    assert any(r["id"] == t.pk for r in mine["items"])
    assert Email.objects.filter(to=owner.email, kind="support_reply").exists()

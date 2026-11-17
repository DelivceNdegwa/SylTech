"""Editable router setup templates: defaults unchanged, validation, preview, saving, history, permissions."""
import pytest

from apps.accounts.models import User
from apps.routers import setup_templates as T
from apps.routers.tests import call

pytestmark = pytest.mark.django_db


def staff(role):
    return User.objects.create_user(email=f"{role}@syltech.co.ke", password="x" * 14, full_name=role,
                                    is_platform_admin=True, platform_role=role)


def test_defaults_are_valid_and_complete():
    for key in T.TEMPLATES:
        T.validate(key, T.TEMPLATES[key]["default"])
        assert T.used(T.TEMPLATES[key]["default"]) <= T.TEMPLATES[key]["placeholders"].keys()


def test_tech_can_change_a_template_safely_and_restore_it(client):
    tech, network = staff("tech"), staff("network_admin")
    tpls = call(client, "get", "/platform/router-setup", network).json()
    assert {t["key"] for t in tpls} == {"routeros7", "routeros6", "starter", "hotspot_login"}
    assert all(t["is_default"] for t in tpls)
    base = next(t for t in tpls if t["key"] == "hotspot_login")["body"]
    # network admins may look but not change
    assert call(client, "put", "/platform/router-setup/hotspot_login", network, {"body": base}).status_code == 403
    bad = call(client, "put", "/platform/router-setup/hotspot_login", tech, {"body": "<html>no link</html>"})
    assert bad.status_code == 400 and "{{portal_url}}" in bad.json()["error"]["message"]
    unknown = call(client, "post", "/platform/router-setup/hotspot_login/preview", tech,
                   {"body": base + "{{api_password}}"}).json()
    assert unknown["ok"] is False and "Unknown placeholder" in unknown["error"]
    pv = call(client, "post", "/platform/router-setup/routeros7/preview", tech,
              {"body": T.TEMPLATES["routeros7"]["default"]}).json()
    assert pv["ok"] and "SAMPLE-PASSWORD" in pv["text"] and "{{" not in pv["text"]
    new = base.replace("Continue", "Tap to continue")
    saved = call(client, "put", "/platform/router-setup/hotspot_login", tech, {"body": new, "note": "wording"}).json()
    assert saved["is_default"] is False and saved["updated_by"] == "tech"
    assert "Tap to continue" in T.render("hotspot_login", {"portal_url": "https://x/portal/y"})  # in use at once
    hist = call(client, "get", "/platform/router-setup/hotspot_login/history", tech).json()
    assert hist[0]["note"] == "wording"
    assert call(client, "post", "/platform/router-setup/hotspot_login/reset", tech).json()["is_default"] is True
    assert "Tap to continue" not in T.render("hotspot_login", {"portal_url": "https://x/portal/y"})
    restored = call(client, "post", f"/platform/router-setup/hotspot_login/restore/{hist[0]['id']}", tech).json()
    assert "Tap to continue" in restored["body"]

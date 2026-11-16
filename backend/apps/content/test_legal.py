import json

import pytest

from apps.content.models import LegalPage

pytestmark = pytest.mark.django_db
API = "/api/v1"


def put(client, admin, kind, body):
    from conftest import bearer

    return client.put(f"{API}/platform/content/legal/{kind}", json.dumps(body), content_type="application/json",
                      HTTP_AUTHORIZATION=bearer(admin)["Authorization"])


def test_drafts_exist_hidden_and_cant_be_published_as_drafts(client, platform_admin):
    LegalPage.objects.get_or_create(kind="privacy", defaults={"title": "Privacy notice", "body": "[DRAFT outline]"})
    assert client.get(f"{API}/site/legal/privacy").status_code == 404
    assert client.get(f"{API}/site/legal").json() == []
    draft = {"title": "Privacy notice", "body": "[DRAFT outline] ...", "is_published": True}
    r = put(client, platform_admin, "privacy", draft)
    assert r.status_code == 400 and r.json()["error"]["code"] == "draft_text"


def test_publishing_shows_the_page_and_bumps_the_version(client, platform_admin):
    LegalPage.objects.get_or_create(kind="terms", defaults={"title": "Terms of use", "body": "[DRAFT]"})
    r = put(client, platform_admin, "terms", {"title": "Terms of use", "body": "## Fees\nMonthly.",
                                              "is_published": True})
    assert r.status_code == 200 and r.json()["version"] == 2
    page = client.get(f"{API}/site/legal/terms").json()
    assert page["title"] == "Terms of use" and "Monthly." in page["body"]
    assert {"kind": "terms", "title": "Terms of use"} in client.get(f"{API}/site/legal").json()

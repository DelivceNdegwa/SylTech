import pytest
from django.core.cache import cache

from apps.content.models import Faq, Post
from apps.routers.tests import call, make_isp


@pytest.mark.django_db
def test_public_content_is_cached_and_admin_edits_clear_it(client, platform_admin, free_tier):
    Faq.objects.all().delete()
    Post.objects.all().delete()
    cache.clear()
    assert client.get("/api/v1/site/faqs").json() == []
    res = call(client, "post", "/platform/content/faqs", platform_admin,
               {"question": "How do I pay?", "answer": "By M-Pesa.", "audience": "customer"})
    assert res.status_code == 201
    assert [f["question"] for f in client.get("/api/v1/site/faqs").json()] == ["How do I pay?"]  # cache cleared

    draft = call(client, "post", "/platform/content/posts", platform_admin,
                 {"title": "Hotspot on a hAP", "summary": "Set up a hotspot step by step.", "body": "## Steps\n\n1. One"})
    assert draft.status_code == 201 and draft.json()["slug"] == "hotspot-on-a-hap"
    assert client.get("/api/v1/site/posts").json() == []  # drafts stay hidden
    assert client.get("/api/v1/site/posts/hotspot-on-a-hap").status_code == 404
    pid = draft.json()["id"]
    body = {**{k: draft.json()[k] for k in ("title", "summary", "body", "category", "tags", "slug")}, "is_published": True}
    pub = call(client, "put", f"/platform/content/posts/{pid}", platform_admin, body).json()
    assert pub["published_at"]
    post = client.get("/api/v1/site/posts/hotspot-on-a-hap").json()
    assert post["title"] == "Hotspot on a hAP" and post["body"].startswith("## Steps")
    assert call(client, "post", "/platform/content/posts", platform_admin, {**body, "title": "Hotspot on a hAP!"}).status_code == 409
    owner, _ = make_isp(free_tier)
    assert call(client, "post", "/platform/content/faqs", owner, {"question": "x" * 10, "answer": "y"}).status_code == 401

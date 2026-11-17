"""Every model is in Django admin, every admin page opens, and no secret is ever shown."""
import pytest
from django.apps import apps
from django.contrib import admin
from django.urls import reverse

from apps.accounts.models import User
from apps.core.admin_tools import FastAdmin, is_secret
from apps.payments.models import MpesaConfig
from apps.routers.tests import make_isp

pytestmark = pytest.mark.django_db

PROJECT = [m for m in apps.get_models() if m.__module__.startswith("apps.")]


def test_every_project_model_has_a_fast_admin():
    for model in PROJECT:
        assert admin.site.is_registered(model), model
        assert isinstance(admin.site._registry[model], FastAdmin), model


@pytest.fixture
def superuser_client(client):
    u = User.objects.create_superuser(email="root@syltech.test", password="x" * 14, full_name="Root")
    client.force_login(u)
    return client


def test_every_admin_page_opens(superuser_client, free_tier):
    _, isp = make_isp(free_tier)
    MpesaConfig.objects.create(isp=isp, shortcode="174379", consumer_key_enc="SECRET-CIPHERTEXT")
    for model in PROJECT:
        info = (model._meta.app_label, model._meta.model_name)
        res = superuser_client.get(reverse("admin:{}_{}_changelist".format(*info)))
        assert res.status_code == 200, (model, res.status_code)
        obj = model.objects.order_by("pk").first()
        if obj is not None:
            res = superuser_client.get(reverse("admin:{}_{}_change".format(*info), args=[obj.pk]))
            assert res.status_code == 200, (model, res.status_code)
            assert b"SECRET-CIPHERTEXT" not in res.content
    res = superuser_client.get(reverse("admin:payments_mpesaconfig_changelist"))
    assert b"SECRET-CIPHERTEXT" not in res.content


def test_secret_fields_are_never_in_forms():
    for model in PROJECT:
        ma = admin.site._registry[model]
        shown = set(ma.get_list_display(None)) | set(ma.get_exclude(None) or ())
        for f in model._meta.fields:
            if is_secret(f):
                assert f.name not in ma.get_list_display(None), (model, f.name)
                assert f.name in shown, (model, f.name)

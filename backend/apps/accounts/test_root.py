import pytest
from django.db import transaction
from django.test import override_settings

from apps.accounts.models import User

pytestmark = pytest.mark.django_db


@override_settings(ROOT_ACCOUNTS=frozenset({"superuser@syltech.co.ke"}))
def test_the_root_account_cant_be_deleted_switched_off_or_demoted():
    root = User.objects.create_superuser(email="superuser@syltech.co.ke", password="x" * 20, full_name="Root")
    other = User.objects.create_superuser(email="other@syltech.co.ke", password="x" * 20, full_name="Other")
    assert root.is_root and not other.is_root
    with pytest.raises(PermissionError), transaction.atomic():
        root.delete()
    with pytest.raises(PermissionError), transaction.atomic():
        User.objects.filter(is_superuser=True).delete()  # a bulk delete is rolled back: nobody is removed
    assert User.objects.filter(pk__in=[root.pk, other.pk]).count() == 2
    for field in ("is_active", "is_superuser", "is_platform_admin"):
        setattr(root, field, False)
        with pytest.raises(PermissionError), transaction.atomic():
            root.save()
        setattr(root, field, True)
    root.full_name = "Syltech root"
    root.save()  # ordinary changes still work
    other.delete()


@override_settings(ROOT_ACCOUNTS=frozenset({"superuser@syltech.co.ke"}))
def test_django_admin_protects_the_root_account(rf):
    from django.contrib.admin.sites import site

    from apps.accounts.admin import UserAdmin

    root = User.objects.create_superuser(email="superuser@syltech.co.ke", password="x" * 20, full_name="Root")
    other = User.objects.create_superuser(email="other@syltech.co.ke", password="x" * 20, full_name="Other")
    ua = UserAdmin(User, site)
    req = rf.get("/")
    req.user = other
    assert not ua.has_delete_permission(req, root) and ua.has_delete_permission(req, other)
    assert {"is_active", "is_superuser", "email"} <= set(ua.get_readonly_fields(req, root))

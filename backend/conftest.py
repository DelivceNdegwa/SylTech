import pytest
from django.core.cache import cache
from ninja.testing import TestClient

from apps.accounts.models import User
from apps.tenancy.models import Tier


@pytest.fixture(autouse=True)
def _clear_cache():
    cache.clear()
    yield
    cache.clear()


@pytest.fixture
def client():
    from django.test import Client

    return Client(enforce_csrf_checks=True)


@pytest.fixture
def free_tier(db):
    """The seeded default tier (re-created if a transactional test truncated the tables)."""
    tier, _ = Tier.objects.get_or_create(
        code="free",
        defaults={"name": "Free", "max_routers": None, "max_subscribers": None, "max_staff": 2,
                  "is_default_signup": True},
    )
    return tier


@pytest.fixture
def platform_admin(db):
    return User.objects.create_superuser(email="admin@syltech.co.ke", password="Adm1n-pass-123",
                                         full_name="Platform Admin")


def bearer(user) -> dict:
    """Platform admins get a platform-scope token (the only kind they can have); others ISP scope."""
    from apps.accounts.tokens import ISP, PLATFORM, issue_pair

    scope = PLATFORM if user.is_platform_admin else ISP
    return {"Authorization": f"Bearer {issue_pair(user, scope)['access']}"}


__all__ = ["TestClient", "bearer"]


@pytest.fixture
def demo_tariff(db):
    """The seeded demo band (0-50 subscribers: KES 500), re-created if a test truncated it."""
    from apps.tenancy.models import TariffBand

    TariffBand.objects.get_or_create(up_to=50, defaults={"monthly_fee": 500, "currency": "KES"})

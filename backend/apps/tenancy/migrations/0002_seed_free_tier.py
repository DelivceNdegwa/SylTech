"""Seed the default sign-up tier. Limits are placeholders until the client confirms them;
platform admins can change them at any time (Django admin or PATCH /platform/tiers/{id})."""

from decimal import Decimal

from django.db import migrations


def seed(apps, schema_editor):
    Tier = apps.get_model("tenancy", "Tier")
    if Tier.objects.filter(is_default_signup=True).exists():
        return
    Tier.objects.update_or_create(
        code="free",
        defaults={
            "name": "Free",
            "description": "Connect all your routers and start billing up to 50 subscribers.",
            "price_monthly": Decimal("0.00"),
            "trial_days": None,
            "max_routers": None,
            "max_subscribers": 50,
            "max_staff": 2,
            "features": {"pppoe": True, "hotspot": True, "mpesa": True, "sms": False,
                         "vouchers": False, "reports": False},
            "is_default_signup": True,
            "is_public": True,
            "is_active": True,
            "sort_order": 0,
        },
    )


class Migration(migrations.Migration):
    dependencies = [("tenancy", "0001_initial")]
    operations = [migrations.RunPython(seed, migrations.RunPython.noop)]

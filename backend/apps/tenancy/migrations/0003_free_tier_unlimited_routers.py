"""Pricing is per subscriber, not per router: the Free plan no longer caps routers."""

from django.db import migrations


def forwards(apps, schema_editor):
    apps.get_model("tenancy", "Tier").objects.filter(code="free").update(
        max_routers=None,
        description="Connect all your routers and start billing up to 50 subscribers.",
    )


class Migration(migrations.Migration):
    dependencies = [("tenancy", "0002_seed_free_tier")]
    operations = [migrations.RunPython(forwards, migrations.RunPython.noop)]

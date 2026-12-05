"""Hotspot customers staff add have no device yet (their first sign-in on the Wi-Fi fills it in), so an empty MAC
is no longer a duplicate: only real MACs are unique per ISP."""

from django.db import migrations, models


class Migration(migrations.Migration):

    dependencies = [
        ("subscribers", "0009_voucherbatch_for_phone"),
    ]

    operations = [
        migrations.RemoveConstraint(
            model_name="subscriber",
            name="subscriber_unique_hotspot_mac",
        ),
        migrations.AddConstraint(
            model_name="subscriber",
            constraint=models.UniqueConstraint(
                condition=models.Q(("kind", "hotspot"), models.Q(("mac_address", ""), _negated=True)),
                fields=("isp", "mac_address"), name="subscriber_unique_hotspot_mac"),
        ),
    ]

"""Hotspot customers get a login code (username = password on the router), so they can sign in on any device.
Existing hotspot customers get one here; usernames become unique per ISP across both kinds."""

import secrets

from django.db import migrations, models
from django.db.models import Q

ALPHABET = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"


def fill(apps, schema_editor):
    Subscriber = apps.get_model("subscribers", "Subscriber")
    taken: dict = {}
    for isp_id, name in Subscriber.objects.exclude(username="").values_list("isp_id", "username").iterator():
        taken.setdefault(isp_id, set()).add(name.upper())
    batch = []
    for sub in Subscriber.objects.filter(kind="hotspot", username="").only("id", "isp_id").iterator():
        used = taken.setdefault(sub.isp_id, set())
        code = ""
        while not code or code in used:
            code = "".join(secrets.choice(ALPHABET) for _ in range(6))
        used.add(code)
        sub.username = code
        batch.append(sub)
        if len(batch) >= 1000:
            Subscriber.objects.bulk_update(batch, ["username"])
            batch = []
    if batch:
        Subscriber.objects.bulk_update(batch, ["username"])


class Migration(migrations.Migration):
    dependencies = [("subscribers", "0007_subscriber_county_subscriber_latitude_and_more")]

    operations = [
        migrations.RunPython(fill, migrations.RunPython.noop),
        migrations.RemoveConstraint(model_name="subscriber", name="subscriber_unique_pppoe_username"),
        migrations.AddConstraint(
            model_name="subscriber",
            constraint=models.UniqueConstraint(condition=~Q(username=""), fields=("isp", "username"),
                                               name="subscriber_unique_username"),
        ),
    ]

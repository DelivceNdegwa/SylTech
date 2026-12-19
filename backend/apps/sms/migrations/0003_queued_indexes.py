from django.contrib.postgres.operations import AddIndexConcurrently
from django.db import migrations, models


class Migration(migrations.Migration):
    atomic = False  # built CONCURRENTLY: the tables stay writable while they build

    dependencies = [("sms", "0002_builtin_providers")]

    operations = [
        AddIndexConcurrently(
            model_name="message",
            index=models.Index(condition=models.Q(status="queued"), fields=["id"], name="smsmsg_queued_idx"),
        ),
        AddIndexConcurrently(
            model_name="broadcast",
            index=models.Index(condition=models.Q(status__in=["queued", "sending"]), fields=["id"],
                               name="broadcast_pending_idx"),
        ),
    ]

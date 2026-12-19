from django.contrib.postgres.operations import AddIndexConcurrently
from django.db import migrations, models


class Migration(migrations.Migration):
    atomic = False  # built CONCURRENTLY: alerts keep arriving while it builds

    dependencies = [("notifications", "0001_initial")]

    operations = [
        AddIndexConcurrently(
            model_name="notification",
            index=models.Index(fields=["isp", "-id"], name="notif_isp_id_idx"),
        ),
    ]

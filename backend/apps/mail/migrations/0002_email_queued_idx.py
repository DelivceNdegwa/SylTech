from django.contrib.postgres.operations import AddIndexConcurrently
from django.db import migrations, models


class Migration(migrations.Migration):
    atomic = False  # built CONCURRENTLY: the table stays writable while it builds

    dependencies = [("mail", "0001_initial")]

    operations = [
        AddIndexConcurrently(
            model_name="email",
            index=models.Index(condition=models.Q(status="queued"), fields=["id"], name="email_queued_idx"),
        ),
    ]

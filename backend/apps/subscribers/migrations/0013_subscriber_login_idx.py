import django.db.models.functions.text
from django.contrib.postgres.operations import AddIndexConcurrently, RemoveIndexConcurrently
from django.db import migrations, models


class Migration(migrations.Migration):
    atomic = False  # CONCURRENTLY: customers keep signing in meanwhile

    dependencies = [("subscribers", "0012_subscriber_isp_login_idx")]

    operations = [
        AddIndexConcurrently(
            model_name="subscriber",
            index=models.Index(django.db.models.functions.text.Upper("username"), name="subscriber_login_idx"),
        ),
        RemoveIndexConcurrently(model_name="subscriber", name="subscriber_isp_login_idx"),
    ]

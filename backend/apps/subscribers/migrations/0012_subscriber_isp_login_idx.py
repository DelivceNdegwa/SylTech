import django.db.models.functions.text
from django.contrib.postgres.operations import AddIndexConcurrently
from django.db import migrations, models


class Migration(migrations.Migration):
    atomic = False  # built CONCURRENTLY: customers keep signing in while it builds

    dependencies = [("subscribers", "0011_alter_subscriber_router")]

    operations = [
        AddIndexConcurrently(
            model_name="subscriber",
            index=models.Index(models.F("isp"), django.db.models.functions.text.Upper("username"),
                               name="subscriber_isp_login_idx"),
        ),
    ]

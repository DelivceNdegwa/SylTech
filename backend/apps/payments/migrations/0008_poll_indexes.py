from django.contrib.postgres.operations import AddIndexConcurrently
from django.db import migrations, models


class Migration(migrations.Migration):
    atomic = False  # built CONCURRENTLY: payments keep flowing while they build

    dependencies = [("payments", "0007_c2b_shortcode")]

    operations = [
        AddIndexConcurrently(
            model_name="mpesatransaction",
            index=models.Index(condition=models.Q(status="awaiting"), fields=["created_at"], name="mpesatx_awaiting_idx"),
        ),
        AddIndexConcurrently(
            model_name="mpesatransaction",
            index=models.Index(condition=models.Q(fulfilled_at__isnull=True, status="paid"), fields=["paid_at"],
                               name="mpesatx_unfulfilled_idx"),
        ),
    ]

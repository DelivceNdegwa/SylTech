"""Postgres enforces what happens when a customer (or a customer group) is deleted: their history, problems and
speed tests go with them; tickets, used vouchers and grouped services stay, unlinked."""
from django.db import migrations

from apps.core.fk_rules import set_rules

RULES = [
    ("subscribers_subscription", "subscriber_id", "subscribers_subscriber", "CASCADE"),
    ("devices_customerissue", "subscriber_id", "subscribers_subscriber", "CASCADE"),
    ("devices_speedtest", "subscriber_id", "subscribers_subscriber", "CASCADE"),
    ("subscribers_voucher", "used_by_id", "subscribers_subscriber", "SET NULL"),
    ("support_ticket", "subscriber_id", "subscribers_subscriber", "SET NULL"),
    ("subscribers_subscriber", "account_id", "subscribers_customeraccount", "SET NULL"),
]


class Migration(migrations.Migration):
    atomic = False

    dependencies = [
        ("subscribers", "0013_subscriber_login_idx"),
        ("devices", "0002_speedtest"),
        ("support", "0002_platform_tickets"),
        ("packages", "0004_fk_delete_rules"),
    ]

    operations = [migrations.RunPython(lambda apps, se: set_rules(se, RULES), lambda apps, se: set_rules(se, RULES, back=True))]

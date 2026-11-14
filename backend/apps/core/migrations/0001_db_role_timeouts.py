"""Guardrails on the application's database role (they apply to every new connection).

- statement_timeout 15s: a runaway query is cancelled instead of tying up a worker until the gateway
  times out (504) and holding locks others need. Request queries are budgeted in milliseconds.
- lock_timeout 5s: never queue forever behind a lock; fail fast and retry instead.
- idle_in_transaction_session_timeout 30s: a crashed or hung worker can't keep a transaction (and its
  row locks) open.

The `migrate` service connects with PGOPTIONS that lift these limits, so long migrations still work.
"""

from django.db import migrations

SETTINGS = {
    "statement_timeout": "15s",
    "lock_timeout": "5s",
    "idle_in_transaction_session_timeout": "30s",
}


class Migration(migrations.Migration):
    dependencies = []

    operations = [
        migrations.RunSQL(
            sql=[f"ALTER ROLE CURRENT_USER SET {k} = '{v}'" for k, v in SETTINGS.items()],
            reverse_sql=[f"ALTER ROLE CURRENT_USER RESET {k}" for k in SETTINGS],
        ),
    ]

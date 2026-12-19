"""Postgres enforces the delete rules the models declare, so a delete is one statement wherever it comes from
(syld deletes a package with a single DELETE). Django's own emulation still runs and finds nothing left to do.

Re-adding a foreign key normally scans the table under a strong lock: NOT VALID adds it at once, and VALIDATE
checks the rows afterwards under a light lock that lets reads and writes continue.
"""
from django.db import migrations

# (table, column, referenced table, rule)
RULES = [
    ("subscribers_subscriber", "package_id", "packages_package", "SET NULL"),
    ("subscribers_subscription", "package_id", "packages_package", "SET NULL"),
    ("devices_speedtest", "package_id", "packages_package", "SET NULL"),
    ("packages_package_routers", "package_id", "packages_package", "CASCADE"),
    ("packages_package_routers", "router_id", "routers_router", "CASCADE"),
]


def apply(apps, schema_editor, rules=RULES, back=False):
    with schema_editor.connection.cursor() as cur:
        for table, column, ref, rule in rules:
            cur.execute(
                """SELECT c.conname FROM pg_constraint c JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = c.conkey[1]
                   WHERE c.contype = 'f' AND c.conrelid = %s::regclass AND a.attname = %s AND c.confrelid = %s::regclass""",
                [table, column, ref])
            row = cur.fetchone()
            name = row[0] if row else f"{table}_{column}_fk"
            q = schema_editor.quote_name
            if row:
                cur.execute(f"ALTER TABLE {q(table)} DROP CONSTRAINT {q(name)}")
            on_delete = "NO ACTION" if back else rule
            cur.execute(f"ALTER TABLE {q(table)} ADD CONSTRAINT {q(name)} FOREIGN KEY ({q(column)}) REFERENCES {q(ref)} (id) "
                        f"ON DELETE {on_delete} DEFERRABLE INITIALLY DEFERRED NOT VALID")
            cur.execute(f"ALTER TABLE {q(table)} VALIDATE CONSTRAINT {q(name)}")


def revert(apps, schema_editor):
    apply(apps, schema_editor, back=True)


class Migration(migrations.Migration):
    atomic = False

    dependencies = [
        ("packages", "0003_package_allow_broadcasts"),
        ("subscribers", "0013_subscriber_login_idx"),
        ("devices", "0002_speedtest"),
        ("routers", "0019_router_hotspot_target"),
    ]

    operations = [migrations.RunPython(apply, revert)]

"""Delete rules enforced by Postgres (ON DELETE CASCADE / SET NULL), so a delete is one statement wherever it comes
from; Django's own emulation still runs and finds nothing left to do.

A foreign key is dropped and re-added NOT VALID (instant), then validated under a light lock that lets reads and
writes continue.
"""


def set_rules(schema_editor, rules, back=False):
    """rules: (table, column, referenced table, rule). back=True restores NO ACTION."""
    q = schema_editor.quote_name
    with schema_editor.connection.cursor() as cur:
        for table, column, ref, rule in rules:
            cur.execute(
                """SELECT c.conname FROM pg_constraint c
                   JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = c.conkey[1]
                   WHERE c.contype = 'f' AND c.conrelid = %s::regclass AND a.attname = %s
                     AND c.confrelid = %s::regclass""",
                [table, column, ref])
            row = cur.fetchone()
            name = row[0] if row else f"{table}_{column}_fk"
            if row:
                cur.execute(f"ALTER TABLE {q(table)} DROP CONSTRAINT {q(name)}")
            cur.execute(f"ALTER TABLE {q(table)} ADD CONSTRAINT {q(name)} FOREIGN KEY ({q(column)}) "
                        f"REFERENCES {q(ref)} (id) ON DELETE {'NO ACTION' if back else rule} "
                        "DEFERRABLE INITIALLY DEFERRED NOT VALID")
            cur.execute(f"ALTER TABLE {q(table)} VALIDATE CONSTRAINT {q(name)}")

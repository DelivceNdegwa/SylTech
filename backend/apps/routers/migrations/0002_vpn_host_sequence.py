from django.db import migrations


class Migration(migrations.Migration):
    """Host numbers for tunnel IPs (10.66.0.N). A sequence is concurrency-safe without locks;
    .1 is the hub, so routers start at 2."""

    dependencies = [("routers", "0001_initial")]
    operations = [
        migrations.RunSQL(
            "CREATE SEQUENCE IF NOT EXISTS routers_vpn_host_seq START WITH 2 MINVALUE 2;",
            "DROP SEQUENCE IF EXISTS routers_vpn_host_seq;",
        ),
    ]

"""Postgres enforces what happens when a router is deleted: its events, samples and outages go with it; customers,
tickets, reported problems and speed tests stay, unlinked."""
from django.db import migrations

from apps.core.fk_rules import set_rules

RULES = [
    ("routers_routerevent", "router_id", "routers_router", "CASCADE"),
    ("routers_routersample", "router_id", "routers_router", "CASCADE"),
    ("routers_routerincident", "router_id", "routers_router", "CASCADE"),
    ("subscribers_subscriber", "router_id", "routers_router", "SET NULL"),
    ("support_ticket", "router_id", "routers_router", "SET NULL"),
    ("devices_customerissue", "router_id", "routers_router", "SET NULL"),
    ("devices_speedtest", "router_id", "routers_router", "SET NULL"),
]


class Migration(migrations.Migration):
    atomic = False

    dependencies = [
        ("routers", "0019_router_hotspot_target"),
        ("subscribers", "0014_fk_delete_rules"),
    ]

    operations = [migrations.RunPython(lambda apps, se: set_rules(se, RULES),
                                       lambda apps, se: set_rules(se, RULES, back=True))]

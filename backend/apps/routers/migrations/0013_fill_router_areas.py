from django.db import migrations


def fill(apps, schema_editor):
    from apps.geo import kenya

    Router = apps.get_model("routers", "Router")
    located = Router.objects.filter(latitude__isnull=False, longitude__isnull=False).only("id", "latitude", "longitude")
    for r in located.iterator(chunk_size=500):
        a = kenya.locate(r.latitude, r.longitude)
        if a:
            Router.objects.filter(pk=r.pk).update(county=a.county, subcounty=a.subcounty, ward=a.ward)


class Migration(migrations.Migration):
    dependencies = [("routers", "0012_router_county_router_subcounty_router_ward")]
    operations = [migrations.RunPython(fill, migrations.RunPython.noop)]

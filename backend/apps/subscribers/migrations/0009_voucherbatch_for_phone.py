"""A single voucher issued 'for' a phone number shows in that customer's account (customer dashboard)."""

import re

from django.db import migrations, models


def _phone(raw: str) -> str:
    digits = re.sub(r"\D", "", raw or "")
    if re.fullmatch(r"0[17]\d{8}", digits):
        return "254" + digits[1:]
    if re.fullmatch(r"254[17]\d{8}", digits):
        return digits
    if re.fullmatch(r"[17]\d{8}", digits):
        return "254" + digits
    return ""


def fill(apps, schema_editor):
    VoucherBatch = apps.get_model("subscribers", "VoucherBatch")
    for b in VoucherBatch.objects.filter(count=1).exclude(issued_to="").only("id", "issued_to").iterator():
        p = _phone(b.issued_to)
        if p:
            VoucherBatch.objects.filter(pk=b.pk).update(for_phone=p)


class Migration(migrations.Migration):
    dependencies = [("subscribers", "0008_hotspot_login_codes")]

    operations = [
        migrations.AddField(
            model_name="voucherbatch",
            name="for_phone",
            field=models.CharField(blank=True, db_index=True, max_length=12,
                                   help_text="issued_to as a phone: the code shows in that customer's account."),
        ),
        migrations.RunPython(fill, migrations.RunPython.noop),
    ]

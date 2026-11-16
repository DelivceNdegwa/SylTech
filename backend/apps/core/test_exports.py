import csv
import io

import pytest

from apps.accounts.models import User
from apps.core.exports import EXPORTS, cell
from apps.routers.tests import call, make_isp
from apps.subscribers.models import Subscriber
from apps.tenancy.models import Membership

pytestmark = pytest.mark.django_db


def read(resp) -> list[list[str]]:
    body = b"".join(resp.streaming_content).decode("utf-8")
    assert body.startswith("﻿")  # Excel opens UTF-8 correctly
    return list(csv.reader(io.StringIO(body.lstrip("﻿"))))


def test_cells_never_become_formulas():
    assert cell("=HYPERLINK(\"http://evil\")") == "'=HYPERLINK(\"http://evil\")"
    assert cell("+254712") == "+254712"  # a number stays a number
    assert cell("@SUM(A1)") == "'@SUM(A1)"
    assert cell(True) == "Yes" and cell(None) == ""


def test_subscribers_export_with_filters(client, free_tier):
    owner, isp = make_isp(free_tier)
    Subscriber.objects.create(isp=isp, kind="pppoe", username="jane", full_name="=cmd|' /C calc'!A0")
    Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="02:11:22:33:44:55")
    r = call(client, "get", "/exports/subscribers?kind=pppoe", owner)
    assert r.status_code == 200 and "attachment" in r["Content-Disposition"] and ".csv" in r["Content-Disposition"]
    rows = read(r)
    assert rows[0][0] == "Name" and len(rows) == 2 and rows[1][0].startswith("'=")


def test_every_table_downloads_for_the_owner(client, free_tier):
    owner, isp = make_isp(free_tier)
    isp.addons = {**isp.addons, "vouchers": True}
    isp.save()
    for name in EXPORTS:
        r = call(client, "get", f"/exports/{name}", owner)
        assert r.status_code == 200, (name, r.content[:200])
        assert len(read(r)) >= 1


def test_roles_limit_downloads_and_other_isps_see_nothing(client, free_tier):
    owner, isp = make_isp(free_tier)
    fin = User.objects.create_user(email="f@kahawa.co.ke", password="Str0ng-pass-2026", full_name="Fin")
    Membership.objects.create(user=fin, isp=isp, role="finance")
    assert call(client, "get", "/exports/invoices", fin).status_code == 200
    assert call(client, "get", "/exports/routers", fin).status_code == 403
    assert call(client, "get", "/exports/nope", owner).status_code == 404
    Subscriber.objects.create(isp=isp, kind="pppoe", username="jane")
    other, _ = make_isp(free_tier, email="x@other.co.ke", name="Other Net")
    assert len(read(call(client, "get", "/exports/subscribers", other))) == 1  # header only

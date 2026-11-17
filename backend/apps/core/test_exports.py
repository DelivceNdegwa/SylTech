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


def test_excel_and_pdf_downloads(client, free_tier):
    import io

    owner, isp = make_isp(free_tier)
    Subscriber.objects.create(isp=isp, kind="pppoe", username="jane", full_name="=SUM(A1) Jane’s shop")
    r = call(client, "get", "/exports/subscribers?format=xlsx", owner)
    assert r.status_code == 200 and r["Content-Disposition"].endswith('.xlsx"')
    from zipfile import ZipFile

    data = b"".join(r.streaming_content)
    with ZipFile(io.BytesIO(data)) as z:  # a real .xlsx; the name is stored as text, never as a formula
        sheet = z.read("xl/worksheets/sheet1.xml").decode()
        strings = z.read("xl/sharedStrings.xml").decode() if "xl/sharedStrings.xml" in z.namelist() else sheet
    assert "<f>" not in sheet and "SUM(A1)" in strings
    r = call(client, "get", "/exports/subscribers?format=pdf", owner)
    assert r.status_code == 200 and r.content.startswith(b"%PDF") and r["Content-Type"] == "application/pdf"
    assert call(client, "get", "/exports/subscribers?format=doc", owner).status_code == 404


def test_numbered_pages(client, free_tier):
    from apps.support.models import Ticket

    owner, isp = make_isp(free_tier)
    for n in range(7):
        Ticket.objects.create(isp=isp, title=f"Problem {n}")
    p2 = call(client, "get", "/tickets?status=all&limit=3&page=2", owner).json()
    assert p2["total"] == 7 and p2["page"] == 2
    assert [t["title"] for t in p2["items"]] == ["Problem 3", "Problem 2", "Problem 1"]

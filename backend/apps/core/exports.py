"""CSV downloads for the tables in the ISP dashboard.

One endpoint, GET /exports/<table>?<the same filters as the screen>. Each export:
- is limited to the ISP and to what the person's role may see (the table's API path in apps.accounts.roles),
- streams rows from the database in chunks (no memory spike, no long request holding a big list), capped,
- protects against spreadsheet formula injection (a cell starting with = + - @ is prefixed with '),
- writes a UTF-8 BOM so Excel shows names and "KES" correctly, and dates in Nairobi time,
- is recorded in the audit log (exports carry customer data).
"""

import csv
from datetime import datetime, timedelta
from decimal import Decimal
from uuid import UUID

from django.db.models import Q
from django.utils import timezone

MAX_ROWS = 100_000
DANGEROUS = ("=", "+", "-", "@", "\t", "\r")


def cell(v) -> str:
    if v is None:
        return ""
    if isinstance(v, bool):
        return "Yes" if v else "No"
    if isinstance(v, datetime):
        return timezone.localtime(v).strftime("%Y-%m-%d %H:%M")
    if isinstance(v, Decimal):
        return f"{v:.2f}"
    s = str(v)
    if s.startswith(DANGEROUS) and not _number(s):
        s = "'" + s  # spreadsheet apps would run it as a formula
    return s


def _number(s: str) -> bool:
    try:
        float(s)
        return True
    except ValueError:
        return False


class Echo:
    def write(self, value):
        return value


def stream(header: list[str], rows):
    w = csv.writer(Echo())
    yield "﻿" + w.writerow(header)
    for n, row in enumerate(rows):
        if n >= MAX_ROWS:
            yield w.writerow([f"Stopped at {MAX_ROWS:,} rows. Narrow the filters to download the rest."])
            return
        yield w.writerow([cell(v) for v in row])


def _dur(start, end) -> str:
    s = int(((end or timezone.now()) - start).total_seconds())
    return f"{s // 3600}h {s % 3600 // 60}m" if s >= 3600 else f"{max(1, s // 60)}m"


# ---- the tables --------------------------------------------------------------------------------------------
# name: (API path whose read permission applies, function(isp, params) -> (header, rows))

def subscribers(isp, p):
    from apps.payments.models import normalize_phone
    from apps.subscribers.api import _state_q
    from apps.subscribers.models import Subscriber, normalize_mac

    now = timezone.now()
    qs = Subscriber.objects.filter(isp=isp)
    if p.get("kind") in ("pppoe", "hotspot"):
        qs = qs.filter(kind=p["kind"])
    if p.get("state") in ("active", "expiring", "expired", "never", "disabled"):
        qs = qs.filter(_state_q(p["state"], now))
    if term := (p.get("q") or "").strip()[:64]:
        cond = Q(full_name__icontains=term) | Q(username__icontains=term)
        if ph := normalize_phone(term):
            cond |= Q(phone=ph)
        if m := normalize_mac(term):
            cond |= Q(mac_address=m)
        qs = qs.filter(cond)
    header = ["Name", "Type", "Username / MAC", "Phone", "Email", "Location", "Router", "Package", "Service ends",
              "Status", "Credit (KES)", "Last seen online", "Added"]
    rows = ([s.full_name, "Home (PPPoE)" if s.kind == "pppoe" else "Hotspot", s.username or s.mac_address, s.phone,
             s.email, s.location, s.router.name if s.router else "", s.package.name if s.package else "", s.expires_at,
             s.state(), s.credit, s.last_seen_at, s.created_at]
            for s in qs.select_related("router", "package").order_by("-created_at").iterator(chunk_size=2000))
    return header, rows


def payments(isp, p):
    from apps.payments.models import MpesaTransaction

    qs = MpesaTransaction.objects.filter(isp=isp)
    if p.get("status") in ("queued", "prompted", "paid", "failed"):
        qs = qs.filter(status=p["status"])
    if p.get("needs_customer") == "true":
        qs = qs.filter(purpose="c2b", meta__needs_customer=True)
    if term := (p.get("q") or "").strip()[:40]:
        qs = qs.filter(Q(receipt__iexact=term) | Q(phone=term) | Q(reference__icontains=term))
    header = ["Date", "Paid at", "Kind", "Phone", "Account / reference", "Payer", "Amount (KES)", "Charged (KES)",
              "Status", "M-Pesa receipt", "Gateway", "Reason", "Test mode"]
    rows = ([t.created_at, t.paid_at, t.get_purpose_display(), t.phone, (t.meta or {}).get("account") or t.reference,
             (t.meta or {}).get("payer", ""), t.amount, t.charge, t.get_status_display(), t.receipt, t.gateway,
             t.failure_reason or t.fulfil_error, t.test_mode]
            for t in qs.order_by("-created_at").iterator(chunk_size=2000))
    return header, rows


def routers(isp, p):
    from django.db.models import Count

    from apps.routers.models import Router

    qs = Router.objects.filter(isp=isp).annotate(customers=Count("subscribers")).order_by("name")
    header = ["Name", "Area", "Serves", "Status", "Switched on", "Model", "RouterOS", "Last seen", "Customers",
              "Latitude", "Longitude"]
    rows = ([r.name, r.site, r.get_mode_display(), r.get_status_display(), r.enabled, r.model, r.ros_version,
             r.last_seen_at, r.customers, r.latitude, r.longitude] for r in qs.iterator(chunk_size=1000))
    return header, rows


def packages(isp, p):
    from apps.packages.models import Package

    qs = Package.objects.filter(isp=isp).select_related("bandwidth").order_by("kind", "price")
    header = ["Type", "Name", "Price (KES)", "Lasts", "Download (kbps)", "Upload (kbps)", "Devices",
              "Data limit (MB)", "On sale", "Broadcasts allowed"]
    rows = (["Home (PPPoE)" if k.kind == "pppoe" else "Hotspot", k.name, k.price,
             f"{k.validity_value} {k.validity_unit}", k.bandwidth.download_kbps, k.bandwidth.upload_kbps,
             k.shared_users, k.data_limit_mb or "Unlimited", k.is_active, k.allow_broadcasts] for k in qs)
    return header, rows


def vouchers(isp, p):
    from apps.subscribers.models import Voucher

    qs = (Voucher.objects.filter(batch__isp=isp).select_related("batch", "package")
          .order_by("-batch__created_at", "code"))
    header = ["Code", "Batch", "Purpose", "Package", "Status", "Used at", "Use by"]
    rows = ([v.code, v.batch.name or v.batch.issued_to, v.batch.get_purpose_display(), v.package.name, v.status,
             v.used_at, v.batch.valid_until] for v in qs.iterator(chunk_size=2000))
    return header, rows


def tickets(isp, p):
    from apps.support.models import Ticket

    qs = Ticket.objects.filter(isp=isp).select_related("subscriber", "router", "assignee").order_by("-id")
    if p.get("status") == "resolved":
        qs = qs.filter(status="resolved")
    elif p.get("status") == "unresolved":
        qs = qs.exclude(status="resolved")
    header = ["#", "Title", "Customer", "Router", "Category", "Priority", "Status", "Assigned to", "Opened", "Resolved"]
    rows = ([t.id, t.title, (t.subscriber.full_name or t.subscriber.username) if t.subscriber else t.contact,
             t.router.name if t.router else "", t.get_category_display(), t.get_priority_display(),
             t.get_status_display(), t.assignee.full_name if t.assignee else "", t.created_at, t.resolved_at]
            for t in qs.iterator(chunk_size=2000))
    return header, rows


def outages(isp, p):
    from apps.routers.models import RouterIncident

    days = int(p.get("days") or 90) if str(p.get("days") or "90").isdigit() else 90
    qs = (RouterIncident.objects.filter(isp=isp, started_at__gte=timezone.now() - timedelta(days=min(days, 400)))
          .select_related("router").order_by("-started_at"))
    header = ["Router", "Area", "Started", "Ended", "Lasted", "Urgency", "Customers on the router", "Cause"]
    rows = ([i.router.name, i.router.site, i.started_at, i.ended_at, _dur(i.started_at, i.ended_at),
             i.get_severity_display(), i.customers, i.cause] for i in qs.iterator(chunk_size=2000))
    return header, rows


def customer_issues(isp, p):
    from apps.devices.api import words
    from apps.devices.models import CustomerIssue

    qs = CustomerIssue.objects.filter(isp=isp).select_related("subscriber", "router").order_by("-id")
    if p.get("status") == "open":
        qs = qs.filter(ended_at__isnull=True)
    header = ["Customer", "Phone", "Problem", "Set up wrong", "Router", "Since", "Cleared"]
    rows = ([i.subscriber.full_name or i.subscriber.username or i.subscriber.mac_address, i.subscriber.phone,
             words(i.kind, i.evidence), i.anomaly, i.router.name if i.router else "", i.started_at, i.ended_at]
            for i in qs.iterator(chunk_size=2000))
    return header, rows


def online_now(isp, p):
    from apps.devices.api import _live_rows

    kind = p.get("kind") if p.get("kind") in ("pppoe", "hotspot") else "all"
    rows, _, _ = _live_rows(isp.pk, kind, (p.get("site") or "")[:120])
    header = ["Customer", "Type", "Login / MAC", "Device", "Maker", "Wi-Fi signal (dBm)", "Speed now (kbps)",
              "Plan (kbps)", "Online for (min)", "IP", "Router", "Problems"]
    return header, ([r["name"], r["kind"], r["login"], r["device"], r["maker"], r["signal"], r["down_bps"] // 1000,
                     r["plan_kbps"], r["uptime"] // 60, r["ip"], r["router"], " ".join(r["issues"])] for r in rows)


def sms(isp, p):
    from apps.sms.models import Message

    qs = Message.objects.filter(isp=isp).order_by("-id")
    header = ["Date", "To", "Message", "Kind", "Units", "Status", "Provider", "Error"]
    rows = ([m.created_at, m.to, m.body, m.get_purpose_display(), m.units, m.get_status_display(), m.provider_name,
             m.error] for m in qs.iterator(chunk_size=2000))
    return header, rows


def invoices(isp, p):
    from apps.billing.models import Invoice

    qs = Invoice.objects.filter(isp=isp).order_by("-period_start")
    header = ["Invoice", "Month", "Due", "Status", "PPPoE customers", "Hotspot users", "SMS units", "Staff",
              "Amount (KES)", "Paid (KES)", "Balance (KES)"]
    rows = ([i.number, i.period_start.strftime("%B %Y"), i.due_date, i.get_status_display(), i.pppoe_count,
             i.hotspot_count, i.sms_units, i.staff_count, i.amount, i.amount_paid, i.balance] for i in qs)
    return header, rows


def team(isp, p):
    from apps.tenancy.models import Membership

    qs = Membership.objects.filter(isp=isp).select_related("user").order_by("created_at")
    header = ["Name", "Email", "Role", "Has access", "Last signed in"]
    return header, ([m.user.full_name, m.user.email, m.get_role_display(), m.is_active and m.user.is_active,
                     m.user.last_login] for m in qs)


EXPORTS = {
    "subscribers": ("/subscribers", subscribers),
    "payments": ("/isp/payments/transactions", payments),
    "routers": ("/routers", routers),
    "packages": ("/packages", packages),
    "vouchers": ("/vouchers", vouchers),
    "tickets": ("/tickets", tickets),
    "outages": ("/analytics/incidents", outages),
    "customer-issues": ("/analytics/live/issues", customer_issues),
    "online-now": ("/analytics/live/devices", online_now),
    "sms": ("/isp/sms", sms),
    "invoices": ("/isp/billing", invoices),
    "team": ("/isp/team", team),
}

__all__ = ["EXPORTS", "UUID", "stream"]

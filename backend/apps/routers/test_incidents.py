"""Downtime log, alerts, the on/off switch and availability numbers."""

from datetime import timedelta
from unittest import mock

import pytest
from django.db import connection
from django.test.utils import CaptureQueriesContext
from django.utils import timezone

from apps.notifications.models import Notification
from apps.routers import incidents, services, tasks
from apps.routers.models import Router, RouterIncident
from apps.routers.tests import call, make_isp


@pytest.fixture(autouse=True)
def _quiet(monkeypatch):
    monkeypatch.setattr(tasks.verify_router, "delay", mock.Mock())


@pytest.fixture
def setup(free_tier):
    user, isp = make_isp(free_tier)
    return user, isp


def make_router(isp, name="Juja POP", online=True, **kw):
    now = timezone.now()
    return Router.objects.create(isp=isp, name=name, site=kw.pop("site", "Juja"), connection="direct", host="x",
                                 api_password_enc="x", status="online" if online else "pending",
                                 first_online_at=now - timedelta(days=60) if online else None, **kw)


def test_outage_opens_once_and_closes_when_back(setup, django_capture_on_commit_callbacks):
    _, isp = setup
    r = make_router(isp)
    with django_capture_on_commit_callbacks(execute=True):
        services.set_status(r, "offline", "gone")
        services.set_status(r, "error", "refused")  # still the same outage
    assert RouterIncident.objects.filter(router=r).count() == 1
    with django_capture_on_commit_callbacks(execute=True):
        services.set_status(r, "online", "back")
    inc = RouterIncident.objects.get(router=r)
    assert inc.ended_at is not None and inc.cause == "offline"


def test_setup_is_not_downtime(setup):
    _, isp = setup
    r = make_router(isp, online=False)
    services.set_status(r, "error", "refused")
    assert not RouterIncident.objects.exists()


def test_alerts_wait_out_blips_then_escalate_once(setup, django_capture_on_commit_callbacks):
    _, isp = setup
    r = make_router(isp)
    services.set_status(r, "offline", "gone")
    inc = RouterIncident.objects.get(router=r)
    start = inc.started_at
    assert incidents.escalate(start + timedelta(minutes=1)) == 0  # a blip: recorded, not alerted
    assert incidents.escalate(start + timedelta(minutes=4)) == 1
    assert incidents.escalate(start + timedelta(minutes=5)) == 0  # told already at this level
    assert incidents.escalate(start + timedelta(minutes=16)) == 1  # high
    assert incidents.escalate(start + timedelta(minutes=61)) == 1  # critical
    assert Notification.objects.filter(isp=isp, kind="router_down").count() == 3
    with django_capture_on_commit_callbacks(execute=True):
        services.set_status(r, "online", "back")
    assert Notification.objects.filter(isp=isp, kind="router_up").count() == 1


@pytest.mark.parametrize("minutes,customers,level", [(2, 0, "low"), (2, 25, "high"), (20, 0, "high"),
                                                     (20, 25, "critical"), (61, 0, "critical")])
def test_severity(minutes, customers, level):
    assert incidents.severity_of(timedelta(minutes=minutes), customers) == level


def test_switching_off_closes_outage_and_silences(client, setup):
    user, isp = setup
    r = make_router(isp)
    services.set_status(r, "offline", "gone")
    res = call(client, "patch", f"/routers/{r.pk}", user, {"enabled": False})
    assert res.status_code == 200 and res.json()["enabled"] is False
    assert RouterIncident.objects.get(router=r).ended_at is not None
    r.refresh_from_db()
    services.set_status(r, "online", "x")
    services.set_status(r, "offline", "gone again")
    assert RouterIncident.objects.filter(router=r).count() == 1  # nothing new while off
    assert call(client, "get", "/analytics/down-now", user).json() == []


def test_availability_clips_outages_to_the_window(setup):
    _, isp = setup
    r = make_router(isp)
    now = timezone.now()
    RouterIncident.objects.create(isp=isp, router=r, cause="offline", started_at=now - timedelta(days=8),
                                  ended_at=now - timedelta(days=7) + timedelta(hours=1))  # 1 h inside 7 d
    RouterIncident.objects.create(isp=isp, router=r, cause="offline", started_at=now - timedelta(hours=2),
                                  ended_at=now - timedelta(hours=1))
    from apps.routers.analytics_api import availability_for

    data = availability_for(isp.pk, 7, now=now)
    row = data["routers"][0]
    assert row["outages"] == 2 and abs(row["down_s"] - 7200) < 5
    assert abs(row["availability"] - 100 * (1 - 7200 / (7 * 86400))) < 0.01
    assert sum(d["down_s"] for d in data["daily"]) == pytest.approx(7200, abs=5)


def test_incident_log_query_count_is_flat(client, setup):
    user, isp = setup

    def count():
        with CaptureQueriesContext(connection) as ctx:
            assert call(client, "get", "/analytics/incidents", user).status_code == 200
        return len(ctx.captured_queries)

    r = make_router(isp)
    RouterIncident.objects.create(isp=isp, router=r, cause="offline", started_at=timezone.now())
    one = count()
    for i in range(10):
        rr = make_router(isp, name=f"R{i}")
        RouterIncident.objects.create(isp=isp, router=rr, cause="offline", started_at=timezone.now(),
                                      ended_at=timezone.now())
    assert count() == one


def test_notifications_paginate_and_mark_read(client, setup):
    user, isp = setup
    from apps.notifications.services import notify

    for i in range(25):
        notify(isp.pk, kind="router_down", title=f"n{i}")
    page = call(client, "get", "/notifications?limit=20", user).json()
    assert len(page["items"]) == 20 and page["next"] and page["unread"] == 25
    rest = call(client, "get", f"/notifications?limit=20&before={page['next']}", user).json()
    assert len(rest["items"]) == 5 and rest["next"] is None
    assert call(client, "post", "/notifications/read", user, {"all": True}).json()["unread"] == 0


def test_analytics_endpoints_answer_over_http(client, setup):
    user, isp = setup
    r = make_router(isp)
    RouterIncident.objects.create(isp=isp, router=r, cause="offline", started_at=timezone.now() - timedelta(hours=1))
    for path in ("/analytics/availability?days=30", "/analytics/availability?days=7", "/analytics/down-now",
                 "/analytics/incidents?state=open", f"/routers/{r.pk}/reliability?days=90", "/notifications/unread"):
        res = call(client, "get", path, user)
        assert res.status_code == 200, (path, res.content)
    data = call(client, "get", "/analytics/availability?days=30", user).json()
    assert data["summary"]["routers"] == 1 and data["routers"][0]["outages"] == 1


def test_incident_log_pages_by_time_not_insert_order(client, setup):
    user, isp = setup
    r = make_router(isp)
    now = timezone.now()
    for h in (5, 1, 9, 3, 7, 2):  # created out of order, as a backfill would
        RouterIncident.objects.create(isp=isp, router=r, cause="offline", started_at=now - timedelta(hours=h),
                                      ended_at=now - timedelta(hours=h) + timedelta(minutes=5))
    first = call(client, "get", "/analytics/incidents?limit=4", user).json()
    rest = call(client, "get", f"/analytics/incidents?limit=4&before={first['next']}", user).json()
    starts = [i["started_at"] for i in first["items"] + rest["items"]]
    assert len(starts) == 6 and starts == sorted(starts, reverse=True) and rest["next"] is None


def test_router_already_down_gets_an_outage_dated_from_last_seen(setup):
    _, isp = setup
    seen = timezone.now() - timedelta(hours=19)
    r = make_router(isp, online=False)
    Router.objects.filter(pk=r.pk).update(status="offline", first_online_at=seen - timedelta(days=3), last_seen_at=seen)
    incidents.escalate()
    inc = RouterIncident.objects.get(router=r)
    assert inc.ended_at is None and abs((inc.started_at - seen).total_seconds()) < 1
    assert inc.severity == "critical"  # 19 h down
    incidents.escalate()
    assert RouterIncident.objects.filter(router=r).count() == 1

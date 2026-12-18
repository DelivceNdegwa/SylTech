"""Demo providers (apps.core.demo): development-only stand-ins for routers and phones."""

from unittest import mock
from uuid import uuid4

import pytest
from django.core.management import CommandError, call_command

from apps.core import demo, demo_api
from apps.core.management.commands import seed_demo
from apps.packages import tasks as package_tasks
from apps.packages.models import Package
from apps.payments import tasks as payment_tasks
from apps.payments.models import MpesaTransaction
from apps.payments.services import request_payment
from apps.routers import tasks as router_tasks
from apps.routers.models import Router
from apps.routers.tests import call
from apps.subscribers.models import Subscriber, normalize_mac
from apps.tenancy.models import ISP


@pytest.fixture
def seeded(free_tier, settings, tmp_path, monkeypatch):
    settings.DEBUG = True
    monkeypatch.setattr(seed_demo, "OUT", tmp_path / "accounts.json")
    monkeypatch.setattr(payment_tasks.send_prompt, "delay", mock.Mock())
    monkeypatch.setattr(package_tasks.sync_router, "delay", mock.Mock())
    call_command("seed_demo", stdout=mock.Mock())
    return ISP.objects.get(slug="demo-mtaani-wi-fi")


def test_seed_refuses_outside_development(free_tier, settings):
    settings.DEBUG = False
    with pytest.raises(CommandError):
        call_command("seed_demo")


def test_seed_creates_providers_on_the_map_and_is_repeatable(seeded, tmp_path, monkeypatch):
    assert ISP.objects.filter(slug__startswith=demo.PREFIX).count() == len(seed_demo.PROVIDERS)
    routers = Router.objects.filter(isp=seeded)
    assert routers.count() == 3 and all(r.connection == "demo" and r.status == "online" and r.latitude for r in routers)
    call_command("seed_demo", stdout=mock.Mock())  # refresh: same providers, nothing doubled
    assert ISP.objects.filter(slug__startswith=demo.PREFIX).count() == len(seed_demo.PROVIDERS)
    call_command("seed_demo", "--remove", stdout=mock.Mock())
    assert not ISP.objects.filter(slug__startswith=demo.PREFIX).exists()


def test_demo_routers_are_never_contacted(seeded):
    r = Router.objects.filter(isp=seeded).first()
    with mock.patch("apps.routers.routeros.read_info") as read, mock.patch("apps.routers.routeros.session") as sess:
        assert router_tasks.verify_router.run(str(r.pk)) == "demo"
        assert package_tasks.sync_router.run(str(r.pk)) == "demo"
    read.assert_not_called()
    sess.assert_not_called()
    r.refresh_from_db()
    assert r.status == "online" and r.packages_synced_at is not None


def test_simulated_prompt_answered_on_the_test_phone(seeded, django_capture_on_commit_callbacks):
    pkg = Package.objects.filter(isp=seeded, kind="hotspot").first()
    sub = Subscriber.objects.create(isp=seeded, kind="hotspot", mac_address=normalize_mac("AA:BB:CC:00:11:22"))
    with mock.patch("apps.payments.daraja.stk_push") as push:
        tx = request_payment(isp=seeded, purpose="subscriber", phone="254712345678", amount=pkg.price,
                             meta={"subscriber_id": str(sub.pk), "package_id": str(pkg.pk), "portal": True})
        assert payment_tasks.send_prompt.run(str(tx.pk)) == "simulated"
    push.assert_not_called()  # nothing left the machine
    with django_capture_on_commit_callbacks(execute=True):  # payment fulfilment runs after commit
        out = demo_api.answer(None, tx.pk, demo_api.AnswerIn(answer="pay"))
    assert out["status"] == MpesaTransaction.Status.PAID
    code = Subscriber.objects.get(pk=sub.pk).username
    assert demo_api.device(None, seeded.slug, username=code, password=code)["allowed"] is True
    assert demo_api.device(None, seeded.slug, username=code, password="wrong")["allowed"] is False


def test_dev_endpoints_vanish_outside_development(settings):
    settings.DEBUG = False
    with pytest.raises(Exception) as exc:
        demo_api.answer(None, uuid4(), demo_api.AnswerIn(answer="pay"))
    assert getattr(exc.value, "status_code", None) == 404


def test_isps_cannot_create_demo_routers(client, free_tier):
    from apps.routers.tests import make_isp

    user, _ = make_isp(free_tier)
    res = call(client, "post", "/routers", user, {"name": "Fake", "site": "x", "mode": "hotspot", "connection": "demo"})
    assert res.status_code == 400


def test_sample_data_comes_off_cleanly(free_tier, settings, django_capture_on_commit_callbacks):
    from apps.payments.models import MpesaTransaction
    from apps.routers.tests import make_isp

    settings.DEBUG = True
    _, isp = make_isp(free_tier)
    real = Subscriber.objects.create(isp=isp, kind="pppoe", username="realcustomer")
    from apps.packages.models import Bandwidth

    bw = Bandwidth.objects.create(isp=isp, name="5", download_kbps=5000, upload_kbps=2000)
    Package.objects.create(isp=isp, kind="hotspot", name="1 Hour", bandwidth=bw, price=20, validity_value=1,
                           validity_unit="hours")
    call_command("seed_demo", "--sample-data", isp.slug, stdout=mock.Mock())
    assert Subscriber.objects.filter(isp=isp).count() > 10 and MpesaTransaction.objects.filter(isp=isp).exists()
    call_command("seed_demo", "--remove-sample-data", isp.slug, stdout=mock.Mock())
    assert list(Subscriber.objects.filter(isp=isp)) == [real]
    assert not MpesaTransaction.objects.filter(isp=isp).exists()


def test_sample_data_never_reaches_a_real_router(free_tier, settings):
    """Sample customers, packages and routers stay in the database: a real router's sync skips them."""
    from apps.packages.models import Bandwidth
    from apps.packages.services import packages_for
    from apps.routers.tests import make_isp
    from apps.subscribers import mikrotik
    from apps.subscribers.analytics_api import customers_for

    settings.DEBUG = True
    _, isp = make_isp(free_tier)
    real_router = Router.objects.create(isp=isp, name="Real", site="Home", mode="both", connection="direct",
                                        host="192.0.2.10", api_password="x")
    bw = Bandwidth.objects.create(isp=isp, name="5", download_kbps=5000, upload_kbps=2000)
    Package.objects.create(isp=isp, kind="hotspot", name="1 Hour", bandwidth=bw, price=20, validity_value=1,
                           validity_unit="hours")
    call_command("seed_demo", "--sample-data", isp.slug, stdout=mock.Mock())
    wanted = mikrotik.desired(real_router)
    assert not any(s.notes == demo.SAMPLE for subs in wanted.values() for s in subs)
    assert [p.name for p in packages_for(real_router)] == ["1 Hour"]
    stats = customers_for(isp.pk, 30)
    assert stats["counts"]["active"] > 0 and stats["by_area"] and stats["packages"]
    call_command("seed_demo", "--remove-sample-data", isp.slug, stdout=mock.Mock())
    assert list(Router.objects.filter(isp=isp)) == [real_router]
    assert list(Package.objects.filter(isp=isp).values_list("name", flat=True)) == ["1 Hour"]


def test_people_can_change_their_own_name_and_phone(client, free_tier):
    from apps.routers.tests import make_isp

    user, _ = make_isp(free_tier)
    res = call(client, "patch", "/auth/me", user, {"full_name": "  Jane   Wanjiku ", "phone": "0712345678"})
    assert res.status_code == 200, res.content
    assert res.json()["full_name"] == "Jane Wanjiku"
    user.refresh_from_db()
    assert (user.full_name, user.phone) == ("Jane Wanjiku", "+254712345678")
    assert call(client, "patch", "/auth/me", user, {"full_name": " "}).status_code in (400, 422)
    assert call(client, "patch", "/auth/me", user, {"phone": "12"}).status_code in (400, 422)


def test_tour_progress_is_remembered(client, free_tier):
    from apps.routers.tests import make_isp

    user, _ = make_isp(free_tier)
    assert call(client, "get", "/auth/me", user).json()["tour"] == {}
    assert call(client, "put", "/auth/me/tour", user, {"done": ["start", "routers", "start"]}).status_code == 200
    tour = call(client, "get", "/auth/me", user).json()["tour"]
    assert tour["done"] == ["routers", "start"] and tour["seen"]
    assert call(client, "put", "/auth/me/tour", user, {"done": ["<script>"]}).status_code in (400, 422)


def test_router_jobs_go_to_syld_with_the_go_gateway(settings):
    import json
    from unittest import mock

    from apps.core import syld
    from apps.routers import tasks

    with mock.patch.object(tasks.apply_wifi, "delay") as delay:
        syld.start(tasks.apply_wifi, "r1", True)
    delay.assert_called_once_with("r1", True)  # without Go: Celery, as before

    settings.GO_GATEWAY, settings.SYLD_LIVE_URL = True, "http://syld.test:8090"
    with mock.patch("apps.core.syld.urlopen") as post:
        syld.start(tasks.apply_wifi, "r1", True)
    req = post.call_args.args[0]
    assert req.full_url == "http://syld.test:8090/run" and req.get_method() == "POST"
    assert json.loads(req.data) == {"task": "apps.routers.apply_wifi", "args": ["r1", True]}
    assert req.get_header("X-syltech-token") == syld.token()
    with mock.patch("apps.core.syld.urlopen", side_effect=OSError("down")):
        syld.start(tasks.apply_wifi, "r1")  # syld restarting: logged, the request still succeeds

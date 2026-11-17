import json
from datetime import timedelta
from unittest import mock

import pytest
from django.core.cache import cache
from django.utils import timezone

from apps.accounts.models import User
from apps.routers import routeros, script, tasks, wireguard
from apps.routers.models import Router, RouterEvent
from apps.tenancy.models import ISP, Membership, Tier
from conftest import bearer

API = "/api/v1"


def make_isp(tier, email="owner@kahawa.co.ke", name="Kahawa Net"):
    user = User.objects.create_user(email=email, password="x" * 12, full_name="Owner")
    isp = ISP.objects.create(name=name, slug=name.lower().replace(" ", "-"), owner=user, email=email,
                             phone="+254712345678", tier=tier, tier_started_at=timezone.now())
    Membership.objects.create(user=user, isp=isp, role="owner")
    return user, isp


def call(client, method, path, user, body=None):
    kwargs = {"HTTP_AUTHORIZATION": bearer(user)["Authorization"]}
    if body is not None:
        kwargs.update(data=json.dumps(body), content_type="application/json")
    return getattr(client, method)(API + path, **kwargs)


@pytest.fixture(autouse=True)
def _no_celery(monkeypatch):
    """Tasks are asserted on, not executed, in API tests."""
    for name in ("add_peer", "remove_peer", "replace_peer", "verify_router"):
        monkeypatch.setattr(getattr(tasks, name), "delay", mock.Mock())


@pytest.fixture
def owner_isp(free_tier):
    Tier.objects.filter(pk=free_tier.pk).update(max_routers=2)
    return make_isp(free_tier)


# ---- create / limits / isolation ---------------------------------------------------------------

@pytest.mark.django_db(transaction=True)
def test_create_router_allocates_tunnel_and_hides_secrets(client, owner_isp):
    user, isp = owner_isp
    res = call(client, "post", "/routers", user, {"name": "Kahawa Site 1", "site": "Kahawa West"})
    assert res.status_code == 201, res.content
    body = res.json()
    assert body["status"] == "pending"
    assert body["vpn_ip"].startswith("10.66.")
    assert "api_password" not in body and "wg_private_key" not in json.dumps(body)
    router = Router.objects.get()
    assert router.api_password and router.api_password_enc != router.api_password  # encrypted at rest
    assert wireguard.public_from_private(router.wg_private_key) == router.wg_public_key
    assert RouterEvent.objects.filter(router=router, kind="created").exists()
    tasks.add_peer.delay.assert_called_once_with(str(router.pk))


@pytest.mark.django_db
def test_tunnel_ips_are_unique(client, owner_isp):
    user, _ = owner_isp
    call(client, "post", "/routers", user, {"name": "Site A"})
    call(client, "post", "/routers", user, {"name": "Site B"})
    ips = list(Router.objects.values_list("vpn_ip", flat=True))
    assert len(set(ips)) == 2


@pytest.mark.django_db
def test_router_limit_from_tier(client, owner_isp):
    user, _ = owner_isp
    assert call(client, "post", "/routers", user, {"name": "Site A"}).status_code == 201
    assert call(client, "post", "/routers", user, {"name": "Site B"}).status_code == 201
    res = call(client, "post", "/routers", user, {"name": "Site C"})
    assert res.status_code == 402
    assert res.json()["error"]["details"] == {"resource": "routers", "limit": 2, "used": 2, "tier": "free"}


@pytest.mark.django_db
def test_duplicate_name_rejected(client, owner_isp):
    user, _ = owner_isp
    call(client, "post", "/routers", user, {"name": "Site"})
    res = call(client, "post", "/routers", user, {"name": "site"})
    assert res.status_code == 409


@pytest.mark.django_db
def test_isps_cannot_see_each_others_routers(client, owner_isp, free_tier):
    user_a, _ = owner_isp
    user_b, _ = make_isp(free_tier, email="b@other.co.ke", name="Other Net")
    rid = call(client, "post", "/routers", user_a, {"name": "Site A"}).json()["id"]
    assert call(client, "get", f"/routers/{rid}", user_b).status_code == 404
    assert call(client, "get", f"/routers/{rid}/setup-script", user_b).status_code == 404
    assert call(client, "delete", f"/routers/{rid}", user_b).status_code == 404
    assert call(client, "get", "/routers", user_b).json()["total"] == 0


@pytest.mark.django_db
def test_support_role_cannot_add_routers(client, owner_isp):
    _, isp = owner_isp
    staff = User.objects.create_user(email="s@kahawa.co.ke", password="x" * 12, full_name="S")
    Membership.objects.create(user=staff, isp=isp, role="support")
    assert call(client, "post", "/routers", staff, {"name": "Site A"}).status_code == 403


# ---- script --------------------------------------------------------------------------------------

@pytest.mark.django_db
def test_setup_script_contents(client, owner_isp, settings):
    settings.WG_PUBLIC_ENDPOINT = "vpn.syltech.co.ke:51820"
    user, _ = owner_isp
    rid = call(client, "post", "/routers", user, {"name": "Site 1"}).json()["id"]
    router = Router.objects.get(pk=rid)
    text = call(client, "get", f"/routers/{rid}/setup-script?version=7", user).json()["script"]
    assert router.wg_private_key in text
    assert wireguard.hub_public_key() in text
    assert "endpoint-address=vpn.syltech.co.ke endpoint-port=51820" in text
    assert f"address={router.vpn_ip}/16" in text
    assert router.api_password in text
    # idempotent: guarded adds, and it removes only its own objects
    assert ":if ([:len [/interface wireguard find name=syltech-wg]] = 0)" in text
    assert "remove [find interface=syltech-wg]" in text
    assert all(len(line) < 4000 for line in text.splitlines())
    # the API login is pinned to the hub's own tunnel address, not the whole tunnel network
    assert "address=10.66.0.1/32" in text


@pytest.mark.django_db
def test_setup_script_name_cannot_inject_commands(client, owner_isp):
    user, _ = owner_isp
    evil = 'Site\n/system reset-configuration "x"; [:put 1]'
    rid = call(client, "post", "/routers", user, {"name": evil}).json()["id"]
    for version in ("7", "6", "auto"):  # the name only ever appears in the comment line, cleaned
        text = call(client, "get", f"/routers/{rid}/setup-script?version={version}", user).json()["script"]
        first = text.splitlines()[0]
        assert first.startswith("# Syltech Telecom setup for Site") and not any(ch in first for ch in '/;"[]')
        assert "reset-configuration" not in "\n".join(text.splitlines()[1:])


@pytest.mark.django_db
def test_api_username_rejects_script_characters(client, owner_isp):
    user, _ = owner_isp
    body = {"name": "Lab", "connection": "direct", "host": "chr1", "api_username": "a; /user remove"}
    assert call(client, "post", "/routers", user, body).status_code == 422


def test_api_password_alphabet_is_script_safe():
    from apps.routers.services import new_api_password

    for _ in range(50):
        assert new_api_password().isalnum()


# ---- delete / rotate -----------------------------------------------------------------------------

@pytest.mark.django_db(transaction=True)
def test_delete_removes_peer(client, owner_isp):
    user, _ = owner_isp
    rid = call(client, "post", "/routers", user, {"name": "Site A"}).json()["id"]
    key = Router.objects.get(pk=rid).wg_public_key
    assert call(client, "delete", f"/routers/{rid}", user).status_code == 200
    assert not Router.objects.exists()
    tasks.remove_peer.delay.assert_called_once_with(key)


@pytest.mark.django_db
def test_rotate_changes_keys_and_password(client, owner_isp):
    user, _ = owner_isp
    rid = call(client, "post", "/routers", user, {"name": "Site A"}).json()["id"]
    before = Router.objects.get(pk=rid)
    Router.objects.filter(pk=rid).update(status="online")
    res = call(client, "post", f"/routers/{rid}/rotate-credentials", user)
    after = Router.objects.get(pk=rid)
    assert res.json()["status"] == "pending"
    assert after.wg_public_key != before.wg_public_key
    assert after.api_password != before.api_password


# ---- status machine (tasks) ----------------------------------------------------------------------

def fake_info():
    return routeros.RouterInfo(identity="Kahawa-Site-1", board_name="CHR", model="CHR", serial="",
                               ros_version="7.23.8 (long-term)", architecture="x86_64", uptime="1h",
                               cpu_load=3, memory_total=512, memory_free=300,
                               ports=[{"name": "ether1", "running": True}], counters={})


@pytest.mark.django_db
def test_handshake_moves_pending_to_connecting_then_verify_online(owner_isp, monkeypatch):
    user, isp = owner_isp
    from apps.routers.services import create_router

    router = create_router(isp=isp, name="Site A", site="", mode="both")
    monkeypatch.setattr(wireguard, "hub_available", lambda: True)
    monkeypatch.setattr(wireguard, "peer_states", lambda: {
        router.wg_public_key: wireguard.PeerState("10.231.0.131:52047", int(timezone.now().timestamp()))})
    tasks.poll_handshakes()
    router.refresh_from_db()
    assert router.status == "connecting"
    assert router.wg_endpoint == "10.231.0.131:52047"  # remembered for hub restarts
    tasks.verify_router.delay.assert_called_with(str(router.pk))

    monkeypatch.setattr(routeros, "read_info", lambda r: fake_info())
    assert tasks.verify_router.run(str(router.pk)) == "online"
    router.refresh_from_db()
    assert router.status == "online" and router.identity == "Kahawa-Site-1"
    assert router.ports == [{"name": "ether1", "running": True}]
    assert router.first_online_at is not None
    kinds = list(RouterEvent.objects.filter(router=router).values_list("kind", flat=True))
    assert {"created", "connecting", "online"} <= set(kinds)


@pytest.mark.django_db
def test_stale_handshake_marks_offline(owner_isp, monkeypatch):
    _, isp = owner_isp
    from apps.routers.services import create_router

    router = create_router(isp=isp, name="Site A", site="", mode="both")
    Router.objects.filter(pk=router.pk).update(status="online")
    old = int((timezone.now() - timedelta(minutes=10)).timestamp())
    monkeypatch.setattr(wireguard, "hub_available", lambda: True)
    monkeypatch.setattr(wireguard, "peer_states",
                        lambda: {router.wg_public_key: wireguard.PeerState("1.2.3.4:5", old)})
    tasks.poll_handshakes()
    router.refresh_from_db()
    assert router.status == "offline"


@pytest.mark.django_db
def test_verify_auth_failure_needs_attention(owner_isp, monkeypatch):
    _, isp = owner_isp
    from apps.routers.services import create_router

    router = create_router(isp=isp, name="Site A", site="", mode="both")

    def boom(r):
        raise routeros.RouterAuthFailed("invalid user name or password")

    monkeypatch.setattr(routeros, "read_info", boom)
    assert tasks.verify_router.run(str(router.pk)) == "auth_failed"
    router.refresh_from_db()
    assert router.status == "error"


@pytest.mark.django_db
def test_verify_is_single_flight_per_router(owner_isp):
    _, isp = owner_isp
    from apps.routers.services import create_router

    router = create_router(isp=isp, name="Site A", site="", mode="both")
    cache.add(f"router-lock:{router.pk}", "1", timeout=30)
    assert tasks.verify_router.run(str(router.pk)) == "busy"


@pytest.mark.django_db
def test_list_query_count_constant(client, owner_isp, free_tier, django_assert_max_num_queries):
    user, _ = owner_isp
    Tier.objects.filter(pk=free_tier.pk).update(max_routers=None)
    for i in range(12):
        call(client, "post", "/routers", user, {"name": f"R{i}"})
    with django_assert_max_num_queries(5):
        res = call(client, "get", "/routers", user)
    assert res.json()["total"] == 12


def test_script_renderer_rejects_direct():
    with pytest.raises(ValueError):
        script.render(Router(connection="direct"))


# ---- statistics ---------------------------------------------------------------------------------

from apps.routers import stats as stats_mod  # noqa: E402
from apps.routers.models import RouterSample  # noqa: E402


def counters(rx, tx, err=0, wg_rx=0):
    return {"clients": {"pppoe": 3, "hotspot": 5, "dhcp": 2, "wireless": 4}, "connections": 120,
            "interfaces": [
                {"name": "ether1", "type": "ether", "running": True, "rx_byte": rx, "tx_byte": tx,
                 "errors": err, "drops": 0},
                {"name": "syltech-wg", "type": "wg", "running": True, "rx_byte": wg_rx, "tx_byte": 0,
                 "errors": 0, "drops": 0},
            ]}


def test_snapshot_rates_errors_and_tunnel_excluded():
    first = stats_mod.build_snapshot(counters(1_000, 2_000), None, now=1000)
    assert first["rx_bps"] == 0 and first["clients"]["total"] == 14  # no baseline yet
    second = stats_mod.build_snapshot(counters(1_000 + 7_500_000, 2_000 + 750_000, err=3, wg_rx=9_999_999),
                                      first, now=1060)
    assert second["rx_bps"] == 1_000_000  # 7.5 MB in 60 s = 1 Mb/s
    assert second["tx_bps"] == 100_000
    assert second["errors_delta"] == 3
    assert second["connections"] == 120


def test_tunnel_errors_do_not_count_against_health():
    def with_wg_errors(n):
        c = counters(0, 0)
        c["interfaces"][1]["errors"] = n
        return c

    first = stats_mod.build_snapshot(with_wg_errors(500), None, now=1000)
    second = stats_mod.build_snapshot(with_wg_errors(504), first, now=1060)
    assert second["errors_delta"] == 0 and second["errors_total"] == 0
    assert second["tunnel_errors_delta"] == 4


def test_snapshot_handles_counter_reset_after_reboot():
    first = stats_mod.build_snapshot(counters(9_000_000, 9_000_000, err=50), None, now=1000)
    after_reboot = stats_mod.build_snapshot(counters(10, 10, err=0), first, now=1060)
    assert after_reboot["rx_bps"] == 0 and after_reboot["errors_delta"] == 0


@pytest.mark.django_db
def test_verify_stores_snapshot_and_sample(owner_isp, monkeypatch, client):
    user, isp = owner_isp
    from apps.routers.services import create_router

    router = create_router(isp=isp, name="Site A", site="", mode="both")
    info = fake_info()
    info.counters = counters(1_000, 2_000)
    monkeypatch.setattr(routeros, "read_info", lambda r: info)
    tasks.verify_router.run(str(router.pk))
    router.refresh_from_db()
    assert router.stats["clients"]["total"] == 14
    assert RouterSample.objects.filter(router=router).count() == 1
    res = call(client, "get", f"/routers/{router.pk}/samples?hours=6", user)
    assert res.status_code == 200 and res.json()[0]["clients"] == 14


@pytest.mark.django_db
def test_samples_are_thinned_and_tenant_scoped(owner_isp, free_tier, client):
    user, isp = owner_isp
    from apps.routers.services import create_router

    router = create_router(isp=isp, name="Site A", site="", mode="both")
    now = timezone.now()
    RouterSample.objects.bulk_create(RouterSample(router=router, at=now - timedelta(minutes=i), clients=i)
                                     for i in range(600))
    data = call(client, "get", f"/routers/{router.pk}/samples?hours=12", user).json()
    assert len(data) == 180 and data[0]["at"] < data[-1]["at"]
    other, _ = make_isp(free_tier, email="x@other.co.ke", name="Other Net")
    assert call(client, "get", f"/routers/{router.pk}/samples", other).status_code == 404


@pytest.mark.django_db
def test_prune_samples(owner_isp):
    _, isp = owner_isp
    from apps.routers.services import create_router

    router = create_router(isp=isp, name="Site A", site="", mode="both")
    old = timezone.now() - timedelta(hours=72)
    RouterSample.objects.create(router=router, at=old)
    RouterSample.objects.create(router=router, at=timezone.now())
    assert tasks.prune_samples.run(batch=1) == 1
    assert RouterSample.objects.count() == 1


@pytest.mark.django_db
def test_old_handshake_does_not_revive_offline_router(owner_isp, monkeypatch):
    _, isp = owner_isp
    from apps.routers.services import create_router

    router = create_router(isp=isp, name="Site A", site="", mode="both")
    hs = timezone.now() - timedelta(seconds=90)  # still "fresh" (< 3 min) but not new
    Router.objects.filter(pk=router.pk).update(status="offline", last_handshake_at=hs.replace(microsecond=0))
    monkeypatch.setattr(wireguard, "hub_available", lambda: True)
    monkeypatch.setattr(wireguard, "peer_states", lambda: {
        router.wg_public_key: wireguard.PeerState("1.2.3.4:5", int(hs.timestamp()))})
    tasks.poll_handshakes()
    router.refresh_from_db()
    assert router.status == "offline"
    tasks.verify_router.delay.assert_not_called()

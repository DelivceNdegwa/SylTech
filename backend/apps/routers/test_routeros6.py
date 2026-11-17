"""RouterOS 6 support: the one-paste starter, OpenVPN tunnel switching, scripts and the gateway's login files."""
import subprocess
import sys
from pathlib import Path
from unittest import mock

import pytest
from django.core import signing

from apps.routers import openvpn, script, services, tasks
from apps.routers.models import Router
from apps.routers.tests import call, make_isp

pytestmark = pytest.mark.django_db
AUTH_SCRIPT = Path(__file__).resolve().parents[2] / "scripts" / "ovpn_auth.py"


@pytest.fixture
def router(free_tier):
    owner, isp = make_isp(free_tier)
    with mock.patch("apps.routers.tasks.add_peer.delay"):
        r = services.create_router(isp=isp, name="Kawangware tower", site="Kawangware", mode="both")
    return owner, r


def test_starter_detects_the_version_and_its_link_expires_with_new_credentials(router, settings):
    owner, r = router
    settings.SETUP_BASE_URL = "https://syltech.example"
    text = script.starter(r)
    assert "[/system resource get version]" in text and "/import" in text and "check-certificate=no" in text
    token = text.split("/routers/setup/")[1].split("/")[0]
    assert script.router_for_token(token).pk == r.pk
    assert script.router_for_token(token + "x") is None
    with mock.patch("apps.routers.tasks.replace_peer.delay"):
        services.rotate_credentials(r)
    assert script.router_for_token(token) is None  # replaced credentials: the old link stops working
    fresh = script.setup_token(r)
    with mock.patch("django.core.signing.time.time", return_value=10**10):  # far in the future: expired
        with pytest.raises(signing.SignatureExpired):
            signing.TimestampSigner(salt=script.SETUP_SALT).unsign(fresh, max_age=script.SETUP_MAX_AGE)


def test_download_gives_routeros6_an_openvpn_setup_and_7_wireguard_same_host_number(client, router):
    owner, r = router
    token = script.setup_token(r)
    host_part = r.vpn_ip.split(".", 2)[2]
    with mock.patch("apps.routers.tasks.sync_peers.delay") as sync:
        res = client.get(f"/api/v1/routers/setup/{token}/6.rsc")
    assert res.status_code == 200 and res["Content-Type"].startswith("text/plain")
    body = res.content.decode()
    r.refresh_from_db()
    assert r.tunnel == "openvpn" and r.vpn_ip == f"10.67.{host_part}" and sync.called
    assert "/interface ovpn-client add name=syltech-ovpn" in body and "cipher=aes256 auth=sha1" in body
    assert r.ovpn_username in body and r.ovpn_password in body and "wireguard" not in body
    assert "src-address=10.67.0.1" in body and "address=10.67.0.1/32" in body
    with mock.patch("apps.routers.tasks.sync_peers.delay"):
        body7 = client.get(f"/api/v1/routers/setup/{script.setup_token(r)}/7.rsc").content.decode()
    r.refresh_from_db()
    assert r.tunnel == "wireguard" and r.vpn_ip == f"10.66.{host_part}"
    assert "/interface ovpn-client remove" in body7 and "/interface wireguard peers add" in body7
    assert client.get("/api/v1/routers/setup/nonsense/6.rsc").status_code == 404


def test_dashboard_can_ask_for_a_specific_version(client, router):
    owner, r = router
    with mock.patch("apps.routers.tasks.sync_peers.delay"):
        d = call(client, "get", f"/routers/{r.pk}/setup-script?version=6", owner).json()
    assert d["tunnel"] == "openvpn" and "ovpn-client" in d["script"] and "ovpn-client get syltech-ovpn" in d["check_v6"]
    auto = call(client, "get", f"/routers/{r.pk}/setup-script", owner).json()
    assert auto["version"] == "auto" and "[/system resource get version]" in auto["script"]


def test_gateway_login_files_and_password_check(router, tmp_path, monkeypatch):
    owner, r = router
    openvpn.switch_tunnel(r, Router.Tunnel.OPENVPN)
    monkeypatch.setattr(openvpn, "RUN_DIR", tmp_path)
    (tmp_path / "ccd").mkdir()
    (tmp_path / "ccd" / "syltech-gone").write_text("ifconfig-push 10.67.0.99 255.255.0.0\n")
    assert openvpn.write_state([r]) == 1
    assert (tmp_path / "ccd" / r.ovpn_username).read_text() == f"ifconfig-push {r.vpn_ip} 255.255.0.0\n"
    assert not (tmp_path / "ccd" / "syltech-gone").exists()  # a removed router's address file goes
    assert r.ovpn_password not in (tmp_path / "users").read_text()  # only salted hashes are stored

    def check(username, password):
        cred = tmp_path / "cred"
        cred.write_text(f"{username}\n{password}\n")
        env = {"OVPN_RUN_DIR": str(tmp_path)}
        return subprocess.run([sys.executable, str(AUTH_SCRIPT), str(cred)], env=env).returncode

    assert check(r.ovpn_username, r.ovpn_password) == 0
    assert check(r.ovpn_username, "wrong") == 1
    assert check("syltech-someoneelse", r.ovpn_password) == 1


def test_a_connected_routeros6_router_is_noticed(router, settings):
    owner, r = router
    openvpn.switch_tunnel(r, Router.Tunnel.OPENVPN)
    with mock.patch.object(openvpn, "hub_available", return_value=True), \
         mock.patch.object(openvpn, "connected", return_value={r.ovpn_username: "102.1.2.3:4567"}), \
         mock.patch("apps.routers.wireguard.hub_available", return_value=False), \
         mock.patch("apps.routers.tasks.verify_router.delay") as verify:
        tasks.poll_handshakes()
    r.refresh_from_db()
    assert r.status == "connecting" and r.last_handshake_at is not None and verify.called

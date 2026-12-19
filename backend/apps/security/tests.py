import json
from datetime import datetime, time, timedelta
from unittest import mock
from zoneinfo import ZoneInfo

import pytest
from cryptography.fernet import Fernet, InvalidToken
from django.utils import timezone

from apps.core import crypto
from apps.payments import services as pay
from apps.payments import vault
from apps.payments.models import MpesaConfig
from apps.routers.tests import call, make_isp
from apps.security import keyring, services, tasks
from apps.security.models import KeyRotation, SecuritySettings

NBO = ZoneInfo("Africa/Nairobi")
SECRETS = {"consumer_key": "ck-AAA-111", "consumer_secret": "cs-BBB-222", "passkey": "pk-CCC-333"}
DATA = {"environment": "sandbox", "kind": "paybill", "shortcode": "174379"}


@pytest.fixture(autouse=True)
def _clean():
    keyring.forget_cached_keys()
    vault.forget()
    yield
    keyring.forget_cached_keys()
    vault.forget()


@pytest.fixture
def two_isps(free_tier):
    (_, a), (_, b) = make_isp(free_tier), make_isp(free_tier, email="b@b.co.ke", name="Bee Net")
    pay.save_config(isp=a, data=DATA, secrets=SECRETS)
    pay.save_config(isp=b, data=DATA, secrets=SECRETS)
    pay.save_config(isp=None, data=DATA, secrets=SECRETS)  # Syltech's own
    return a, b


@pytest.mark.django_db
def test_each_owner_has_its_own_key(two_isps):
    a, b = two_isps
    ka, kb = keyring.active_key(a.pk), keyring.active_key(b.pk)
    kp = keyring.active_key(None)
    assert len({ka.pk, kb.pk, kp.pk}) == 3
    ca, cb = MpesaConfig.objects.get(isp=a), MpesaConfig.objects.get(isp=b)
    assert keyring.key_id_of(ca.passkey_enc) == ka.pk and keyring.key_id_of(cb.passkey_enc) == kb.pk
    # the key itself is stored only wrapped by the master key
    assert ka.wrapped and Fernet(crypto.decrypt(ka.wrapped).encode())
    # A's key can't open B's secrets: a leak of one owner's key exposes only that owner
    a_key = Fernet(crypto.decrypt(ka.wrapped).encode())
    with pytest.raises(InvalidToken):
        a_key.decrypt(cb.passkey_enc.split(":", 2)[2].encode())
    assert keyring.decrypt(cb.passkey_enc) == "pk-CCC-333"


@pytest.mark.django_db
def test_rotation_reencrypts_without_breaking_running_payments(two_isps):
    a, b = two_isps
    cfg = MpesaConfig.objects.get(isp=a)
    old_token, old_key = cfg.passkey_enc, keyring.active_key(a.pk)
    creds_before = vault.credentials(cfg)  # a payment session already running in this worker

    row = services.rotate_owner(a.pk, trigger="manual")
    assert row.reencrypted == 3 and row.old_key_id == old_key.pk
    cfg.refresh_from_db()
    new_key = keyring.active_key(a.pk)
    assert new_key.pk != old_key.pk and keyring.key_id_of(cfg.passkey_enc) == new_key.pk
    assert keyring.decrypt(cfg.passkey_enc) == "pk-CCC-333"
    assert cfg.secrets_version == MpesaConfig.objects.get(isp=a).secrets_version  # plaintext unchanged
    # the running session keeps working, and a worker holding the pre-rotation row can still read it
    assert vault.credentials(cfg) is creds_before
    assert keyring.decrypt(old_token) == "pk-CCC-333"
    # other owners untouched
    assert keyring.key_id_of(MpesaConfig.objects.get(isp=b).passkey_enc) == keyring.active_key(b.pk).pk

    # after the grace period the old key is destroyed (crypto-shredded)
    assert services.destroy_retired(timezone.now()) == 0  # still in grace
    assert services.destroy_retired(timezone.now() + services.GRACE + timedelta(minutes=1)) == 1
    old_key.refresh_from_db()
    assert old_key.status == "destroyed" and old_key.wrapped == ""
    with pytest.raises(keyring.KeyUnavailable):
        keyring.decrypt(old_token)
    assert keyring.decrypt(MpesaConfig.objects.get(isp=a).passkey_enc) == "pk-CCC-333"


@pytest.mark.django_db
def test_legacy_master_key_tokens_move_onto_owner_keys(free_tier):
    _, isp = make_isp(free_tier)
    cfg = pay.save_config(isp=isp, data=DATA, secrets=SECRETS)
    MpesaConfig.objects.filter(pk=cfg.pk).update(passkey_enc=crypto.encrypt("legacy-pk"))
    cfg.refresh_from_db()
    assert keyring.decrypt(cfg.passkey_enc) == "legacy-pk"
    services.rotate_owner(isp.pk, trigger="manual")
    cfg.refresh_from_db()
    assert keyring.key_id_of(cfg.passkey_enc) is not None and keyring.decrypt(cfg.passkey_enc) == "legacy-pk"


def _s(period, at=time(3, 0), last=None):
    return SecuritySettings(rotation_period=period, rotation_time=at, last_rotation_at=last)


def test_schedule():
    now = datetime(2026, 11, 14, 10, 0, tzinfo=NBO)
    assert services.compute_next(_s("off"), now) is None
    assert services.compute_next(_s("daily"), now) == datetime(2026, 11, 15, 3, 0, tzinfo=NBO)  # 03:00 passed today
    assert services.compute_next(_s("daily", time(23, 30)), now) == datetime(2026, 11, 14, 23, 30, tzinfo=NBO)
    last = datetime(2026, 11, 14, 3, 0, tzinfo=NBO)
    assert services.compute_next(_s("weekly", last=last), now) == datetime(2026, 11, 21, 3, 0, tzinfo=NBO)
    jan31 = datetime(2026, 1, 31, 3, 0, tzinfo=NBO)
    assert services.compute_next(_s("monthly", last=jan31), now) == datetime(2026, 2, 28, 3, 0, tzinfo=NBO)


@pytest.mark.django_db
def test_scheduled_run_happens_once_per_slot(two_isps):
    s = services.settings_row()
    assert s.rotation_period == "monthly" and s.rotation_time == time(3, 0) and s.next_rotation_at
    due = s.next_rotation_at + timedelta(minutes=1)
    assert services.run_if_due(due - timedelta(minutes=2)) is None  # not yet
    assert services.run_if_due(due) == {"rotated": 3, "failed": 0}  # two ISPs + Syltech
    assert services.run_if_due(due + timedelta(minutes=5)) is None  # claimed: doesn't run twice
    s.refresh_from_db()
    assert s.last_rotation_at == due and s.next_rotation_at > due + timedelta(days=27)
    assert KeyRotation.objects.filter(trigger="scheduled").count() == 3


@pytest.mark.django_db
def test_one_failing_owner_does_not_stop_the_rest(two_isps, monkeypatch):
    a, _ = two_isps
    real = services.rotate_owner

    def flaky(isp_id, **kw):
        if isp_id == a.pk:
            raise RuntimeError("boom")
        return real(isp_id, **kw)

    monkeypatch.setattr(services, "rotate_owner", flaky)
    assert services.rotate_all(trigger="manual") == {"rotated": 2, "failed": 1}
    assert KeyRotation.objects.filter(error="boom").count() == 1


@pytest.mark.django_db
def test_platform_security_api(client, two_isps, platform_admin, monkeypatch):
    a, _ = two_isps
    monkeypatch.setattr(tasks.rotate_now, "delay", mock.Mock())
    body = call(client, "get", "/platform/security", platform_admin).json()
    assert body["rotation_period"] == "monthly" and body["rotation_time"] == "03:00"
    assert body["owners_protected"] == 3 and body["grace_hours"] == 24
    res = call(client, "put", "/platform/security", platform_admin, {"rotation_period": "weekly", "rotation_time": "02:30"})
    assert res.status_code == 200 and res.json()["rotation_period"] == "weekly"
    nxt = datetime.fromisoformat(res.json()["next_rotation_at"].replace("Z", "+00:00")).astimezone(NBO)
    assert (nxt.hour, nxt.minute) == (2, 30)
    assert call(client, "post", "/platform/security/rotate-now", platform_admin).status_code == 202
    tasks.rotate_now.delay.assert_called_with(None, True, str(platform_admin.pk))
    assert call(client, "post", f"/platform/security/rotate/{a.pk}", platform_admin).status_code == 202
    tasks.rotate_now.delay.assert_called_with(str(a.pk), False, str(platform_admin.pk))
    owner, _ = make_isp(a.tier, email="x@x.co.ke", name="X Net")
    assert call(client, "get", "/platform/security", owner).status_code == 401  # ISPs can't see it
    assert "ck-AAA" not in json.dumps(body)


@pytest.mark.django_db
def test_rotation_keeps_sms_credentials_readable(free_tier):
    from apps.sms.models import IspSms, Provider
    from apps.sms.services import secrets_of

    _, isp = make_isp(free_tier)
    keyring.active_key(isp.pk)
    IspSms.objects.create(isp=isp, provider=Provider.objects.first(),
                          secrets={"api_key": keyring.encrypt(isp.pk, "sms-key-123"), "unused": ""})
    old_key = keyring.active_key(isp.pk)
    services.rotate_owner(isp.pk, trigger="manual")
    cfg = IspSms.objects.get(isp=isp)
    assert keyring.key_id_of(cfg.secrets["api_key"]) == keyring.active_key(isp.pk).pk != old_key.pk
    services.destroy_retired(timezone.now() + services.GRACE + timedelta(minutes=1))
    assert secrets_of(IspSms.objects.get(isp=isp)) == {"api_key": "sms-key-123"}


@pytest.mark.django_db
def test_secrets_saved_during_a_rotation_are_moved_before_the_old_key_is_destroyed(free_tier):
    """A setting saved with the old key while the rotation ran must not be lost when that key is destroyed."""
    from apps.sms.models import IspSms, Provider
    from apps.sms.services import secrets_of

    _, isp = make_isp(free_tier)
    pay.save_config(isp=isp, data=DATA, secrets=SECRETS)
    old_key = keyring.active_key(isp.pk)
    late_sms = {"api_key": keyring.encrypt_with(old_key, "sms-late")}
    late_pk = keyring.encrypt_with(old_key, "pk-late")
    services.rotate_owner(isp.pk, trigger="manual")
    # written after the rotation re-encrypted everything, but with the old key it had already loaded
    IspSms.objects.create(isp=isp, provider=Provider.objects.first(), secrets=late_sms)
    MpesaConfig.objects.filter(isp=isp).update(passkey_enc=late_pk)

    assert services.destroy_retired(timezone.now() + services.GRACE + timedelta(minutes=1)) == 1
    new_key = keyring.active_key(isp.pk)
    cfg = MpesaConfig.objects.get(isp=isp)
    assert keyring.key_id_of(cfg.passkey_enc) == new_key.pk and keyring.decrypt(cfg.passkey_enc) == "pk-late"
    assert secrets_of(IspSms.objects.get(isp=isp)) == {"api_key": "sms-late"}


@pytest.mark.django_db
def test_a_failed_rotation_changes_nothing(two_isps):
    a, _ = two_isps
    cfg = MpesaConfig.objects.get(isp=a)
    old_key = keyring.active_key(a.pk)
    with mock.patch.object(keyring, "encrypt_with", side_effect=RuntimeError("disk full")):
        with pytest.raises(RuntimeError):
            services.rotate_owner(a.pk, trigger="manual")
    assert keyring.active_key(a.pk).pk == old_key.pk  # still the active key, nothing retired
    assert MpesaConfig.objects.get(isp=a).passkey_enc == cfg.passkey_enc
    assert keyring.decrypt(cfg.passkey_enc) == "pk-CCC-333"


def test_with_syld_rotate_now_goes_to_it(client, platform_admin, settings):
    import hashlib
    import io

    settings.GO_GATEWAY, settings.SYLD_LIVE_URL = True, "http://syld.test:8090"
    with mock.patch("apps.core.syld.urlopen", return_value=io.BytesIO(b"")) as post:
        assert call(client, "post", "/platform/security/rotate-now", platform_admin).status_code == 202
    req = post.call_args.args[0]
    assert req.full_url == "http://syld.test:8090/run"
    assert json.loads(req.data) == {"task": "apps.security.rotate_now", "args": [None, True, str(platform_admin.pk)]}
    assert req.get_header("X-syltech-token") == hashlib.sha256(f"syltech-live:{settings.SECRET_KEY}".encode()).hexdigest()

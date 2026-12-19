import base64
import json
import time
from decimal import Decimal
from unittest import mock

import httpx
import pytest

from apps.payments import daraja, services, tasks, vault
from apps.payments.models import MpesaConfig, MpesaTransaction, normalize_phone
from apps.routers.tests import call, make_isp
from apps.security import keyring

KEY, SECRET, PASSKEY = "ck_live_AbCdEf123456", "cs_live_ZyXwVu987654", "pk_bfb279f9aa9bdbcf158e97dd71a467cd"
FULL = {"environment": "sandbox", "kind": "paybill", "shortcode": "174379",
        "consumer_key": KEY, "consumer_secret": SECRET, "passkey": PASSKEY}


@pytest.fixture(autouse=True)
def _isolate(monkeypatch, settings):
    settings.PUBLIC_BASE_URL = "https://staging.syltech.test"
    monkeypatch.setattr(tasks.send_prompt, "delay", mock.Mock())
    vault.forget()
    yield
    vault.forget()


@pytest.fixture
def owner(free_tier):
    return make_isp(free_tier)


def leaks(payload) -> bool:
    text = json.dumps(payload)
    return any(s in text for s in (KEY, SECRET, PASSKEY))


# ---- write-only secrets ---------------------------------------------------------------------------

@pytest.mark.django_db
def test_secrets_are_write_only_and_encrypted(client, owner):
    user, isp = owner
    res = call(client, "get", "/isp/payments/mpesa", user)
    assert res.json()["configured"] is False
    res = call(client, "put", "/isp/payments/mpesa", user, FULL)
    assert res.status_code == 200, res.content
    body = res.json()
    assert not leaks(body)
    assert body["secrets"] == {"consumer_key": True, "consumer_secret": True, "passkey": True}
    assert body["ready"] and body["secrets_set_by"] == "Owner"
    cfg = MpesaConfig.objects.get(isp=isp)
    assert KEY not in cfg.consumer_key_enc and keyring.decrypt(cfg.consumer_key_enc) == KEY
    assert not leaks(call(client, "get", "/isp/payments/mpesa", user).json())
    # audit trail never contains secret values
    from apps.audit.models import AuditLog
    assert not leaks(list(AuditLog.objects.values_list("payload", flat=True)))

    # editing other fields keeps the stored secrets (blank = keep)
    v = cfg.secrets_version
    res = call(client, "put", "/isp/payments/mpesa", user,
               {**FULL, "consumer_key": "", "consumer_secret": None, "passkey": "  ", "account_label": "KahawaNet"})
    assert res.status_code == 200 and res.json()["ready"]
    cfg.refresh_from_db()
    assert cfg.secrets_version == v and keyring.decrypt(cfg.passkey_enc) == PASSKEY

    # replacing one secret bumps the version (every process drops its decrypted copy)
    call(client, "put", "/isp/payments/mpesa", user, {**FULL, "consumer_key": None, "consumer_secret": None,
                                                     "passkey": "new-passkey-123"})
    cfg.refresh_from_db()
    assert cfg.secrets_version == v + 1 and keyring.decrypt(cfg.passkey_enc) == "new-passkey-123"


@pytest.mark.django_db
def test_first_save_needs_all_secrets_and_env_switch_needs_new_ones(client, owner):
    user, _ = owner
    res = call(client, "put", "/isp/payments/mpesa", user, {**FULL, "passkey": None})
    assert res.status_code == 400 and "passkey" in res.json()["error"]["details"]["fields"]
    call(client, "put", "/isp/payments/mpesa", user, FULL)
    res = call(client, "put", "/isp/payments/mpesa", user,
               {**FULL, "environment": "production", "consumer_key": None, "consumer_secret": None, "passkey": None})
    assert res.status_code == 400 and "sandbox and live" in res.json()["error"]["message"]
    res = call(client, "put", "/isp/payments/mpesa", user, {**FULL, "kind": "till"})
    assert res.status_code == 422  # till needs a till number


@pytest.mark.django_db
def test_roles_and_scopes(client, owner, platform_admin):
    user, isp = owner
    from apps.accounts.models import User
    from apps.tenancy.models import Membership

    support = User.objects.create_user(email="s@k.co.ke", password="x" * 12, full_name="S")
    Membership.objects.create(user=support, isp=isp, role="support")
    assert call(client, "put", "/isp/payments/mpesa", support, FULL).status_code == 403
    assert call(client, "get", "/platform/payments/mpesa", user).status_code == 401  # ISP session
    res = call(client, "put", "/platform/payments/mpesa", platform_admin, FULL)
    assert res.status_code == 200 and not leaks(res.json())
    assert MpesaConfig.objects.filter(isp__isnull=True).count() == 1
    call(client, "put", "/platform/payments/mpesa", platform_admin, {**FULL, "shortcode": "600000"})
    assert MpesaConfig.objects.filter(isp__isnull=True).count() == 1  # still one Syltech config


def test_phone_numbers():
    assert normalize_phone("0712 345 678") == "254712345678"
    assert normalize_phone("+254112345678") == "254112345678"
    assert normalize_phone("254712345678") == "254712345678"
    assert normalize_phone("0812345678") is None and normalize_phone("abc") is None


# ---- the vault: decrypt once per payment session -----------------------------------------------

@pytest.mark.django_db
def test_vault_decrypts_once_and_forgets(monkeypatch, owner):
    _, isp = owner
    cfg = services.save_config(isp=isp, data={"environment": "sandbox", "kind": "paybill", "shortcode": "174379"},
                               secrets={"consumer_key": KEY, "consumer_secret": SECRET, "passkey": PASSKEY})
    calls = []
    real = keyring.decrypt
    monkeypatch.setattr(keyring, "decrypt", lambda t: calls.append(1) or real(t))
    for _ in range(5):
        creds = vault.credentials(cfg)
    assert len(calls) == 3  # three secrets, decrypted once for five payments
    assert creds.passkey == PASSKEY and repr(creds) == "Credentials(<sealed>)" and PASSKEY not in str(creds)
    cfg.secrets_version += 1  # someone replaced a key
    vault.credentials(cfg)
    assert len(calls) == 6
    monkeypatch.setattr(vault, "SESSION_IDLE", -1)  # idle session: forgotten on next sweep
    vault._sweep(time.monotonic())
    assert vault.held() == 0


# ---- Daraja requests ----------------------------------------------------------------------------

def mock_safaricom(monkeypatch, handler):
    monkeypatch.setattr(daraja, "_client", httpx.Client(transport=httpx.MockTransport(handler)))


@pytest.mark.django_db
def test_stk_push_payload_and_token_reuse(monkeypatch, owner):
    _, isp = owner
    cfg = services.save_config(isp=isp, data={"environment": "sandbox", "kind": "till", "shortcode": "174379",
                                              "till_number": "5432100"},
                               secrets={"consumer_key": KEY, "consumer_secret": SECRET, "passkey": PASSKEY})
    seen = {"oauth": 0, "stk": []}

    def handler(req: httpx.Request):
        if req.url.path == "/oauth/v1/generate":
            seen["oauth"] += 1
            assert req.headers["authorization"] == "Basic " + base64.b64encode(f"{KEY}:{SECRET}".encode()).decode()
            return httpx.Response(200, json={"access_token": "tok", "expires_in": "3599"})
        body = json.loads(req.content)
        seen["stk"].append(body)
        assert req.headers["authorization"] == "Bearer tok"
        return httpx.Response(200, json={"ResponseCode": "0", "MerchantRequestID": "m1",
                                         "CheckoutRequestID": f"ws_CO_{len(seen['stk'])}", "CustomerMessage": "ok"})

    mock_safaricom(monkeypatch, handler)
    for _ in range(3):
        daraja.stk_push(cfg, phone="254712345678", amount=Decimal("50.00"), reference="INV-1",
                        description="Invoice", callback_url="https://x.test/cb/abc")
    assert seen["oauth"] == 1  # one login for many payments
    b = seen["stk"][0]
    assert b["TransactionType"] == "CustomerBuyGoodsOnline" and b["PartyB"] == "5432100"
    assert b["Amount"] == 50 and b["BusinessShortCode"] == "174379"
    assert base64.b64decode(b["Password"]).decode() == f"174379{PASSKEY}{b['Timestamp']}"


@pytest.mark.django_db
def test_test_connection_reports_bad_keys(monkeypatch, client, owner):
    user, isp = owner
    call(client, "put", "/isp/payments/mpesa", user, FULL)
    mock_safaricom(monkeypatch, lambda req: httpx.Response(400, json={"errorMessage": "Invalid credentials"}))
    body = call(client, "post", "/isp/payments/mpesa/test-connection", user).json()
    assert body["last_test_ok"] is False and "rejected" in body["last_test_message"]
    mock_safaricom(monkeypatch, lambda req: httpx.Response(200, json={"access_token": "t", "expires_in": "3599"}))
    body = call(client, "post", "/isp/payments/mpesa/test-connection", user).json()
    assert body["last_test_ok"] is True


# ---- payment lifecycle --------------------------------------------------------------------------

def success_callback(checkout_id, amount=1, receipt="TKA1B2C3D4"):
    return {"Body": {"stkCallback": {
        "MerchantRequestID": "m1", "CheckoutRequestID": checkout_id, "ResultCode": 0,
        "ResultDesc": "The service request is processed successfully.",
        "CallbackMetadata": {"Item": [{"Name": "Amount", "Value": amount},
                                      {"Name": "MpesaReceiptNumber", "Value": receipt},
                                      {"Name": "TransactionDate", "Value": 20261114120000},
                                      {"Name": "PhoneNumber", "Value": 254712345678}]}}}}


def post_callback(client, token, body):
    return client.post(f"/api/v1/payments/mpesa/callback/{token}", data=json.dumps(body),
                       content_type="application/json")


@pytest.mark.django_db
def test_test_payment_flow_and_idempotent_callback(monkeypatch, client, owner):
    user, isp = owner
    call(client, "put", "/isp/payments/mpesa", user, FULL)
    res = call(client, "post", "/isp/payments/mpesa/test-payment", user, {"phone": "0712345678"})
    assert res.status_code == 202, res.content
    tx = MpesaTransaction.objects.get(pk=res.json()["id"])
    assert tx.status == "queued" and tx.phone == "254712345678" and tx.amount == 1

    mock_safaricom(monkeypatch, lambda req: httpx.Response(200, json={"access_token": "t", "expires_in": "3599"})
                   if "oauth" in req.url.path else httpx.Response(200, json={
                       "ResponseCode": "0", "MerchantRequestID": "m1", "CheckoutRequestID": "ws_CO_1"}))
    assert tasks.send_prompt.run(str(tx.pk)) == "prompted"
    tx.refresh_from_db()
    assert tx.status == "prompted" and tx.checkout_request_id == "ws_CO_1"
    assert services.callback_url(tx).startswith("https://staging.syltech.test/api/v1/payments/mpesa/callback/")

    # wrong token or wrong checkout id: ignored
    assert post_callback(client, "nope", success_callback("ws_CO_1")).json()["ResultCode"] == 0
    post_callback(client, tx.callback_token, success_callback("ws_CO_OTHER"))
    tx.refresh_from_db()
    assert tx.status == "prompted"

    for _ in range(2):  # Safaricom may deliver twice
        assert post_callback(client, tx.callback_token, success_callback("ws_CO_1")).status_code == 200
    tx.refresh_from_db()
    assert tx.status == "paid" and tx.receipt == "TKA1B2C3D4" and tx.paid_at
    assert call(client, "get", f"/isp/payments/transactions/{tx.pk}", user).json()["status"] == "paid"
    other, _ = make_isp(isp.tier, email="o@b.co.ke", name="Other Net")
    assert call(client, "get", f"/isp/payments/transactions/{tx.pk}", other).status_code == 404


@pytest.mark.django_db
def test_failures_are_explained_and_lost_callbacks_reconciled(monkeypatch, client, owner):
    user, isp = owner
    call(client, "put", "/isp/payments/mpesa", user, FULL)
    cfg = MpesaConfig.objects.get(isp=isp)
    cancelled = MpesaTransaction.objects.create(config=cfg, isp=isp, purpose="test", phone="254712345678",
                                                amount=1, status="prompted", checkout_request_id="ws_A")
    post_callback(client, cancelled.callback_token, {"Body": {"stkCallback": {
        "CheckoutRequestID": "ws_A", "ResultCode": 1032, "ResultDesc": "Request cancelled by user"}}})
    cancelled.refresh_from_db()
    assert cancelled.status == "failed" and cancelled.failure_reason == "The customer cancelled the prompt."

    lost = MpesaTransaction.objects.create(config=cfg, isp=isp, purpose="test", phone="254712345678",
                                           amount=1, status="prompted", checkout_request_id="ws_B")
    MpesaTransaction.objects.filter(pk=lost.pk).update(created_at=lost.created_at - tasks.QUERY_AFTER * 2)
    mock_safaricom(monkeypatch, lambda req: httpx.Response(200, json={"access_token": "t", "expires_in": "3599"})
                   if "oauth" in req.url.path else httpx.Response(200, json={
                       "ResultCode": "1037", "ResultDesc": "DS timeout user cannot be reached"}))
    assert tasks.reconcile_prompts.run() == 1
    lost.refresh_from_db()
    assert lost.status == "failed" and "couldn't be reached" in lost.failure_reason


@pytest.mark.django_db
def test_duplicate_receipt_counts_once(owner):
    _, isp = owner
    cfg = services.save_config(isp=isp, data={"environment": "sandbox", "kind": "paybill", "shortcode": "174379"},
                               secrets={"consumer_key": KEY, "consumer_secret": SECRET, "passkey": PASSKEY})
    a = MpesaTransaction.objects.create(config=cfg, isp=isp, purpose="test", phone="254712345678", amount=5,
                                        status="prompted", checkout_request_id="ws_1")
    b = MpesaTransaction.objects.create(config=cfg, isp=isp, purpose="test", phone="254712345678", amount=5,
                                        status="prompted", checkout_request_id="ws_2")
    meta = {"MpesaReceiptNumber": "TKSAME", "Amount": 3}
    assert services.apply_result(a.pk, code="0", desc="", meta=meta).status == "paid"
    a.refresh_from_db()
    assert a.amount == Decimal("3") and "expected KES 5" in a.failure_reason  # partial payment recorded
    assert services.apply_result(b.pk, code="0", desc="", meta=meta).status == "failed"


# ---- gateways: choice, Kopo Kopo, dev mode ------------------------------------------------------

K2 = {"environment": "sandbox", "till_number": "k123456", "client_id": "k2-client-id-001",
      "client_secret": "k2-client-secret-002", "api_key": "k2-api-key-0003"}


def k2_handler(seen, location="https://sandbox.kopokopo.com/api/v2/incoming_payments/abc-123"):
    def handler(req: httpx.Request):
        if req.url.path == "/oauth/token":
            assert b"client_id=k2-client-id-001" in req.content
            return httpx.Response(200, json={"access_token": "k2tok", "expires_in": 3600})
        if req.url.path == "/api/v2/incoming_payments":
            seen.append(json.loads(req.content))
            assert req.headers["authorization"] == "Bearer k2tok"
            return httpx.Response(201, headers={"Location": location})
        return httpx.Response(200, json={"data": {"attributes": {"status": "Success", "event": {"resource": {
            "reference": "K2RCPT1", "amount": "1.0"}}}}})
    return handler


def signed(body: dict, key: str) -> tuple[bytes, str]:
    import hashlib
    import hmac

    raw = json.dumps(body).encode()
    return raw, hmac.new(key.encode(), raw, hashlib.sha256).hexdigest()


@pytest.mark.django_db
def test_gateway_choice_and_overview(client, owner):
    user, isp = owner
    body = call(client, "get", "/isp/payments", user).json()
    assert body["gateway"] == "mpesa" and body["kopokopo"]["configured"] is False
    # can't pick a gateway that isn't set up
    assert call(client, "put", "/isp/payments/gateway", user, {"gateway": "kopokopo"}).status_code == 400
    res = call(client, "put", "/isp/payments/kopokopo", user, K2)
    assert res.status_code == 200 and res.json()["fields"] == {"till_number": "K123456"} and not leaks(res.json())
    assert "k2-client-secret" not in res.content.decode()
    # first gateway set up becomes the one used
    assert call(client, "get", "/isp/payments", user).json()["gateway"] == "kopokopo"
    call(client, "put", "/isp/payments/mpesa", user, FULL)
    assert call(client, "put", "/isp/payments/gateway", user, {"gateway": "mpesa"}).json()["gateway"] == "mpesa"


@pytest.mark.django_db
def test_kopokopo_prompt_signed_callback_and_reconcile(monkeypatch, client, owner):
    from apps.payments import kopokopo

    user, isp = owner
    call(client, "put", "/isp/payments/kopokopo", user, K2)
    seen = []
    monkeypatch.setattr(kopokopo, "_client", httpx.Client(transport=httpx.MockTransport(k2_handler(seen))))
    res = call(client, "post", "/isp/payments/kopokopo/test-payment", user, {"phone": "0712345678"})
    assert res.status_code == 202
    tx = MpesaTransaction.objects.get(pk=res.json()["id"])
    assert tasks.send_prompt.run(str(tx.pk)) == "prompted"
    tx.refresh_from_db()
    assert tx.gateway == "kopokopo" and tx.checkout_request_id.endswith("/abc-123")
    sent = seen[0]
    assert sent["till_number"] == "K123456" and sent["subscriber"]["phone_number"] == "+254712345678"
    assert sent["amount"] == {"currency": "KES", "value": "1"} and sent["_links"]["callback_url"].startswith(
        "https://staging.syltech.test/api/v1/payments/kopokopo/callback/")

    body = {"data": {"type": "incoming_payment", "attributes": {
        "status": "Success", "_links": {"self": tx.checkout_request_id},
        "event": {"type": "Incoming Payment Request", "resource": {"reference": "K2RCPT9", "amount": "1.0"},
                  "errors": None}}}}
    url = f"/api/v1/payments/kopokopo/callback/{tx.callback_token}"
    raw, _ = signed(body, "wrong-key")
    bad = client.post(url, data=raw, content_type="application/json", HTTP_X_KOPOKOPO_SIGNATURE="00ff")
    assert bad.status_code == 401
    tx.refresh_from_db()
    assert tx.status == "prompted"  # unsigned/forged callbacks change nothing
    raw, sig = signed(body, K2["client_secret"])
    ok = client.post(url, data=raw, content_type="application/json", HTTP_X_KOPOKOPO_SIGNATURE=sig)
    assert ok.status_code == 200
    tx.refresh_from_db()
    assert tx.status == "paid" and tx.receipt == "K2RCPT9"

    # a lost callback is recovered by asking Kopo Kopo
    lost = MpesaTransaction.objects.create(gateway="kopokopo", k2_config=tx.k2_config, isp=isp, purpose="test",
                                           phone="254712345678", amount=1, status="prompted",
                                           checkout_request_id="https://sandbox.kopokopo.com/api/v2/incoming_payments/zz")
    MpesaTransaction.objects.filter(pk=lost.pk).update(created_at=lost.created_at - tasks.QUERY_AFTER * 2)
    assert tasks.reconcile_prompts.run() == 1
    lost.refresh_from_db()
    assert lost.status == "paid" and lost.receipt == "K2RCPT1"


@pytest.mark.django_db
def test_dev_mode_charges_a_token_amount_but_keeps_the_real_one(client, owner, platform_admin):
    from apps.security import mode

    user, isp = owner
    call(client, "put", "/isp/payments/mpesa", user, FULL)
    # switching needs the exact word
    res = call(client, "put", "/platform/security/payment-mode", platform_admin,
               {"gateway": "mpesa", "mode": "dev", "confirm": "yes"})
    assert res.status_code == 400 and res.json()["error"]["details"]["field"] == "confirm"
    res = call(client, "put", "/platform/security/payment-mode", platform_admin,
               {"gateway": "mpesa", "mode": "dev", "confirm": "dev", "test_charge": 1})
    body = res.json()
    assert res.status_code == 200 and body["mpesa"]["mode"] == "dev" and body["mpesa"]["changed_by"]
    assert body["kopokopo"]["mode"] == "prod"  # each gateway has its own mode
    assert call(client, "put", "/platform/security/payment-mode", user,
                {"gateway": "mpesa", "mode": "prod"}).status_code == 401

    cfg = MpesaConfig.objects.get(isp=isp)
    tx = services.request_payment(isp=isp, purpose="isp_invoice", phone="254712345678", amount=Decimal("600"),
                                  cfg=cfg)
    assert tx.amount == Decimal("600") and tx.charged_amount == Decimal("1") and tx.test_mode
    MpesaTransaction.objects.filter(pk=tx.pk).update(status="prompted", checkout_request_id="ws_T")
    done = services.apply_result(tx.pk, code="0", desc="", meta={"MpesaReceiptNumber": "TTEST1", "Amount": 1})
    assert done.status == "paid" and done.amount == Decimal("600")  # the bill shows the real amount
    assert "Test mode: KES 1 charged for KES 600" in done.failure_reason

    call(client, "put", "/platform/security/payment-mode", platform_admin,
         {"gateway": "mpesa", "mode": "prod", "confirm": "prod"})
    mode.forget()
    tx2 = services.request_payment(isp=isp, purpose="isp_invoice", phone="254712345678", amount=Decimal("600"),
                                   cfg=cfg)
    assert tx2.charged_amount == Decimal("600") and not tx2.test_mode


@pytest.mark.django_db
def test_isp_gets_its_own_stable_safaricom_addresses(client, free_tier):
    from apps.payments import services as pay
    from apps.routers.tests import call, make_isp

    owner, isp = make_isp(free_tier)
    assert call(client, "get", "/isp/payments/safaricom-urls", owner).status_code == 404  # nothing saved yet
    pay.save_config(isp=isp, data={"environment": "sandbox", "kind": "paybill", "shortcode": "174379"},
                    secrets={"consumer_key": "a", "consumer_secret": "b", "passkey": "c"})
    first = call(client, "get", "/isp/payments/safaricom-urls", owner).json()
    assert first["confirmation_url"].endswith("/confirm") and "/api/v1/pay/c2b/" in first["confirmation_url"]
    assert "mpesa" not in first["confirmation_url"].lower()  # Safaricom rejects callback URLs containing it
    assert first == call(client, "get", "/isp/payments/safaricom-urls", owner).json()  # stable
    assert first["shortcode"] == "174379"


def test_prompt_reference_and_description_are_plain_letters_and_digits():
    from apps.payments.daraja import _plain

    assert _plain("1 minute Test", 12, "Syltech") == "1minuteTest"
    assert _plain("Customer pays ISP", 13, "Payment") == "CustomerpaysI"
    assert _plain("  &%$ ", 12, "Syltech") == "Syltech"
    assert _plain("Wi-Fi ñ 1hr", 12, "x") == "WiFi1hr"


@pytest.mark.django_db
def test_with_syld_payments_are_only_recorded(owner, settings, monkeypatch, django_capture_on_commit_callbacks):
    """syld sends every queued prompt and delivers every paid payment itself: Django must not do either as well
    (a prompt sent twice rings the phone twice; a payment delivered twice gives two packages)."""
    _, isp = owner
    cfg = services.save_config(isp=isp, data={"environment": "sandbox", "kind": "paybill", "shortcode": "174379"},
                               secrets={"consumer_key": KEY, "consumer_secret": SECRET, "passkey": PASSKEY})
    settings.GO_GATEWAY = True
    monkeypatch.setattr(tasks.send_prompt, "delay", mock.Mock(side_effect=AssertionError("sent by Celery")))
    monkeypatch.setitem(services.FULFILMENT, "test", mock.Mock(side_effect=AssertionError("delivered by Django")))
    with django_capture_on_commit_callbacks(execute=True):
        tx = services.request_payment(isp=isp, purpose="test", phone="254712345678", amount=Decimal("10"), cfg=cfg)
    assert tx.status == "queued"
    MpesaTransaction.objects.filter(pk=tx.pk).update(status="prompted", checkout_request_id="ws_SYLD")
    with django_capture_on_commit_callbacks(execute=True):
        done = services.apply_result(tx.pk, code="0", desc="", meta={"MpesaReceiptNumber": "TSYLD1", "Amount": 10})
    done.refresh_from_db()
    assert done.status == "paid" and done.fulfilled_at is None  # left for syld

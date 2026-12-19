"""SMS: template safety, sending, provider verification, ISP settings, broadcasts and billing."""

import json
from datetime import timedelta
from decimal import Decimal
from unittest import mock

import httpx
import pytest
from django.utils import timezone

from apps.packages.models import Bandwidth, Package
from apps.routers.tests import call, make_isp
from apps.sms import engine, services, tasks
from apps.sms.models import Broadcast, IspSms, Message, Pricing, Provider
from apps.subscribers.models import Subscriber

REAL_CLIENT = httpx.Client
CELCOM_OK = {"responses": [{"respose-code": 200, "response-description": "Success", "messageid": 8290842}]}


def celcom(**kw) -> Provider:
    base = dict(name="Celcom test", method="POST", url="https://isms.celcomafrica.com/api/services/sendsms/",
                body_format="json", headers={},
                params={"apikey": "{{secret.api_key}}", "partnerID": "{{secret.partner_id}}", "message": "{{message}}",
                        "shortcode": "{{sender}}", "mobile": "{{to}}"},
                secret_fields=[{"key": "api_key", "label": "API key"}, {"key": "partner_id", "label": "Partner ID"}],
                phone_format="254", success_path="responses.0.respose-code", success_values=["200"],
                message_id_path="responses.0.messageid", error_path="responses.0.response-description")
    base.update(kw)
    return Provider.objects.create(**base)


def client_answering(payload, status=200, seen=None):
    def handler(request):
        if seen is not None:
            seen.append(request)
        return httpx.Response(status, json=payload)
    return REAL_CLIENT(transport=httpx.MockTransport(handler))


@pytest.fixture(autouse=True)
def _public_dns(monkeypatch):
    monkeypatch.setattr(engine.socket, "getaddrinfo", lambda *a, **k: [(None, None, None, None, ("196.201.214.10", 443))])


# --- engine ----------------------------------------------------------------------------------------------


def test_units():
    assert engine.units("a" * 160) == 1 and engine.units("a" * 161) == 2 and engine.units("€" * 80) == 1 and engine.units("€" * 81) == 2
    assert engine.units("Habari 😀") == 1 and engine.units("😀" * 40) == 2


@pytest.mark.parametrize("fmt,out", [("254", "254712345678"), ("+254", "+254712345678"), ("0", "0712345678")])
def test_phone_formats(fmt, out):
    assert engine.phone_for(fmt, "254712345678") == out


@pytest.mark.parametrize("change,msg", [
    ({"url": "http://x.example.com/send"}, "https"),
    ({"url": "https://127.0.0.1/send"}, "public"),
    ({"url": "https://169.254.169.254/latest"}, "public"),
    ({"url": "https://api.example.com/{{to}}"}, "address"),
    ({"params": {"to": "{{to}}", "message": "{{message}}", "x": "{{secret.nope}}"}}, "Unknown"),
    ({"params": {"message": "{{message}}"}}, "{{to}}"),
    ({"method": "GET"}, "GET"),
])
def test_validation_rejects_unsafe_templates(db, change, msg):
    p = Provider(**{**dict(name="x", method="POST", url="https://api.example.com/send", body_format="json",
                           params={"to": "{{to}}", "message": "{{message}}"}, secret_fields=[]), **change})
    with pytest.raises(engine.TemplateError, match=msg):
        engine.validate(p)


def test_values_cannot_break_out_of_their_field(db):
    p = celcom()
    nasty = 'hi", "apikey": "stolen'
    req = engine.build(p, secrets={"api_key": "K", "partner_id": "P"}, sender="SYL", to="0712345678", message=nasty)
    body = json.loads(req.body)
    assert body["message"] == nasty and body["apikey"] == "K" and body["mobile"] == "254712345678"
    form = engine.build(celcom(name="Form", body_format="form"),
                        secrets={"api_key": "K", "partner_id": "P"}, sender="SYL", to="0712345678",
                        message="a&apikey=x")
    assert b"apikey=K" in form.body and b"a%26apikey%3Dx" in form.body
    with pytest.raises(engine.SendError):
        engine.build(Provider(name="h", url="https://a.example.com", headers={"X-Key": "{{secret.k}}"},
                              params={"to": "{{to}}", "message": "{{message}}"}),
                     secrets={"k": "a\r\nInjected: 1"}, sender="", to="0712345678", message="x")


def test_private_hosts_blocked_at_send_time(db, monkeypatch):
    monkeypatch.setattr(engine.socket, "getaddrinfo", lambda *a, **k: [(None, None, None, None, ("10.0.0.5", 443))])
    p = celcom()
    req = engine.build(p, secrets={"api_key": "K", "partner_id": "P"}, sender="S", to="0712345678", message="x")
    with pytest.raises(engine.TemplateError):
        engine.send(req, p, client=client_answering(CELCOM_OK))


def test_parse_curl():
    cmd = """curl -X POST https://api.africastalking.com/version1/messaging \\
      -H 'Accept: application/json' -H 'apiKey: MYKEY' \\
      -d 'username=sandbox&to=%2B254711XXXYYY&message=Hello&from=AFRICASTKNG'"""
    out = engine.parse_curl(cmd)
    assert out["method"] == "POST" and out["body_format"] == "form" and out["headers"] == {"apiKey": "MYKEY"}
    assert out["params"]["username"] == "sandbox" and out["params"]["to"] == "+254711XXXYYY"
    j = engine.parse_curl("""curl https://x.example.com/send -H 'Content-Type: application/json' -d '{"mobile":"1"}'""")
    assert j["body_format"] == "json" and j["params"] == {"mobile": "1"}


def test_send_reads_success_and_message_id(db):
    p = celcom()
    req = engine.build(p, secrets={"api_key": "K", "partner_id": "P"}, sender="S", to="0712345678", message="x")
    ok = engine.send(req, p, client=client_answering(CELCOM_OK))
    assert ok.ok and ok.message_id == "8290842"
    bad = engine.send(req, p, client=client_answering({"responses": [{"respose-code": 1006,
                                                                      "response-description": "Invalid credentials"}]}))
    assert not bad.ok and bad.error == "Invalid credentials"


# --- platform: providers ---------------------------------------------------------------------------------


@pytest.fixture
def admin(platform_admin):
    return platform_admin


def test_provider_needs_a_passing_test_of_this_version_to_be_verified(client, admin, monkeypatch):
    from conftest import bearer

    h = {"HTTP_AUTHORIZATION": bearer(admin)["Authorization"]}
    p = celcom()
    url = f"/api/v1/platform/sms/providers/{p.pk}"
    r = client.post(url + "/status", data={"status": "verified"}, content_type="application/json", **h)
    assert r.status_code == 400, r.content
    monkeypatch.setattr(engine.httpx, "Client", lambda **k: client_answering(CELCOM_OK))
    r = client.post(url + "/test", data={"secrets": {"api_key": "SECRETKEY123", "partner_id": "P"}, "sender": "S",
                                         "to": "0712345678"}, content_type="application/json", **h)
    assert r.status_code == 200 and r.json()["ok"], r.content
    assert "SECRETKEY123" not in json.dumps(r.json())  # credentials blanked in the preview
    assert client.post(url + "/status", data={"status": "verified"}, content_type="application/json",
                       **h).json()["status"] == "verified"
    body = {**{k: getattr(p, k) for k in ("name", "method", "url", "body_format", "headers", "params", "secret_fields",
                                          "phone_format", "success_path", "success_values", "message_id_path",
                                          "error_path")}, "url": "https://isms.celcomafrica.com/api/v2/sendsms/"}
    edited = client.put(url, data=body, content_type="application/json", **h).json()
    assert edited["status"] == "draft" and edited["version"] == 2  # changed: must be tested again


# --- ISP: settings, sending ------------------------------------------------------------------------------


@pytest.fixture
def isp_ready(free_tier):
    user, isp = make_isp(free_tier)
    isp.addons = {"sms": True, "vouchers": True, "reports": False}
    isp.save()
    p = celcom(status="verified")
    services.save_config(isp, provider=p, secrets={"api_key": "SECRETKEY123", "partner_id": "P"}, sender_id="KAHAWA",
                         enabled=True, system_alerts=True, alert_phone="")
    return user, isp, p


def test_isp_config_never_returns_secrets(client, isp_ready):
    user, isp, p = isp_ready
    out = call(client, "get", "/isp/sms/config", user).json()
    assert out["ready"] and out["secrets_set"] == ["api_key", "partner_id"] and "SECRETKEY123" not in json.dumps(out)
    assert "SECRETKEY123" not in json.dumps(IspSms.objects.get(isp=isp).secrets)  # stored encrypted
    draft = celcom(name="Draft one")
    r = call(client, "put", "/isp/sms/config", user, {"provider_id": str(draft.pk), "sender_id": "X"})
    assert r.status_code == 400  # only verified providers


def test_deliver_and_dedupe(isp_ready):
    _, isp, _ = isp_ready
    m = services.queue(isp.pk, to="254712345678", body="Hello", purpose="action", dedupe="pay:1", send=False)
    assert services.queue(isp.pk, to="254712345678", body="Hello", purpose="action", dedupe="pay:1", send=False) is None
    seen = []
    assert services.deliver(m.pk, client=client_answering(CELCOM_OK, seen=seen)) == "sent"
    m.refresh_from_db()
    assert m.status == "sent" and m.provider_message_id == "8290842"
    assert json.loads(seen[0].content)["apikey"] == "SECRETKEY123"


def _customers(isp, n=3):
    bw = Bandwidth.objects.create(isp=isp, name="5", download_kbps=5000, upload_kbps=2000)
    on = Package.objects.create(isp=isp, kind="hotspot", name="Day", bandwidth=bw, price=50, validity_value=1,
                                validity_unit="days")
    off = Package.objects.create(isp=isp, kind="hotspot", name="VIP", bandwidth=bw, price=500, validity_value=1,
                                 validity_unit="days", allow_broadcasts=False)
    later = timezone.now() + timedelta(days=1)
    for i in range(n):
        Subscriber.objects.create(isp=isp, kind="hotspot", mac_address=f"02:00:00:00:01:{i:02X}",
                                  phone=f"25471200000{i}", package=on, expires_at=later)
    Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="02:00:00:00:02:01", phone="254712999999",
                              package=off, expires_at=later)
    Subscriber.objects.create(isp=isp, kind="hotspot", mac_address="02:00:00:00:02:02", package=on, expires_at=later)


def test_broadcast_runs_in_background_and_reports(client, isp_ready, monkeypatch, django_capture_on_commit_callbacks):
    user, isp, _ = isp_ready
    _customers(isp)
    monkeypatch.setattr(tasks.run_broadcast, "delay", mock.Mock())
    pre = call(client, "post", "/isp/sms/broadcasts/preview", user, {"audience": {}, "body": "Hi {{name}}"}).json()
    assert pre["recipients"] == 3  # no phone and broadcasts-off package left out
    r = call(client, "post", "/isp/sms/broadcasts", user, {"audience": {}, "body": "Hi {{name}}, offer!"})
    assert r.status_code == 201, r.content
    monkeypatch.setattr(tasks.httpx, "Client", lambda **k: client_answering(CELCOM_OK))
    monkeypatch.setattr(tasks.services, "alert_isp", mock.Mock())
    tasks.run_broadcast(r.json()["id"])
    b = Broadcast.objects.get()
    assert (b.status, b.sent, b.failed) == ("done", 3, 0)
    from apps.notifications.models import Notification

    assert Notification.objects.filter(isp=isp, kind="broadcast_done").exists()


def test_sms_fee_is_on_the_invoice(isp_ready):
    _, isp, _ = isp_ready
    Pricing.objects.update_or_create(pk=1, defaults={"fee_per_unit": Decimal("0.30")})
    now = timezone.now()
    Message.objects.create(isp=isp, to="1", body="x", units=2, purpose="broadcast", status="sent", sent_at=now)
    Message.objects.create(isp=isp, to="1", body="x", units=1, purpose="action", status="sent", sent_at=now)
    Message.objects.create(isp=isp, to="1", body="x", units=5, purpose="system", status="sent", sent_at=now)  # free
    Message.objects.create(isp=isp, to="1", body="x", units=5, purpose="broadcast", status="failed")  # not sent
    from apps.billing.services import current_invoice

    inv = current_invoice(isp)
    assert inv.sms_units == 3 and inv.sms_fee == Decimal("0.90") and inv.amount >= Decimal("0.90")


def test_payment_receipt_sms(isp_ready, django_capture_on_commit_callbacks):
    _, isp, _ = isp_ready
    _customers(isp, n=1)
    sub = Subscriber.objects.filter(isp=isp, phone="254712000000").select_related("isp", "package").get()
    m = services.send_action(sub, "payment_received", dedupe="pay:x", amount="50", receipt="QKX1")
    assert m and "KES 50" in m.body and "QKX1" in m.body and isp.name in m.body


def test_parse_curl_endpoint(client, admin):
    from conftest import bearer

    r = client.post("/api/v1/platform/sms/parse-curl", data={"command": "curl https://a.example.com/s -d 'to=1&msg=x'"},
                    content_type="application/json", HTTP_AUTHORIZATION=bearer(admin)["Authorization"])
    assert r.status_code == 200 and r.json()["params"] == {"to": "1", "msg": "x"}, r.content


def test_with_syld_messages_and_broadcasts_are_only_recorded(client, isp_ready, settings, monkeypatch,
                                                             django_capture_on_commit_callbacks):
    """syld sends every queued row itself; Django must not hand it to Celery as well (it would go twice)."""
    from apps.mail import services as mail
    from apps.mail import tasks as mail_tasks

    user, isp, _ = isp_ready
    _customers(isp)
    settings.GO_GATEWAY = True
    for task in (tasks.deliver, tasks.run_broadcast, mail_tasks.deliver):
        monkeypatch.setattr(task, "delay", mock.Mock(side_effect=AssertionError("sent by Celery")))
    with django_capture_on_commit_callbacks(execute=True):
        m = services.queue(isp.pk, to="254712345678", body="Hello", purpose="action", dedupe="pay:9")
        e = mail.send(to="jane@example.com", subject="Hi", title="Hi", lines=["x"], kind="t", isp_id=isp.pk)
        r = call(client, "post", "/isp/sms/broadcasts", user, {"audience": {}, "body": "Hi {{name}}"})
    assert r.status_code == 201 and m.status == "queued" and e.status == "queued"
    assert Broadcast.objects.get().status == "queued"

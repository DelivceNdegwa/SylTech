from datetime import timedelta
from decimal import Decimal

from django.conf import settings
from django.db import transaction
from django.utils import timezone

from apps.audit import services as audit
from apps.security import mode

from . import daraja, kopokopo, vault
from .models import Gateway, KopoKopoConfig, MpesaConfig, MpesaTransaction, PaymentProfile, new_callback_token

MODELS = {Gateway.MPESA: MpesaConfig, Gateway.KOPOKOPO: KopoKopoConfig}
CLIENTS = {Gateway.MPESA: daraja, Gateway.KOPOKOPO: kopokopo}


def _owner(qs, isp):
    return qs.filter(isp=isp) if isp else qs.filter(isp__isnull=True)


def get_config(isp=None, gateway: str = Gateway.MPESA):
    return _owner(MODELS[gateway].objects.all(), isp).first()


def profile(isp=None) -> PaymentProfile:
    p = _owner(PaymentProfile.objects.all(), isp).first()
    return p or PaymentProfile.objects.create(isp=isp)


def set_gateway(isp, gateway: str, request=None) -> PaymentProfile:
    p = profile(isp)
    p.gateway = gateway
    p.save(update_fields=["gateway", "updated_at"])
    audit.record("payments.gateway_selected", request=request, isp=isp, target=p, payload={"gateway": gateway})
    return p


def active_config(isp=None):
    """The ready config of the owner's chosen gateway, or None."""
    cfg = get_config(isp, profile(isp).gateway)
    return cfg if cfg is not None and cfg.ready else None


def _forget_public(isp=None) -> None:
    """Payments decide whether an ISP appears in the public search and whether its hotspot page takes M-Pesa:
    drop those cached answers."""
    from apps.subscribers.portal_api import forget, forget_near

    forget_near()
    if isp is not None:
        forget(isp.slug)


def save_config(*, isp, data: dict, secrets: dict, request=None, gateway: str = Gateway.MPESA):
    """Create or update a gateway's settings. `secrets` holds only the secrets being set or replaced;
    the others keep their stored (encrypted) value. Secret values are never logged or audited."""
    model = MODELS[gateway]
    with transaction.atomic():
        cfg = _owner(model.objects.select_for_update(), isp).first()
        creating = cfg is None
        cfg = cfg or model(isp=isp)
        env_changed = not creating and data.get("environment", cfg.environment) != cfg.environment
        menu_before = None if creating or gateway != Gateway.MPESA else cfg.menu_number
        for k, v in data.items():
            setattr(cfg, k, v)
        if gateway == Gateway.MPESA and cfg.kind == MpesaConfig.Kind.PAYBILL:
            cfg.till_number = ""
        if menu_before is not None and (cfg.menu_number != menu_before or env_changed):
            # Safaricom knows the old number (or the other environment): register the new one again.
            cfg.c2b_registered_at, cfg.c2b_error = None, ""
        if env_changed and not secrets:
            # Sandbox keys don't work live (and vice versa): never keep them across a switch.
            for name in model.SECRETS:
                setattr(cfg, f"{name}_enc", "")
        if secrets or env_changed:
            for name, value in secrets.items():
                cfg.set_secret(name, value)
            cfg.secrets_version += 1
            cfg.secrets_set_at = timezone.now()
            cfg.secrets_set_by = getattr(request, "user", None) if request else None
            cfg.last_test_at, cfg.last_test_ok, cfg.last_test_message = None, None, ""
        cfg.save()
        safe = {k: v for k, v in data.items()}
        _forget_public(isp)
        audit.record(f"{gateway}.settings_saved", request=request, isp=isp, target=cfg,
                     payload={**safe, "secrets_changed": sorted(secrets)})
    vault.forget(cfg)
    if creating and not _owner(MpesaConfig.objects.all(), isp).exclude(pk=cfg.pk).exists() and \
            not _owner(KopoKopoConfig.objects.all(), isp).exclude(pk=cfg.pk).exists():
        set_gateway(isp, gateway, request=request)  # first gateway set up becomes the default
    return cfg


def test_connection(cfg, request=None):
    gateway = Gateway.KOPOKOPO if isinstance(cfg, KopoKopoConfig) else Gateway.MPESA
    try:
        CLIENTS[gateway].check_credentials(cfg)
        ok, msg = True, f"{'Kopo Kopo' if gateway == Gateway.KOPOKOPO else 'Safaricom'} accepted the keys."
    except daraja.DarajaError as exc:
        ok, msg = False, exc.message
    type(cfg).objects.filter(pk=cfg.pk).update(last_test_at=timezone.now(), last_test_ok=ok,
                                               last_test_message=msg[:255])
    cfg.refresh_from_db()
    audit.record(f"{gateway}.connection_tested", request=request, isp=cfg.isp, target=cfg, payload={"ok": ok})
    return cfg


def callback_url(tx: MpesaTransaction) -> str:
    base = settings.PUBLIC_BASE_URL.rstrip("/")
    return f"{base}/api/v1/payments/{tx.gateway}/callback/{tx.callback_token}"


def request_payment(*, isp, purpose: str, phone: str, amount: Decimal, reference: str = "", user=None,
                    cfg=None, meta: dict | None = None) -> MpesaTransaction:
    """Record the payment and queue the prompt (returns at once; the phone rings a moment later).

    Uses `cfg` if given (e.g. a test of one gateway), else the owner's chosen, ready gateway. In the
    platform's dev mode the prompt asks for a token amount; `amount` stays the real one.
    """
    from . import tasks

    cfg = cfg or active_config(isp)
    if cfg is None or not cfg.ready:
        from apps.core.errors import ApiError

        raise ApiError("Payments aren't set up yet.", code="payments_not_configured")
    gateway = Gateway.KOPOKOPO if isinstance(cfg, KopoKopoConfig) else Gateway.MPESA
    charge, test_mode = mode.charge_for(gateway, Decimal(amount))
    tx = MpesaTransaction.objects.create(
        gateway=gateway, config=cfg if gateway == Gateway.MPESA else None,
        k2_config=cfg if gateway == Gateway.KOPOKOPO else None, isp=isp, purpose=purpose,
        reference=reference, phone=phone, amount=amount, charged_amount=charge, test_mode=test_mode,
        initiated_by=user, meta=meta or {})
    if not settings.GO_GATEWAY:  # syld sends every queued prompt within a second
        transaction.on_commit(lambda: tasks.send_prompt.delay(str(tx.pk)))
    return tx


# ---- customers paying the till / paybill themselves (no prompt) --------------------------------------------
DIRECT_WINDOW = timedelta(minutes=30)  # how long a hotspot customer has to pay before we stop waiting


def payment_ways(isp) -> dict:
    """How a hotspot customer can pay this ISP: {"prompt": bool, "direct": {kind, number, account?} | None}."""
    prompt = active_config(isp) is not None
    cfg = MpesaConfig.objects.filter(isp=isp).first()
    direct = None
    if cfg is not None and cfg.direct_ready:
        direct = {"kind": cfg.kind, "number": cfg.menu_number}
    return {"prompt": prompt, "direct": direct}


def plain_account(v) -> str:
    """What someone typed as the account, compared loosely: "syl-2026-11 0042" == "SYL2026110042"."""
    return "".join(ch for ch in str(v or "").upper() if ch.isalnum())


def _account_code() -> str:
    """Short and easy to type on a phone: 6 characters, no 0/O or 1/I to confuse."""
    import secrets as _s

    alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
    return "".join(_s.choice(alphabet) for _ in range(6))


def start_direct(*, isp, purpose: str, phone: str, amount: Decimal, reference: str = "", meta: dict | None = None,
                 account_code: str | None = None):
    """A customer will pay the till/paybill themselves. Record what we expect (amount, the phone they said they'll
    pay from, and for a paybill a short account code to type); the C2B confirmation completes it (match_direct)."""
    from apps.core.errors import ApiError

    cfg = MpesaConfig.objects.filter(isp=isp).first()
    if cfg is None or not cfg.direct_ready:
        raise ApiError("Till or paybill payments aren't switched on here yet.", code="direct_off")
    charge, test_mode = mode.charge_for(Gateway.MPESA, Decimal(amount))
    code = (account_code or _account_code()) if cfg.kind == MpesaConfig.Kind.PAYBILL else ""
    return MpesaTransaction.objects.create(
        gateway=Gateway.MPESA, config=cfg, isp=isp, purpose=purpose, reference=reference or code, phone=phone,
        amount=amount, charged_amount=charge, test_mode=test_mode, status=MpesaTransaction.Status.AWAITING,
        meta={**(meta or {}), "direct": True, "account_code": code, "kind": cfg.kind, "number": cfg.menu_number})


def match_direct(c2b_tx) -> MpesaTransaction | None:
    """A till/paybill payment arrived: is a hotspot customer waiting for it? Matched by, in order: the account
    code they were given (paybill), the phone they said they'd pay from, or (when Safaricom hides the number)
    the only waiting payment of that amount. Enough money is required; the rest of the flow is unchanged."""
    since = timezone.now() - DIRECT_WINDOW
    waiting = MpesaTransaction.objects.select_for_update().filter(
        isp_id=c2b_tx.isp_id, status=MpesaTransaction.Status.AWAITING, created_at__gte=since,
        charged_amount__lte=c2b_tx.amount).order_by("created_at")
    account = plain_account((c2b_tx.meta or {}).get("account", ""))
    tx = None
    if account:
        tx = next((t for t in waiting if (t.meta or {}).get("account_code") == account), None)
    if tx is None and c2b_tx.phone:
        tx = waiting.filter(phone=c2b_tx.phone).first()
    if tx is None and not c2b_tx.phone:
        same = list(waiting.filter(charged_amount=c2b_tx.amount)[:2])
        tx = same[0] if len(same) == 1 else None
    if tx is None:
        return None
    # One payment, one row that counts: the customer's payment takes the receipt (it's unique, so a Safaricom
    # retry is still recognised) and the incoming record steps aside as "merged" (out of lists and totals).
    MpesaTransaction.objects.filter(pk=c2b_tx.pk).update(receipt=None, status=MpesaTransaction.Status.MERGED)
    tx.status, tx.result_code = MpesaTransaction.Status.PAID, "0"
    tx.receipt, tx.paid_at = c2b_tx.receipt, timezone.now()
    tx.meta = {**(tx.meta or {}), "paid_by": str(c2b_tx.pk), "payer": (c2b_tx.meta or {}).get("payer", ""),
               "paid_amount": str(c2b_tx.amount)}
    tx.save(update_fields=["status", "result_code", "receipt", "paid_at", "meta"])
    transaction.on_commit(lambda: fulfil(tx.pk))
    return tx


def kes(v) -> str:
    """1 -> "1", 600.00 -> "600", 99.50 -> "99.50" (with thousands separators)."""
    d = Decimal(str(v))
    return f"{d:,.0f}" if d == d.to_integral_value() else f"{d:,.2f}"


# purpose -> handler(tx). Apps register what a paid transaction should do (subscribers: activate the
# package; billing: settle the invoice). Runs once per payment, after the "paid" status is committed.
FULFILMENT: dict[str, object] = {}


def register_fulfilment(purpose: str, handler) -> None:
    FULFILMENT[purpose] = handler


# purpose -> handler(tx) for failed payments (e.g. billing marks the invoice "payment failed" with the reason)
FAILURE: dict[str, object] = {}


def register_failure(purpose: str, handler) -> None:
    FAILURE[purpose] = handler


def fulfil(tx_id) -> None:
    import logging

    if settings.GO_GATEWAY:  # syld delivers every paid payment within seconds (and retries failed deliveries)
        return

    with transaction.atomic():
        tx = MpesaTransaction.objects.select_for_update().get(pk=tx_id)
        if tx.status != MpesaTransaction.Status.PAID or tx.fulfilled_at is not None:
            return  # not paid, or already done: exactly once
        key = tx.purpose
        if tx.purpose == MpesaTransaction.Purpose.PAYBILL and tx.isp_id is None:
            key = "platform_c2b"  # paid to Syltech's own till/paybill: an ISP paying its invoice (apps.billing)
        handler = FULFILMENT.get(key)
        if handler is None:
            tx.fulfilled_at = timezone.now()
            tx.save(update_fields=["fulfilled_at"])
            return
        try:
            with transaction.atomic():
                handler(tx)
            tx.fulfilled_at, tx.fulfil_error = timezone.now(), ""
        except Exception as exc:  # money arrived but delivery failed: keep it visible, never lose it
            logging.getLogger(__name__).exception("fulfilment failed for %s", tx.pk)
            tx.fulfil_error = str(exc)[:255]
        tx.save(update_fields=["fulfilled_at", "fulfil_error"])


def _final(tx) -> bool:
    return tx.status in (MpesaTransaction.Status.PAID, MpesaTransaction.Status.FAILED)


def apply_result(tx_id, *, code: str, desc: str, meta: dict | None = None, raw=None) -> MpesaTransaction:
    """Record the outcome exactly once, whether it arrives by callback, by status query, or twice."""
    with transaction.atomic():
        tx = MpesaTransaction.objects.select_for_update().get(pk=tx_id)
        if _final(tx):
            return tx
        tx.result_code = str(code)[:10]
        if raw is not None:
            tx.raw_callback = raw
        if str(code) == "0":
            meta = meta or {}
            receipt = str(meta.get("MpesaReceiptNumber") or "")[:20] or None
            if receipt and MpesaTransaction.objects.filter(receipt=receipt).exclude(pk=tx.pk).exists():
                tx.status, tx.failure_reason = MpesaTransaction.Status.FAILED, f"Duplicate receipt {receipt}."
            else:
                tx.status, tx.receipt, tx.paid_at = MpesaTransaction.Status.PAID, receipt, timezone.now()
                paid = meta.get("Amount")
                if paid is not None and Decimal(str(paid)) != tx.charge:
                    tx.failure_reason = f"Paid KES {kes(paid)}, expected KES {kes(tx.charge)}."
                    if not tx.test_mode:
                        tx.amount = Decimal(str(paid))  # record what actually arrived
                if tx.test_mode:
                    tx.failure_reason = (tx.failure_reason + " " if tx.failure_reason else "") + \
                        f"Test mode: KES {kes(tx.charge)} charged for KES {kes(tx.amount)}."
        else:
            tx.status = MpesaTransaction.Status.FAILED
            tx.failure_reason = daraja.result_text(str(code), desc)[:255]
        tx.save()
        if tx.status == MpesaTransaction.Status.PAID:
            transaction.on_commit(lambda: fulfil(tx.pk))
        elif tx.status == MpesaTransaction.Status.FAILED and tx.purpose in FAILURE:
            handler = FAILURE[tx.purpose]
            transaction.on_commit(lambda: handler(tx))
    return tx


def _items(callback: dict) -> dict:
    items = (callback.get("CallbackMetadata") or {}).get("Item") or []
    return {i.get("Name"): i.get("Value") for i in items if isinstance(i, dict)}


def handle_mpesa_callback(token: str, body: dict) -> None:
    cb = (body or {}).get("Body", {}).get("stkCallback", {})
    tx = MpesaTransaction.objects.filter(callback_token=token, gateway=Gateway.MPESA).only(
        "id", "checkout_request_id").first()
    if tx is None or not cb or cb.get("CheckoutRequestID") != tx.checkout_request_id:
        return  # unknown or mismatched: ignore (the token is unguessable; nothing to act on)
    apply_result(tx.pk, code=str(cb.get("ResultCode", "")), desc=str(cb.get("ResultDesc", "")),
                 meta=_items(cb), raw=body)


def handle_kopokopo_callback(token: str, raw: bytes, signature: str, body: dict) -> bool:
    tx = MpesaTransaction.objects.select_related("k2_config").filter(
        callback_token=token, gateway=Gateway.KOPOKOPO).first()
    if tx is None or tx.k2_config is None or not kopokopo.signature_ok(tx.k2_config, raw, signature):
        return False
    attrs = ((body or {}).get("data") or {}).get("attributes") or {}
    self_link = ((attrs.get("_links") or {}).get("self")) or ""
    if tx.checkout_request_id and self_link and self_link != tx.checkout_request_id:
        return False
    code, desc, meta = kopokopo.outcome(attrs)
    if code:
        apply_result(tx.pk, code=code, desc=desc, meta=meta, raw=body)
    return True


# Backwards-compatible name used by the M-Pesa callback route
handle_callback = handle_mpesa_callback


# ---- paybill / till payments without a prompt (Daraja C2B) ---------------------------------------------

def c2b_urls(cfg: MpesaConfig) -> tuple[str, str]:
    base = settings.PUBLIC_BASE_URL.rstrip("/")
    return f"{base}/api/v1/pay/c2b/{cfg.c2b_token}/confirm", f"{base}/api/v1/pay/c2b/{cfg.c2b_token}/validate"


def enable_c2b(isp, request=None) -> MpesaConfig:
    """Register this ISP's paybill (or till) with Safaricom so payments made from the M-Pesa menu reach
    Syltech. Safe to repeat (e.g. after changing keys)."""
    from apps.core import demo
    from apps.core.errors import ApiError

    # Only the Daraja keys and the number are needed to hear about till/paybill payments (no passkey).
    cfg = MpesaConfig.objects.filter(isp=isp).first()
    if cfg is None or not cfg.has_number or not cfg.keys_set:
        raise ApiError("Save your M-Pesa (Daraja) number and keys first.", code="c2b_needs_mpesa")
    if not cfg.c2b_token:
        cfg.c2b_token = new_callback_token()
        cfg.save(update_fields=["c2b_token"])
    if not demo.is_demo_isp(isp):  # demo ISPs pay from the test phone; nothing to register
        confirm, validate = c2b_urls(cfg)
        try:
            daraja.register_c2b(cfg, confirmation_url=confirm, validation_url=validate)
        except daraja.DarajaError as exc:
            if cfg.environment != MpesaConfig.Environment.SANDBOX:
                MpesaConfig.objects.filter(pk=cfg.pk).update(c2b_error=exc.message[:255])
                raise ApiError(f"Safaricom didn't accept it: {exc.message}", code="c2b_register_failed") from exc
            # Safaricom's sandbox URL registration is often down. Turn it on anyway so the whole path can be
            # tested: the test then sends a pretend payment from Syltech itself (see pretend_c2b).
            cfg.c2b_registered_at, cfg.c2b_error = timezone.now(), (SANDBOX_C2B_OFFLINE + exc.message)[:255]
            cfg.save(update_fields=["c2b_registered_at", "c2b_error"])
            audit.record("payments.c2b_enabled", request=request, isp=isp, target=cfg,
                         payload={"shortcode": cfg.menu_number, "safaricom_registered": False})
            return cfg
    cfg.c2b_registered_at, cfg.c2b_error = timezone.now(), ""
    cfg.save(update_fields=["c2b_registered_at", "c2b_error"])
    audit.record("payments.c2b_enabled", request=request, isp=isp, target=cfg, payload={"shortcode": cfg.menu_number})
    return cfg


SANDBOX_C2B_OFFLINE = "Sandbox: Safaricom didn't answer, so test payments come from Syltech. Safaricom said: "


def pretend_c2b(cfg: MpesaConfig, *, account: str) -> None:
    """Sandbox only: a pretend till/paybill payment of KES 1 sent through the same path Safaricom's would take
    (recorded, matched, never credited: the account is the test account)."""
    import secrets

    if cfg.environment != MpesaConfig.Environment.SANDBOX or not cfg.c2b_token:
        raise ValueError("pretend payments are for sandbox numbers only")
    handle_c2b(cfg.c2b_token, {
        "TransactionType": "Pay Bill" if cfg.kind == MpesaConfig.Kind.PAYBILL else "Buy Goods",
        "TransID": "SYLT" + secrets.token_hex(3).upper(), "TransAmount": "1.00",
        "BusinessShortCode": cfg.menu_number, "BillRefNumber": account, "MSISDN": "254708374149",
        "FirstName": "Sandbox", "LastName": "Test",
    })


def handle_c2b(token: str, body: dict) -> bool:
    """A payment made straight to the paybill/till. Recorded once per M-Pesa receipt (Safaricom may retry),
    then matched to a customer by the account number they typed (see subscribers.paybill)."""
    from django.db import IntegrityError

    # An ISP's till/paybill (customers paying the ISP) or Syltech's own (ISPs paying their Syltech invoices)
    cfg = MpesaConfig.objects.filter(c2b_token=token).first() if token else None
    if cfg is None or not isinstance(body, dict):
        return False
    receipt = str(body.get("TransID") or "")[:20]
    try:
        amount = Decimal(str(body.get("TransAmount") or "0"))
    except ArithmeticError:
        return False
    if not receipt or amount <= 0:
        return False
    msisdn = str(body.get("MSISDN") or "")
    phone = msisdn if msisdn.isdigit() and len(msisdn) == 12 else ""  # newer APIs send a hash, not the number
    name = " ".join(p for p in (str(body.get(k) or "").strip() for k in ("FirstName", "MiddleName", "LastName")) if p)
    try:
        with transaction.atomic():
            tx = MpesaTransaction.objects.create(
                gateway=Gateway.MPESA, config=cfg, isp_id=cfg.isp_id, purpose=MpesaTransaction.Purpose.PAYBILL,
                reference=str(body.get("BillRefNumber") or "")[:64], phone=phone, amount=amount,
                charged_amount=amount, status=MpesaTransaction.Status.PAID, result_code="0", receipt=receipt,
                paid_at=timezone.now(), raw_callback=body, checkout_request_id=None,
                meta={"account": str(body.get("BillRefNumber") or "")[:64], "payer": name[:80],
                      "msisdn": msisdn[:80], "type": str(body.get("TransactionType") or "")[:30]})
            transaction.on_commit(lambda: fulfil(tx.pk))
    except IntegrityError:
        return True  # this receipt was already recorded: Safaricom retried
    return True

from decimal import Decimal

from django.conf import settings
from django.db import transaction
from django.utils import timezone

from apps.audit import services as audit

from . import daraja, vault
from .models import SECRET_FIELDS, MpesaConfig, MpesaTransaction


def get_config(isp=None) -> MpesaConfig | None:
    return MpesaConfig.objects.filter(isp=isp).first() if isp else \
        MpesaConfig.objects.filter(isp__isnull=True).first()


def save_config(*, isp, data: dict, secrets: dict, request=None) -> MpesaConfig:
    """Create or update settings. `secrets` holds only the secrets being set or replaced; the others
    keep their stored (encrypted) value. Secret values are never logged or audited."""
    with transaction.atomic():
        cfg = (MpesaConfig.objects.select_for_update().filter(isp=isp).first() if isp else
               MpesaConfig.objects.select_for_update().filter(isp__isnull=True).first())
        creating = cfg is None
        cfg = cfg or MpesaConfig(isp=isp)
        env_changed = not creating and data["environment"] != cfg.environment
        for k, v in data.items():
            setattr(cfg, k, v)
        if cfg.kind == MpesaConfig.Kind.PAYBILL:
            cfg.till_number = ""
        if env_changed and not secrets:
            # Sandbox keys don't work live (and vice versa): never keep them across a switch.
            for name in SECRET_FIELDS:
                setattr(cfg, f"{name}_enc", "")
        if secrets or env_changed:
            for name, value in secrets.items():
                cfg.set_secret(name, value)
            cfg.secrets_version += 1
            cfg.secrets_set_at = timezone.now()
            cfg.secrets_set_by = getattr(request, "user", None) if request else None
            cfg.last_test_at, cfg.last_test_ok, cfg.last_test_message = None, None, ""
        cfg.save()
        audit.record("mpesa.settings_saved", request=request, isp=isp, target=cfg, payload={
            "environment": cfg.environment, "kind": cfg.kind, "shortcode": cfg.shortcode,
            "till_number": cfg.till_number, "secrets_changed": sorted(secrets),
        })
    vault.forget(cfg.pk)
    return cfg


def test_connection(cfg: MpesaConfig, request=None) -> MpesaConfig:
    """Log in to Safaricom with the stored keys (admin action, short timeout)."""
    try:
        daraja.check_credentials(cfg)
        ok, msg = True, "Safaricom accepted the keys."
    except daraja.DarajaError as exc:
        ok, msg = False, exc.message
    MpesaConfig.objects.filter(pk=cfg.pk).update(last_test_at=timezone.now(), last_test_ok=ok,
                                                 last_test_message=msg[:255])
    cfg.refresh_from_db()
    audit.record("mpesa.connection_tested", request=request, isp=cfg.isp, target=cfg, payload={"ok": ok})
    return cfg


def callback_url(tx: MpesaTransaction) -> str:
    return f"{settings.PUBLIC_BASE_URL.rstrip('/')}/api/v1/payments/mpesa/callback/{tx.callback_token}"


def request_payment(*, cfg: MpesaConfig, purpose: str, phone: str, amount: Decimal, reference: str = "",
                    isp=None, user=None) -> MpesaTransaction:
    """Record the payment and queue the prompt. Returns at once; the phone rings a moment later."""
    from . import tasks

    tx = MpesaTransaction.objects.create(config=cfg, isp=isp, purpose=purpose, reference=reference,
                                         phone=phone, amount=amount, initiated_by=user)
    transaction.on_commit(lambda: tasks.send_prompt.delay(str(tx.pk)))
    return tx


def _final(tx) -> bool:
    return tx.status in (MpesaTransaction.Status.PAID, MpesaTransaction.Status.FAILED)


def _items(callback: dict) -> dict:
    items = (callback.get("CallbackMetadata") or {}).get("Item") or []
    return {i.get("Name"): i.get("Value") for i in items if isinstance(i, dict)}


def apply_result(tx_id, *, code: str, desc: str, meta: dict | None = None, raw=None) -> MpesaTransaction:
    """Record the outcome exactly once, whether it arrives by callback, by status query, or twice."""
    with transaction.atomic():
        tx = MpesaTransaction.objects.select_for_update().get(pk=tx_id)
        if _final(tx):
            return tx
        tx.result_code = str(code)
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
                if paid is not None and Decimal(str(paid)) != tx.amount:
                    tx.failure_reason = f"Paid KES {paid}, expected KES {tx.amount}."
                    tx.amount = Decimal(str(paid))  # record what actually arrived
        else:
            tx.status = MpesaTransaction.Status.FAILED
            tx.failure_reason = daraja.result_text(str(code), desc)[:255]
        tx.save()
    return tx


def handle_callback(token: str, body: dict) -> None:
    cb = (body or {}).get("Body", {}).get("stkCallback", {})
    tx = MpesaTransaction.objects.filter(callback_token=token).only("id", "checkout_request_id").first()
    if tx is None or not cb or cb.get("CheckoutRequestID") != tx.checkout_request_id:
        return  # unknown or mismatched: ignore (the token is unguessable; nothing to act on)
    apply_result(tx.pk, code=str(cb.get("ResultCode", "")), desc=str(cb.get("ResultDesc", "")),
                 meta=_items(cb), raw=body)

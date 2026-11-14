from datetime import timedelta

from celery import shared_task
from django.utils import timezone

from . import daraja, services
from .models import MpesaTransaction

QUERY_AFTER = timedelta(seconds=75)   # a prompt times out on the phone after about a minute
GIVE_UP_AFTER = timedelta(hours=6)


@shared_task(name="apps.payments.send_prompt", bind=True, max_retries=3)
def send_prompt(self, tx_id: str) -> str:
    tx = MpesaTransaction.objects.select_related("config").filter(
        pk=tx_id, status=MpesaTransaction.Status.QUEUED).first()
    if tx is None:
        return "skipped"
    try:
        started = daraja.stk_push(tx.config, phone=tx.phone, amount=tx.amount,
                                  reference=tx.reference or "Syltech", description=tx.get_purpose_display(),
                                  callback_url=services.callback_url(tx))
    except daraja.DarajaError as exc:
        if exc.retryable and self.request.retries < self.max_retries:
            raise self.retry(countdown=2 ** self.request.retries * 3) from exc
        MpesaTransaction.objects.filter(pk=tx.pk, status=MpesaTransaction.Status.QUEUED).update(
            status=MpesaTransaction.Status.FAILED, failure_reason=exc.message[:255],
            result_code=exc.code[:10])
        return "failed"
    MpesaTransaction.objects.filter(pk=tx.pk, status=MpesaTransaction.Status.QUEUED).update(
        status=MpesaTransaction.Status.PROMPTED, merchant_request_id=started.merchant_request_id[:64],
        checkout_request_id=started.checkout_request_id[:64])
    return "prompted"


@shared_task(name="apps.payments.reconcile_prompts")
def reconcile_prompts(limit: int = 200) -> int:
    """Callbacks can be lost. Ask Safaricom about prompts that have been quiet for over a minute."""
    now = timezone.now()
    stale = MpesaTransaction.objects.filter(status=MpesaTransaction.Status.PROMPTED,
                                            created_at__lt=now - QUERY_AFTER).select_related("config")[:limit]
    done = 0
    for tx in stale:
        try:
            res = daraja.stk_query(tx.config, tx.checkout_request_id)
        except daraja.DarajaError as exc:
            if exc.code == "500.001.1001":  # "still being processed"
                continue
            if tx.created_at < now - GIVE_UP_AFTER:
                services.apply_result(tx.pk, code="timeout", desc="No answer from M-Pesa.")
                done += 1
            continue
        if "ResultCode" in res:
            services.apply_result(tx.pk, code=str(res["ResultCode"]), desc=str(res.get("ResultDesc", "")))
            done += 1
    return done

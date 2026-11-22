from datetime import timedelta

from celery import shared_task
from django.core.cache import cache
from django.utils import timezone

from . import daraja, kopokopo, services
from .models import Gateway, MpesaTransaction

QUERY_AFTER = timedelta(seconds=75)   # a prompt times out on the phone after about a minute
GIVE_UP_AFTER = timedelta(hours=6)


@shared_task(name="apps.payments.send_prompt", bind=True, max_retries=3)
def send_prompt(self, tx_id: str) -> str:
    tx = MpesaTransaction.objects.select_related("config", "k2_config", "isp").filter(
        pk=tx_id, status=MpesaTransaction.Status.QUEUED).first()
    if tx is None:
        return "skipped"
    from apps.core import demo

    if demo.is_demo_isp(tx.isp):  # development: the "phone" is the /dev/phone page, nothing is sent
        MpesaTransaction.objects.filter(pk=tx.pk, status=MpesaTransaction.Status.QUEUED).update(
            status=MpesaTransaction.Status.PROMPTED, checkout_request_id=f"SIM-{tx.pk}")
        return "simulated"
    kwargs = {"phone": tx.phone, "amount": tx.charge, "reference": tx.reference or "Syltech",
              "description": tx.get_purpose_display(), "callback_url": services.callback_url(tx)}
    try:
        if tx.gateway == Gateway.KOPOKOPO:
            merchant_id, checkout_id = "", kopokopo.stk_push(tx.k2_config, **kwargs)
        else:
            started = daraja.stk_push(tx.config, **kwargs)
            merchant_id, checkout_id = started.merchant_request_id, started.checkout_request_id
    except daraja.DarajaError as exc:
        if exc.retryable and self.request.retries < self.max_retries:
            raise self.retry(countdown=2 ** self.request.retries * 3) from exc
        updated = MpesaTransaction.objects.filter(pk=tx.pk, status=MpesaTransaction.Status.QUEUED).update(
            status=MpesaTransaction.Status.FAILED, failure_reason=exc.message[:255],
            result_code=exc.code[:10])
        if updated and tx.purpose in services.FAILURE:
            tx.refresh_from_db()
            services.FAILURE[tx.purpose](tx)
        return "failed"
    MpesaTransaction.objects.filter(pk=tx.pk, status=MpesaTransaction.Status.QUEUED).update(
        status=MpesaTransaction.Status.PROMPTED, merchant_request_id=merchant_id[:64],
        checkout_request_id=checkout_id[:255])
    return "prompted"


@shared_task(name="apps.payments.reconcile_prompts")
def reconcile_prompts(limit: int = 200) -> int:
    """Callbacks can be lost. Ask the gateway about prompts that have been quiet for over a minute. Also closes
    till/paybill payments nobody made within the window."""
    now = timezone.now()
    unpaid = MpesaTransaction.objects.filter(status=MpesaTransaction.Status.AWAITING,
                                             created_at__lt=now - services.DIRECT_WINDOW)
    for tx_id in unpaid.values_list("id", flat=True)[:limit]:
        services.apply_result(tx_id, code="no_payment", desc="")
    stale = MpesaTransaction.objects.filter(status=MpesaTransaction.Status.PROMPTED,
                                            created_at__lt=now - QUERY_AFTER).select_related(
        "config", "k2_config")[:limit]
    done = 0
    for tx in stale:
        # Ask about each quiet prompt at most every 2 minutes: Safaricom rate-limits status queries (429).
        if not cache.add(f"stk-query:{tx.pk}", 1, 120):
            continue
        if tx.checkout_request_id.startswith("SIM-"):  # simulated prompt: answered on /dev/phone
            if tx.created_at < now - timedelta(minutes=10):
                services.apply_result(tx.pk, code="1037", desc="No answer from the phone.")
            continue
        try:
            if tx.gateway == Gateway.KOPOKOPO:
                code, desc, meta = kopokopo.outcome(kopokopo.payment_status(tx.k2_config, tx.checkout_request_id))
            else:
                res = daraja.stk_query(tx.config, tx.checkout_request_id)
                code, desc, meta = str(res.get("ResultCode", "")), str(res.get("ResultDesc", "")), None
        except daraja.DarajaError:
            # e.g. "500.001.1001 still being processed", or the sandbox answering 500: no verdict yet. Keep
            # asking, but only until GIVE_UP_AFTER (below), so a lost prompt never stays "pending" forever.
            code, desc, meta = "", "", None
        if code:
            services.apply_result(tx.pk, code=code, desc=desc, meta=meta)
            done += 1
        elif tx.created_at < now - GIVE_UP_AFTER:
            services.apply_result(tx.pk, code="timeout", desc="No answer from the payment provider.")
            done += 1
    return done


@shared_task(name="apps.payments.retry_fulfilment")
def retry_fulfilment(limit: int = 200) -> int:
    """Paid but not delivered (e.g. a crash between the two): try again every few minutes."""
    ids = list(MpesaTransaction.objects.filter(status=MpesaTransaction.Status.PAID, fulfilled_at__isnull=True,
                                               paid_at__lt=timezone.now() - timedelta(minutes=1))
               .values_list("id", flat=True)[:limit])
    for tx_id in ids:
        services.fulfil(tx_id)
    return len(ids)

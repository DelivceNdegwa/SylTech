"""Safaricom Daraja API client: OAuth, STK push (M-Pesa Express) and STK status query.

Called from Celery tasks (and the admin-only "Test connection" button), never from customer-facing
request paths. One pooled HTTP client per process: connections to Safaricom are kept alive and
reused, and every call has a hard timeout.
"""

import base64
from dataclasses import dataclass
from datetime import datetime
from decimal import Decimal
from zoneinfo import ZoneInfo

import httpx

from . import vault

BASE_URL = {"sandbox": "https://sandbox.safaricom.co.ke", "production": "https://api.safaricom.co.ke"}
NAIROBI = ZoneInfo("Africa/Nairobi")

_client = httpx.Client(timeout=httpx.Timeout(10.0, connect=5.0),
                       limits=httpx.Limits(max_connections=50, max_keepalive_connections=20),
                       headers={"Accept": "application/json"})


class DarajaError(Exception):
    """Safaricom refused or failed. `message` is safe to show (never contains secrets)."""

    def __init__(self, message: str, *, code: str = "", retryable: bool = False):
        super().__init__(message)
        self.message, self.code, self.retryable = message, code, retryable


def _url(config, path: str) -> str:
    return BASE_URL[config.environment] + path


def _fetch_token(config):
    def fetch(creds):
        try:
            r = _client.get(_url(config, "/oauth/v1/generate"), params={"grant_type": "client_credentials"},
                            auth=(creds.consumer_key, creds.consumer_secret))
        except httpx.HTTPError as exc:
            raise DarajaError("Couldn't reach Safaricom. Try again in a moment.", retryable=True) from exc
        if r.status_code in (400, 401, 403):
            raise DarajaError("Safaricom rejected the consumer key or secret.", code="bad_credentials")
        if r.status_code >= 500:
            raise DarajaError("Safaricom is having problems. Try again shortly.", retryable=True)
        try:
            body = r.json()
            return body["access_token"], int(body.get("expires_in", 3599))
        except (ValueError, KeyError) as exc:
            raise DarajaError("Safaricom sent an unexpected reply to the login.", retryable=True) from exc
    return fetch


def access_token(config) -> str:
    return vault.access_token(config, _fetch_token(config))


def check_credentials(config) -> None:
    """Raises DarajaError if Safaricom won't log us in with these keys. Always asks Safaricom afresh."""
    vault.drop_token(config)
    access_token(config)


def _timestamp() -> str:
    return datetime.now(NAIROBI).strftime("%Y%m%d%H%M%S")


def _password(config, ts: str) -> str:
    passkey = vault.credentials(config).passkey
    return base64.b64encode(f"{config.shortcode}{passkey}{ts}".encode()).decode()


def _post(config, path: str, payload: dict) -> dict:
    for attempt in (1, 2):
        token = access_token(config)
        try:
            r = _client.post(_url(config, path), json=payload, headers={"Authorization": f"Bearer {token}"})
        except httpx.HTTPError as exc:
            raise DarajaError("Couldn't reach Safaricom. Try again in a moment.", retryable=True) from exc
        if r.status_code == 401 and attempt == 1:  # token expired early: refresh once
            vault.drop_token(config)
            continue
        try:
            body = r.json()
        except ValueError:
            body = {}
        if r.status_code >= 400:
            msg = body.get("errorMessage") or f"Safaricom returned {r.status_code}."
            raise DarajaError(str(msg)[:200], code=str(body.get("errorCode", r.status_code)),
                              retryable=r.status_code >= 500 or r.status_code == 429)
        return body
    raise DarajaError("Safaricom kept refusing the login token.", code="token")


@dataclass
class StkStarted:
    merchant_request_id: str
    checkout_request_id: str
    customer_message: str


def _plain(text: str, limit: int, fallback: str) -> str:
    """Letters and digits only. Safaricom accepts a prompt whose reference or description has spaces or symbols
    (e.g. a package name like "1 minute Test") but may never deliver it to the phone: keep them simple."""
    clean = "".join(ch for ch in text if ch.isascii() and ch.isalnum())[:limit]
    return clean or fallback


def stk_push(config, *, phone: str, amount: Decimal, reference: str, description: str,
             callback_url: str) -> StkStarted:
    """Send the "enter your M-Pesa PIN" prompt to `phone` (format 2547XXXXXXXX)."""
    ts = _timestamp()
    till = config.kind == config.Kind.TILL
    body = _post(config, "/mpesa/stkpush/v1/processrequest", {
        "BusinessShortCode": config.shortcode,
        "Password": _password(config, ts),
        "Timestamp": ts,
        "TransactionType": "CustomerBuyGoodsOnline" if till else "CustomerPayBillOnline",
        "Amount": int(amount.to_integral_value()),  # M-Pesa takes whole shillings
        "PartyA": phone,
        "PartyB": config.party_b,
        "PhoneNumber": phone,
        "CallBackURL": callback_url,
        "AccountReference": _plain(reference or config.account_label or "", 12, "Syltech"),
        "TransactionDesc": _plain(description, 13, "Payment"),
    })
    if str(body.get("ResponseCode")) != "0":
        desc = body.get("ResponseDescription") or "Safaricom didn't accept the request."
        raise DarajaError(str(desc)[:200], code=str(body.get("ResponseCode", "")))
    return StkStarted(body.get("MerchantRequestID", ""), body["CheckoutRequestID"],
                      body.get("CustomerMessage", ""))


def stk_query(config, checkout_request_id: str) -> dict:
    """Ask Safaricom what happened to a prompt. Returns {"ResultCode": "...", "ResultDesc": "..."}."""
    ts = _timestamp()
    return _post(config, "/mpesa/stkpushquery/v1/query", {
        "BusinessShortCode": config.shortcode, "Password": _password(config, ts), "Timestamp": ts,
        "CheckoutRequestID": checkout_request_id})


# Result codes customers actually hit, in plain words.
RESULT_TEXT = {
    "0": "Paid",
    "1": "Not enough money in the M-Pesa account.",
    "1032": "The customer cancelled the prompt.",
    "1037": "The phone couldn't be reached (off, no signal or no response in time).",
    "2001": "Wrong M-Pesa PIN.",
    "1019": "The prompt expired before it was completed.",
    "1025": "M-Pesa couldn't send the prompt. Try again.",
    "1001": "The customer already has a payment in progress. Try again in a minute.",
    "timeout": "No answer from the payment provider.",
    "no_payment": ("No payment arrived at the till/paybill in time. "
                   "If you paid, show the M-Pesa message to the provider."),
}


def result_text(code: str, desc: str = "") -> str:
    return RESULT_TEXT.get(str(code), desc or f"M-Pesa error {code}.")


# Words Safaricom refuses in C2B callback addresses (their URL filter).
C2B_BANNED_WORDS = ("mpesa", "m-pesa", "safaricom", "exe", "exec", "cmd", "sql", "query")


def register_c2b(config, *, confirmation_url: str, validation_url: str) -> None:
    """Tell Safaricom where to send payments made straight to this paybill or till (no prompt).

    ResponseType "Completed": if our validation address can't be reached, Safaricom completes the payment
    anyway (customers are never turned away because Syltech had a hiccup).
    """
    lowered = (confirmation_url + validation_url).lower()
    banned = [w for w in C2B_BANNED_WORDS if w in lowered]
    if banned:
        raise DarajaError(f"Safaricom refuses callback addresses containing \"{banned[0]}\". Change PUBLIC_BASE_URL.",
                          code="c2b_url")
    payload = {"ShortCode": config.menu_number, "ResponseType": "Completed",
               "ConfirmationURL": confirmation_url, "ValidationURL": validation_url}
    # The sandbox documents v1 and often answers v2 with "Service is currently unreachable"; live uses v2.
    # Try the expected one first, then the other, and report the first error if both fail.
    paths = ["/mpesa/c2b/v1/registerurl", "/mpesa/c2b/v2/registerurl"]
    if config.environment != "sandbox":
        paths.reverse()
    first: DarajaError | None = None
    for path in paths:
        try:
            body = _post(config, path, payload)
            if str(body.get("ResponseCode", "0")) not in ("0", "00000000"):
                why = str(body.get("ResponseDescription") or "Safaricom didn't accept the addresses.")[:200]
                raise DarajaError(why, code=str(body.get("ResponseCode", "")))
            return
        except DarajaError as exc:
            first = first or exc
    if config.environment == "sandbox" and str(config.menu_number) == "174379":
        raise DarajaError(f"{first.message} In the sandbox, till/paybill payments use the C2B test shortcode (600xxx "
                          "on Daraja's C2B simulator page), not 174379, which is for prompts only. Enter it as the "
                          "menu payments number in the M-Pesa settings.", code=first.code)
    raise first


def c2b_simulate(config, *, amount: int, msisdn: str, bill_ref: str) -> None:
    """Sandbox only: ask Safaricom to send a pretend till/paybill payment, as if a customer paid from the M-Pesa
    menu. It arrives at the confirmation address like a real one."""
    if config.environment != "sandbox":
        raise DarajaError("Simulated payments only exist in the sandbox. Pay a small amount from your phone instead.",
                          code="not_sandbox")
    till = config.kind == config.Kind.TILL
    body = _post(config, "/mpesa/c2b/v1/simulate", {
        "ShortCode": config.menu_number, "CommandID": "CustomerBuyGoodsOnline" if till else "CustomerPayBillOnline",
        "Amount": amount, "Msisdn": msisdn, "BillRefNumber": "" if till else bill_ref,
    })
    if str(body.get("ResponseCode", "0")) not in ("0", "00000000"):
        raise DarajaError(str(body.get("ResponseDescription") or "Safaricom didn't accept the simulation.")[:200],
                          code=str(body.get("ResponseCode", "")))

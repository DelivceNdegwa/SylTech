"""Kopo Kopo K2 Connect client: OAuth (client credentials), M-Pesa STK push ("incoming payments"),
status lookup, and webhook signature checks. Same rules as daraja.py: background tasks only, one
pooled HTTP client, hard timeouts, secrets only from the in-memory vault.

Docs: developers.kopokopo.com (receive money / STK push, client credentials flow, validating webhooks).
"""

import hashlib
import hmac
from decimal import Decimal

import httpx

from . import vault
from .daraja import DarajaError as GatewayError  # same error shape for every gateway

BASE_URL = {"sandbox": "https://sandbox.kopokopo.com", "production": "https://api.kopokopo.com"}

_client = httpx.Client(timeout=httpx.Timeout(10.0, connect=5.0),
                       limits=httpx.Limits(max_connections=50, max_keepalive_connections=20),
                       headers={"Accept": "application/json", "User-Agent": "Syltech/1.0"})


def _url(config, path: str) -> str:
    return BASE_URL[config.environment] + path


def _fetch_token(config):
    def fetch(creds):
        try:
            r = _client.post(_url(config, "/oauth/token"), data={
                "client_id": creds.client_id, "client_secret": creds.client_secret,
                "grant_type": "client_credentials"})
        except httpx.HTTPError as exc:
            raise GatewayError("Couldn't reach Kopo Kopo. Try again in a moment.", retryable=True) from exc
        if r.status_code in (400, 401, 403):
            raise GatewayError("Kopo Kopo rejected the client ID or secret.", code="bad_credentials")
        if r.status_code >= 500:
            raise GatewayError("Kopo Kopo is having problems. Try again shortly.", retryable=True)
        try:
            body = r.json()
            token = body.get("access_token") or body["accessToken"]
            return token, int(body.get("expires_in") or body.get("expiresIn") or 3600)
        except (ValueError, KeyError) as exc:
            raise GatewayError("Kopo Kopo sent an unexpected reply to the login.", retryable=True) from exc
    return fetch


def access_token(config) -> str:
    return vault.access_token(config, _fetch_token(config))


def check_credentials(config) -> None:
    vault.drop_token(config)
    access_token(config)


def _headers(config) -> dict:
    return {"Authorization": f"Bearer {access_token(config)}"}


def stk_push(config, *, phone: str, amount: Decimal, reference: str, description: str,
             callback_url: str) -> str:
    """Send the PIN prompt. Returns the payment request URL (Kopo Kopo's id for it)."""
    payload = {
        "payment_channel": "M-PESA STK Push",
        "till_number": config.till_number,
        "subscriber": {"phone_number": f"+{phone}"},
        "amount": {"currency": "KES", "value": str(int(amount.to_integral_value()))},
        "metadata": {"reference": reference[:40], "notes": description[:60]},
        "_links": {"callback_url": callback_url},
    }
    for attempt in (1, 2):
        try:
            r = _client.post(_url(config, "/api/v2/incoming_payments"), json=payload, headers=_headers(config))
        except httpx.HTTPError as exc:
            raise GatewayError("Couldn't reach Kopo Kopo. Try again in a moment.", retryable=True) from exc
        if r.status_code == 401 and attempt == 1:
            vault.drop_token(config)
            continue
        if r.status_code == 201 and r.headers.get("location"):
            return r.headers["location"]
        try:
            msg = r.json().get("error_message") or r.json().get("message")
        except ValueError:
            msg = None
        raise GatewayError(str(msg or f"Kopo Kopo returned {r.status_code}.")[:200], code=str(r.status_code),
                           retryable=r.status_code >= 500 or r.status_code == 429)
    raise GatewayError("Kopo Kopo kept refusing the login token.", code="token")


def payment_status(config, location: str) -> dict:
    """GET the payment request. Returns its `data.attributes` (status: Pending / Success / Failed)."""
    if not location.startswith(BASE_URL[config.environment] + "/"):
        raise GatewayError("Unexpected payment URL.", code="bad_location")  # never send our token elsewhere
    try:
        r = _client.get(location, headers=_headers(config))
    except httpx.HTTPError as exc:
        raise GatewayError("Couldn't reach Kopo Kopo.", retryable=True) from exc
    if r.status_code >= 400:
        raise GatewayError(f"Kopo Kopo returned {r.status_code}.", code=str(r.status_code),
                           retryable=r.status_code >= 500)
    return (r.json().get("data") or {}).get("attributes") or {}


def signature_ok(config, body: bytes, signature: str) -> bool:
    """X-KopoKopo-Signature = hex HMAC-SHA256 of the raw body. Kopo Kopo's docs name both the client
    secret and the API key as the signing key, so either is accepted (both are secrets we hold)."""
    if not signature:
        return False
    creds = vault.credentials(config)
    for key in (creds.client_secret, creds.api_key):
        expected = hmac.new(key.encode(), body, hashlib.sha256).hexdigest()
        if hmac.compare_digest(expected, signature.strip()):
            return True
    return False


def outcome(attributes: dict) -> tuple[str, str, dict]:
    """(code, description, meta) in the same terms as Daraja: code "0" = paid."""
    status = str(attributes.get("status", ""))
    event = attributes.get("event") or {}
    resource = event.get("resource") or {}
    if status == "Success":
        return "0", "Paid", {"MpesaReceiptNumber": resource.get("reference"), "Amount": resource.get("amount")}
    if status == "Failed":
        errors = event.get("errors")
        desc = "; ".join(map(str, errors)) if isinstance(errors, list) else str(errors or "Payment failed.")
        return "k2_failed", desc[:200], {}
    return "", "", {}  # still pending

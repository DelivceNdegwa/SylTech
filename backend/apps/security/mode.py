"""Payment mode per gateway (danger zone). Read on every payment, so it's cached briefly."""

import time
from decimal import Decimal

GATEWAYS = ("mpesa", "kopokopo")
_memo: tuple[float, dict] | None = None
TTL = 5.0


def current() -> dict:
    """{"mpesa": {"mode": "dev", "charge": 1}, "kopokopo": {...}}"""
    global _memo
    now = time.monotonic()
    if _memo and _memo[0] > now:
        return _memo[1]
    from .services import settings_row

    s = settings_row()
    value = {g: {"mode": getattr(s, f"mode_{g}"), "charge": getattr(s, f"test_charge_{g}")} for g in GATEWAYS}
    _memo = (now + TTL, value)
    return value


def forget() -> None:
    global _memo
    _memo = None
    from apps.core import syld

    syld.forget("mode")


def is_test(gateway: str) -> bool:
    return current()[gateway]["mode"] == "dev"


def charge_for(gateway: str, amount: Decimal) -> tuple[Decimal, bool]:
    """(amount to put on the phone prompt, test_mode). Bills keep the real `amount` either way."""
    g = current()[gateway]
    if g["mode"] == "dev":
        return Decimal(g["charge"]), True
    return amount, False

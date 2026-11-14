"""JSON responses through orjson (Rust): several times faster than the stdlib encoder, less memory."""

from decimal import Decimal

import orjson
from ninja.renderers import BaseRenderer

OPTIONS = orjson.OPT_NON_STR_KEYS | orjson.OPT_UTC_Z


def _default(obj):
    if isinstance(obj, Decimal):
        return str(obj)  # money stays exact: "1500.00", never a float
    if hasattr(obj, "model_dump"):
        return obj.model_dump()
    raise TypeError(f"Not JSON serializable: {type(obj).__name__}")


class ORJSONRenderer(BaseRenderer):
    media_type = "application/json"

    def render(self, request, data, *, response_status):
        return orjson.dumps(data, default=_default, option=OPTIONS)

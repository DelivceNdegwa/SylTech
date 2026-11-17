"""Fill county / sub-county / ward on anything with latitude and longitude."""
from __future__ import annotations

from . import kenya


def fill(obj) -> list[str]:
    """Set obj.county/subcounty/ward from obj.latitude/longitude; returns the fields it set (for update_fields)."""
    area = kenya.locate(obj.latitude, obj.longitude)
    obj.county, obj.subcounty, obj.ward = (area.county, area.subcounty, area.ward) if area else ("", "", "")
    return ["county", "subcounty", "ward"]

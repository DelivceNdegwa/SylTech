"""Which county, sub-county and ward a point is in: offline, from apps/geo/data/kenya.json (scripts/build_kenya_geo.py).

Loaded once per process (~1.6 MB); a lookup checks bounding boxes first, so it takes well under a millisecond.
"""
from __future__ import annotations

import json
from dataclasses import dataclass
from functools import cache
from pathlib import Path

DATA = Path(__file__).resolve().parent / "data" / "kenya.json"


@dataclass(frozen=True)
class Area:
    county: str
    subcounty: str
    ward: str


@cache
def _data() -> dict:
    return json.loads(DATA.read_text())


def _inside_ring(x: float, y: float, ring: list) -> bool:
    hit = False
    j = len(ring) - 1
    for i in range(len(ring)):
        xi, yi = ring[i]
        xj, yj = ring[j]
        if (yi > y) != (yj > y) and x < (xj - xi) * (y - yi) / (yj - yi) + xi:
            hit = not hit
        j = i
    return hit


def _contains(polys: list, x: float, y: float) -> bool:
    return any(_inside_ring(x, y, p[0]) and not any(_inside_ring(x, y, h) for h in p[1:]) for p in polys)


def _in_box(b: list, x: float, y: float) -> bool:
    return b[0] <= x <= b[2] and b[1] <= y <= b[3]


def locate(lat: float | None, lng: float | None) -> Area | None:
    """The ward (and its sub-county and county) at a point, or None outside Kenya."""
    if lat is None or lng is None:
        return None
    x, y = float(lng), float(lat)
    d = _data()
    # The county comes from the county map itself (authoritative); the ward map adds ward and sub-county, kept only
    # when it agrees on the county (the datasets come from different surveys and borders differ slightly).
    county = next((i for i, c in enumerate(d["counties"]) if _in_box(c["bbox"], x, y) and _contains(c["polys"], x, y)),
                  None)
    ward = next((w for w in d["wards"] if _in_box(w["bbox"], x, y) and _contains(w["polys"], x, y)), None)
    if county is None:
        if ward is None:
            return None
        county = ward["county"]
    if ward is None or ward["county"] != county:
        return Area(d["counties"][county]["name"], "", "")
    return Area(d["counties"][county]["name"], d["subcounties"][ward["sub"]]["name"], ward["name"])


def counties() -> list[str]:
    return sorted(c["name"] for c in _data()["counties"])


def counties_geojson() -> dict:
    """County outlines for the maps (cached by the API)."""
    d = _data()
    return {"type": "FeatureCollection", "attribution": d["source"], "features": [
        {"type": "Feature", "properties": {"name": c["name"]},
         "geometry": {"type": "MultiPolygon", "coordinates": c["polys"]}} for c in d["counties"]]}


def wards_geojson(county: str) -> dict:
    d = _data()
    idx = next((i for i, c in enumerate(d["counties"]) if c["name"].lower() == county.lower()), None)
    feats = [] if idx is None else [
        {"type": "Feature", "properties": {"name": w["name"], "subcounty": d["subcounties"][w["sub"]]["name"]},
         "geometry": {"type": "MultiPolygon", "coordinates": w["polys"]}} for w in d["wards"] if w["county"] == idx]
    return {"type": "FeatureCollection", "attribution": d["source"], "features": feats}

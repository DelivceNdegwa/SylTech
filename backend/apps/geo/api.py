"""Places for the maps: search ("Gachororo"), what's at a pin, and county / ward outlines.

Search and reverse lookups go to Photon (OpenStreetMap data, https://photon.komoot.io) through this server, so
browsers never talk to it directly: answers are cached (a day), limited to Kenya, and rate-limited per person.
Only the typed text or the pin's coordinates are sent; never who asked. County, sub-county and ward always come
from the offline map (apps.geo.kenya).
"""
from __future__ import annotations

import hashlib
import logging

import httpx
from django.core.cache import cache
from django.http import HttpResponse
from ninja import Field, Query, Schema
from ninja import Router as NinjaRouter

from apps.accounts.auth import jwt_auth, platform_auth
from apps.core.errors import ApiError
from apps.core.ratelimit import check_rate_limit

from . import kenya

log = logging.getLogger(__name__)
router = NinjaRouter(tags=["places"], auth=[jwt_auth, platform_auth])

PHOTON = "https://photon.komoot.io"
KENYA_BBOX = "33.9,-4.8,41.95,5.1"
TIMEOUT = httpx.Timeout(6.0, connect=3.0)
UA = {"User-Agent": "Syltech/1.0 (ISP management)"}
PLACE_TYPES = ("locality", "district", "city", "town", "village", "suburb", "neighbourhood", "county", "state")


class PlaceOut(Schema):
    name: str
    detail: str  # "Juja, Kiambu"
    latitude: float
    longitude: float
    county: str = ""
    subcounty: str = ""
    ward: str = ""


class SearchQuery(Schema):
    q: str = Field(min_length=2, max_length=80)


class PointQuery(Schema):
    lat: float = Field(ge=-5.5, le=5.5)
    lng: float = Field(ge=33.5, le=42.5)


def _photon(path: str, params: dict) -> list[dict]:
    try:
        res = httpx.get(PHOTON + path, params=params, headers=UA, timeout=TIMEOUT)
        res.raise_for_status()
        return res.json().get("features", [])
    except (httpx.HTTPError, ValueError) as exc:
        log.warning("place lookup failed: %s", exc)
        raise ApiError("Place search isn't answering right now. Tap the map or use your location instead.",
                       code="places_unavailable", status=503) from exc


def _area(lat: float, lng: float) -> dict:
    a = kenya.locate(lat, lng)
    return {"county": a.county, "subcounty": a.subcounty, "ward": a.ward} if a else {}


def _limit(request) -> None:
    check_rate_limit("geo", str(request.auth.pk), limit=60, window_seconds=60)


@router.get("/search", response=list[PlaceOut])
def search(request, params: Query[SearchQuery]):
    _limit(request)
    return places_for(params.q)


def places_for(text: str) -> list[dict]:
    """Places in Kenya matching `text`, cached a day (shared by the dashboard and the public site)."""
    q = " ".join(text.split())[:80]
    key = "geo:s:" + hashlib.sha1(q.lower().encode()).hexdigest()
    hit = cache.get(key)
    if hit is not None:
        return hit
    out, seen = [], set()
    for f in _photon("/api/", {"q": q, "bbox": KENYA_BBOX, "limit": 8, "lang": "en"}):
        p, (lng, lat) = f["properties"], f["geometry"]["coordinates"]
        name = p.get("name") or p.get("street") or ""
        detail = ", ".join(dict.fromkeys(x for x in (p.get("district") or p.get("locality"), p.get("city"),
                                                     p.get("county") or p.get("state")) if x and x != name))
        if not name or (name, detail) in seen or p.get("countrycode", "KE") != "KE":
            continue
        seen.add((name, detail))
        out.append({"name": name, "detail": detail, "latitude": round(lat, 5), "longitude": round(lng, 5),
                    **_area(lat, lng)})
    cache.set(key, out[:6], 86400)
    return out[:6]


@router.get("/reverse", response=PlaceOut)
def reverse(request, params: Query[PointQuery]):
    """What's at a pin: a neighbourhood name to suggest (editable), and the county, sub-county and ward."""
    lat, lng = round(params.lat, 4), round(params.lng, 4)  # ~11 m: nearby pins share a cached answer
    key = f"geo:r:{lat}:{lng}"
    hit = cache.get(key)
    if hit is not None:
        return hit
    _limit(request)
    area = _area(lat, lng)
    name = ""
    try:
        feats = _photon("/reverse", {"lat": lat, "lon": lng, "limit": 5, "radius": 2, "lang": "en"})
        for f in feats:
            p = f["properties"]
            name = (p.get("name") if p.get("type") in PLACE_TYPES else "") or p.get("locality") or p.get("district")
            if name:
                break
    except ApiError:
        pass  # the offline ward is still useful
    name = name or area.get("ward", "")
    out = {"name": name, "detail": ", ".join(x for x in (area.get("ward"), area.get("county")) if x and x != name),
           "latitude": params.lat, "longitude": params.lng, **area}
    cache.set(key, out, 86400)
    return out


def _geojson(key: str, build) -> HttpResponse:
    body = cache.get(key)
    if body is None:
        import orjson

        body = orjson.dumps(build())
        cache.set(key, body, 86400)
    res = HttpResponse(body, content_type="application/geo+json")
    res["Cache-Control"] = "private, max-age=86400"
    return res


@router.get("/counties.geojson")
def counties_geojson(request):
    return _geojson("geo:counties:v1", kenya.counties_geojson)


@router.get("/counties/{county}/wards.geojson")
def wards_geojson(request, county: str):
    if county.lower() not in {c.lower() for c in kenya.counties()}:
        raise ApiError("No such county.", code="not_found", status=404)
    return _geojson(f"geo:wards:v1:{county.lower()}", lambda: kenya.wards_geojson(county))


@router.get("/counties", response=list[str])
def counties(request):
    return kenya.counties()

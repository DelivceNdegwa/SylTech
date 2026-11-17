"""Build apps/geo/data/kenya.json: Kenya's counties, constituencies (sub-counties) and wards, for offline lookups.

Source: geoBoundaries (simplified), https://www.geoboundaries.org
  counties (ADM1): RCMRD / Africa GeoPortal, public domain
  constituencies (ADM2): IEBC, OCHA ROSEA, CC BY 3.0 IGO
  wards (ADM3): Benedict Aboki Omare and George Omare, CC BY 4.0
Usage: python scripts/build_kenya_geo.py ADM1.geojson ADM2.geojson ADM3.geojson
Each smaller area is assigned to the bigger one containing its interior point. Coordinates are rounded to 4
decimals (about 11 m), which is plenty for "which ward is this in".
"""
import json
import sys
from pathlib import Path


def rings(geom):
    polys = geom["coordinates"] if geom["type"] == "MultiPolygon" else [geom["coordinates"]]
    return [[[[round(x, 4), round(y, 4)] for x, y in ring] for ring in poly] for poly in polys]


def bbox(polys):
    xs = [p[0] for poly in polys for p in poly[0]]
    ys = [p[1] for poly in polys for p in poly[0]]
    return [min(xs), min(ys), max(xs), max(ys)]


def inside_ring(x, y, ring):
    hit = False
    j = len(ring) - 1
    for i in range(len(ring)):
        xi, yi = ring[i]
        xj, yj = ring[j]
        if (yi > y) != (yj > y) and x < (xj - xi) * (y - yi) / (yj - yi) + xi:
            hit = not hit
        j = i
    return hit


def contains(polys, x, y):
    return any(inside_ring(x, y, poly[0]) and not any(inside_ring(x, y, h) for h in poly[1:]) for poly in polys)


def interior_point(polys):
    """A point inside the biggest polygon: scan a horizontal line through its middle for an inside midpoint."""
    poly = max(polys, key=lambda p: len(p[0]))
    b = bbox([poly])
    for frac in (0.5, 0.4, 0.6, 0.3, 0.7, 0.2, 0.8):
        y = b[1] + (b[3] - b[1]) * frac
        xs = []
        ring = poly[0]
        for i in range(len(ring) - 1):
            (x1, y1), (x2, y2) = ring[i], ring[i + 1]
            if (y1 > y) != (y2 > y):
                xs.append(x1 + (y - y1) * (x2 - x1) / (y2 - y1))
        xs.sort()
        for a, c in zip(xs[::2], xs[1::2], strict=False):
            mx = (a + c) / 2
            if contains([poly], mx, y):
                return mx, y
    return (b[0] + b[2]) / 2, (b[1] + b[3]) / 2


def load(path):
    out = []
    for f in json.load(open(path))["features"]:
        polys = rings(f["geometry"])
        out.append({"name": f["properties"]["shapeName"].strip(), "polys": polys, "bbox": bbox(polys)})
    return out


def sample_points(polys, n=9):
    """Several points inside an area (a grid over its box, kept if inside), for a majority vote on its parent."""
    b = bbox(polys)
    pts = [interior_point(polys)]
    for i in range(1, 4):
        for j in range(1, 4):
            x, y = b[0] + (b[2] - b[0]) * i / 4, b[1] + (b[3] - b[1]) * j / 4
            if contains(polys, x, y):
                pts.append((x, y))
    return pts[:n + 1]


def parent_of(child, parents):
    """The parent containing most of the child's sample points (datasets from different sources don't share
    exact borders, so one point can land across a line)."""
    votes = {}
    for x, y in sample_points(child["polys"]):
        for i, p in enumerate(parents):
            b = p["bbox"]
            if b[0] <= x <= b[2] and b[1] <= y <= b[3] and contains(p["polys"], x, y):
                votes[i] = votes.get(i, 0) + 1
                break
    if votes:
        return max(votes, key=votes.get)
    x, y = interior_point(child["polys"])
    return min(range(len(parents)), key=lambda i: (x - (parents[i]["bbox"][0] + parents[i]["bbox"][2]) / 2) ** 2
               + (y - (parents[i]["bbox"][1] + parents[i]["bbox"][3]) / 2) ** 2)


def main(adm1, adm2, adm3):
    counties, subs, wards = load(adm1), load(adm2), load(adm3)
    for s in subs:
        s["county"] = parent_of(s, counties)
    for w in wards:
        w["sub"] = parent_of(w, subs)
        w["county"] = parent_of(w, counties)
    data = {
        "source": "geoBoundaries (RCMRD public domain; IEBC/OCHA CC BY 3.0 IGO; B. A. Omare & G. Omare CC BY 4.0)",
        "counties": [{"name": c["name"], "bbox": c["bbox"], "polys": c["polys"]} for c in counties],
        "subcounties": [{"name": s["name"], "county": s["county"], "bbox": s["bbox"]} for s in subs],
        "wards": [{"name": w["name"], "sub": w["sub"], "county": w["county"], "bbox": w["bbox"], "polys": w["polys"]}
                  for w in wards],
    }
    out = Path(__file__).resolve().parent.parent / "apps" / "geo" / "data" / "kenya.json"
    out.write_text(json.dumps(data, separators=(",", ":")))
    print(f"{out}: {len(counties)} counties, {len(subs)} sub-counties, {len(wards)} wards, {out.stat().st_size} bytes")


if __name__ == "__main__":
    main(*sys.argv[1:4])

"use client";

import { useEffect, useRef, useState } from "react";
import type { GeoJSONSource, Map as MlMap, Marker } from "maplibre-gl";
import "maplibre-gl/dist/maplibre-gl.css";
import { ClipboardPaste, Crosshair, MapPin } from "lucide-react";

import { PlaceSearch } from "@/components/place-search";
import { Alert, Button, TextField } from "@/components/ui";
import { areaLine, type Place, placeAt } from "@/lib/places";

/**
 * Put a pin where something is: search a place, use this phone's location (e.g. the installer standing at the
 * customer's door), tap the map, drag the pin, or paste coordinates. The place name is suggested from the pin
 * (editable) and the county / sub-county / ward line comes from Kenya's map. Controlled: every change goes to
 * `onChange`; saving is the caller's job.
 */
export type Spot = {
  lat: number | null; lng: number | null; area: string; reachKm?: number;
  county?: string; subcounty?: string; ward?: string;
};

const NAIROBI: [number, number] = [36.85, -1.25];
const STYLE = "https://tiles.openfreemap.org/styles/positron";

function circle([lng, lat]: [number, number], km: number): GeoJSON.Feature {
  const pts: [number, number][] = [];
  for (let i = 0; i <= 64; i++) {
    const a = (i / 64) * 2 * Math.PI;
    pts.push([lng + (km / (111 * Math.cos((lat * Math.PI) / 180))) * Math.cos(a), lat + (km / 111) * Math.sin(a)]);
  }
  return { type: "Feature", properties: {}, geometry: { type: "Polygon", coordinates: [pts] } };
}

/** "-1.2153, 36.8912" or "-1.2153 36.8912" (what Google Maps copies), inside Kenya. */
export function parseCoords(v: string): [number, number] | null {
  const m = v.match(/(-?\d+(?:\.\d+)?)\s*[, ]\s*(-?\d+(?:\.\d+)?)/);
  if (!m) return null;
  const lat = Number(m[1]), lng = Number(m[2]);
  return lat >= -5.5 && lat <= 5.5 && lng >= 33.5 && lng <= 42.5 ? [lng, lat] : null;
}

export function LocationPicker({ value, onChange, canEdit = true, areaLabel = "Place name", areaHint, reach = false,
  mapLabel = "Map: tap to place the pin", height = "h-72 sm:h-80" }: {
  value: Spot; onChange: (s: Spot) => void; canEdit?: boolean; areaLabel?: string; areaHint?: string;
  reach?: boolean; mapLabel?: string; height?: string;
}) {
  const box = useRef<HTMLDivElement>(null);
  const map = useRef<MlMap | null>(null);
  const pin = useRef<Marker | null>(null);
  const latest = useRef(value);
  latest.current = value;
  // The last name we filled in ourselves: replaced freely when the pin moves. A saved or typed name (a customer's
  // address, a router's area) is never overwritten.
  const suggested = useRef("");
  const [coords, setCoords] = useState("");
  const [err, setErr] = useState("");
  const [locating, setLocating] = useState(false);
  const [looking, setLooking] = useState(false);
  const point: [number, number] | null = value.lat !== null && value.lng !== null ? [value.lng, value.lat] : null;

  /** A new pin: show it at once, then ask what's there (name suggestion + county/ward). */
  async function setPin(p: [number, number], known?: Place) {
    const lng = Number(p[0].toFixed(5)), lat = Number(p[1].toFixed(5));
    const keepName = latest.current.area.trim() && latest.current.area !== suggested.current;
    onChange({ ...latest.current, lat, lng });
    setLooking(true);
    try {
      const place = known ?? await placeAt(lat, lng);
      const name = keepName ? latest.current.area : place.name;
      if (!keepName) suggested.current = place.name;
      onChange({ ...latest.current, lat, lng, area: name, county: place.county, subcounty: place.subcounty, ward: place.ward });
    } catch { /* the pin still counts; the server fills county/ward on save */ } finally { setLooking(false); }
  }

  function goTo(p: [number, number], known?: Place) {
    map.current?.flyTo({ center: p, zoom: 16 });
    void setPin(p, known);
  }

  useEffect(() => {
    let alive = true;
    (async () => {
      const ml = await import("maplibre-gl");
      if (!alive || !box.current) return;
      if (!ml.getWorkerUrl().includes("/vendor/")) ml.setWorkerUrl(`/vendor/maplibre-gl-worker-${ml.getVersion()}.mjs`);
      const m = new ml.Map({ container: box.current, style: STYLE, center: point ?? NAIROBI, zoom: point ? 15 : 10.5,
        attributionControl: { compact: true }, cooperativeGestures: true });
      map.current = m;
      m.addControl(new ml.NavigationControl({ showCompass: false }), "top-right");
      m.on("load", () => {
        m.addSource("reach", { type: "geojson", data: { type: "FeatureCollection", features: [] } });
        m.addLayer({ id: "reach-fill", type: "fill", source: "reach", paint: { "fill-color": "#0e9f9a", "fill-opacity": 0.12 } });
        m.addLayer({ id: "reach-edge", type: "line", source: "reach", paint: { "line-color": "#0e9f9a", "line-width": 1.5, "line-dasharray": [2, 2] } });
        draw(m);
        fitReach(m, false);
      });
      if (canEdit) m.on("click", (e: { lngLat: { lng: number; lat: number } }) => void setPin([e.lngLat.lng, e.lngLat.lat]));
    })();
    return () => { alive = false; map.current?.remove(); map.current = null; pin.current = null; };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  function draw(m: MlMap) {
    const src = m.getSource("reach") as GeoJSONSource | undefined;
    src?.setData({ type: "FeatureCollection", features: point && reach && value.reachKm ? [circle(point, value.reachKm)] : [] });
    if (!point) { pin.current?.remove(); pin.current = null; return; }
    void import("maplibre-gl").then((ml) => {
      if (!pin.current) {
        const marker = new ml.Marker({ color: "#ef5b3a", draggable: canEdit }).setLngLat(point).addTo(m);
        marker.on("dragend", () => { const p = marker.getLngLat(); void setPin([p.lng, p.lat]); });
        pin.current = marker;
      } else pin.current.setLngLat(point);
    });
  }
  useEffect(() => { if (map.current?.isStyleLoaded()) draw(map.current);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [value.lat, value.lng, value.reachKm]);

  // Editing the reach: zoom so the whole circle is in view (a 2 km reach is wider than a street-level view).
  function fitReach(m: MlMap, animate: boolean) {
    if (!reach || !point || !value.reachKm) return;
    const dLat = value.reachKm / 111, dLng = value.reachKm / (111 * Math.cos((point[1] * Math.PI) / 180));
    m.fitBounds([[point[0] - dLng, point[1] - dLat], [point[0] + dLng, point[1] + dLat]], { padding: 28, duration: animate ? 350 : 0, maxZoom: 16 });
  }
  useEffect(() => {
    const m = map.current; if (!m) return;
    const t = setTimeout(() => fitReach(m, true), 150);  // after the slider settles
    return () => clearTimeout(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [value.reachKm]);

  // a plain box, not a <form>: the picker sits inside other forms (adding a router)
  function goCoords() {
    const p = parseCoords(coords);
    if (p) { goTo(p); setCoords(""); } else setErr("Paste coordinates like -1.2153, 36.8912 (in Kenya).");
  }

  function useMine() {
    if (!navigator.geolocation) { setErr("This browser can't share its location."); return; }
    setLocating(true); setErr("");
    navigator.geolocation.getCurrentPosition(
      (pos) => {
        setLocating(false);
        const p = parseCoords(`${pos.coords.latitude}, ${pos.coords.longitude}`);
        if (!p) { setErr("That location is outside Kenya."); return; }
        if (pos.coords.accuracy > 150) setErr(`Your location is only accurate to about ${Math.round(pos.coords.accuracy)} m. Drag the pin to the exact spot if it's off.`);
        goTo(p);
      },
      () => { setLocating(false); setErr("Couldn't get your location. Allow location for this site, or search or tap the map instead."); },
      { enableHighAccuracy: true, timeout: 15000, maximumAge: 0 });
  }

  const where = areaLine(value);
  return (
    <div className="flex flex-col gap-3">
      {canEdit && (
        <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
          <PlaceSearch className="flex-1" onPick={(p) => goTo([p.longitude, p.latitude], p)} />
          <Button type="button" variant="secondary" className="h-10 shrink-0" loading={locating} onClick={useMine}>
            <Crosshair size={15} aria-hidden /> Use my location
          </Button>
        </div>
      )}
      <div className="relative overflow-hidden rounded-lg border border-line">
        <div ref={box} className={`${height} w-full bg-surface-2`} role="application" aria-label={mapLabel} />
        {canEdit && !point && (
          <p className="pointer-events-none absolute inset-x-0 bottom-3 mx-auto w-fit rounded-md bg-surface/95 px-3 py-1.5 text-xs text-ink-2 shadow">
            Search, use your location, or tap the map
          </p>
        )}
      </div>
      {err && <Alert tone="amber">{err}</Alert>}
      <p className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-ink-2" aria-live="polite">
        {point ? <>
          <span className="inline-flex items-center gap-1"><MapPin size={13} aria-hidden /> {looking ? "Finding the area…" : where || "Outside the county map"}</span>
          <span className="font-mono text-muted">{point[1].toFixed(5)}, {point[0].toFixed(5)}</span>
          {canEdit && <button type="button" className="text-muted underline-offset-2 hover:text-ink hover:underline"
            onClick={() => onChange({ ...value, lat: null, lng: null, county: "", subcounty: "", ward: "" })}>Remove pin</button>}
        </> : <span className="text-muted">No pin yet.</span>}
      </p>
      {canEdit && (
        <div className="grid gap-4 sm:grid-cols-2">
          <TextField label={areaLabel} placeholder="e.g. Gachororo" value={value.area} hint={areaHint}
            onChange={(e) => onChange({ ...value, area: e.target.value })} />
          {reach ? (
            <label className="flex flex-col gap-1.5">
              <span className="text-sm font-medium text-ink">Reach: <span className="font-mono">{(value.reachKm ?? 3).toFixed(1)} km</span></span>
              <input type="range" min={0.2} max={15} step={0.1} value={value.reachKm ?? 3}
                onChange={(e) => onChange({ ...value, reachKm: Number(e.target.value) })} className="accent-[var(--teal)]" aria-label="Reach in kilometres" />
              <span className="text-xs text-muted">How far customers can be and still get a signal (a hotspot is often under 1 km; a tower a few km).</span>
            </label>
          ) : (
            <div className="flex items-end gap-2">
              <TextField label="Or paste coordinates" placeholder="-1.2153, 36.8912" value={coords} className="flex-1"
                onChange={(e) => setCoords(e.target.value)}
                onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); goCoords(); } }} />
              <Button type="button" variant="ghost" className="mb-0.5" disabled={!coords.trim()} onClick={goCoords}><ClipboardPaste size={15} aria-hidden /> Go</Button>
            </div>
          )}
        </div>
      )}
    </div>
  );
}

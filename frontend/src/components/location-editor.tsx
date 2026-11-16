"use client";

import { useEffect, useRef, useState } from "react";
import type { GeoJSONSource, Map as MlMap, Marker } from "maplibre-gl";
import "maplibre-gl/dist/maplibre-gl.css";
import { Crosshair, MapPin } from "lucide-react";

import { Alert, Button, TextField } from "@/components/ui";
import { api, ApiError } from "@/lib/api";

/**
 * Where a router is and how far it reaches: tap the map or drag the pin, set the reach, save.
 * This is what puts the ISP on the public "Internet near you" map (only when they have a router
 * switched on and payments set up).
 */
type Props = {
  routerId: string; site: string; lat: number | null; lng: number | null; reachKm: number; canEdit: boolean;
  onSaved: () => void;
};

const KENYA: [number, number] = [36.95, -1.2];  // Nairobi area until a pin is set
const STYLE = "https://tiles.openfreemap.org/styles/positron";

function circle([lng, lat]: [number, number], km: number): GeoJSON.Feature {
  const pts: [number, number][] = [];
  for (let i = 0; i <= 64; i++) {
    const a = (i / 64) * 2 * Math.PI;
    const dLat = (km / 111) * Math.sin(a);
    const dLng = (km / (111 * Math.cos((lat * Math.PI) / 180))) * Math.cos(a);
    pts.push([lng + dLng, lat + dLat]);
  }
  return { type: "Feature", properties: {}, geometry: { type: "Polygon", coordinates: [pts] } };
}

/** "-1.2153, 36.8912" or "-1.2153 36.8912" (what Google Maps copies) */
function parseCoords(v: string): [number, number] | null {
  const m = v.match(/(-?\d+(?:\.\d+)?)\s*[, ]\s*(-?\d+(?:\.\d+)?)/);
  if (!m) return null;
  const lat = Number(m[1]), lng = Number(m[2]);
  return lat >= -5.5 && lat <= 5.5 && lng >= 33.5 && lng <= 42.5 ? [lng, lat] : null;
}

export function LocationEditor({ routerId, site, lat, lng, reachKm, canEdit, onSaved }: Props) {
  const box = useRef<HTMLDivElement>(null);
  const map = useRef<MlMap | null>(null);
  const pin = useRef<Marker | null>(null);
  const [point, setPoint] = useState<[number, number] | null>(lat !== null && lng !== null ? [lng, lat] : null);
  const [reach, setReach] = useState(reachKm || 3);
  const [area, setArea] = useState(site);
  const [coords, setCoords] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [saved, setSaved] = useState(false);
  const [locating, setLocating] = useState(false);
  // what's saved: starts as the router's values, then whatever this editor last saved
  const [base, setBase] = useState({ area: site, reach: reachKm || 3, lat, lng });
  const dirty = area.trim() !== base.area || reach !== base.reach || (point ? point[1] !== base.lat || point[0] !== base.lng : base.lat !== null);

  // the map, once
  useEffect(() => {
    let alive = true;
    (async () => {
      const ml = await import("maplibre-gl");
      if (!alive || !box.current) return;
      // the worker is served from public/ (see region-map.tsx and scripts/vendor-maplibre.mjs)
      if (!ml.getWorkerUrl().includes("/vendor/")) ml.setWorkerUrl(`/vendor/maplibre-gl-worker-${ml.getVersion()}.mjs`);
      const m = new ml.Map({ container: box.current, style: STYLE, center: point ?? KENYA, zoom: point ? 14 : 10.5,
        attributionControl: { compact: true }, cooperativeGestures: true });
      map.current = m;
      m.addControl(new ml.NavigationControl({ showCompass: false }), "top-right");
      m.on("load", () => {
        m.addSource("reach", { type: "geojson", data: { type: "FeatureCollection", features: [] } });
        m.addLayer({ id: "reach-fill", type: "fill", source: "reach", paint: { "fill-color": "#0e9f9a", "fill-opacity": 0.12 } });
        m.addLayer({ id: "reach-edge", type: "line", source: "reach", paint: { "line-color": "#0e9f9a", "line-width": 1.5, "line-dasharray": [2, 2] } });
        draw(m);
      });
      if (canEdit) m.on("click", (e: { lngLat: { lng: number; lat: number } }) => setPoint([e.lngLat.lng, e.lngLat.lat]));
    })();
    return () => { alive = false; map.current?.remove(); map.current = null; };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // pin + reach circle follow the state
  function draw(m: MlMap) {
    const src = m.getSource("reach") as GeoJSONSource | undefined;
    src?.setData({ type: "FeatureCollection", features: point ? [circle(point, reach)] : [] });
    if (!point) { pin.current?.remove(); pin.current = null; return; }
    import("maplibre-gl").then((ml) => {
      if (!pin.current) {
        const marker = new ml.Marker({ color: "#ef5b3a", draggable: canEdit }).setLngLat(point).addTo(m);
        marker.on("dragend", () => { const p = marker.getLngLat(); setPoint([p.lng, p.lat]); });
        pin.current = marker;
      } else {
        pin.current.setLngLat(point);
      }
    });
  }
  useEffect(() => { if (map.current?.isStyleLoaded()) draw(map.current);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [point, reach]);

  function goTo(p: [number, number]) {
    setPoint(p);
    map.current?.flyTo({ center: p, zoom: 15 });
  }

  function useMine() {
    if (!navigator.geolocation) { setErr("This browser can't share its location."); return; }
    setLocating(true); setErr("");
    navigator.geolocation.getCurrentPosition(
      (pos) => { setLocating(false); const p = parseCoords(`${pos.coords.latitude}, ${pos.coords.longitude}`); if (p) goTo(p); else setErr("That location is outside Kenya."); },
      () => { setLocating(false); setErr("Couldn't get your location. Allow location for this site, or tap the map instead."); },
      { enableHighAccuracy: true, timeout: 15000 });
  }

  async function save() {
    setBusy(true); setErr("");
    try {
      await api(`/routers/${routerId}`, { method: "PATCH", body: {
        site: area.trim(), reach_km: Math.round(reach * 10) / 10,
        ...(point ? { latitude: Number(point[1].toFixed(5)), longitude: Number(point[0].toFixed(5)) } : {}) } });
      setBase({ area: area.trim(), reach, lat: point ? point[1] : base.lat, lng: point ? point[0] : base.lng });
      setSaved(true); onSaved();
    } catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't save."); } finally { setBusy(false); }
  }

  return (
    <section className="panel overflow-hidden" aria-labelledby="loc-h">
      <div className="flex flex-wrap items-start justify-between gap-3 px-5 pt-4">
        <div>
          <h2 id="loc-h" className="font-medium">Location</h2>
          <p className="text-xs text-muted">{canEdit ? "Tap the map or drag the pin to where the router is, then set how far its signal reaches." : "Where this router is and how far it reaches."} Customers nearby find you on Syltech&rsquo;s map.</p>
        </div>
        {point && <span className="font-mono text-xs text-ink-2">{point[1].toFixed(5)}, {point[0].toFixed(5)}</span>}
      </div>
      <div ref={box} className="relative mt-3 h-72 w-full bg-surface-2 sm:h-80" role="application" aria-label="Map: tap to place the router" />
      {canEdit && (
        <div className="flex flex-col gap-4 px-5 py-4">
          {err && <Alert>{err}</Alert>}
          <div className="flex flex-wrap items-end gap-3">
            <Button type="button" variant="secondary" loading={locating} onClick={useMine}><Crosshair size={15} /> Use my location</Button>
            <form className="flex min-w-60 flex-1 items-end gap-2" onSubmit={(e) => { e.preventDefault(); const p = parseCoords(coords); if (p) { goTo(p); setCoords(""); } else setErr("Paste coordinates like -1.2153, 36.8912 (in Kenya)."); }}>
              <TextField label="Or paste coordinates" placeholder="-1.2153, 36.8912" value={coords} onChange={(e) => setCoords(e.target.value)} className="flex-1" />
              <Button type="submit" variant="ghost" className="mb-0.5" disabled={!coords.trim()}><MapPin size={15} /> Go</Button>
            </form>
          </div>
          <div className="grid gap-4 sm:grid-cols-2">
            <TextField label="Area name" placeholder="e.g. Kahawa West" value={area} onChange={(e) => setArea(e.target.value)} hint="Shown to customers and used to group outages by area." />
            <label className="flex flex-col gap-1.5">
              <span className="text-sm font-medium text-ink">Reach: <span className="font-mono">{reach.toFixed(1)} km</span></span>
              <input type="range" min={0.2} max={15} step={0.1} value={reach} onChange={(e) => setReach(Number(e.target.value))} className="accent-[var(--teal)]" aria-label="Reach in kilometres" />
              <span className="text-xs text-muted">How far customers can be and still get a signal (a hotspot is often under 1 km; a tower with sector antennas a few km).</span>
            </label>
          </div>
          <div className="flex items-center gap-3">
            <Button onClick={save} loading={busy} disabled={!dirty}>Save location</Button>
            {saved && !dirty && <span className="text-sm text-ink-2">Saved.</span>}
            {!point && <span className="text-sm text-muted">No pin yet: this router isn&rsquo;t on the map.</span>}
          </div>
        </div>
      )}
    </section>
  );
}

"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import type { GeoJSONSource, LngLatBoundsLike, Map as MlMap, Popup } from "maplibre-gl";
import "maplibre-gl/dist/maplibre-gl.css";
import { ChevronRight } from "lucide-react";

import { cx, Spinner } from "@/components/ui";
import { api } from "@/lib/api";
import { onThemeChange, themeColors } from "@/lib/places";

/**
 * Where the network is, in three steps: Kenya by county → wards inside a county → each router (and customer) at its
 * exact spot. Shading = how many routers an area has; a red edge = something is down there. Picking an area on the
 * map or in the list filters whatever sits next to it (the network list, the stats).
 *
 * Outlines come from our own server (Kenya's county and ward map), streets and place names from OpenStreetMap,
 * all drawn in the dashboard's colours so it fits every theme.
 */
export type AreaRow = { name: string; routers: number; online: number; down: number; setup: number; isps: number; customers: number };
export type Pin = { id: string; name: string; site: string; ward: string; state: "online" | "down" | "setup" | "off"; latitude: number; longitude: number; reach_km: number; isp?: string };

/** A router's reach as a circle (64 points), for the coverage layer. */
function reachCircle(p: Pin): GeoJSON.Feature {
  const pts: [number, number][] = [];
  for (let i = 0; i <= 64; i++) {
    const a = (i / 64) * 2 * Math.PI;
    pts.push([p.longitude + (p.reach_km / (111 * Math.cos((p.latitude * Math.PI) / 180))) * Math.cos(a), p.latitude + (p.reach_km / 111) * Math.sin(a)]);
  }
  return { type: "Feature", properties: { state: p.state }, geometry: { type: "Polygon", coordinates: [pts] } };
}
type Home = { id: string; name: string; ward: string; latitude: number; longitude: number };
export type MapData = { level: "county" | "ward"; county: string; areas: AreaRow[]; routers: Pin[]; customers: Home[]; unlocated_routers: number };

const KENYA: LngLatBoundsLike = [[33.9, -4.75], [41.95, 5.05]];
const TILES = "https://tiles.openfreemap.org/planet";
const GLYPHS = "https://tiles.openfreemap.org/fonts/{fontstack}/{range}.pbf";
const STATE_WORD = { online: "Online", down: "Down", setup: "Not connected yet", off: "Switched off" };

function boundsOf(geom: GeoJSON.Geometry): LngLatBoundsLike {
  let [x0, y0, x1, y1] = [180, 90, -180, -90];
  const walk = (c: unknown): void => {
    if (typeof (c as number[])[0] === "number") {
      const [x, y] = c as number[];
      x0 = Math.min(x0, x); y0 = Math.min(y0, y); x1 = Math.max(x1, x); y1 = Math.max(y1, y);
    } else (c as unknown[]).forEach(walk);
  };
  walk((geom as GeoJSON.MultiPolygon).coordinates);
  return [[x0, y0], [x1, y1]];
}

/** A label point for each area: the middle of its biggest ring's box (good enough for county/ward names). */
function labels(fc: GeoJSON.FeatureCollection): GeoJSON.FeatureCollection {
  return { type: "FeatureCollection", features: fc.features.map((f) => {
    const polys = (f.geometry as GeoJSON.MultiPolygon).coordinates;
    const ring = polys.reduce((a, p) => (p[0].length > a.length ? p[0] : a), polys[0][0]);
    const xs = ring.map((p) => p[0]), ys = ring.map((p) => p[1]);
    return { type: "Feature", properties: f.properties, geometry: { type: "Point",
      coordinates: [(Math.min(...xs) + Math.max(...xs)) / 2, (Math.min(...ys) + Math.max(...ys)) / 2] } };
  }) };
}

const EMPTY: GeoJSON.FeatureCollection = { type: "FeatureCollection", features: [] };

export function AreaMap({ endpoint, county, ward, onCounty, onWard, routerHref, height = "h-[420px]", title = "Where your network is" }: {
  endpoint: string; county: string; ward: string; onCounty: (c: string) => void; onWard: (w: string) => void;
  routerHref?: (id: string) => string; height?: string; title?: string;
}) {
  const box = useRef<HTMLDivElement>(null);
  const map = useRef<MlMap | null>(null);
  const popup = useRef<Popup | null>(null);
  const fitted = useRef(false);  // the first view was fitted to the pins
  const wasCounty = useRef("");  // so "Kenya" in the breadcrumb zooms out, but loading the outlines doesn't
  const [ready, setReady] = useState(false);
  const [data, setData] = useState<MapData | null>(null);
  const [counties, setCounties] = useState<GeoJSON.FeatureCollection | null>(null);
  const [wards, setWards] = useState<GeoJSON.FeatureCollection | null>(null);
  const cb = useRef({ onCounty, onWard, routerHref });
  cb.current = { onCounty, onWard, routerHref };

  // data: totals per area + pins (refreshed every minute), outlines (cached by the browser for a day)
  useEffect(() => {
    let alive = true;
    const load = () => api<MapData>(`${endpoint}?county=${encodeURIComponent(county)}`).then((d) => alive && setData(d)).catch(() => {});
    void load();
    const t = setInterval(load, 60_000);
    return () => { alive = false; clearInterval(t); };
  }, [endpoint, county]);
  useEffect(() => { void api<GeoJSON.FeatureCollection>("/geo/counties.geojson").then(setCounties).catch(() => {}); }, []);
  useEffect(() => {
    if (!county) { setWards(null); return; }
    let alive = true;
    void api<GeoJSON.FeatureCollection>(`/geo/counties/${encodeURIComponent(county)}/wards.geojson`).then((w) => alive && setWards(w)).catch(() => {});
    return () => { alive = false; };
  }, [county]);

  // the map, once
  useEffect(() => {
    let alive = true;
    (async () => {
      const ml = await import("maplibre-gl");
      if (!alive || !box.current) return;
      if (!ml.getWorkerUrl().includes("/vendor/")) ml.setWorkerUrl(`/vendor/maplibre-gl-worker-${ml.getVersion()}.mjs`);
      const C = themeColors();
      const m = new ml.Map({
        container: box.current, bounds: KENYA, fitBoundsOptions: { padding: 16 }, attributionControl: { compact: true },
        cooperativeGestures: true, dragRotate: false, pitchWithRotate: false,
        style: {
          version: 8, glyphs: GLYPHS,
          sources: {
            osm: { type: "vector", url: TILES, attribution: "© OpenStreetMap · areas: geoBoundaries (IEBC, RCMRD, Omare)" },
            areas: { type: "geojson", data: EMPTY, promoteId: "name" },
            labels: { type: "geojson", data: EMPTY },
            routers: { type: "geojson", data: EMPTY },
            reach: { type: "geojson", data: EMPTY },
            homes: { type: "geojson", data: EMPTY },
          },
          layers: [
            { id: "bg", type: "background", paint: { "background-color": C.surface2 } },
            { id: "water", type: "fill", source: "osm", "source-layer": "water", paint: { "fill-color": C.line } },
            { id: "area-fill", type: "fill", source: "areas", paint: {
              "fill-color": C.accent,
              "fill-opacity": ["case", ["boolean", ["feature-state", "picked"], false], 0.34,
                ["interpolate", ["linear"], ["coalesce", ["feature-state", "routers"], 0], 0, 0.02, 1, 0.12, 10, 0.26]] } },
            { id: "roads", type: "line", source: "osm", "source-layer": "transportation", minzoom: 9,
              filter: ["in", ["get", "class"], ["literal", ["motorway", "trunk", "primary", "secondary", "tertiary", "minor"]]],
              paint: { "line-color": C.lineStrong, "line-width": ["interpolate", ["linear"], ["zoom"], 9, 0.4, 15, 2.2] } },
            { id: "area-line", type: "line", source: "areas", paint: {
              "line-color": ["case", [">", ["coalesce", ["feature-state", "down"], 0], 0], C.red, C.muted],
              "line-width": ["case", [">", ["coalesce", ["feature-state", "down"], 0], 0], 1.6, 0.6] } },
            { id: "places", type: "symbol", source: "osm", "source-layer": "place", minzoom: 10,
              filter: ["in", ["get", "class"], ["literal", ["suburb", "neighbourhood", "village", "town", "city", "hamlet", "locality"]]],
              layout: { "text-field": ["get", "name"], "text-font": ["Noto Sans Regular"], "text-size": 11 },
              paint: { "text-color": C.muted, "text-halo-color": C.surface2, "text-halo-width": 1.2 } },
            { id: "area-label", type: "symbol", source: "labels", maxzoom: 12,
              layout: { "text-field": ["get", "name"], "text-font": ["Noto Sans Regular"], "text-size": 11.5, "text-allow-overlap": false },
              paint: { "text-color": C.ink2, "text-halo-color": C.surface2, "text-halo-width": 1.4 } },
            // how far each router's signal reaches (set on the router): shown once you're inside a county
            { id: "reach-fill", type: "fill", source: "reach", minzoom: 8, paint: {
              "fill-color": ["match", ["get", "state"], "down", C.red, C.accent], "fill-opacity": 0.1 } },
            { id: "reach-edge", type: "line", source: "reach", minzoom: 8, paint: {
              "line-color": ["match", ["get", "state"], "down", C.red, C.accent], "line-width": 1, "line-dasharray": [2, 2], "line-opacity": 0.7 } },
            { id: "homes", type: "circle", source: "homes", minzoom: 9, paint: {
              "circle-radius": ["interpolate", ["linear"], ["zoom"], 9, 1.6, 15, 4], "circle-color": C.home,
              "circle-opacity": 0.85, "circle-stroke-width": 0.6, "circle-stroke-color": C.surface } },
            { id: "routers", type: "circle", source: "routers", paint: {
              "circle-radius": ["interpolate", ["linear"], ["zoom"], 5, 3.5, 12, 6.5, 16, 9],
              "circle-color": ["match", ["get", "state"], "online", C.green, "down", C.red, "setup", C.amber, C.off],
              "circle-stroke-width": 1.5, "circle-stroke-color": C.surface } },
          ],
        },
      });
      map.current = m;
      m.addControl(new ml.NavigationControl({ showCompass: false }), "top-right");
      popup.current = new ml.Popup({ closeButton: false, closeOnClick: false, offset: 10, className: "area-popup" });
      m.on("load", () => alive && setReady(true));
      // clicks: a router pin opens it; an area drills in (county) or filters (ward)
      m.on("click", (e) => {
        const hit = m.queryRenderedFeatures(e.point, { layers: ["routers"] })[0];
        if (hit && cb.current.routerHref) { window.location.assign(cb.current.routerHref(String(hit.properties.id))); return; }
        const area = m.queryRenderedFeatures(e.point, { layers: ["area-fill"] })[0];
        if (!area) return;
        const name = String(area.properties.name);
        if (m.getSource("areas") && (m.getSource("areas") as GeoJSONSource & { _level?: string })._level === "ward") cb.current.onWard(name);
        else cb.current.onCounty(name);
      });
      const hover = (e: { point: { x: number; y: number }; lngLat: { lng: number; lat: number } }) => {
        const pinHit = m.queryRenderedFeatures([e.point.x, e.point.y], { layers: ["routers"] })[0];
        const areaHit = m.queryRenderedFeatures([e.point.x, e.point.y], { layers: ["area-fill"] })[0];
        m.getCanvas().style.cursor = pinHit || areaHit ? "pointer" : "";
        const el = document.createElement("div");
        const head = el.appendChild(document.createElement("strong"));
        const sub = el.appendChild(document.createElement("span"));
        if (pinHit) {
          const p = pinHit.properties as Record<string, string>;
          head.textContent = p.name;
          sub.textContent = [STATE_WORD[p.state as keyof typeof STATE_WORD], p.isp, p.site || p.ward].filter(Boolean).join(" · ");
        } else if (areaHit) {
          const s = m.getFeatureState({ source: "areas", id: areaHit.properties.name }) as Partial<AreaRow>;
          head.textContent = String(areaHit.properties.name);
          sub.textContent = s.routers || s.customers
            ? [`${s.routers ?? 0} router${s.routers === 1 ? "" : "s"}`, s.down ? `${s.down} down` : "", s.customers ? `${s.customers} customers pinned` : ""].filter(Boolean).join(" · ")
            : "Nothing here yet";
        } else { popup.current?.remove(); return; }
        popup.current?.setLngLat(e.lngLat).setDOMContent(el).addTo(m);
      };
      m.on("mousemove", hover);
      m.on("mouseout", () => popup.current?.remove());
    })();
    return () => { alive = false; popup.current?.remove(); map.current?.remove(); map.current = null; };
  }, []);

  // recolour on theme change
  useEffect(() => onThemeChange(() => {
    const m = map.current; if (!m?.isStyleLoaded()) return;
    const C = themeColors();
    m.setPaintProperty("bg", "background-color", C.surface2);
    m.setPaintProperty("water", "fill-color", C.line);
    m.setPaintProperty("roads", "line-color", C.lineStrong);
    for (const l of ["places", "area-label"]) m.setPaintProperty(l, "text-halo-color", C.surface2);
    m.setPaintProperty("places", "text-color", C.muted);
    m.setPaintProperty("area-label", "text-color", C.ink2);
  }), []);

  // outlines for the current level
  const shapes = county ? wards : counties;
  useEffect(() => {
    const m = map.current; if (!ready || !m || !shapes) return;
    const src = m.getSource("areas") as GeoJSONSource & { _level?: string };
    src._level = county ? "ward" : "county";
    m.removeFeatureState({ source: "areas" });
    src.setData(shapes);
    (m.getSource("labels") as GeoJSONSource).setData(labels(shapes));
    if (county && counties) {
      const f = counties.features.find((x) => x.properties?.name === county);
      if (f) m.fitBounds(boundsOf(f.geometry), { padding: 24, duration: 700 });
    } else if (wasCounty.current || !fitted.current) m.fitBounds(KENYA, { padding: 16, duration: 700 });
    wasCounty.current = county;
  }, [ready, shapes, county, counties]);

  // totals + pins
  useEffect(() => {
    const m = map.current; if (!ready || !m || !data || !shapes) return;
    for (const a of data.areas) m.setFeatureState({ source: "areas", id: a.name }, { ...a, picked: false });
    if (ward) m.setFeatureState({ source: "areas", id: ward }, { picked: true });
    const pts = <T extends { latitude: number; longitude: number }>(rows: T[]): GeoJSON.FeatureCollection => ({
      type: "FeatureCollection", features: rows.map((r) => ({ type: "Feature", properties: r, geometry: { type: "Point", coordinates: [r.longitude, r.latitude] } })) });
    (m.getSource("routers") as GeoJSONSource).setData(pts(data.routers));
    (m.getSource("reach") as GeoJSONSource).setData({ type: "FeatureCollection",
      features: data.routers.filter((r) => r.state !== "off" && r.reach_km > 0).map(reachCircle) });
    (m.getSource("homes") as GeoJSONSource).setData(pts(data.customers));
  }, [ready, data, shapes, ward]);

  // First view: fitted to the routers (and pinned customers), not the whole of Kenya. Spread over many counties
  // it stays wide; one area or one router opens close up. Only once, so it never fights the person's own zooming.
  useEffect(() => {
    const m = map.current; if (!ready || !m || !data || county || fitted.current) return;
    const pts = [...data.routers.map((r) => [r.longitude, r.latitude, r.reach_km] as const), ...data.customers.map((c) => [c.longitude, c.latitude, 0.3] as const)];
    if (!pts.length) return;
    fitted.current = true;
    const pad = (km: number) => km / 111;
    const xs = pts.flatMap(([x, , k]) => [x - pad(k), x + pad(k)]), ys = pts.flatMap(([, y, k]) => [y - pad(k), y + pad(k)]);
    m.fitBounds([[Math.min(...xs), Math.min(...ys)], [Math.max(...xs), Math.max(...ys)]], { padding: 40, maxZoom: 14, duration: 0 });
  }, [ready, data, county]);

  // zoom to a picked ward
  useEffect(() => {
    const m = map.current; if (!ready || !m || !ward || !wards) return;
    const f = wards.features.find((x) => x.properties?.name === ward);
    if (f) m.fitBounds(boundsOf(f.geometry), { padding: 40, maxZoom: 15, duration: 600 });
  }, [ready, ward, wards]);

  const rows = useMemo(() => [...(data?.areas ?? [])].sort((a, b) => b.down - a.down || b.routers - a.routers || b.customers - a.customers), [data]);
  const showCustomers = (data?.customers.length ?? 0) > 0 || rows.some((r) => r.customers);

  return (
    <section className="area-map panel overflow-hidden" aria-label={title}>
      <div className="flex flex-wrap items-center justify-between gap-3 border-b border-line px-5 py-3">
        <nav aria-label="Area" className="flex flex-wrap items-center gap-1 text-sm">
          <button className={cx("rounded px-1.5 py-0.5", county ? "text-ink-2 hover:text-ink" : "font-medium text-ink")} onClick={() => { onWard(""); onCounty(""); }}>Kenya</button>
          {county && <><ChevronRight size={14} className="text-muted" aria-hidden />
            <button className={cx("rounded px-1.5 py-0.5", ward ? "text-ink-2 hover:text-ink" : "font-medium text-ink")} onClick={() => onWard("")}>{county} County</button></>}
          {ward && <><ChevronRight size={14} className="text-muted" aria-hidden /><span className="px-1.5 py-0.5 font-medium text-ink">{ward} ward</span></>}
        </nav>
        <ul className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-ink-2" aria-label="Legend">
          <li className="flex items-center gap-1.5"><span className="size-2.5 rounded-full bg-led-green" />Online</li>
          <li className="flex items-center gap-1.5"><span className="size-2.5 rounded-full bg-led-red" />Down</li>
          <li className="flex items-center gap-1.5"><span className="size-2.5 rounded-full bg-led-amber" />Not connected</li>
          {showCustomers && <li className="flex items-center gap-1.5"><span className="size-2 rounded-full bg-[#5aa9e6]" />Customers</li>}
          {county && <li className="flex items-center gap-1.5"><span className="size-3 rounded-full border border-dashed border-[#0e9f9a] bg-[#0e9f9a]/15" />Reach</li>}
        </ul>
      </div>
      <div className="grid lg:grid-cols-[minmax(0,1fr)_280px]">
        <div className="relative">
          <div ref={box} className={cx(height, "w-full bg-surface-2")} role="application"
            aria-label={county ? `Map of ${county} County. Pick a ward to filter.` : "Map of Kenya. Pick a county to see its wards."} />
          {!ready && <div className="absolute inset-0 grid place-items-center"><Spinner label="Loading the map" /></div>}
          {data && data.unlocated_routers > 0 && (
            <p className="absolute bottom-2 left-2 rounded-md bg-surface/95 px-2.5 py-1 text-xs text-ink-2 shadow">
              {data.unlocated_routers} router{data.unlocated_routers === 1 ? " has" : "s have"} no pin yet
            </p>
          )}
        </div>
        <div className="max-h-[420px] overflow-auto border-t border-line lg:border-l lg:border-t-0">
          <p className="sticky top-0 bg-surface px-4 py-2 text-xs text-muted">{county ? "Wards" : "Counties"} with routers{showCustomers ? " or customers" : ""}</p>
          {!data ? <div className="px-4 py-3"><Spinner label="Loading" /></div> : rows.length === 0 ? (
            <p className="px-4 py-3 text-sm text-ink-2">Nothing pinned {county ? "in this county" : "yet"}.</p>
          ) : (
            <ul className="divide-y divide-line">
              {rows.map((a) => {
                const picked = county ? a.name === ward : false;
                return (
                  <li key={a.name}>
                    <button onClick={() => (county ? onWard(picked ? "" : a.name) : onCounty(a.name))} aria-pressed={picked}
                      className={cx("flex w-full items-center justify-between gap-3 px-4 py-2 text-left text-sm hover:bg-surface-2", picked && "bg-surface-2")}>
                      <span className="min-w-0">
                        <span className="block truncate text-ink">{a.name}</span>
                        <span className="block text-xs text-muted">
                          {[a.routers ? `${a.routers} router${a.routers === 1 ? "" : "s"}` : "", a.isps > 1 ? `${a.isps} ISPs` : "", a.customers ? `${a.customers} customer${a.customers === 1 ? "" : "s"}` : ""].filter(Boolean).join(" · ")}
                        </span>
                      </span>
                      {a.down > 0 ? <span className="shrink-0 text-xs text-danger-ink">{a.down} down</span>
                        : a.routers > 0 ? <span className="shrink-0 text-xs text-ink-2">{a.online}/{a.routers} up</span> : null}
                    </button>
                  </li>
                );
              })}
            </ul>
          )}
        </div>
      </div>
    </section>
  );
}

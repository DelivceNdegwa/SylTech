"use client";

import { useEffect, useRef, useState } from "react";
import type { GeoJSONSource, Map as MlMap, Marker, StyleSpecification } from "maplibre-gl";
import "maplibre-gl/dist/maplibre-gl.css";

import { MapLoader } from "@/components/map-loader";
import { currentTheme, useTheme } from "@/components/site-theme";

/**
 * "Clay streets": the visitor's real neighbourhood (OpenStreetMap via MapLibre) rendered as soft clay
 * models, with the network drawn over it. Coral = a provider's site, teal = its reach and signal,
 * sun = homes online, violet = you. See DESIGN.md.
 *
 * Light by design: no models or textures (vector tiles only), animation updates a few paint
 * properties on a timer (never rebuilds data), and everything pauses when the map is off-screen,
 * the tab is hidden, or the visitor prefers reduced motion.
 */

export type Site = { id: string; lat: number; lng: number; reachKm: number; label: string; sub?: string; online?: boolean };
type LngLat = [number, number];

const LIGHT = { paper: "#f1e8da", clay: "#fbf4ea", clayTop: "#fffdf8", road: "#ffffff", roadEdge: "#d8c9b2",
  park: "#bfe2c3", water: "#8fcbe4", label: "#4a4560", coral: "#ef5b3a", signal: "#0e9f9a", sun: "#f5b83d", violet: "#6b4cf0", reach: 0.045 };
// The same clay town after dark: buildings catch a little light, signal glows a touch brighter.
const DARK: typeof LIGHT = { paper: "#1a1722", clay: "#2a2637", clayTop: "#433c58", road: "#4a4459", roadEdge: "#100e16",
  park: "#1d3a2e", water: "#1a3b50", label: "#c0b8cb", coral: "#ef5b3a", signal: "#19c2bb", sun: "#f5b83d", violet: "#7458f5", reach: 0.07 };
type Palette = typeof LIGHT;
const C = LIGHT; // marker colours, the same in both themes

/** Paint values that change with the theme, as [layer, property, value]. */
function themed(P: Palette): [string, string, unknown][] {
  return [
    ["bg", "background-color", P.paper],
    ["park", "fill-color", P.park], ["park2", "fill-color", P.park],
    ["water", "fill-color", P.water], ["river", "line-color", P.water],
    ["road-edge", "line-color", P.roadEdge], ["road", "line-color", P.road],
    ["reach-fill", "fill-color", P.signal], ["reach-fill", "fill-opacity", P.reach], ["reach-edge", "line-color", P.signal], ["signal", "line-color", P.signal],
    ["buildings", "fill-extrusion-color", ["interpolate", ["linear"], ["coalesce", ["get", "render_height"], 6], 0, P.clay, 30, P.clayTop]],
    ["homes", "circle-stroke-color", P === DARK ? P.paper : "#ffffff"],
    ["places", "text-color", P.label], ["places", "text-halo-color", P.paper],
  ];
}

const TILES = "https://tiles.openfreemap.org/planet";
const EMPTY: GeoJSON.FeatureCollection = { type: "FeatureCollection", features: [] };
const GLYPHS = "https://tiles.openfreemap.org/fonts/{fontstack}/{range}.pbf";

function clayStyle(P: Palette): StyleSpecification {
  const style: StyleSpecification = {
    version: 8,
    glyphs: GLYPHS,
    sources: {
      omt: { type: "vector", url: TILES, attribution: "© OpenStreetMap contributors · OpenFreeMap" },
      reach: { type: "geojson", data: EMPTY },
      links: { type: "geojson", data: EMPTY },
      homes: { type: "geojson", data: EMPTY },
    },
    light: { anchor: "viewport", color: "#ffffff", intensity: 0.32, position: [1.4, 210, 40] },
    layers: [
      { id: "bg", type: "background", paint: { "background-color": C.paper } },
      { id: "park", type: "fill", source: "omt", "source-layer": "landcover", filter: ["in", ["get", "class"], ["literal", ["grass", "wood", "farmland"]]],
        paint: { "fill-color": C.park, "fill-opacity": 0.7 } },
      { id: "park2", type: "fill", source: "omt", "source-layer": "park", paint: { "fill-color": C.park, "fill-opacity": 0.8 } },
      { id: "water", type: "fill", source: "omt", "source-layer": "water", paint: { "fill-color": C.water } },
      { id: "river", type: "line", source: "omt", "source-layer": "waterway", paint: { "line-color": C.water, "line-width": 2 } },
      { id: "road-edge", type: "line", source: "omt", "source-layer": "transportation", filter: ["!=", ["get", "class"], "path"],
        layout: { "line-cap": "round", "line-join": "round" },
        paint: { "line-color": C.roadEdge, "line-width": ["interpolate", ["linear"], ["zoom"], 12, 1.5, 16, ["match", ["get", "class"], ["motorway", "trunk", "primary"], 16, ["secondary", "tertiary"], 11, 7]] } },
      { id: "road", type: "line", source: "omt", "source-layer": "transportation", filter: ["!=", ["get", "class"], "path"],
        layout: { "line-cap": "round", "line-join": "round" },
        paint: { "line-color": C.road, "line-width": ["interpolate", ["linear"], ["zoom"], 12, 0.8, 16, ["match", ["get", "class"], ["motorway", "trunk", "primary"], 12, ["secondary", "tertiary"], 8, 5]] } },
      { id: "reach-fill", type: "fill", source: "reach", paint: { "fill-color": C.signal, "fill-opacity": 0.045 } },
      { id: "reach-edge", type: "line", source: "reach", paint: { "line-color": C.signal, "line-width": 1.5, "line-opacity": 0.55, "line-dasharray": [2, 2] } },
      { id: "signal", type: "line", source: "links", layout: { "line-cap": "round" },
        paint: { "line-color": C.signal, "line-width": 2.2, "line-opacity": 0.85, "line-dasharray": [0, 4, 3] } },
      { id: "buildings", type: "fill-extrusion", source: "omt", "source-layer": "building", minzoom: 13,
        paint: {
          "fill-extrusion-color": ["interpolate", ["linear"], ["coalesce", ["get", "render_height"], 6], 0, C.clay, 30, C.clayTop],
          "fill-extrusion-height": ["max", ["coalesce", ["get", "render_height"], 6], 4],
          "fill-extrusion-base": ["coalesce", ["get", "render_min_height"], 0],
          "fill-extrusion-opacity": 0.96,
        } },
      { id: "homes", type: "circle", source: "homes",
        paint: { "circle-color": C.sun, "circle-radius": ["interpolate", ["linear"], ["zoom"], 12, 3.5, 16, 8], "circle-stroke-color": "#fff",
          "circle-stroke-width": 1.5, "circle-opacity": 0.95, "circle-stroke-opacity": 0.95 } },
      { id: "places", type: "symbol", source: "omt", "source-layer": "place",
        filter: ["in", ["get", "class"], ["literal", ["suburb", "neighbourhood", "town", "village", "quarter"]]],
        layout: { "text-field": ["coalesce", ["get", "name:en"], ["get", "name"]], "text-font": ["Noto Sans Regular"], "text-size": 13,
          "text-letter-spacing": 0.02, "text-max-width": 8 },
        paint: { "text-color": C.label, "text-halo-color": C.paper, "text-halo-width": 1.6 } },
    ],
  };
  // apply the palette over the light defaults written above
  for (const [id, prop, v] of themed(P)) {
    const l = style.layers.find((x) => x.id === id) as { paint?: Record<string, unknown> } | undefined;
    if (l) l.paint = { ...l.paint, [prop]: v };
  }
  return style;
}

// --- geometry helpers ------------------------------------------------------------------------------

function circle([lng, lat]: LngLat, km: number, steps = 64): LngLat[] {
  const out: LngLat[] = [];
  const dLat = km / 111.32;
  const dLng = km / (111.32 * Math.cos((lat * Math.PI) / 180));
  for (let i = 0; i <= steps; i++) {
    const a = (i / steps) * 2 * Math.PI;
    out.push([lng + dLng * Math.cos(a), lat + dLat * Math.sin(a)]);
  }
  return out;
}

/** Deterministic pseudo-random homes around a site (same every visit: nothing flickers or "reshuffles"). */
function homesFor(site: Site, n: number) {
  let seed = Math.abs(Math.round(site.lat * 1e5) * 31 + Math.round(site.lng * 1e5));
  const rnd = () => ((seed = (seed * 1664525 + 1013904223) % 4294967296) / 4294967296);
  const pts: { at: LngLat; phase: number }[] = [];
  for (let i = 0; i < n; i++) {
    const r = Math.sqrt(rnd()) * site.reachKm * 0.85;
    const a = rnd() * Math.PI * 2;
    pts.push({
      at: [site.lng + (r / (111.32 * Math.cos((site.lat * Math.PI) / 180))) * Math.cos(a), site.lat + (r / 111.32) * Math.sin(a)],
      phase: rnd(),
    });
  }
  return pts;
}

function overlays(sites: Site[]) {
  const reach = { type: "FeatureCollection", features: sites.map((s) => ({ type: "Feature", properties: {}, geometry: { type: "Polygon", coordinates: [circle([s.lng, s.lat], s.reachKm)] } })) };
  const homes: GeoJSON.Feature[] = [];
  const links: GeoJSON.Feature[] = [];
  for (const s of sites) {
    for (const h of homesFor(s, 14)) {
      homes.push({ type: "Feature", properties: { phase: h.phase }, geometry: { type: "Point", coordinates: h.at } });
      links.push({ type: "Feature", properties: {}, geometry: { type: "LineString", coordinates: [[s.lng, s.lat], h.at] } });
    }
  }
  return { reach, homes: { type: "FeatureCollection", features: homes }, links: { type: "FeatureCollection", features: links } };
}

// Marching-dash frames for the "signal" lines (MapLibre's recommended way to animate a dashed line).
const DASHES = [[0, 4, 3], [0.5, 4, 2.5], [1, 4, 2], [1.5, 4, 1.5], [2, 4, 1], [2.5, 4, 0.5], [3, 4, 0], [0, 0.5, 3, 3.5], [0, 1, 3, 3], [0, 1.5, 3, 2.5],
  [0, 2, 3, 2], [0, 2.5, 3, 1.5], [0, 3, 3, 1], [0, 3.5, 3, 0.5]];

function node(tag: string, style: Partial<CSSStyleDeclaration>, className = "") {
  const el = document.createElement(tag);
  if (className) el.className = className;
  Object.assign(el.style, style);
  return el;
}

const WIFI_SVG = '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="white" stroke-width="2.4" stroke-linecap="round" aria-hidden="true"><path d="M5 12.5a10 10 0 0 1 14 0M8.5 16a5 5 0 0 1 7 0M12 19.5h.01"/></svg>';

/** A provider's site: coral pin + pulse + name. Built with DOM APIs; names are set as text, never HTML. */
function towerEl(site: Site, onClick?: (s: Site) => void) {
  const el = node("button", { display: "flex", flexDirection: "column", alignItems: "center", position: "relative", cursor: "pointer", background: "none", border: "0", padding: "0" }, "group");
  el.setAttribute("type", "button");
  el.setAttribute("aria-label", `${site.label}${site.sub ? `, ${site.sub}` : ""}`);
  const pulse = node("span", { position: "absolute", left: "50%", top: "13px", width: "40px", height: "40px", marginLeft: "-20px", marginTop: "-20px", borderRadius: "999px", background: C.coral, pointerEvents: "none" }, "site-pulse");
  const dot = node("span", { position: "relative", display: "flex", alignItems: "center", justifyContent: "center", width: "26px", height: "26px", borderRadius: "999px", border: "2px solid #fff", background: C.coral, boxShadow: "0 6px 14px -4px rgb(239 91 58 / 0.6)" }, "transition-transform group-hover:scale-110");
  dot.innerHTML = WIFI_SVG; // static markup, no user data
  const name = node("span", { marginTop: "4px", whiteSpace: "nowrap", borderRadius: "6px", background: "var(--surface)", padding: "2px 6px", fontSize: "11px", fontWeight: "500", color: "var(--ink)", boxShadow: "0 2px 6px rgb(30 26 43 / 0.12)" });
  name.textContent = site.label;
  el.append(pulse, dot, name);
  if (onClick) el.addEventListener("click", () => onClick(site));
  return el;
}

function youEl() {
  const el = node("div", { position: "relative", display: "flex", alignItems: "center", justifyContent: "center", width: "16px", height: "16px" });
  el.setAttribute("role", "img");
  el.setAttribute("aria-label", "You are here");
  el.append(
    node("span", { position: "absolute", width: "40px", height: "40px", borderRadius: "999px", background: C.violet }, "site-pulse"),
    node("span", { position: "relative", width: "16px", height: "16px", borderRadius: "999px", border: "3px solid #fff", background: C.violet, boxShadow: "0 4px 12px rgb(107 76 240 / 0.6)" }),
  );
  return el;
}

export function RegionMap({
  center, zoom = 13.2, sites, you, onSiteClick, className, label, spin = true, focus, inset,
}: {
  center: LngLat;
  zoom?: number;
  sites: Site[];
  you?: LngLat | null;
  onSiteClick?: (s: Site) => void;
  className?: string;
  label: string;
  /** Share of the box covered by page content (e.g. a headline), so the map centres in what is left. */
  inset?: { bottom?: number; left?: number };
  /** Slowly orbit while nobody is touching it. */
  spin?: boolean;
  /** Fly here when it changes (e.g. after "use my location"). */
  focus?: { center: LngLat; zoom?: number } | null;
}) {
  const box = useRef<HTMLDivElement>(null);
  const mapRef = useRef<MlMap | null>(null);
  const markers = useRef<Marker[]>([]);
  const [failed, setFailed] = useState(false);
  const [ready, setReady] = useState(false);
  const [drawn, setDrawn] = useState(false); // first frame with tiles on screen
  const [loaderGone, setLoaderGone] = useState(false);
  const [theme] = useTheme();
  const live = useRef({ sites, onSiteClick });
  live.current = { sites, onSiteClick };

  // create the map once
  useEffect(() => {
    let cancelled = false;
    let raf = 0;
    let visible = true;
    let lastTouch = 0;
    const reduced = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    let io: IntersectionObserver | null = null;
    (async () => {
      const ml = await import("maplibre-gl");
      if (cancelled || !box.current) return;
      // Served from public/ (scripts/vendor-maplibre.mjs): bundlers don't put the worker where MapLibre looks.
      if (!ml.getWorkerUrl().includes("/vendor/")) ml.setWorkerUrl(`/vendor/maplibre-gl-worker-${ml.getVersion()}.mjs`);
      let map: MlMap;
      try {
        map = new ml.Map({
          container: box.current, style: clayStyle(currentTheme() === "dark" ? DARK : LIGHT), center, zoom, pitch: 58, bearing: -18, maxPitch: 70,
          attributionControl: { compact: true }, pixelRatio: Math.min(window.devicePixelRatio || 1, 2),
          cooperativeGestures: false, dragRotate: true, touchPitch: false,
        });
      } catch {
        setFailed(true);
        return;
      }
      mapRef.current = map;
      const fit = () => {
        const el = box.current;
        if (!el || !inset) return;
        const wide = el.clientWidth >= 1024;
        map.setPadding({ top: 0, right: 0, bottom: el.clientHeight * Math.min(0.7, (inset.bottom ?? 0) + (wide ? 0 : 0.25)), left: wide ? el.clientWidth * (inset.left ?? 0) : 0 });
      };
      fit();
      map.on("resize", fit);
      map.scrollZoom.disable(); // the page scrolls; zoom with buttons, pinch or double-tap
      map.addControl(new ml.NavigationControl({ showCompass: false, visualizePitch: false }), "top-right");
      map.on("error", () => {}); // a missing tile must not break the page
      const touched = () => { lastTouch = performance.now(); };
      map.on("dragstart", touched);
      map.on("zoomstart", touched);
      // Hand over from the loader once the streets are on screen. Not "idle": the map animates, so it never idles.
      const shown = () => {
        // isSourceLoaded throws until the style has loaded, and a throw here stalls the map
        if (!map.isStyleLoaded() || !map.getSource("omt") || !map.isSourceLoaded("omt")) return;
        map.off("render", shown);
        setDrawn(true);
      };
      map.on("render", shown);
      map.once("load", () => setTimeout(() => setDrawn(true), 8000)); // slow tiles: show what's there
      map.on("load", () => {
        setReady(true);
        if (reduced) return;
        let step = 0;
        let last = 0;
        const tick = (now: number) => {
          raf = requestAnimationFrame(tick);
          if (!visible || document.hidden || now - last < 90) return; // ~11 fps is plenty for this
          last = now;
          step++;
          map.setPaintProperty("signal", "line-dasharray", DASHES[step % DASHES.length]);
          const t = (step % 120) / 120; // homes light up in a wave, then rest
          map.setPaintProperty("homes", "circle-opacity", ["case", ["<", ["get", "phase"], t * 1.4], 0.95, 0.25]);
          map.setPaintProperty("homes", "circle-stroke-opacity", ["case", ["<", ["get", "phase"], t * 1.4], 0.95, 0.25]);
          if (spin && now - lastTouch > 6000 && !map.isMoving()) map.setBearing(map.getBearing() + 0.08);
        };
        raf = requestAnimationFrame(tick);
      });
      io = new IntersectionObserver(([e]) => { visible = e.isIntersecting; }, { threshold: 0.05 });
      io.observe(box.current);
    })();
    return () => {
      cancelled = true;
      cancelAnimationFrame(raf);
      io?.disconnect();
      markers.current.forEach((m) => m.remove());
      mapRef.current?.remove();
      mapRef.current = null;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // sites and the "you" marker
  useEffect(() => {
    const map = mapRef.current;
    if (!map || !ready) return;
    let alive = true;
    (async () => {
      const ml = await import("maplibre-gl");
      if (!alive) return;
      const o = overlays(sites);
      (map.getSource("reach") as GeoJSONSource | undefined)?.setData(o.reach as GeoJSON.FeatureCollection);
      (map.getSource("links") as GeoJSONSource | undefined)?.setData(o.links as GeoJSON.FeatureCollection);
      (map.getSource("homes") as GeoJSONSource | undefined)?.setData(o.homes as GeoJSON.FeatureCollection);
      markers.current.forEach((m) => m.remove());
      markers.current = sites.map((s) => new ml.Marker({ element: towerEl(s, (x) => live.current.onSiteClick?.(x)), anchor: "top", offset: [0, -13] })
        .setLngLat([s.lng, s.lat]).addTo(map));
      if (you) markers.current.push(new ml.Marker({ element: youEl() }).setLngLat(you).addTo(map));
    })();
    return () => { alive = false; };
  }, [sites, you, ready]);

  // follow light/dark without rebuilding the map
  useEffect(() => {
    const map = mapRef.current;
    if (!map || !ready) return;
    for (const [id, prop, v] of themed(theme === "dark" ? DARK : LIGHT)) if (map.getLayer(id)) map.setPaintProperty(id, prop as Parameters<MlMap["setPaintProperty"]>[1], v as never);
  }, [theme, ready]);

  // Go where `focus` says once the map exists. The view often arrives (e.g. providers' coverage) while the map is
  // still loading: then it jumps there before anything is drawn; afterwards it flies.
  const drawnRef = useRef(false);
  drawnRef.current = drawn;
  useEffect(() => {
    const map = mapRef.current;
    if (!focus || !map || !ready) return;
    const to = { center: focus.center, zoom: focus.zoom ?? 13.6, pitch: 58 };
    if (drawnRef.current) map.flyTo({ ...to, speed: 0.9, essential: true });
    else map.jumpTo(to);
  }, [focus, ready]);

  if (failed) {
    return (
      <div className={className} role="img" aria-label={label}>
        <div className="grid h-full place-items-center bg-surface-2 p-6 text-center text-sm text-ink-2">The map needs graphics acceleration, which is off on this device.</div>
      </div>
    );
  }
  return (
    <div className={`relative ${className ?? ""}`} role="region" aria-label={label} aria-busy={!drawn}>
      {/* inline: maplibre-gl.css sets .maplibregl-map { position: relative }, which beats a class */}
      <div ref={box} style={{ position: "absolute", inset: 0 }} />
      {!loaderGone && (
        <MapLoader inset={inset} className={drawn ? "pointer-events-none opacity-0" : ""} onFaded={() => drawn && setLoaderGone(true)} />
      )}
    </div>
  );
}

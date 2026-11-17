import { api } from "@/lib/api";

/** A place from search or a pin (backend apps/geo/api.py). County, sub-county and ward come from Kenya's map. */
export type Place = {
  name: string; detail: string; latitude: number; longitude: number;
  county?: string; subcounty?: string; ward?: string;
};

export const searchPlaces = (q: string) => api<Place[]>(`/geo/search?q=${encodeURIComponent(q)}`);
export const placeAt = (lat: number, lng: number) => api<Place>(`/geo/reverse?lat=${lat.toFixed(5)}&lng=${lng.toFixed(5)}`);

/** "Juja ward · Juja · Kiambu County" (skipping repeats and blanks). */
export function areaLine(a: { ward?: string; subcounty?: string; county?: string }): string {
  const parts: string[] = [];
  if (a.ward) parts.push(`${a.ward} ward`);
  if (a.subcounty && a.subcounty !== a.ward) parts.push(a.subcounty);
  if (a.county) parts.push(`${a.county} County`);
  return parts.join(" · ");
}

/** Map colours from the dashboard's theme tokens (MapLibre needs literal colours, not CSS variables). */
export function themeColors() {
  const css = getComputedStyle(document.documentElement);
  const v = (name: string, fallback: string) => css.getPropertyValue(name).trim() || fallback;
  return {
    page: v("--page", "#000"), surface: v("--surface-solid", "#0d0d0d"), surface2: v("--surface-2", "#161616"),
    ink: v("--ink", "#fff"), ink2: v("--ink-2", "#a6a6a6"), muted: v("--muted", "#727272"),
    line: v("--line", "#1e1e1e"), lineStrong: v("--line-strong", "#2e2e2e"),
    green: v("--led-green", "#12b76a"), amber: v("--led-amber", "#f5a524"), red: v("--led-red", "#f04438"),
    off: v("--led-off", "#333"), accent: "#0e9f9a", home: "#5aa9e6",
  };
}

/** Re-run `fn` when the dashboard theme changes (html[data-theme]). */
export function onThemeChange(fn: () => void): () => void {
  const obs = new MutationObserver(fn);
  obs.observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme", "class"] });
  return () => obs.disconnect();
}

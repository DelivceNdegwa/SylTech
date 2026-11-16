"use client";

import dynamic from "next/dynamic";
import Link from "next/link";
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { ArrowRight, Crosshair, LoaderCircle, MapPin, Search } from "lucide-react";

import { MapLoader } from "@/components/map-loader";
import type { Site } from "@/components/region-map";
import { cx } from "@/components/ui";

/* "Internet near you": which providers' networks reach a place, on the clay map. Used on the landing
   page and on /find. */

const RegionMap = dynamic(() => import("@/components/region-map").then((m) => m.RegionMap), {
  ssr: false,
  loading: () => <MapLoader />,
});

const kes = (n: number | string) => `KES ${Math.round(Number(n)).toLocaleString("en-KE")}`;
type LngLat = [number, number];

export type NearIsp = {
  name: string; slug: string; distance_km: number; packages: number;
  cheapest_hotspot: string | null; cheapest_home: string | null;
  sites: { lat: number; lng: number; area: string; reach_km: number; online: boolean }[];
};

/** Approximate centres of places people type. Used only to place the map; nothing is sent until search. */
const PLACES: [string, number, number][] = [
  ["Nairobi CBD", -1.2864, 36.8172], ["Westlands", -1.2675, 36.8108], ["Kilimani", -1.2899, 36.7868], ["Kileleshwa", -1.2833, 36.7833],
  ["Lavington", -1.2789, 36.77], ["Karen", -1.3193, 36.7076], ["Lang'ata", -1.3626, 36.748], ["South B", -1.311, 36.8406],
  ["South C", -1.3176, 36.8263], ["Eastleigh", -1.2766, 36.8485], ["Pangani", -1.27, 36.835], ["Kasarani", -1.2215, 36.8986],
  ["Roysambu", -1.2182, 36.8876], ["Zimmerman", -1.2117, 36.8941], ["Githurai 45", -1.205, 36.915], ["Kahawa West", -1.1856, 36.9046],
  ["Kahawa Sukari", -1.1855, 36.9233], ["Ruiru", -1.1466, 36.9609], ["Juja", -1.1018, 37.0144], ["Thika", -1.0333, 37.0693],
  ["Kiambu", -1.1714, 36.8356], ["Ruaka", -1.2072, 36.779], ["Kikuyu", -1.246, 36.663], ["Kangemi", -1.265, 36.745],
  ["Dagoretti", -1.3, 36.74], ["Kibera", -1.3133, 36.7878], ["Ngong", -1.3527, 36.6699], ["Rongai", -1.3967, 36.7471],
  ["Kitengela", -1.473, 36.958], ["Syokimau", -1.37, 36.93], ["Embakasi", -1.322, 36.905], ["Donholm", -1.295, 36.885],
  ["Buruburu", -1.286, 36.875], ["Umoja", -1.282, 36.897], ["Kayole", -1.275, 36.915], ["Utawala", -1.285, 36.96],
  ["Nakuru", -0.3031, 36.08], ["Kisumu", -0.0917, 34.768], ["Eldoret", 0.5143, 35.2698], ["Mombasa", -4.0435, 39.6682],
];
export const HOME_AREA: LngLat = [36.9609, -1.1466]; // Kahawa–Ruiru–Juja, where the first Syltech routers are

export function sitesOf(isps: NearIsp[]): Site[] {
  return isps.flatMap((i) => i.sites.map((s, k) => ({
    id: `${i.slug}-${k}`, lat: s.lat, lng: s.lng, reachKm: s.reach_km, label: i.name, sub: s.area,
  })));
}

export async function nearby(lat: number, lng: number): Promise<NearIsp[]> {
  const r = await fetch(`/api/v1/portal/near?lat=${lat.toFixed(2)}&lng=${lng.toFixed(2)}`);
  if (!r.ok) throw new Error("search");
  return r.json();
}

export /** Mount heavy things (a WebGL map) only while they're near the viewport: one live map at a time. */
function NearViewport({ children, className, margin = "600px" }: { children: ReactNode; className?: string; margin?: string }) {
  const ref = useRef<HTMLDivElement>(null);
  const [on, setOn] = useState(false);
  useEffect(() => {
    const io = new IntersectionObserver(([e]) => setOn(e.isIntersecting), { rootMargin: margin });
    if (ref.current) io.observe(ref.current);
    return () => io.disconnect();
  }, [margin]);
  return <div ref={ref} className={className}>{on ? children : <div className="relative h-full w-full"><MapLoader /></div>}</div>;
}

/* ---- internet near you ------------------------------------------------------------------------- */

export function Near({ handle, title = "Internet near you.", headingLevel = 2 }: { handle?: React.MutableRefObject<{ locate: () => void } | null>; title?: string; headingLevel?: 2 | 1 }) {
  const [you, setYou] = useState<LngLat | null>(null);
  const [where, setWhere] = useState("");
  const [isps, setIsps] = useState<NearIsp[] | null>(null);
  const [busy, setBusy] = useState(false);
  const [note, setNote] = useState("");
  const [query, setQuery] = useState("");
  const [focusSlug, setFocusSlug] = useState<string | null>(null);

  const search = useCallback(async (lat: number, lng: number, label: string) => {
    setBusy(true);
    setNote("");
    setYou([lng, lat]);
    setWhere(label);
    try { setIsps(await nearby(lat, lng)); } catch { setNote("Couldn't search just now. Try again in a moment."); } finally { setBusy(false); }
  }, []);

  const locate = useCallback(() => {
    if (!("geolocation" in navigator)) { setNote("Your browser can't share location. Type your area instead."); return; }
    setBusy(true);
    setNote("");
    navigator.geolocation.getCurrentPosition(
      (p) => search(p.coords.latitude, p.coords.longitude, "your location"),
      () => { setBusy(false); setNote("Location is off or was declined. Type your estate or town instead."); },
      { enableHighAccuracy: false, timeout: 9000, maximumAge: 300000 },
    );
  }, [search]);
  useEffect(() => { if (handle) handle.current = { locate }; }, [handle, locate]);

  const matches = query.trim().length >= 2 ? PLACES.filter(([n]) => n.toLowerCase().includes(query.trim().toLowerCase())).slice(0, 6) : [];
  const sites = useMemo(() => sitesOf(isps ?? []), [isps]);
  const focus = useMemo(() => (you ? { center: you, zoom: 13.4 } : null), [you]);

  return (
    <section id="near" className="scroll-mt-16">
      <div className="mx-auto max-w-6xl px-4 py-20 sm:py-24">
        {headingLevel === 1
          ? <h1 className="max-w-2xl text-4xl font-semibold leading-tight tracking-[-0.03em] text-ink sm:text-5xl">{title}</h1>
          : <h2 className="max-w-2xl text-3xl font-semibold leading-tight tracking-[-0.02em] text-ink sm:text-[2.6rem]">{title}</h2>}
        <p className="mt-3 max-w-xl text-ink-2">See which providers&rsquo; networks reach where you are, what they charge, and buy a package on the spot.</p>
        <div className="mt-8 flex flex-col gap-3 sm:flex-row">
          <button onClick={locate} disabled={busy} className="inline-flex h-12 shrink-0 items-center justify-center gap-2 rounded-xl bg-violet px-5 font-semibold text-white hover:bg-violet-hover disabled:opacity-60">
            {busy ? <LoaderCircle size={18} className="animate-spin" /> : <Crosshair size={18} />} Use my location
          </button>
          <div className="relative flex-1 sm:max-w-sm">
            <Search size={17} className="pointer-events-none absolute left-3.5 top-1/2 -translate-y-1/2 text-muted" />
            <input value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Or type your estate or town" aria-label="Your estate or town"
              className="h-12 w-full rounded-xl border border-line-strong bg-surface pl-10 pr-3 text-ink placeholder:text-muted focus:border-violet focus:outline-none focus:ring-3 focus:ring-violet/20" />
            {matches.length > 0 && (
              <ul className="absolute inset-x-0 top-full z-20 mt-1 overflow-hidden rounded-xl border border-line bg-surface shadow-[0_16px_32px_-16px_rgb(30_26_43/0.35)]">
                {matches.map(([n, lat, lng]) => (
                  <li key={n}><button onClick={() => { setQuery(""); search(lat, lng, n); }} className="flex w-full items-center gap-2 px-4 py-2.5 text-left text-ink hover:bg-clay"><MapPin size={15} className="text-violet" />{n}</button></li>
                ))}
              </ul>
            )}
          </div>
        </div>
        {note && <p className="mt-3 text-sm text-coral">{note}</p>}
        <p className="mt-2 text-xs text-muted">Your location is rounded to about 1 km and is never stored.</p>

        <div className="mt-8 grid gap-4 lg:grid-cols-[1.35fr_1fr]">
          <NearViewport className="h-[420px] overflow-hidden rounded-2xl shadow-[0_16px_40px_-20px_rgb(30_26_43/0.4)] lg:h-[520px]">
            <RegionMap center={you ?? HOME_AREA} zoom={you ? 13.4 : 12} sites={sites} you={you} focus={focus} spin={!you}
              onSiteClick={(s) => setFocusSlug(s.id.replace(/-\d+$/, ""))} className="h-full w-full" label="Map of internet providers near you" />
          </NearViewport>
          <div className="flex flex-col gap-2" aria-live="polite">
            {isps === null ? (
              <div className="rounded-2xl border border-dashed border-line-strong px-6 py-10 text-center text-ink-2">
                <MapPin className="mx-auto text-violet" />
                <p className="mt-3">Share your location or pick your area to see who covers it.</p>
              </div>
            ) : isps.length === 0 ? (
              <div className="rounded-2xl bg-surface px-6 py-8">
                <p className="text-lg font-medium text-ink">No provider on Syltech covers {where} yet.</p>
                <p className="mt-2 text-ink-2">Run an internet business around here? Put your network on the map.</p>
                <Link href="/signup" className="mt-5 inline-flex h-11 items-center gap-2 rounded-xl bg-ink px-4 font-semibold text-page">Start as a provider <ArrowRight size={16} /></Link>
              </div>
            ) : (
              <>
                <p className="text-sm text-ink-2">{isps.length === 1 ? "1 provider reaches" : `${isps.length} providers reach`} {where}</p>
                {isps.map((i) => (
                  <article key={i.slug} className={cx("rounded-2xl bg-surface px-5 py-4 transition-shadow", focusSlug === i.slug ? "shadow-[0_0_0_2px_var(--coral)]" : "shadow-[0_8px_24px_-16px_rgb(30_26_43/0.35)]")}>
                    <div className="flex items-baseline justify-between gap-3">
                      <h3 className="font-semibold text-ink">{i.name}</h3>
                      <span className="text-sm tabular-nums text-ink-2">{i.distance_km} km away</span>
                    </div>
                    <p className="mt-1 text-sm text-ink-2">
                      {[i.cheapest_hotspot && `Wi-Fi from ${kes(i.cheapest_hotspot)}`, i.cheapest_home && `home internet from ${kes(i.cheapest_home)}`].filter(Boolean).join(" · ") || "Packages coming soon"}
                    </p>
                    <div className="mt-3 flex items-center gap-3">
                      <Link href={`/portal/${i.slug}`} className="inline-flex h-10 items-center gap-1.5 rounded-xl bg-violet px-4 text-sm font-semibold text-white hover:bg-violet-hover">See packages <ArrowRight size={15} /></Link>
                      <span className="text-xs text-muted">{i.sites.length} site{i.sites.length === 1 ? "" : "s"} nearby</span>
                    </div>
                  </article>
                ))}
              </>
            )}
          </div>
        </div>
      </div>
    </section>
  );
}


"use client";

import dynamic from "next/dynamic";
import Link from "next/link";
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { ArrowRight, ChevronDown, Crosshair, LoaderCircle, MapPin, Search, Wifi } from "lucide-react";

import { Markdown } from "@/components/markdown";
import { MapLoader } from "@/components/map-loader";
import type { Site } from "@/components/region-map";
import { CATEGORY, SiteFooter, SiteNav, type SiteFaq, type SitePost } from "@/components/site-chrome";
import { cx } from "@/components/ui";
import type { Band, Tariff } from "@/lib/api";

const RegionMap = dynamic(() => import("@/components/region-map").then((m) => m.RegionMap), {
  ssr: false,
  loading: () => <MapLoader />,
});

const kes = (n: number | string) => `KES ${Math.round(Number(n)).toLocaleString("en-KE")}`;
type LngLat = [number, number];

type NearIsp = {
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
const HOME_AREA: LngLat = [36.9609, -1.1466]; // Kahawa–Ruiru–Juja, where the first Syltech routers are

function sitesOf(isps: NearIsp[]): Site[] {
  return isps.flatMap((i) => i.sites.map((s, k) => ({
    id: `${i.slug}-${k}`, lat: s.lat, lng: s.lng, reachKm: s.reach_km, label: i.name, sub: s.area,
  })));
}

async function nearby(lat: number, lng: number): Promise<NearIsp[]> {
  const r = await fetch(`/api/v1/portal/near?lat=${lat.toFixed(2)}&lng=${lng.toFixed(2)}`);
  if (!r.ok) throw new Error("search");
  return r.json();
}

/** Mount heavy things (a WebGL map) only while they're near the viewport: one live map at a time. */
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

export default function Landing() {
  const nearRef = useRef<{ locate: () => void } | null>(null);
  const goNear = () => {
    document.getElementById("near")?.scrollIntoView({ behavior: "smooth", block: "start" });
    setTimeout(() => nearRef.current?.locate(), 450);
  };
  return (
    <div className="site min-h-dvh">
      <SiteNav overlay />
      <main>
        <Hero onFind={goNear} />
        <ForIsps />
        <Near handle={nearRef} />
        <Guides />
        <Faqs />
        <Closing onFind={goNear} />
      </main>
      <SiteFooter />
    </div>
  );
}

/* ---- hero: your area, connected ----------------------------------------------------------------- */

function Hero({ onFind }: { onFind: () => void }) {
  const [isps, setIsps] = useState<NearIsp[] | null>(null);
  useEffect(() => { nearby(HOME_AREA[1], HOME_AREA[0]).then(setIsps).catch(() => setIsps([])); }, []);
  const sites = useMemo(() => sitesOf(isps ?? []), [isps]);
  return (
    <section className="relative">
      <NearViewport className="hero-map h-[78svh] min-h-[520px] w-full sm:h-[86svh]">
        <RegionMap center={HOME_AREA} zoom={13.7} sites={sites} inset={{ bottom: 0.42, left: 0.3 }} className="h-full w-full" label="3D map of Kahawa, Ruiru and Juja with internet providers' towers and their reach" />
      </NearViewport>
      <div className="pointer-events-none absolute inset-x-0 bottom-0 bg-gradient-to-t from-page from-35% via-page/80 to-transparent pb-8 pt-24 sm:pb-12">
        <div className="pointer-events-auto mx-auto max-w-6xl px-4">
          <h1 className="max-w-3xl text-[2.6rem] font-semibold leading-[1.02] tracking-[-0.03em] text-ink sm:text-6xl">
            Good internet starts on your street.
          </h1>
          <p className="mt-4 max-w-xl text-lg text-ink-2">
            Find a provider whose network reaches you and pay with M-Pesa in seconds. Run the network yourself? Manage every router, package and payment from here.
          </p>
          <div className="mt-6 flex flex-wrap items-center gap-3">
            <button onClick={onFind} className="inline-flex h-12 items-center gap-2 rounded-xl bg-violet px-5 font-semibold text-white shadow-[0_10px_24px_-10px_rgb(107_76_240/0.7)] transition-colors hover:bg-violet-hover">
              <Crosshair size={18} /> Find internet near me
            </button>
            <Link href="/signup" className="inline-flex h-12 items-center gap-2 rounded-xl border border-ink/15 bg-surface/80 px-5 font-medium text-ink backdrop-blur hover:border-ink/40">
              I run an ISP <ArrowRight size={17} />
            </Link>
          </div>
          <Legend />
        </div>
      </div>
    </section>
  );
}

function Legend() {
  const items: [string, string][] = [["bg-coral", "Provider's tower"], ["bg-signal", "Signal and reach"], ["bg-sun", "Homes online"]];
  return (
    <ul className="mt-6 flex flex-wrap gap-x-5 gap-y-1.5 text-sm text-ink-2" aria-label="Map legend">
      {items.map(([c, l]) => <li key={l} className="inline-flex items-center gap-2"><span className={cx("size-2.5 rounded-full", c)} />{l}</li>)}
    </ul>
  );
}

/* ---- for providers -------------------------------------------------------------------------- */

const STEPS = [
  { title: "Plug in your MikroTik", body: "Paste one script in WinBox. The router opens its own secure tunnel to Syltech, so you need no public IP and no port forwarding.",
    where: "WinBox · New Terminal", lines: ["/import syltech-setup.rsc", "secure tunnel … up", "Syltech can now manage this router", "Return to your Syltech dashboard"] },
  { title: "Set your packages", body: "Your speeds, prices and durations: an hour for KES 20, a month of 10 Mbps for KES 2,000. Every router gets them by itself.",
    where: "Syltech · Packages", lines: ["Hotspot  1 Hour     KES 20     3 routers", "Hotspot  Full Day   KES 60     3 routers", "PPPoE    Home 10    KES 2,000  Ruiru", "All routers up to date"] },
  { title: "Get paid, hands off", body: "Customers pay by M-Pesa on your hotspot page. They're online in seconds and off when time runs out; nobody calls you.",
    where: "Syltech · Payments", lines: ["KES 60   QKX12AB   Full Day   paid", "→ device A4:5E:60:12:34:56 online", "… 24 hours later", "→ time up: switched off"] },
];

function ForIsps() {
  return (
    <section id="features" className="scroll-mt-16 bg-surface">
      <div className="mx-auto max-w-6xl px-4 py-20 sm:py-24">
        <h2 className="max-w-2xl text-3xl font-semibold leading-tight tracking-[-0.02em] text-ink sm:text-[2.6rem]">
          For internet providers: your whole network, minus the phone calls.
        </h2>
        <Steps />
        <Pricing />
        <PortalPreview />
      </div>
    </section>
  );
}

function Steps() {
  const [step, setStep] = useState(0);
  const [typed, setTyped] = useState(0);
  const lines = STEPS[step].lines;
  useEffect(() => { setTyped(0); }, [step]);
  useEffect(() => {
    if (typed >= lines.length) { const t = setTimeout(() => setStep((s) => (s + 1) % STEPS.length), 2800); return () => clearTimeout(t); }
    const t = setTimeout(() => setTyped((n) => n + 1), 650);
    return () => clearTimeout(t);
  }, [typed, lines.length]);
  return (
    <div className="mt-12 grid gap-8 lg:grid-cols-[1fr_1.1fr] lg:items-center">
      <ol className="flex flex-col">
        {STEPS.map((s, i) => (
          <li key={s.title} className="border-t border-line first:border-t-0">
            <button onClick={() => setStep(i)} aria-pressed={step === i} className="group w-full py-5 text-left">
              <span className="flex items-baseline gap-4">
                <span className={cx("text-sm font-semibold tabular-nums transition-colors", step === i ? "text-coral" : "text-muted")}>{i + 1}</span>
                <span className={cx("text-xl font-medium transition-colors", step === i ? "text-ink" : "text-ink-2 group-hover:text-ink")}>{s.title}</span>
              </span>
              <span className={cx("grid pl-8 transition-[grid-template-rows,opacity] duration-500", step === i ? "grid-rows-[1fr] opacity-100" : "grid-rows-[0fr] opacity-0")}>
                <span className="overflow-hidden"><span className="block pt-2 text-ink-2">{s.body}</span></span>
              </span>
            </button>
          </li>
        ))}
      </ol>
      <div className="overflow-hidden rounded-2xl bg-[#1e1a2b] shadow-[0_24px_48px_-24px_rgb(30_26_43/0.5)]">
        <div className="flex items-center gap-1.5 border-b border-white/10 px-4 py-3">
          {["#ef5b3a", "#f5b83d", "#0e9f9a"].map((c) => <span key={c} className="size-2.5 rounded-full" style={{ background: c }} />)}
          <span className="ml-3 text-xs text-white/60">{STEPS[step].where}</span>
        </div>
        <pre className="min-h-60 px-5 py-5 font-mono text-[13px] leading-7 text-[#f3ece2]" aria-live="polite">
          {lines.slice(0, typed).map((l, i) => <div key={`${step}-${i}`} style={{ animation: "fade-up .35s cubic-bezier(.16,1,.3,1)" }}>{l}</div>)}
          {typed < lines.length && <span className="inline-block h-4 w-2 animate-pulse bg-[#f5b83d] align-middle" />}
        </pre>
      </div>
    </div>
  );
}

function bandFor(n: number, table: Band[]): Band | null {
  if (!n || !table.length) return null;
  return table.find((b) => b.up_to === null || n <= b.up_to) ?? table[table.length - 1];
}
const feeFor = (n: number, table: Band[]) => { const b = bandFor(n, table); return b ? Number(b.monthly_fee) + Number(b.per_subscriber) * n : 0; };

function Pricing() {
  const [tariff, setTariff] = useState<Tariff | null>(null);
  const [pppoe, setPppoe] = useState(120);
  const [hotspot, setHotspot] = useState(300);
  useEffect(() => { fetch("/api/v1/tariff").then((r) => r.json()).then(setTariff).catch(() => setTariff({ pppoe: [], hotspot: [] })); }, []);
  const p = tariff ? feeFor(pppoe, tariff.pppoe) : 0;
  const h = tariff ? feeFor(hotspot, tariff.hotspot) : 0;
  return (
    <div id="pricing" className="mt-24 grid scroll-mt-20 gap-10 lg:grid-cols-[1fr_1.1fr] lg:items-center">
      <div>
        <h3 className="text-2xl font-semibold tracking-[-0.02em] text-ink sm:text-3xl">Pay for the customers you actually serve.</h3>
        <p className="mt-4 max-w-md text-ink-2">One monthly fee from your active customers. PPPoE homes and hotspot users are priced separately, and a type you don&rsquo;t sell costs nothing. No limit on routers or customers.</p>
        <p className="mt-3 max-w-md text-sm text-muted">Active means a home whose service hasn&rsquo;t run out, or a phone that bought something in the last 30 days.</p>
      </div>
      <div className="rounded-2xl bg-page p-6 shadow-[0_12px_32px_-14px_rgb(30_26_43/0.25)] sm:p-8">
        <Slider label="PPPoE homes" value={pppoe} onChange={setPppoe} max={2000} accent="accent-coral" fee={p} />
        <Slider label="Hotspot users" value={hotspot} onChange={setHotspot} max={3000} accent="accent-signal" fee={h} />
        <div className="mt-6 flex items-baseline justify-between border-t border-line pt-5">
          <span className="text-ink-2">You&rsquo;d pay Syltech</span>
          <span className="text-4xl font-semibold tabular-nums tracking-[-0.02em] text-ink">{tariff ? kes(p + h) : "…"}<span className="text-base font-normal text-muted"> /month</span></span>
        </div>
        <Link href="/signup" className="mt-6 flex h-12 items-center justify-center gap-2 rounded-xl bg-ink font-semibold text-page hover:bg-teal-hover">Create your ISP account <ArrowRight size={17} /></Link>
      </div>
    </div>
  );
}

function Slider({ label, value, onChange, max, accent, fee }: { label: string; value: number; onChange: (n: number) => void; max: number; accent: string; fee: number }) {
  return (
    <label className="mt-5 block first:mt-0">
      <span className="flex items-baseline justify-between"><span className="text-ink">{label}: <span className="font-semibold tabular-nums">{value.toLocaleString()}</span></span><span className="text-sm tabular-nums text-ink-2">{kes(fee)}</span></span>
      <input type="range" min={0} max={max} step={10} value={value} onChange={(e) => onChange(Number(e.target.value))} className={cx("mt-2.5 w-full", accent)} />
    </label>
  );
}

function PortalPreview() {
  const pkgs = [["1 Hour", "20", "5 Mbps"], ["3 Hours", "40", "5 Mbps"], ["Full Day", "60", "5 Mbps"], ["Weekly", "300", "2 devices"]];
  const [sel, setSel] = useState(2);
  const [paid, setPaid] = useState(false);
  useEffect(() => { if (!paid) return; const t = setTimeout(() => setPaid(false), 3500); return () => clearTimeout(t); }, [paid]);
  return (
    <div className="mt-24 grid items-center gap-12 lg:grid-cols-[1.1fr_1fr]">
      <div className="order-2 lg:order-1">
        <div className="mx-auto w-[290px] rounded-[2.6rem] bg-[#1e1a2b] p-2.5 shadow-[0_30px_60px_-28px_rgb(30_26_43/0.6)]">
          <div className="rounded-[2.1rem] bg-page px-4 pb-6 pt-8">
            <p className="flex items-center gap-2 font-semibold text-ink"><span className="flex size-7 items-center justify-center rounded-lg bg-coral text-white"><Wifi size={15} /></span>Your Wi-Fi</p>
            {paid ? (
              <div className="flex flex-col items-center py-12 text-center" style={{ animation: "fade-up .4s cubic-bezier(.16,1,.3,1)" }}>
                <span className="flex size-14 items-center justify-center rounded-full bg-sun text-2xl font-bold text-ink">✓</span>
                <p className="mt-4 text-lg font-semibold text-ink">You&rsquo;re online</p>
                <p className="text-sm text-ink-2">{pkgs[sel][0]}</p>
              </div>
            ) : (
              <>
                <div className="mt-5 flex flex-col gap-1.5">
                  {pkgs.map(([n, p, s], i) => (
                    <button key={n} onClick={() => setSel(i)} className={cx("flex items-center justify-between rounded-xl border px-3 py-2.5 text-left transition-colors", sel === i ? "border-violet bg-surface" : "border-line bg-surface/60")}>
                      <span><span className="block text-sm font-medium text-ink">{n}</span><span className="text-[11px] text-ink-2">{s}</span></span>
                      <span className="text-sm font-semibold tabular-nums text-ink">KES {p}</span>
                    </button>
                  ))}
                </div>
                <button onClick={() => setPaid(true)} className="mt-4 h-11 w-full rounded-xl bg-violet text-sm font-semibold text-white">Pay KES {pkgs[sel][1]} with M-Pesa</button>
              </>
            )}
          </div>
        </div>
      </div>
      <div className="order-1 lg:order-2">
        <h3 className="text-2xl font-semibold tracking-[-0.02em] text-ink sm:text-3xl">A hotspot page that sells for you.</h3>
        <p className="mt-4 max-w-md text-ink-2">Customers join your Wi-Fi, pick a package and approve an M-Pesa prompt, or type a voucher from a shop. Seconds later they&rsquo;re online. Tap the phone to try it.</p>
      </div>
    </div>
  );
}

/* ---- internet near you ------------------------------------------------------------------------- */

function Near({ handle }: { handle: React.MutableRefObject<{ locate: () => void } | null> }) {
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
  useEffect(() => { handle.current = { locate }; }, [handle, locate]);

  const matches = query.trim().length >= 2 ? PLACES.filter(([n]) => n.toLowerCase().includes(query.trim().toLowerCase())).slice(0, 6) : [];
  const sites = useMemo(() => sitesOf(isps ?? []), [isps]);
  const focus = useMemo(() => (you ? { center: you, zoom: 13.4 } : null), [you]);

  return (
    <section id="near" className="scroll-mt-16">
      <div className="mx-auto max-w-6xl px-4 py-20 sm:py-24">
        <h2 className="max-w-2xl text-3xl font-semibold leading-tight tracking-[-0.02em] text-ink sm:text-[2.6rem]">Internet near you.</h2>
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

/* ---- guides & FAQ ------------------------------------------------------------------------------ */

function Guides() {
  const [posts, setPosts] = useState<SitePost[] | null>(null);
  useEffect(() => { fetch("/api/v1/site/posts").then((r) => r.json()).then(setPosts).catch(() => setPosts([])); }, []);
  if (posts && posts.length === 0) return null;
  return (
    <section className="bg-surface">
      <div className="mx-auto max-w-6xl px-4 py-20">
        <div className="flex flex-wrap items-end justify-between gap-4">
          <h2 className="text-3xl font-semibold tracking-[-0.02em] text-ink">Setup guides, and the things that trip people up.</h2>
          <Link href="/guides" className="inline-flex items-center gap-1.5 font-medium text-violet hover:underline">All guides <ArrowRight size={16} /></Link>
        </div>
        <ul className="mt-8 divide-y divide-line border-y border-line">
          {(posts ?? []).slice(0, 4).map((p) => (
            <li key={p.slug}>
              <Link href={`/guides/${p.slug}`} className="group grid gap-1 py-5 sm:grid-cols-[160px_1fr_auto] sm:items-baseline sm:gap-6">
                <span className="text-sm text-coral">{CATEGORY[p.category] ?? p.category}</span>
                <span><span className="block text-lg font-medium text-ink group-hover:underline group-hover:underline-offset-4">{p.title}</span><span className="text-ink-2">{p.summary}</span></span>
                <span className="text-sm text-muted">{p.reading_minutes} min</span>
              </Link>
            </li>
          ))}
        </ul>
      </div>
    </section>
  );
}

function Faqs() {
  const [faqs, setFaqs] = useState<SiteFaq[] | null>(null);
  const [who, setWho] = useState<"customer" | "isp">("customer");
  const [open, setOpen] = useState<number | null>(null);
  useEffect(() => { fetch("/api/v1/site/faqs").then((r) => r.json()).then(setFaqs).catch(() => setFaqs([])); }, []);
  const shown = (faqs ?? []).filter((f) => f.audience === who || f.audience === "both");
  return (
    <section id="faq" className="scroll-mt-16">
      <div className="mx-auto grid max-w-6xl gap-10 px-4 py-20 lg:grid-cols-[1fr_1.5fr]">
        <div>
          <h2 className="text-3xl font-semibold tracking-[-0.02em] text-ink">Questions people ask.</h2>
          <div className="mt-6 inline-flex rounded-xl bg-clay p-1" role="tablist" aria-label="Who's asking">
            {([["customer", "Getting online"], ["isp", "Running an ISP"]] as const).map(([v, l]) => (
              <button key={v} role="tab" aria-selected={who === v} onClick={() => { setWho(v); setOpen(null); }}
                className={cx("h-10 rounded-lg px-4 text-sm transition-colors", who === v ? "bg-surface font-semibold text-ink shadow-sm" : "text-ink-2 hover:text-ink")}>{l}</button>
            ))}
          </div>
        </div>
        <ul className="divide-y divide-line border-y border-line">
          {faqs === null ? <li className="py-6 text-ink-2">Loading…</li> : shown.map((f) => (
            <li key={f.id}>
              <button className="flex w-full items-center justify-between gap-4 py-5 text-left" aria-expanded={open === f.id} onClick={() => setOpen(open === f.id ? null : f.id)}>
                <span className="text-lg font-medium text-ink">{f.question}</span>
                <ChevronDown size={20} className={cx("shrink-0 text-ink-2 transition-transform duration-300", open === f.id && "rotate-180")} />
              </button>
              <div className={cx("grid transition-[grid-template-rows] duration-300", open === f.id ? "grid-rows-[1fr]" : "grid-rows-[0fr]")}>
                <div className="overflow-hidden"><div className="pb-5 [&>div>p:first-child]:mt-0"><Markdown source={f.answer} /></div></div>
              </div>
            </li>
          ))}
        </ul>
      </div>
    </section>
  );
}

function Closing({ onFind }: { onFind: () => void }) {
  return (
    <section className="bg-ink">
      <div className="mx-auto flex max-w-6xl flex-col items-start gap-6 px-4 py-16 sm:flex-row sm:items-center sm:justify-between">
        <p className="max-w-xl text-2xl font-semibold leading-snug tracking-[-0.02em] text-page">Looking for internet, or selling it? Both start here.</p>
        <div className="flex flex-wrap gap-3">
          <button onClick={onFind} className="inline-flex h-12 items-center gap-2 rounded-xl bg-violet px-5 font-semibold text-white hover:bg-violet-hover"><Crosshair size={18} /> Find internet</button>
          <Link href="/signup" className="inline-flex h-12 items-center gap-2 rounded-xl bg-page px-5 font-semibold text-ink">Start as a provider <ArrowRight size={17} /></Link>
        </div>
      </div>
    </section>
  );
}

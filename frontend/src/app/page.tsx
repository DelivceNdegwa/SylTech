"use client";

import dynamic from "next/dynamic";
import Link from "next/link";
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { ArrowRight, Check, ChevronDown, Crosshair, LoaderCircle, MapPin, Search, Wifi } from "lucide-react";

import { Markdown } from "@/components/markdown";
import { MapLoader } from "@/components/map-loader";
import type { Site } from "@/components/region-map";
import { CATEGORY, SiteFooter, SiteNav, type SiteFaq, type SitePost } from "@/components/site-chrome";
import { cx } from "@/components/ui";
import type { Band, Tariff } from "@/lib/api";

const RegionMap = dynamic(() => import("@/components/region-map").then((m) => m.RegionMap), { ssr: false });

type Inset = { bottom?: number; left?: number; narrowBottom?: number };
// The hero's gate leaf covers the left 42% on desktop; on phones it sits below the map.
const HERO_INSET: Inset = { left: 0.42, bottom: 0, narrowBottom: 0 };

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

/**
 * Mount heavy things (a WebGL map) only while they're near the viewport: one live map at a time.
 * The drawn loader sits underneath while the map code downloads; the map brings its own loader on top.
 */
function NearViewport({ children, className, margin = "600px", inset }: { children: ReactNode; className?: string; margin?: string; inset?: Inset }) {
  const ref = useRef<HTMLDivElement>(null);
  const [on, setOn] = useState(false);
  const [base, setBase] = useState(true);
  useEffect(() => {
    const io = new IntersectionObserver(([e]) => setOn(e.isIntersecting), { rootMargin: margin });
    if (ref.current) io.observe(ref.current);
    return () => io.disconnect();
  }, [margin]);
  useEffect(() => {
    setBase(true);
    if (!on) return;
    const t = setTimeout(() => setBase(false), 5000);
    return () => clearTimeout(t);
  }, [on]);
  return (
    <div ref={ref} className={cx("relative", className)}>
      {base && <MapLoader inset={inset} />}
      {on && <div className="absolute inset-0">{children}</div>}
    </div>
  );
}

export default function Landing() {
  const nearRef = useRef<{ locate: () => void } | null>(null);
  const goNear = () => {
    document.getElementById("near")?.scrollIntoView({ behavior: "smooth", block: "start" });
    setTimeout(() => nearRef.current?.locate(), 450);
  };
  return (
    <div className="site min-h-dvh bg-limewash">
      <SiteNav overlay />
      <main>
        <Hero onFind={goNear} />
        <ForIsps />
        <Portal />
        <Pricing />
        <Near handle={nearRef} />
        <Guides />
        <Faqs />
        <Closing onFind={goNear} />
      </main>
      <SiteFooter />
    </div>
  );
}

/* ---- the gate: your area, seen through it ------------------------------------------------------ */

function Hero({ onFind }: { onFind: () => void }) {
  const [isps, setIsps] = useState<NearIsp[] | null>(null);
  useEffect(() => { nearby(HOME_AREA[1], HOME_AREA[0]).then(setIsps).catch(() => setIsps([])); }, []);
  const sites = useMemo(() => sitesOf(isps ?? []), [isps]);
  return (
    <section className="relative flex flex-col pt-[4.5rem] lg:block lg:h-svh lg:min-h-[680px] lg:pt-0">
      <NearViewport inset={HERO_INSET} className="hero-map h-[36svh] min-h-[250px] lg:absolute lg:inset-0 lg:h-auto">
        <RegionMap center={HOME_AREA} zoom={13.7} sites={sites} inset={HERO_INSET} className="h-full w-full"
          label="3D map of Kahawa, Ruiru and Juja with internet providers' towers and their reach" />
      </NearViewport>
      <MapKey className="absolute bottom-12 right-4 hidden lg:flex" />
      <MapKey className="absolute left-3 top-[calc(4.5rem+0.75rem)] flex max-w-[calc(100%-4.5rem)] text-xs lg:hidden" />

      {/* the gate leaf, swung open on its hinge so you see the street */}
      <div className="sheet sheet-green leaf-frame relative flex flex-col justify-end px-6 pb-10 pt-9 text-stencil-white sm:px-10 lg:absolute lg:inset-y-0 lg:left-0 lg:w-[42%] lg:px-14 lg:pb-16 lg:pt-28 lg:shadow-[28px_0_44px_-24px_rgb(0_0_0/0.45)]">
        <span className="absolute inset-y-[18%] right-0 hidden w-2.5 flex-col justify-between lg:flex" aria-hidden="true">
          <span className="h-14 rounded-l-sm bg-[#0a2f24]" /><span className="h-14 rounded-l-sm bg-[#0a2f24]" />
        </span>
        <h1 className="stencil text-[clamp(2.9rem,6.3vw,6rem)]">
          Good internet starts<br /> on your street.
        </h1>
        <p className="mt-5 max-w-md text-[1.05rem] leading-relaxed text-stencil-white/85 sm:text-lg lg:mt-6">
          See whose network reaches you, what it costs, and pay with M-Pesa in seconds.
        </p>
        <div className="mt-6 flex flex-wrap gap-3 lg:mt-8">
          <button onClick={onFind} className="plate plate-sun"><Crosshair size={20} /> Find internet near me</button>
          <Link href="/signup" className="plate plate-white">I run an ISP <ArrowRight size={19} /></Link>
        </div>
      </div>
    </section>
  );
}

function MapKey({ className, plain }: { className?: string; plain?: boolean }) {
  const items: [string, string][] = [["bg-coral", "Provider's tower"], ["bg-signal", "Its reach and signal"], ["bg-sun", "Homes online"]];
  return (
    <ul aria-label="Map key" className={cx("flex-wrap gap-x-5 gap-y-2 text-sm",
      plain ? "text-stencil-white/80" : "rounded-md bg-stencil-white/92 px-4 py-2.5 text-rail shadow-[0_8px_20px_-12px_rgb(23_21_31/0.5)]", className)}>
      {items.map(([c, l]) => <li key={l} className="inline-flex items-center gap-2"><span className={cx("size-2.5 rounded-full ring-2 ring-white/70", c)} />{l}</li>)}
    </ul>
  );
}

/* ---- for providers: three words, one terminal ------------------------------------------------ */

const STEPS = [
  { word: "Plug in.", body: "Paste one script in WinBox. The router opens its own secure tunnel to Syltech: no public IP, no port forwarding.",
    where: "WinBox · New Terminal", lines: ["/import syltech-setup.rsc", "secure tunnel … up", "Syltech can now manage this router", "Back to your Syltech dashboard"] },
  { word: "Price it.", body: "Your speeds, prices and durations: an hour for KES 20, a month of 10 Mbps for KES 2,000. Every router gets them by itself.",
    where: "Syltech · Packages", lines: ["Hotspot  1 Hour     KES 20     3 routers", "Hotspot  Full Day   KES 60     3 routers", "PPPoE    Home 10    KES 2,000  Ruiru", "All routers up to date"] },
  { word: "Get paid.", body: "Customers pay by M-Pesa straight to your paybill. They're online in seconds and off when time runs out. Nobody calls you.",
    where: "Syltech · Payments", lines: ["KES 60   QKX12AB   Full Day   paid", "→ device A4:5E:60:12:34:56 online", "… 24 hours later", "→ time up: switched off"] },
];

function ForIsps() {
  const [step, setStep] = useState(0);
  const [typed, setTyped] = useState(0);
  const [auto, setAuto] = useState(true);
  const lines = STEPS[step].lines;
  const [still, setStill] = useState(false);
  useEffect(() => { setStill(window.matchMedia("(prefers-reduced-motion: reduce)").matches); }, []);
  useEffect(() => { setTyped(still ? STEPS[step].lines.length : 0); }, [step, still]);
  useEffect(() => {
    if (typed >= lines.length) {
      if (!auto || still) return;
      const t = setTimeout(() => setStep((s) => (s + 1) % STEPS.length), 3200);
      return () => clearTimeout(t);
    }
    const t = setTimeout(() => setTyped((n) => n + 1), 600);
    return () => clearTimeout(t);
  }, [typed, lines.length, auto, still]);
  return (
    <section id="features" className="sheet sheet-cobalt scroll-mt-16 text-stencil-white">
      <div className="mx-auto max-w-[1400px] px-4 py-20 sm:px-8 sm:py-28">
        <h2 className="stencil max-w-4xl text-[clamp(2.8rem,5.6vw,5.4rem)]">For internet providers: your whole network, minus the phone calls.</h2>
        <div className="mt-14 grid gap-12 lg:grid-cols-[1fr_1.05fr] lg:items-center">
          <ol>
            {STEPS.map((s, i) => (
              <li key={s.word}>
                <button onClick={() => { setStep(i); setAuto(false); }} aria-pressed={step === i}
                  className={cx("stencil block text-left text-[clamp(3.6rem,8vw,6rem)] transition-colors duration-300",
                    step === i ? "text-stencil-white" : "text-stencil-white/55 hover:text-stencil-white/80")}>
                  {s.word}
                </button>
                <div className={cx("grid transition-[grid-template-rows,opacity] duration-500", step === i ? "grid-rows-[1fr] opacity-100" : "grid-rows-[0fr] opacity-0")}>
                  <p className="overflow-hidden"><span className="block max-w-md pb-5 pt-1 text-lg text-stencil-white/85">{s.body}</span></p>
                </div>
              </li>
            ))}
          </ol>
          <div className="overflow-hidden rounded-xl bg-rail shadow-[0_30px_60px_-30px_rgb(0_0_0/0.7)]">
            <div className="flex items-center justify-between border-b border-white/10 px-5 py-3.5">
              <span className="text-sm text-stencil-white/60">Example · {STEPS[step].where}</span>
              <span className="flex gap-1.5" aria-hidden="true">{STEPS.map((_, i) => <span key={i} className={cx("h-1.5 w-6 rounded-full", i === step ? "bg-stencil-white" : "bg-white/15")} />)}</span>
            </div>
            <pre className="min-h-64 overflow-x-auto px-5 py-6 font-mono text-[11.5px] leading-8 text-[#f3ece2] sm:px-6 sm:text-[13.5px]" aria-live="polite">
              {lines.slice(0, typed).map((l, i) => <div key={`${step}-${i}`} style={{ animation: "fade-up .35s cubic-bezier(.16,1,.3,1)" }}>{l}</div>)}
              {typed < lines.length && <span className="inline-block h-4 w-2 animate-pulse bg-sun align-middle" />}
            </pre>
          </div>
        </div>
      </div>
    </section>
  );
}

/* ---- the hotspot page --------------------------------------------------------------------------- */

const PKGS = [["1 Hour", "20", "5 Mbps"], ["3 Hours", "40", "5 Mbps"], ["Full Day", "60", "5 Mbps"], ["Weekly", "300", "2 devices"]];

function Portal() {
  const [sel, setSel] = useState(2);
  const [stage, setStage] = useState<"pick" | "prompt" | "online">("pick");
  useEffect(() => {
    if (stage === "pick") return;
    const t = setTimeout(() => setStage(stage === "prompt" ? "online" : "pick"), stage === "prompt" ? 1800 : 3600);
    return () => clearTimeout(t);
  }, [stage]);
  return (
    <section className="sheet sheet-oxide text-stencil-white">
      <div className="mx-auto grid max-w-[1400px] items-center gap-14 px-4 py-20 sm:px-8 sm:py-28 lg:grid-cols-[1fr_1.1fr]">
        <div>
          <h2 className="stencil text-[clamp(2.8rem,5.6vw,5.4rem)]">A hotspot page that sells for you.</h2>
          <p className="mt-6 max-w-md text-lg text-stencil-white/85">Customers join your Wi-Fi, pick a package and approve an M-Pesa prompt, or type a voucher from a shop. Seconds later they&rsquo;re online.</p>
          <p className="mt-4 text-stencil-white/70">Try it on the phone: an example hotspot page, as your customers see it.</p>
        </div>
        <div className="flex justify-center lg:justify-start">
          <div className="w-[300px] rounded-[2.6rem] bg-rail p-2.5 shadow-[0_40px_70px_-30px_rgb(0_0_0/0.75)]">
            <div className="relative min-h-[520px] overflow-hidden rounded-[2.1rem] bg-limewash px-4 pb-6 pt-8 text-rail">
              <p className="flex items-center gap-2 font-semibold"><span className="flex size-7 items-center justify-center rounded-md bg-coral text-white"><Wifi size={15} /></span>Mtaani Wi-Fi</p>
              {stage === "online" ? (
                <div className="flex flex-col items-center py-16 text-center" style={{ animation: "fade-up .4s cubic-bezier(.16,1,.3,1)" }}>
                  <span className="flex size-16 items-center justify-center rounded-full bg-sun"><Check size={30} strokeWidth={3} /></span>
                  <p className="stencil mt-5 text-4xl">You&rsquo;re online</p>
                  <p className="mt-1 text-sm text-ink-2">{PKGS[sel][0]} · ends tomorrow at this time</p>
                </div>
              ) : (
                <>
                  <div className="mt-5 flex flex-col">
                    {PKGS.map(([n, p, sp], i) => (
                      <button key={n} onClick={() => setSel(i)} disabled={stage !== "pick"}
                        className={cx("flex items-center justify-between border-b border-[#ddd2bf] px-1 py-3 text-left transition-colors last:border-b-0",
                          sel === i ? "text-rail" : "text-rail/55 hover:text-rail")}>
                        <span><span className="block font-semibold">{n}</span><span className="text-xs">{sp}</span></span>
                        <span className="flex items-center gap-2 font-semibold tabular"><span className={cx("size-3 rounded-full border-2", sel === i ? "border-rail bg-sun" : "border-[#bdb19c]")} />KES {p}</span>
                      </button>
                    ))}
                  </div>
                  <button onClick={() => setStage("prompt")} disabled={stage !== "pick"} className="plate plate-ink mt-5 h-12 w-full px-3 text-[1.05rem]">
                    {stage === "prompt" ? <><LoaderCircle size={17} className="animate-spin" /> Check your phone</> : <>Pay KES {PKGS[sel][1]} · M-Pesa</>}
                  </button>
                  <p className="mt-3 text-center text-xs text-ink-2">Have a voucher? Type the code instead.</p>
                </>
              )}
              {stage === "prompt" && (
                <div className="absolute inset-x-3 top-3 rounded-xl bg-white p-3 text-[13px] shadow-[0_14px_30px_-12px_rgb(23_21_31/0.5)]" style={{ animation: "fade-up .3s cubic-bezier(.16,1,.3,1)" }}>
                  <p className="font-semibold">M-PESA</p>
                  <p className="mt-0.5 text-ink-2">Pay KES {PKGS[sel][1]} to Mtaani Wi-Fi? Enter your PIN.</p>
                </div>
              )}
            </div>
          </div>
        </div>
      </div>
    </section>
  );
}

/* ---- pricing: a painted price board -------------------------------------------------------------- */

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
    <section id="pricing" className="scroll-mt-16 bg-limewash text-rail">
      <div className="mx-auto grid max-w-[1400px] gap-12 px-4 py-20 sm:px-8 sm:py-28 lg:grid-cols-[1fr_1.1fr] lg:items-center">
        <div>
          <h2 className="stencil text-[clamp(2.8rem,5.6vw,5.4rem)]">Pay for the customers you actually serve.</h2>
          <p className="mt-6 max-w-md text-lg text-ink-2">One monthly fee from your active customers. Homes and hotspot users are priced separately, and a type you don&rsquo;t sell costs nothing. No limit on routers.</p>
          <p className="mt-4 max-w-md text-sm text-muted">Active: a home whose service hasn&rsquo;t run out, or a phone that bought something in the last 30 days.</p>
        </div>
        <div className="relative rounded-lg border-[7px] border-oxide bg-stencil-white px-6 py-7 shadow-[0_24px_44px_-28px_rgb(23_21_31/0.55)] sm:px-9 sm:py-9">
          <p className="stencil text-3xl text-oxide">Syltech price board</p>
          <PriceRow label="PPPoE homes" value={pppoe} onChange={setPppoe} max={2000} fee={p} />
          <PriceRow label="Hotspot users" value={hotspot} onChange={setHotspot} max={3000} fee={h} />
          <div className="mt-2 flex flex-col items-start gap-1 border-t-[3px] border-rail pt-5 sm:flex-row sm:items-end sm:justify-between">
            <span className="text-ink-2">You&rsquo;d pay a month</span>
            <span className="stencil tabular text-[clamp(3rem,6vw,4.6rem)] leading-none text-oxide">{tariff ? kes(p + h) : "…"}</span>
          </div>
          <Link href="/signup" className="plate plate-ink mt-7 w-full">Create your ISP account <ArrowRight size={19} /></Link>
        </div>
      </div>
    </section>
  );
}

function PriceRow({ label, value, onChange, max, fee }: { label: string; value: number; onChange: (n: number) => void; max: number; fee: number }) {
  return (
    <label className="mt-5 block border-t border-dashed border-[#cfc3ad] pt-5">
      <span className="flex items-baseline justify-between gap-4">
        <span className="text-lg">{label} <span className="stencil tabular ml-1 text-2xl">{value.toLocaleString()}</span></span>
        <span className="tabular font-semibold">{kes(fee)}</span>
      </span>
      <input type="range" min={0} max={max} step={10} value={value} onChange={(e) => onChange(Number(e.target.value))} className="mt-3 w-full" />
    </label>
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
  // The nav's search box (and /?area=… from other pages) lands here.
  useEffect(() => {
    const take = (area: string) => {
      const hit = PLACES.find(([n]) => n.toLowerCase().includes(area.toLowerCase()));
      if (hit) search(hit[1], hit[2], hit[0]);
      else { setQuery(area); setNote(area ? `We don't know "${area}" yet. Pick the nearest place from the list, or use your location.` : ""); }
    };
    const area = new URLSearchParams(window.location.search).get("area");
    if (area) take(area.trim());
    const on = (e: Event) => { const a = String((e as CustomEvent).detail ?? "").trim(); if (a) take(a); else locate(); };
    window.addEventListener("syltech:find", on);
    return () => window.removeEventListener("syltech:find", on);
  }, [search, locate]);

  const matches = query.trim().length >= 2 ? PLACES.filter(([n]) => n.toLowerCase().includes(query.trim().toLowerCase())).slice(0, 6) : [];
  const sites = useMemo(() => sitesOf(isps ?? []), [isps]);
  const focus = useMemo(() => (you ? { center: you, zoom: 13.4 } : null), [you]);

  return (
    <section id="near" className="scroll-mt-16 bg-limewash text-rail">
      <div className="mx-auto max-w-[1400px] border-t-[3px] border-rail px-4 py-20 sm:px-8 sm:py-28">
        <div className="grid gap-8 lg:grid-cols-[1fr_auto] lg:items-end">
          <div>
            <h2 className="stencil text-[clamp(3.2rem,7vw,6rem)]">Internet near you.</h2>
            <p className="mt-4 max-w-xl text-lg text-ink-2">See which providers&rsquo; networks reach where you are, what they charge, and buy a package on the spot.</p>
          </div>
          <div className="flex flex-col gap-3 sm:flex-row lg:w-[560px]">
            <button onClick={locate} disabled={busy} className="plate plate-sun shrink-0">
              {busy ? <LoaderCircle size={19} className="animate-spin" /> : <Crosshair size={19} />} Use my location
            </button>
            <div className="relative flex-1">
              <Search size={18} className="pointer-events-none absolute left-3.5 top-1/2 -translate-y-1/2 text-muted" />
              <input value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Or type your estate or town" aria-label="Your estate or town"
                className="h-[3.25rem] w-full rounded-md border-2 border-rail/80 bg-stencil-white pl-10 pr-3 text-rail placeholder:text-muted focus:border-rail focus:outline-none focus:ring-4 focus:ring-sun/50" />
              {matches.length > 0 && (
                <ul className="absolute inset-x-0 top-full z-20 mt-1 overflow-hidden rounded-md border-2 border-rail bg-stencil-white shadow-[0_16px_32px_-16px_rgb(23_21_31/0.45)]">
                  {matches.map(([n, lat, lng]) => (
                    <li key={n}><button onClick={() => { setQuery(""); search(lat, lng, n); }} className="flex w-full items-center gap-2 px-4 py-2.5 text-left hover:bg-limewash"><MapPin size={15} className="text-oxide" />{n}</button></li>
                  ))}
                </ul>
              )}
            </div>
          </div>
        </div>
        {note && <p className="mt-4 text-sm font-medium text-oxide">{note}</p>}
        <p className="mt-3 text-sm text-muted lg:text-right">Your location is rounded to about 1 km and never stored.</p>

        <div className="mt-8 grid gap-6 lg:grid-cols-[1.45fr_1fr]">
          <div className="sheet sheet-green leaf-frame relative rounded-lg p-3">
            <NearViewport className="h-[400px] overflow-hidden rounded-[4px] lg:h-[540px]">
              <RegionMap center={you ?? HOME_AREA} zoom={you ? 13.4 : 12} sites={sites} you={you} focus={focus} spin={!you}
                onSiteClick={(s) => setFocusSlug(s.id.replace(/-\d+$/, ""))} className="h-full w-full" label="Map of internet providers near you" />
            </NearViewport>
          </div>
          <div aria-live="polite">
            {isps === null ? (
              <div className="flex h-full flex-col justify-center border-y-[3px] border-rail py-10">
                <p className="stencil text-4xl">Where are you?</p>
                <p className="mt-3 max-w-sm text-ink-2">Share your location or pick your estate and the providers whose network reaches you will show up here.</p>
              </div>
            ) : isps.length === 0 ? (
              <div className="border-y-[3px] border-rail py-10">
                <p className="stencil text-4xl">No provider here yet.</p>
                <p className="mt-3 max-w-sm text-ink-2">Nobody on Syltech covers {where} yet. Run an internet business around here? Put your network on the map.</p>
                <Link href="/signup" className="plate plate-ink mt-6">Start as a provider <ArrowRight size={18} /></Link>
              </div>
            ) : (
              <>
                <p className="border-b-[3px] border-rail pb-3 text-ink-2">{isps.length === 1 ? "1 provider reaches" : `${isps.length} providers reach`} {where}</p>
                <ul>
                  {isps.map((i) => (
                    <li key={i.slug} className={cx("border-b border-[#cfc3ad] py-5 transition-colors", focusSlug === i.slug && "bg-stencil-white")}>
                      <div className="flex items-baseline justify-between gap-3">
                        <h3 className="stencil text-[2rem]">{i.name}</h3>
                        <span className="tabular text-sm text-ink-2">{i.distance_km} km</span>
                      </div>
                      <p className="mt-1 text-ink-2">
                        {[i.cheapest_hotspot && `Wi-Fi from ${kes(i.cheapest_hotspot)}`, i.cheapest_home && `home internet from ${kes(i.cheapest_home)}`].filter(Boolean).join(" · ") || "Packages coming soon"}
                      </p>
                      <Link href={`/portal/${i.slug}`} className="plate plate-sun mt-4 h-11 text-[1.1rem]">See packages <ArrowRight size={17} /></Link>
                    </li>
                  ))}
                </ul>
              </>
            )}
          </div>
        </div>
      </div>
    </section>
  );
}

/* ---- guides & questions: the quiet wall --------------------------------------------------------- */

function Guides() {
  const [posts, setPosts] = useState<SitePost[] | null>(null);
  useEffect(() => { fetch("/api/v1/site/posts").then((r) => r.json()).then(setPosts).catch(() => setPosts([])); }, []);
  if (posts && posts.length === 0) return null;
  return (
    <section className="bg-limewash text-rail">
      <div className="mx-auto max-w-[1400px] px-4 pb-10 pt-8 sm:px-8">
        <div className="flex flex-wrap items-end justify-between gap-4">
          <h2 className="stencil text-[clamp(2.4rem,4.4vw,4rem)]">Setup guides and gotchas.</h2>
          <Link href="/guides" className="inline-flex items-center gap-1.5 font-semibold underline decoration-2 underline-offset-4 hover:decoration-oxide">All guides <ArrowRight size={16} /></Link>
        </div>
        <ul className="mt-8 border-t-[3px] border-rail">
          {(posts ?? []).slice(0, 4).map((p) => (
            <li key={p.slug} className="border-b border-[#cfc3ad]">
              <Link href={`/guides/${p.slug}`} className="group grid gap-1 py-6 sm:grid-cols-[170px_1fr_auto] sm:items-baseline sm:gap-8">
                <span className="text-sm font-semibold text-oxide">{CATEGORY[p.category] ?? p.category}</span>
                <span><span className="block text-xl font-semibold group-hover:underline group-hover:decoration-2 group-hover:underline-offset-4">{p.title}</span><span className="text-ink-2">{p.summary}</span></span>
                <span className="tabular text-sm text-muted">{p.reading_minutes} min read</span>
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
    <section id="faq" className="scroll-mt-16 bg-limewash text-rail">
      <div className="mx-auto grid max-w-[1400px] gap-10 px-4 pb-28 pt-16 sm:px-8 lg:grid-cols-[1fr_1.5fr]">
        <div>
          <h2 className="stencil text-[clamp(2.4rem,4.4vw,4rem)]">Questions people ask.</h2>
          <div className="mt-6 flex flex-wrap gap-2" role="tablist" aria-label="Who's asking">
            {([["customer", "Getting online"], ["isp", "Running an ISP"]] as const).map(([v, l]) => (
              <button key={v} role="tab" aria-selected={who === v} onClick={() => { setWho(v); setOpen(null); }}
                className={cx("plate h-11 px-4 text-[1.1rem]", who === v ? "plate-ink" : "text-rail shadow-[inset_0_0_0_2px_var(--rail)]")}>{l}</button>
            ))}
          </div>
        </div>
        <ul className="border-t-[3px] border-rail">
          {faqs === null ? <li className="py-6 text-ink-2">Loading…</li> : shown.map((f) => (
            <li key={f.id} className="border-b border-[#cfc3ad]">
              <button className="flex w-full items-center justify-between gap-4 py-5 text-left" aria-expanded={open === f.id} onClick={() => setOpen(open === f.id ? null : f.id)}>
                <span className="text-xl font-semibold">{f.question}</span>
                <ChevronDown size={22} className={cx("shrink-0 transition-transform duration-300", open === f.id && "rotate-180")} />
              </button>
              <div className={cx("grid transition-[grid-template-rows] duration-300", open === f.id ? "grid-rows-[1fr]" : "grid-rows-[0fr]")}>
                <div className="overflow-hidden"><div className="pb-6 text-lg [&>div>p:first-child]:mt-0"><Markdown source={f.answer} /></div></div>
              </div>
            </li>
          ))}
        </ul>
      </div>
    </section>
  );
}

/* ---- the gate again, closing -------------------------------------------------------------------- */

function Closing({ onFind }: { onFind: () => void }) {
  return (
    <section className="sheet sheet-green leaf-frame relative text-stencil-white">
      <div className="mx-auto flex max-w-[1400px] flex-col gap-10 px-6 py-24 sm:px-10 lg:flex-row lg:items-end lg:justify-between">
        <h2 className="stencil max-w-4xl text-[clamp(3rem,6.4vw,6rem)]">Looking for internet,<br /> or selling it?</h2>
        <div className="flex flex-wrap gap-3">
          <button onClick={onFind} className="plate plate-sun"><Crosshair size={20} /> Find internet</button>
          <Link href="/signup" className="plate plate-white">Start as a provider <ArrowRight size={19} /></Link>
        </div>
      </div>
    </section>
  );
}

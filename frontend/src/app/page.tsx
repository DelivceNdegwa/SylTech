"use client";

import dynamic from "next/dynamic";
import Link from "next/link";
import { useEffect, useMemo, useRef, useState } from "react";
import { ArrowRight, ChevronDown, Crosshair, LogIn, Wifi } from "lucide-react";

import { Markdown } from "@/components/markdown";
import { MapLoader } from "@/components/map-loader";
import { coverage, HOME_AREA, Near, NearViewport, viewOf } from "@/components/near-you";
import { CATEGORY, SiteFooter, SiteNav, type SiteFaq, type SitePost } from "@/components/site-chrome";
import { cx } from "@/components/ui";
import type { Band, Tariff } from "@/lib/api";
import { IfSignup } from "@/components/if-signup";

const RegionMap = dynamic(() => import("@/components/region-map").then((m) => m.RegionMap), {
  ssr: false,
  loading: () => <MapLoader />,
});

const kes = (n: number | string) => `KES ${Math.round(Number(n)).toLocaleString("en-KE")}`;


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
  // Every provider's Wi-Fi on Syltech; the map opens fitted to them (close up if they're in one area).
  const [cov, setCov] = useState<Awaited<ReturnType<typeof coverage>>>([]);
  useEffect(() => { void coverage().then(setCov).catch(() => {}); }, []);
  const sites = useMemo(() => cov.map((c, k) => ({ id: `${c.slug}-${k}`, lat: c.lat, lng: c.lng, reachKm: c.reach_km, label: c.isp, sub: c.area })), [cov]);
  const view = useMemo(() => viewOf(cov), [cov]);
  return (
    <section className="relative">
      <NearViewport className="hero-map h-[78svh] min-h-[520px] w-full sm:h-[86svh]">
        <RegionMap center={view?.center ?? HOME_AREA} zoom={view ? Math.min(view.zoom, 13.7) : 13.7} focus={view} sites={sites} inset={{ bottom: 0.42, left: 0.3 }} className="h-full w-full" label="3D map of internet providers on Syltech, their towers and how far they reach" />
      </NearViewport>
      <div className="pointer-events-none absolute inset-x-0 bottom-0 bg-gradient-to-t from-page from-35% via-page/80 to-transparent pb-8 pt-24 sm:pb-12">
        <div className="pointer-events-auto mx-auto max-w-6xl px-4">
          <h1 className="max-w-3xl text-[2.6rem] font-semibold leading-[1.02] tracking-[-0.03em] text-ink sm:text-6xl">
            Good internet starts on your street.
          </h1>
          <p className="mt-4 max-w-xl text-lg text-ink-2">
            Already connected? Sign in to see your package, renew with M-Pesa and get help. New here? Find a provider whose network reaches you. Run the network yourself? Manage every router, package and payment from here.
          </p>
          <div className="mt-6 flex flex-wrap items-center gap-3">
            <Link href="/account" className="inline-flex h-12 items-center gap-2 rounded-xl bg-violet px-5 font-semibold text-white shadow-[0_10px_24px_-10px_rgb(107_76_240/0.7)] transition-colors hover:bg-violet-hover">
              <LogIn size={18} /> Sign in to my internet
            </Link>
            <button onClick={onFind} className="inline-flex h-12 items-center gap-2 rounded-xl border border-ink/15 bg-surface/80 px-5 font-medium text-ink backdrop-blur hover:border-ink/40">
              <Crosshair size={18} /> Find internet near me
            </button>
            <IfSignup>
              <Link href="/signup" className="inline-flex h-12 items-center gap-2 rounded-xl border border-ink/15 bg-surface/80 px-5 font-medium text-ink backdrop-blur hover:border-ink/40">
                I run an ISP <ArrowRight size={17} />
              </Link>
            </IfSignup>
          </div>
          <Legend />
        </div>
      </div>
    </section>
  );
}

function Legend() {
  const items: [string, string][] = [["bg-coral", "Provider's Wi-Fi"], ["bg-signal", "How far it reaches"]];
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
        <IfSignup otherwise={<p className="mt-6 text-center text-sm text-ink-2">New ISPs join Syltech by invitation for now. Already invited? Use the link in your email.</p>}>
          <Link href="/signup" className="mt-6 flex h-12 items-center justify-center gap-2 rounded-xl bg-ink font-semibold text-page hover:bg-teal-hover">Create your ISP account <ArrowRight size={17} /></Link>
        </IfSignup>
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
          <Link href="/account" className="inline-flex h-12 items-center gap-2 rounded-xl bg-violet px-5 font-semibold text-white hover:bg-violet-hover"><LogIn size={18} /> Sign in</Link>
          <button onClick={onFind} className="inline-flex h-12 items-center gap-2 rounded-xl border border-page/25 px-5 font-medium text-page hover:border-page/60"><Crosshair size={18} /> Find internet</button>
          <IfSignup><Link href="/signup" className="inline-flex h-12 items-center gap-2 rounded-xl bg-page px-5 font-semibold text-ink">Start as a provider <ArrowRight size={17} /></Link></IfSignup>
        </div>
      </div>
    </section>
  );
}

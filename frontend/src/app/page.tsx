"use client";

import dynamic from "next/dynamic";
import Link from "next/link";
import { useEffect, useMemo, useRef, useState } from "react";
import { ArrowRight, Banknote, ChevronDown, Gauge, Network, Search, ShieldCheck, Smartphone, Ticket, Users, Wifi } from "lucide-react";

import { Markdown } from "@/components/markdown";
import { CATEGORY, SiteFooter, SiteNav, type SiteFaq, type SitePost } from "@/components/site-chrome";
import { cx } from "@/components/ui";
import type { FleetUnit } from "@/components/three/fleet-scene";
import type { Band, Tariff } from "@/lib/api";

const FleetScene = dynamic(() => import("@/components/three/fleet-scene").then((m) => m.FleetScene), {
  ssr: false,
  loading: () => <div className="h-full w-full animate-pulse rounded-xl bg-surface" />,
});

const kes = (n: number) => `KES ${Math.round(n).toLocaleString("en-KE")}`;

export default function Landing() {
  return (
    <div className="min-h-dvh bg-black text-ink">
      <SiteNav />
      <main>
        <Hero />
        <Steps />
        <Features />
        <Pricing />
        <PortalPreview />
        <Guides />
        <Faqs />
        <FinalCta />
      </main>
      <SiteFooter />
    </div>
  );
}

/* ---- hero: a live fleet ----------------------------------------------------------------------- */

const NAMES = ["Kahawa West", "Ruiru Tower", "Juja POP", "Githurai 45", "Thika Rd", "Roysambu"]; // 6 fit the panel

function useDemoFleet(): FleetUnit[] {
  const [units, setUnits] = useState<FleetUnit[]>(() =>
    NAMES.map((name, i) => ({ id: String(i), name, status: i === 4 ? "connecting" : "online", clients: 40 + ((i * 53) % 180), errorsDelta: 0 })));
  useEffect(() => {
    const t = setInterval(() => {
      setUnits((us) => us.map((u, i) => {
        const roll = Math.random();
        if (u.status === "offline") return roll < 0.5 ? { ...u, status: "online" } : u;
        if (u.status === "connecting") return { ...u, status: "online" };
        if (roll < 0.04 && i !== 0) return { ...u, status: "offline", clients: 0 };
        return { ...u, clients: Math.max(5, u.clients + Math.round((Math.random() - 0.45) * 18)) };
      }));
    }, 2200);
    return () => clearInterval(t);
  }, []);
  return units;
}

function Hero() {
  const units = useDemoFleet();
  const [hover, setHover] = useState<string | null>(null);
  const online = units.filter((u) => u.status === "online").length;
  const clients = units.reduce((a, u) => a + (u.status === "online" ? u.clients : 0), 0);
  const focus = units.find((u) => u.id === hover);
  return (
    <section className="relative overflow-hidden">
      <div className="pointer-events-none absolute inset-0 bg-[radial-gradient(ellipse_at_70%_20%,rgba(255,255,255,0.08),transparent_55%)]" />
      <div className="relative mx-auto grid max-w-6xl items-center gap-10 px-4 pb-16 pt-10 lg:grid-cols-[1.05fr_1fr] lg:pt-20">
        <div>
          <p className="inline-flex items-center gap-2 rounded-full border border-line-strong px-3 py-1 text-xs text-ink-2">
            <span className="size-1.5 rounded-full bg-led-green" /> Built for MikroTik ISPs in Kenya
          </p>
          <h1 className="mt-5 text-4xl font-semibold leading-[1.05] tracking-tight text-white sm:text-6xl">
            Run your ISP<br />from one screen.
          </h1>
          <p className="mt-5 max-w-lg text-lg text-ink-2">
            Connect your MikroTik routers in minutes, sell hotspot and PPPoE packages, and get paid by M-Pesa. Customers switch on when they pay and off when time runs out. No one has to touch WinBox.
          </p>
          <div className="mt-8 flex flex-wrap gap-3">
            <Link href="/signup" className="inline-flex h-12 items-center gap-2 rounded-xl bg-white px-5 font-semibold text-black hover:bg-white/90">Start free <ArrowRight size={18} /></Link>
            <Link href="/find" className="inline-flex h-12 items-center gap-2 rounded-xl border border-line-strong px-5 text-white hover:border-white/50"><Wifi size={18} /> I&rsquo;m an internet customer</Link>
          </div>
          <dl className="mt-10 grid max-w-md grid-cols-3 gap-4">
            {[["2 min", "to connect a router"], ["0", "ports to open"], ["24/7", "auto on & off"]].map(([v, l]) => (
              <div key={l}><dt className="sr-only">{l}</dt><dd className="readout text-2xl text-white">{v}</dd><p className="mt-1 text-xs text-muted">{l}</p></div>
            ))}
          </dl>
        </div>
        <div className="relative">
          <div className="relative h-[420px] overflow-hidden rounded-2xl border border-line bg-[#070707] sm:h-[480px]">
            <FleetScene units={units} hoveredId={hover} onHover={setHover} distance={1.45} className="h-full w-full" label="Example network of routers" />
            <div className="pointer-events-none absolute left-4 top-4 flex gap-3 font-mono text-xs">
              <span className="rounded-md bg-black/70 px-2 py-1 text-led-green">{online}/{units.length} online</span>
              <span className="rounded-md bg-black/70 px-2 py-1 text-ink-2">{clients.toLocaleString()} customers connected</span>
            </div>
            <div className="pointer-events-none absolute bottom-4 left-4 right-4 flex items-end justify-between gap-3">
              <p className="rounded-md bg-black/70 px-2.5 py-1.5 text-xs text-ink-2">
                {focus ? <><span className="text-white">{focus.name}</span> · {focus.status === "online" ? `${focus.clients} customers` : focus.status}</> : "Example network · hover a router"}
              </p>
              <span className="rounded-md bg-black/70 px-2 py-1 font-mono text-[10px] text-muted">LIVE DEMO</span>
            </div>
          </div>
          <ActivityTicker />
        </div>
      </div>
    </section>
  );
}

const EVENTS = [
  ["payment", "KES 50 · Full Day · Kahawa West"], ["online", "Thika Rd back online"], ["payment", "KES 1,500 · Home 5 Mbps · Ruiru"],
  ["expiry", "3 customers expired · switched off"], ["voucher", "Voucher used · 1 Hour · Juja"], ["payment", "KES 20 · 1 Hour · Githurai 45"],
];

function ActivityTicker() {
  const [i, setI] = useState(0);
  useEffect(() => { const t = setInterval(() => setI((x) => x + 1), 2600); return () => clearInterval(t); }, []);
  const shown = [0, 1, 2].map((k) => EVENTS[(i + k) % EVENTS.length]);
  const dot = { payment: "bg-led-green", online: "bg-white", expiry: "bg-led-amber", voucher: "bg-teal" } as Record<string, string>;
  return (
    <ul className="mt-3 flex flex-col gap-1.5" aria-label="Example activity">
      {shown.map(([kind, text], k) => (
        <li key={`${i}-${k}`} className={cx("flex items-center gap-2.5 rounded-lg border border-line bg-surface px-3 py-2 text-sm transition-all duration-500", k === 0 ? "text-white" : "text-ink-2 opacity-70")}
          style={{ animation: k === 0 ? "fade-up .5s ease-out" : undefined }}>
          <span className={cx("size-1.5 rounded-full", dot[kind])} />{text}
        </li>
      ))}
    </ul>
  );
}

/* ---- how it works ---------------------------------------------------------------------------- */

const STEPS = [
  { title: "Connect your router", body: "Paste one script into WinBox. The router opens a secure tunnel to Syltech by itself: no public IP, no port forwarding.",
    lines: ["[admin@MikroTik] > /import syltech-setup.rsc", "Creating secure tunnel… done", "Allowing Syltech's API over the tunnel… done", "Syltech: setup finished. Return to the dashboard."] },
  { title: "Create packages", body: "Set speeds, prices and durations: 1 hour for KES 20, a month of 10 Mbps for KES 2,000. Syltech puts them on every router.",
    lines: ["+ Speed 5 Mbps / 2 Mbps", "+ Hotspot \"1 Hour\"  KES 20   → 3 routers", "+ PPPoE   \"Home 10\" KES 2,000 → Ruiru Tower", "✓ All routers up to date"] },
  { title: "Get paid, automatically", body: "Customers pay by M-Pesa on your hotspot page or from a prompt you send. They go online at once and off when time runs out.",
    lines: ["M-Pesa  KES 50  QKX12AB  paid", "→ Full Day switched on for A4:5E:60:12:34:56", "… 24 hours later", "→ time up: switched off, session ended"] },
];

function Steps() {
  const [step, setStep] = useState(0);
  const [typed, setTyped] = useState(0);
  const lines = STEPS[step].lines;
  useEffect(() => { setTyped(0); }, [step]);
  useEffect(() => {
    if (typed >= lines.length) {
      const t = setTimeout(() => setStep((s) => (s + 1) % STEPS.length), 2600);
      return () => clearTimeout(t);
    }
    const t = setTimeout(() => setTyped((n) => n + 1), 700);
    return () => clearTimeout(t);
  }, [typed, lines.length]);
  return (
    <section className="border-t border-line">
      <div className="mx-auto grid max-w-6xl gap-10 px-4 py-20 lg:grid-cols-2">
        <div>
          <p className="label-mono">How it works</p>
          <h2 className="mt-2 text-3xl font-semibold tracking-tight text-white">From router to revenue in three steps</h2>
          <ol className="mt-8 flex flex-col gap-2">
            {STEPS.map((s, i) => (
              <li key={s.title}>
                <button onClick={() => setStep(i)} aria-pressed={step === i}
                  className={cx("w-full rounded-xl border px-5 py-4 text-left transition-colors", step === i ? "border-white/50 bg-surface" : "border-line hover:border-white/25")}>
                  <span className="flex items-center gap-3">
                    <span className={cx("flex size-7 items-center justify-center rounded-full font-mono text-xs", step === i ? "bg-white text-black" : "bg-surface-2 text-ink-2")}>{i + 1}</span>
                    <span className="font-medium text-white">{s.title}</span>
                  </span>
                  {step === i && <span className="mt-2 block pl-10 text-sm text-ink-2">{s.body}</span>}
                </button>
              </li>
            ))}
          </ol>
        </div>
        <div className="self-center overflow-hidden rounded-2xl border border-line-strong bg-[#050505] shadow-[0_0_80px_-30px_rgba(255,255,255,0.25)]">
          <div className="flex items-center gap-1.5 border-b border-line px-4 py-2.5">
            {[0, 1, 2].map((d) => <span key={d} className="size-2.5 rounded-full bg-line-strong" />)}
            <span className="ml-3 font-mono text-xs text-muted">{["WinBox · New Terminal", "Syltech · Packages", "Syltech · Payments"][step]}</span>
          </div>
          <pre className="min-h-56 px-5 py-5 font-mono text-[13px] leading-7 text-[#dcdcdc]" aria-live="polite">
            {lines.slice(0, typed).map((l, i) => <div key={i} style={{ animation: "fade-up .35s ease-out" }}>{l}</div>)}
            {typed < lines.length && <span className="inline-block h-4 w-2 animate-pulse bg-white align-middle" />}
          </pre>
        </div>
      </div>
    </section>
  );
}

/* ---- features ------------------------------------------------------------------------------- */

const FEATURES = [
  { icon: Network, title: "Every router, live", body: "Status, customers online, traffic and errors for each MikroTik, in 3D. Know a site is down before the calls start." },
  { icon: Gauge, title: "Speeds & packages", body: "Your own speeds, prices and durations, from minutes to months. Syltech keeps every router's profiles in sync." },
  { icon: Users, title: "PPPoE & hotspot customers", body: "Logins created on the router for you. Expiring-soon warnings a week ahead. Switch anyone off in one click." },
  { icon: Smartphone, title: "M-Pesa built in", body: "Your own paybill or till (or Kopo Kopo). Customers pay, switch on instantly, and every payment is tracked." },
  { icon: Ticket, title: "Vouchers", body: "Print codes to sell in shops, or send one to a customer who paid cash. Each code works once." },
  { icon: ShieldCheck, title: "Secure by default", body: "Routers dial out through encrypted tunnels. Payment keys are sealed with your business's own key." },
];

function Features() {
  return (
    <section id="features" className="scroll-mt-20 border-t border-line">
      <div className="mx-auto max-w-6xl px-4 py-20">
        <p className="label-mono">Features</p>
        <h2 className="mt-2 max-w-xl text-3xl font-semibold tracking-tight text-white">Everything an ISP does every day, without the spreadsheets</h2>
        <div className="mt-10 grid gap-1.5 sm:grid-cols-2 lg:grid-cols-3">
          {FEATURES.map((f) => (
            <div key={f.title} className="group relative overflow-hidden rounded-xl border border-line bg-surface px-6 py-6 transition-colors hover:border-white/30">
              <div className="pointer-events-none absolute -right-10 -top-10 size-32 rounded-full bg-white/5 opacity-0 blur-2xl transition-opacity group-hover:opacity-100" />
              <f.icon size={22} className="text-white" />
              <h3 className="mt-4 font-medium text-white">{f.title}</h3>
              <p className="mt-1.5 text-sm text-ink-2">{f.body}</p>
            </div>
          ))}
        </div>
      </div>
    </section>
  );
}

/* ---- pricing calculator (real tariff) --------------------------------------------------------- */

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
    <section id="pricing" className="scroll-mt-20 border-t border-line">
      <div className="mx-auto grid max-w-6xl gap-10 px-4 py-20 lg:grid-cols-2">
        <div>
          <p className="label-mono">Pricing</p>
          <h2 className="mt-2 text-3xl font-semibold tracking-tight text-white">Pay for what you serve</h2>
          <p className="mt-4 max-w-md text-ink-2">A monthly fee by your active customers: PPPoE and hotspot are priced separately, and a type you don&rsquo;t sell costs nothing. No limits on routers or customers.</p>
          <p className="mt-3 text-sm text-muted">Active means a PPPoE customer whose service hasn&rsquo;t expired, or a hotspot device that bought something in the last 30 days.</p>
        </div>
        <div className="rounded-2xl border border-line-strong bg-surface p-6">
          <Slider label="PPPoE customers" value={pppoe} onChange={setPppoe} max={2000} />
          <Slider label="Hotspot users" value={hotspot} onChange={setHotspot} max={3000} />
          <dl className="mt-6 flex flex-col gap-2 border-t border-line pt-5 text-sm">
            <div className="flex justify-between"><dt className="text-ink-2">PPPoE</dt><dd className="font-mono text-white">{kes(p)}</dd></div>
            <div className="flex justify-between"><dt className="text-ink-2">Hotspot</dt><dd className="font-mono text-white">{kes(h)}</dd></div>
          </dl>
          <div className="mt-4 flex items-baseline justify-between border-t border-line pt-4">
            <span className="text-white">Your monthly fee</span>
            <span className="readout text-4xl text-white">{tariff ? kes(p + h) : "…"}</span>
          </div>
          <Link href="/signup" className="mt-6 flex h-12 items-center justify-center gap-2 rounded-xl bg-white font-semibold text-black hover:bg-white/90">Start free <ArrowRight size={18} /></Link>
        </div>
      </div>
    </section>
  );
}

function Slider({ label, value, onChange, max }: { label: string; value: number; onChange: (n: number) => void; max: number }) {
  return (
    <label className="mt-4 block first:mt-0">
      <span className="flex items-baseline justify-between text-sm"><span className="text-ink-2">{label}</span><span className="font-mono text-lg text-white">{value.toLocaleString()}</span></span>
      <input type="range" min={0} max={max} step={10} value={value} onChange={(e) => onChange(Number(e.target.value))}
        className="mt-2 w-full accent-white" aria-label={label} />
    </label>
  );
}

/* ---- what customers see ---------------------------------------------------------------------- */

function PortalPreview() {
  const pkgs = [["1 Hour", "20", "5 Mbps"], ["3 Hours", "40", "5 Mbps"], ["Full Day", "60", "5 Mbps"], ["Weekly", "300", "2 devices"]];
  const [sel, setSel] = useState(2);
  const [paid, setPaid] = useState(false);
  useEffect(() => { if (!paid) return; const t = setTimeout(() => setPaid(false), 3500); return () => clearTimeout(t); }, [paid]);
  return (
    <section className="border-t border-line">
      <div className="mx-auto grid max-w-6xl items-center gap-12 px-4 py-20 lg:grid-cols-2">
        <div className="order-2 lg:order-1">
          <div className="mx-auto w-[300px] rounded-[2.5rem] border border-line-strong bg-[#050505] p-3 shadow-[0_30px_80px_-30px_rgba(255,255,255,0.2)]">
            <div className="rounded-[2rem] bg-black px-4 pb-6 pt-8">
              <div className="flex items-center gap-2.5"><span className="flex size-8 items-center justify-center rounded-lg bg-white text-black"><Wifi size={16} /></span><span className="font-semibold text-white">Your ISP</span></div>
              {paid ? (
                <div className="mt-10 flex flex-col items-center py-8 text-center" style={{ animation: "fade-up .4s ease-out" }}>
                  <span className="flex size-14 items-center justify-center rounded-full bg-led-green text-2xl font-bold text-black">✓</span>
                  <p className="mt-4 text-lg font-semibold text-white">You&rsquo;re online</p>
                  <p className="text-sm text-ink-2">{pkgs[sel][0]}</p>
                </div>
              ) : (
                <>
                  <p className="mt-5 text-xs text-ink-2">Choose a package</p>
                  <div className="mt-2 flex flex-col gap-1.5">
                    {pkgs.map(([n, p, s], i) => (
                      <button key={n} onClick={() => setSel(i)} className={cx("flex items-center justify-between rounded-xl border px-3 py-2.5 text-left", sel === i ? "border-white bg-surface-2" : "border-line-strong")}>
                        <span><span className="block text-sm text-white">{n}</span><span className="text-[11px] text-muted">{s}</span></span>
                        <span className="font-mono text-sm text-white">KES {p}</span>
                      </button>
                    ))}
                  </div>
                  <button onClick={() => setPaid(true)} className="mt-4 h-11 w-full rounded-xl bg-white text-sm font-semibold text-black">Pay KES {pkgs[sel][1]}</button>
                </>
              )}
            </div>
          </div>
        </div>
        <div className="order-1 lg:order-2">
          <p className="label-mono">What your customers see</p>
          <h2 className="mt-2 text-3xl font-semibold tracking-tight text-white">A hotspot page that sells for you</h2>
          <p className="mt-4 max-w-md text-ink-2">Customers join your Wi-Fi, pick a package and pay with an M-Pesa prompt, or type a voucher. They&rsquo;re online seconds later. Try it on the phone.</p>
          <ul className="mt-6 flex flex-col gap-2 text-sm text-ink-2">
            {["Works on any phone, no app", "Your packages and prices, always up to date", "Vouchers for cash sales and M-Pesa problems"].map((t) => (
              <li key={t} className="flex items-center gap-2.5"><span className="size-1.5 rounded-full bg-white" />{t}</li>
            ))}
          </ul>
        </div>
      </div>
    </section>
  );
}

/* ---- guides ----------------------------------------------------------------------------------- */

function Guides() {
  const [posts, setPosts] = useState<SitePost[] | null>(null);
  useEffect(() => { fetch("/api/v1/site/posts").then((r) => r.json()).then(setPosts).catch(() => setPosts([])); }, []);
  if (posts && posts.length === 0) return null;
  return (
    <section className="border-t border-line">
      <div className="mx-auto max-w-6xl px-4 py-20">
        <div className="flex flex-wrap items-end justify-between gap-4">
          <div>
            <p className="label-mono">Guides</p>
            <h2 className="mt-2 text-3xl font-semibold tracking-tight text-white">Setups, how-tos and gotchas</h2>
          </div>
          <Link href="/guides" className="inline-flex items-center gap-1.5 text-sm text-ink-2 hover:text-white">All guides <ArrowRight size={15} /></Link>
        </div>
        <div className="mt-8 grid gap-1.5 md:grid-cols-3">
          {(posts ?? [null, null, null]).slice(0, 3).map((p, i) => p ? (
            <Link key={p.slug} href={`/guides/${p.slug}`} className="group flex flex-col rounded-xl border border-line bg-surface px-6 py-6 transition-colors hover:border-white/30">
              <span className="label-mono">{CATEGORY[p.category] ?? p.category} · {p.reading_minutes} min</span>
              <h3 className="mt-3 font-medium text-white group-hover:underline group-hover:underline-offset-4">{p.title}</h3>
              <p className="mt-2 flex-1 text-sm text-ink-2">{p.summary}</p>
              <span className="mt-4 inline-flex items-center gap-1 text-sm text-white">Read <ArrowRight size={14} className="transition-transform group-hover:translate-x-0.5" /></span>
            </Link>
          ) : <div key={i} className="h-48 animate-pulse rounded-xl bg-surface" />)}
        </div>
      </div>
    </section>
  );
}

/* ---- FAQ -------------------------------------------------------------------------------------- */

function Faqs() {
  const [faqs, setFaqs] = useState<SiteFaq[] | null>(null);
  const [who, setWho] = useState<"isp" | "customer">("isp");
  const [q, setQ] = useState("");
  const [open, setOpen] = useState<number | null>(null);
  useEffect(() => { fetch("/api/v1/site/faqs").then((r) => r.json()).then(setFaqs).catch(() => setFaqs([])); }, []);
  const shown = useMemo(() => (faqs ?? []).filter((f) => (f.audience === who || f.audience === "both")
    && (!q.trim() || (f.question + " " + f.answer).toLowerCase().includes(q.trim().toLowerCase()))), [faqs, who, q]);
  const searchRef = useRef<HTMLInputElement>(null);
  return (
    <section id="faq" className="scroll-mt-20 border-t border-line">
      <div className="mx-auto grid max-w-6xl gap-10 px-4 py-20 lg:grid-cols-[1fr_1.4fr]">
        <div>
          <p className="label-mono">FAQ</p>
          <h2 className="mt-2 text-3xl font-semibold tracking-tight text-white">Questions, answered</h2>
          <div className="mt-6 inline-flex rounded-lg border border-line-strong bg-surface p-1" role="tablist" aria-label="Who's asking">
            {([["isp", "I run an ISP"], ["customer", "I'm a customer"]] as const).map(([v, l]) => (
              <button key={v} role="tab" aria-selected={who === v} onClick={() => { setWho(v); setOpen(null); }}
                className={cx("h-9 rounded-md px-3.5 text-sm", who === v ? "bg-white font-medium text-black" : "text-ink-2 hover:text-white")}>{l}</button>
            ))}
          </div>
          <label className="relative mt-4 block max-w-sm">
            <span className="sr-only">Search questions</span>
            <Search size={16} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted" />
            <input ref={searchRef} value={q} onChange={(e) => setQ(e.target.value)} placeholder="Search questions"
              className="h-10 w-full rounded-lg border border-line-strong bg-black pl-9 pr-3 text-sm text-ink placeholder:text-muted/80 focus:border-white focus:outline-none" />
          </label>
        </div>
        <ul className="flex flex-col gap-1.5">
          {faqs === null ? [0, 1, 2].map((i) => <li key={i} className="h-14 animate-pulse rounded-xl bg-surface" />) : shown.length === 0 ? (
            <li className="rounded-xl border border-line px-5 py-6 text-sm text-ink-2">Nothing matches. Try other words, or <Link href="/guides" className="text-white underline">read the guides</Link>.</li>
          ) : shown.map((f) => (
            <li key={f.id} className={cx("rounded-xl border transition-colors", open === f.id ? "border-white/40 bg-surface" : "border-line hover:border-white/25")}>
              <button className="flex w-full items-center justify-between gap-4 px-5 py-4 text-left" aria-expanded={open === f.id} onClick={() => setOpen(open === f.id ? null : f.id)}>
                <span className="font-medium text-white">{f.question}</span>
                <ChevronDown size={18} className={cx("shrink-0 text-ink-2 transition-transform", open === f.id && "rotate-180")} />
              </button>
              {open === f.id && <div className="px-5 pb-5 [&>div>p:first-child]:mt-0" style={{ animation: "fade-up .25s ease-out" }}><Markdown source={f.answer} /></div>}
            </li>
          ))}
        </ul>
      </div>
    </section>
  );
}

function FinalCta() {
  return (
    <section className="border-t border-line">
      <div className="mx-auto max-w-6xl px-4 py-20 text-center">
        <Banknote size={28} className="mx-auto text-white" />
        <h2 className="mx-auto mt-4 max-w-2xl text-3xl font-semibold tracking-tight text-white sm:text-4xl">Your routers are already online. Start earning from them properly.</h2>
        <div className="mt-8 flex flex-wrap justify-center gap-3">
          <Link href="/signup" className="inline-flex h-12 items-center gap-2 rounded-xl bg-white px-6 font-semibold text-black hover:bg-white/90">Create your ISP account <ArrowRight size={18} /></Link>
          <Link href="/guides/add-mikrotik-to-syltech" className="inline-flex h-12 items-center rounded-xl border border-line-strong px-6 text-white hover:border-white/50">See how setup works</Link>
        </div>
      </div>
    </section>
  );
}

"use client";

import Link from "next/link";
import { use, useCallback, useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { Check, ChevronLeft, Clock, Gauge, History as HistoryIcon, Home, LifeBuoy, LogOut, MessageSquare, Phone, ShoppingBag, Smartphone, Ticket, Users, Wifi, X } from "lucide-react";

import { cx } from "@/components/ui";
import { call, readToken, rememberProvider, saveToken, SignedOut } from "@/lib/customer";
import { bytes, dataSize, duration, kes, localPhone, mbps, remembered, span, until } from "@/lib/portal";

/* ---- types ------------------------------------------------------------------------------------------------- */

type Pkg = {
  id: string; name: string; description: string; price: string; validity_value: number; validity_unit: "minutes" | "hours" | "days" | "months";
  download_kbps: number | null; upload_kbps: number | null; devices: number; data_limit_mb: number | null;
};
type State = "active" | "expiring" | "expired" | "never" | "disabled";
type Service = {
  id: string; kind: "pppoe" | "hotspot"; username: string; mac: string; name: string; phone: string; location: string;
  package: Pkg | null; expires_at: string | null; state: State; credit: string; last_seen_at: string | null; started_at?: string | null;
};
type Account = { isp: { name: string; slug: string; support: string }; name: string; services: Service[] };
type Session = { device: string; maker: string; mac: string; uptime: number; down_bps: number; plan_kbps: number | null; signal: number | null; down_bytes: number; up_bytes: number };
type Period = { package: string; price: string; starts_at: string; expires_at: string; source: "manual" | "payment" | "voucher"; receipt: string };
type Ways = { prompt: boolean; direct: { kind: "paybill" | "till"; number: string } | null };
type Tone = "good" | "warn" | "bad" | "off";
type Health = { state: "healthy" | "weak" | "unstable" | "offline" | "outage" | "paused" | "no_package"; tone: Tone; title: string; detail: string; since: string | null };
type Detail = {
  service: Service; online: boolean; sessions: Session[]; history: Period[]; packages: Pkg[]; ways: Ways; health: Health;
  paybill: { number: string; kind: string; account: string } | null;
};
type VoucherRow = { code: string; package: string; kind: string; validity_value: number; validity_unit: Pkg["validity_unit"]; valid_until: string | null; used_at: string | null; used_on: string };
type TicketRow = { id: number; title: string; category: string; status: "open" | "in_progress" | "resolved"; description: string; created_at: string; updated_at: string; resolved_at: string | null; service_id: string | null };
type Provider = { isp: { name: string; slug: string; support: string }; sms_sign_in: boolean };
type Tab = "home" | "buy" | "vouchers" | "history" | "support";

/* ---- the page ---------------------------------------------------------------------------------------------- */

export default function AccountPage({ params }: { params: Promise<{ slug: string }> }) {
  const { slug } = use(params);
  const [token, setToken] = useState<string | null>(null);  // null = not read yet
  useEffect(() => setToken(readToken(slug)), [slug]);
  const signIn = (t: string) => { saveToken(slug, t); setToken(t); };
  const signOut = () => { saveToken(slug, ""); setToken(""); };
  return (
    <main className="portal min-h-dvh bg-page text-ink">
      <div className="mx-auto flex min-h-dvh max-w-2xl flex-col px-4 pb-8 pt-4">
        <Link href="/account" className="mb-3 inline-flex items-center gap-1 self-start text-sm text-ink-2 hover:text-ink"><ChevronLeft size={16} aria-hidden />All my providers</Link>
        {token === null ? <Skeleton /> : token ? <Dashboard token={token} onSignOut={signOut} /> : <SignIn slug={slug} onSignedIn={signIn} />}
        <p className="mt-auto pt-10 text-center text-xs text-muted">
          Powered by Syltech · <a href="/privacy" className="underline underline-offset-2 hover:text-ink">Privacy</a>
        </p>
      </div>
    </main>
  );
}

function Header({ isp, right }: { isp?: { name: string; support: string }; right?: ReactNode }) {
  return (
    <header className="mb-6 flex items-center gap-3">
      <span className="flex size-10 shrink-0 items-center justify-center rounded-xl bg-teal text-teal-ink"><Wifi size={20} /></span>
      <div className="min-w-0 flex-1">
        <h1 className="truncate text-lg font-semibold text-ink">{isp?.name ?? " "}</h1>
        <p className="text-sm text-muted">My account</p>
      </div>
      {isp?.support && (
        <a href={`tel:${isp.support}`} className="flex shrink-0 flex-col items-end rounded-lg px-2 py-1 text-right hover:bg-surface">
          <span className="text-xs text-muted">Need help?</span>
          <span className="inline-flex items-center gap-1 font-mono text-sm text-ink"><Phone size={12} aria-hidden />{localPhone(isp.support)}</span>
        </a>
      )}
      {right}
    </header>
  );
}

function Skeleton() {
  return <div className="flex flex-col gap-3" aria-busy="true">{[0, 1, 2].map((i) => <div key={i} className="h-24 animate-pulse rounded-2xl bg-surface" />)}</div>;
}

const input = "h-12 w-full rounded-xl border border-line-strong bg-page px-4 text-lg text-ink placeholder:text-muted/60 focus:border-ink focus:outline-none";
const primary = "h-12 w-full rounded-xl bg-teal font-semibold text-teal-ink transition-opacity disabled:opacity-40";

/* ---- signing in -------------------------------------------------------------------------------------------- */

function SignIn({ slug, onSignedIn }: { slug: string; onSignedIn: (t: string) => void }) {
  const [p, setP] = useState<Provider | null>(null);
  const [err, setErr] = useState("");
  const [way, setWay] = useState<"login" | "sms">("login");
  useEffect(() => { call<Provider>(`/${slug}`).then((x) => { setP(x); rememberProvider(x.isp); }).catch((e) => setErr(e.message)); }, [slug]);
  if (err) return <><Header /><p className="rounded-xl border border-line-strong bg-surface px-4 py-3 text-sm text-ink-2">{err}</p></>;
  if (!p) return <Skeleton />;
  return (
    <>
      <Header isp={p.isp} />
      <section className="portal-rise rounded-2xl border border-line-strong bg-surface px-5 py-6">
        <h2 className="text-xl font-semibold text-ink">Sign in to your account</h2>
        <p className="mt-1 text-sm text-ink-2">See your package and time left, buy or renew, use vouchers, and get help.</p>
        {p.sms_sign_in && (
          <div role="tablist" className="mt-5 grid grid-cols-2 rounded-xl border border-line-strong bg-page p-1">
            {([["login", "Username"], ["sms", "SMS code"]] as const).map(([v, label]) => (
              <button key={v} role="tab" aria-selected={way === v} onClick={() => setWay(v)}
                className={cx("h-10 rounded-lg text-sm", way === v ? "bg-teal font-medium text-teal-ink" : "text-ink-2 hover:text-ink")}>{label}</button>
            ))}
          </div>
        )}
        <div className="mt-5">{way === "login" ? <ByLogin slug={slug} onSignedIn={onSignedIn} /> : <BySms slug={slug} onSignedIn={onSignedIn} />}</div>
      </section>
      <p className="mt-4 text-center text-sm text-ink-2">
        On {p.isp.name}&rsquo;s Wi-Fi without a package? <Link href={`/portal/${slug}`} className="text-ink underline underline-offset-4">Buy one here</Link>
      </p>
    </>
  );
}

function ByLogin({ slug, onSignedIn }: { slug: string; onSignedIn: (t: string) => void }) {
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [needsPassword, setNeedsPassword] = useState(false);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const pw = useRef<HTMLInputElement>(null);
  useEffect(() => { const c = remembered(slug); if (c) setUsername(c); }, [slug]);
  async function go(e: FormEvent) {
    e.preventDefault();
    setErr("");
    setBusy(true);
    try {
      const r = await call<{ token: string }>(`/${slug}/sign-in`, { body: { username: username.trim(), password } });
      onSignedIn(r.token);
    } catch (e2) {
      const code = (e2 as { code?: string }).code;
      if (code === "password_required") { setNeedsPassword(true); setTimeout(() => pw.current?.focus(), 50); } else setErr((e2 as Error).message);
    } finally {
      setBusy(false);
    }
  }
  return (
    <form onSubmit={go} className="flex flex-col gap-4" noValidate>
      <label className="flex flex-col gap-1.5">
        <span className="text-sm text-ink-2">Username or Wi-Fi login code</span>
        <input className={input} autoCapitalize="none" autoComplete="username" spellCheck={false} value={username} placeholder="jane.w or K7Q2MX"
          onChange={(e) => { setUsername(e.target.value); setErr(""); }} />
        <span className="text-xs text-muted">Wi-Fi customers: the code from your payment SMS. It&rsquo;s also your password, so that&rsquo;s all you need.</span>
      </label>
      {needsPassword && (
        <label className="portal-rise flex flex-col gap-1.5">
          <span className="text-sm text-ink-2">Password</span>
          <input ref={pw} className={input} type="password" autoComplete="current-password" value={password} onChange={(e) => { setPassword(e.target.value); setErr(""); }} />
          <span className="text-xs text-muted">Home internet accounts have one. Forgot it? Call your provider.</span>
        </label>
      )}
      {err && <p role="alert" className="text-sm text-danger-ink">{err}</p>}
      <button type="submit" className={primary} disabled={busy || username.trim().length < 3 || (needsPassword && !password)}>{busy ? "Signing in…" : "Sign in"}</button>
    </form>
  );
}

function BySms({ slug, onSignedIn }: { slug: string; onSignedIn: (t: string) => void }) {
  const [phone, setPhone] = useState("");
  const [sent, setSent] = useState(false);
  const [code, setCode] = useState("");
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  async function send(e?: FormEvent) {
    e?.preventDefault();
    setErr("");
    setBusy(true);
    try { await call(`/${slug}/sms-code`, { body: { phone } }); setSent(true); } catch (e2) { setErr((e2 as Error).message); } finally { setBusy(false); }
  }
  async function verify(e: FormEvent) {
    e.preventDefault();
    setErr("");
    setBusy(true);
    try { onSignedIn((await call<{ token: string }>(`/${slug}/sms-code/verify`, { body: { phone, code } })).token); } catch (e2) { setErr((e2 as Error).message); } finally { setBusy(false); }
  }
  if (!sent) {
    return (
      <form onSubmit={send} className="flex flex-col gap-4" noValidate>
        <label className="flex flex-col gap-1.5">
          <span className="text-sm text-ink-2">Phone number on your account</span>
          <input className={input} type="tel" inputMode="tel" autoComplete="tel" placeholder="0712 345 678" value={phone} onChange={(e) => setPhone(e.target.value)} />
        </label>
        {err && <p role="alert" className="text-sm text-danger-ink">{err}</p>}
        <button type="submit" className={primary} disabled={busy || phone.replace(/\D/g, "").length < 9}>{busy ? "Sending…" : "Text me a code"}</button>
      </form>
    );
  }
  return (
    <form onSubmit={verify} className="portal-rise flex flex-col gap-4" noValidate>
      <p className="text-sm text-ink-2">If <span className="font-mono text-ink">{phone}</span> is on an account, a 6-digit code is on its way. It works for 10 minutes.</p>
      <input className={cx(input, "text-center font-mono text-2xl tracking-[0.4em]")} inputMode="numeric" autoComplete="one-time-code" maxLength={6}
        placeholder="••••••" value={code} onChange={(e) => { setCode(e.target.value.replace(/\D/g, "")); setErr(""); }} aria-label="Code from the SMS" />
      {err && <p role="alert" className="text-sm text-danger-ink">{err}</p>}
      <button type="submit" className={primary} disabled={busy || code.length !== 6}>{busy ? "Checking…" : "Sign in"}</button>
      <div className="flex justify-between text-sm">
        <button type="button" onClick={() => { setSent(false); setCode(""); }} className="text-ink-2 underline underline-offset-4">Change number</button>
        <button type="button" onClick={() => send()} disabled={busy} className="text-ink-2 underline underline-offset-4">Send again</button>
      </div>
    </form>
  );
}

/* ---- the dashboard ----------------------------------------------------------------------------------------- */

const TABS: { id: Tab; label: string; icon: ReactNode }[] = [
  { id: "home", label: "Home", icon: <Home size={16} /> },
  { id: "buy", label: "Buy", icon: <ShoppingBag size={16} /> },
  { id: "vouchers", label: "Vouchers", icon: <Ticket size={16} /> },
  { id: "history", label: "History", icon: <HistoryIcon size={16} /> },
  { id: "support", label: "Support", icon: <LifeBuoy size={16} /> },
];

function Dashboard({ token, onSignOut }: { token: string; onSignOut: () => void }) {
  const [acct, setAcct] = useState<Account | null>(null);
  const [sid, setSid] = useState("");
  const [detail, setDetail] = useState<Detail | null>(null);
  const [tab, setTab] = useState<Tab>("home");
  const [cat, setCat] = useState("");  // Support opened from the health card: what's wrong, picked already
  const [flash, setFlash] = useState("");
  useEffect(() => {  // /account/<slug>?tab=buy&service=<id>, from "All my providers"
    const q = new URLSearchParams(window.location.search);
    const t = q.get("tab");
    if (t && TABS.some((x) => x.id === t)) setTab(t as Tab);
    if (q.get("service")) setSid(q.get("service")!);
  }, []);
  const report = (category: string) => { setCat(category); setTab("support"); window.scrollTo({ top: 0, behavior: "smooth" }); };
  const [err, setErr] = useState("");

  const guard = useCallback((e: unknown) => { if (e instanceof SignedOut) onSignOut(); else setErr((e as Error).message); }, [onSignOut]);
  const loadAccount = useCallback(() => call<Account>("/me/account", { token }).then((a) => {
    rememberProvider(a.isp);
    setAcct(a);
    setSid((cur) => (a.services.some((x) => x.id === cur) ? cur : a.services[0]?.id || ""));  // a stale link: their first
  }).catch(guard), [token, guard]);
  const loadDetail = useCallback(() => sid ? call<Detail>(`/me/services/${sid}`, { token }).then(setDetail).catch(guard) : Promise.resolve(), [sid, token, guard]);

  useEffect(() => { void loadAccount(); }, [loadAccount]);
  useEffect(() => { setDetail(null); void loadDetail(); }, [loadDetail]);
  useEffect(() => {  // usage right now: refresh while the page is open
    const t = setInterval(() => { if (document.visibilityState === "visible") void loadDetail(); }, 20000);
    return () => clearInterval(t);
  }, [loadDetail]);

  const done = (message: string) => { setFlash(message); setTab("home"); void loadAccount(); void loadDetail(); window.scrollTo({ top: 0, behavior: "smooth" }); };
  useEffect(() => { if (!flash) return; const t = setTimeout(() => setFlash(""), 6000); return () => clearTimeout(t); }, [flash]);

  const signOut = <button onClick={onSignOut} aria-label="Sign out" className="flex size-9 shrink-0 items-center justify-center rounded-lg text-ink-2 hover:bg-surface hover:text-ink"><LogOut size={17} /></button>;
  if (!acct) return <>{err ? <><Header right={signOut} /><p className="text-sm text-danger-ink">{err}</p></> : <Skeleton />}</>;
  const svc = acct.services.find((s) => s.id === sid) ?? acct.services[0];

  return (
    <>
      <Header isp={acct.isp} right={signOut} />
      <p className="mb-4 text-2xl font-semibold tracking-[-0.01em] text-ink">Hi {acct.name ? acct.name.split(" ")[0] : "there"}</p>

      {acct.services.length > 1 && (
        <div className="mb-4 flex gap-2 overflow-x-auto pb-1" role="radiogroup" aria-label="Your services">
          {acct.services.map((s) => (
            <button key={s.id} role="radio" aria-checked={s.id === svc.id} onClick={() => setSid(s.id)}
              className={cx("flex shrink-0 flex-col items-start rounded-xl border px-3.5 py-2 text-left transition-colors",
                s.id === svc.id ? "border-ink bg-surface-2" : "border-line-strong bg-surface hover:border-ink/40")}>
              <span className="text-sm font-medium text-ink">{s.kind === "pppoe" ? "Home internet" : "Wi-Fi"}</span>
              <span className="font-mono text-xs text-muted">{s.username || s.mac}</span>
            </button>
          ))}
        </div>
      )}

      <div role="tablist" aria-label="Account" className="mb-4 grid grid-cols-5 rounded-xl border border-line-strong bg-surface p-1">
        {TABS.map((t) => (
          <button key={t.id} role="tab" aria-selected={tab === t.id} onClick={() => { setTab(t.id); setCat(""); }}
            className={cx("flex h-14 flex-col items-center justify-center gap-1 rounded-lg text-xs transition-colors",
              tab === t.id ? "bg-teal font-medium text-teal-ink" : "text-ink-2 hover:text-ink")}>
            {t.icon}{t.label}
          </button>
        ))}
      </div>

      {flash && (
        <p className="portal-rise mb-4 flex items-center gap-2.5 rounded-xl border border-led-green/40 bg-surface px-4 py-3 text-sm text-ink" role="status">
          <span className="flex size-6 shrink-0 items-center justify-center rounded-full bg-led-green text-teal-ink"><Check size={14} strokeWidth={3} className="portal-pop" /></span>{flash}
        </p>
      )}

      {!detail ? <Skeleton /> : (
        <div key={`${svc.id}-${tab}`} className="portal-rise">
          {tab === "home" && <Overview svc={detail.service} detail={detail} isp={acct.isp} onBuy={() => setTab("buy")} onReport={report} />}
          {tab === "buy" && <Buy svc={detail.service} detail={detail} token={token} onDone={done} onGuard={guard} />}
          {tab === "vouchers" && <Vouchers svc={detail.service} token={token} onDone={done} onGuard={guard} />}
          {tab === "history" && <History periods={detail.history} />}
          {tab === "support" && <Support acct={acct} svc={detail.service} token={token} onGuard={guard} initialCat={cat} />}
        </div>
      )}
    </>
  );
}

/* ---- home: package, time left, usage right now ------------------------------------------------------------- */

function useNow(everyMs = 30000) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => { const t = setInterval(() => setNow(Date.now()), everyMs); return () => clearInterval(t); }, [everyMs]);
  return now;
}

const STATE_WORDS: Record<State, [string, string]> = {
  active: ["Active", "bg-led-green"], expiring: ["Ends soon", "bg-led-amber"], expired: ["Ended", "bg-led-red"],
  never: ["No package yet", "bg-led-off"], disabled: ["Switched off", "bg-led-off"],
};

function Overview({ svc, detail, isp, onBuy, onReport }: { svc: Service; detail: Detail; isp: Account["isp"]; onBuy: () => void; onReport: (category: string) => void }) {
  const now = useNow();
  const p = svc.package;
  const end = svc.expires_at ? new Date(svc.expires_at).getTime() : null;
  // When the current run began (the server's answer), else one package length before the end
  const UNIT_MS = { minutes: 60e3, hours: 3600e3, days: 86400e3, months: 30 * 86400e3 } as const;
  const byLength = end !== null && p ? end - p.validity_value * UNIT_MS[p.validity_unit] : null;
  const fromHistory = svc.started_at ? new Date(svc.started_at).getTime() : null;
  const start = fromHistory !== null && fromHistory < (end ?? 0) ? fromHistory : byLength;
  const live = end !== null && end > now && svc.state !== "disabled";
  const pct = live && start && end > start ? Math.min(100, Math.max(0, ((end - now) / (end - start)) * 100)) : 0;
  const [word, led] = STATE_WORDS[svc.state];
  return (
    <div className="flex flex-col gap-4">
      <section className="rounded-2xl border border-line-strong bg-surface px-5 py-5">
        <div className="flex items-center justify-between gap-3">
          <span className="text-sm text-muted">{svc.kind === "pppoe" ? "Home internet" : "Wi-Fi"} package</span>
          <span className="inline-flex items-center gap-1.5 text-sm text-ink-2"><span className={cx("size-2 rounded-full", led)} />{word}</span>
        </div>
        <p className="mt-1 text-2xl font-semibold text-ink">{p?.name ?? "No package yet"}</p>
        {live ? (
          <>
            <p className="mt-4 font-mono text-4xl font-medium tabular-nums tracking-tight text-ink">{span(end - now)}</p>
            <p className="text-sm text-ink-2">left · until {until(svc.expires_at!)}</p>
            <div className="mt-3 h-2 overflow-hidden rounded-full bg-page" role="progressbar" aria-valuenow={Math.round(pct)} aria-valuemin={0} aria-valuemax={100} aria-label="Time left">
              <div className={cx("h-full rounded-full transition-[width] duration-700", pct < 15 ? "bg-led-amber" : "bg-teal")} style={{ width: `${pct}%` }} />
            </div>
          </>
        ) : (
          <p className="mt-3 text-ink-2">{end ? `Ended ${span(now - end)} ago.` : "Buy a package to get online."}{svc.state === "disabled" ? " Your provider has switched this service off. Call them for help." : ""}</p>
        )}
        {p && (
          <dl className="mt-4 grid grid-cols-3 gap-2 border-t border-line pt-4 text-sm">
            <Fact icon={<Gauge size={14} />} k="Speed" v={p.download_kbps ? mbps(p.download_kbps) : "–"} />
            <Fact icon={<Clock size={14} />} k="Each time" v={duration(p)} />
            {p.data_limit_mb ? <Fact icon={<Gauge size={14} />} k="Data" v={dataSize(p.data_limit_mb)} />
              : <Fact icon={<Users size={14} />} k="Devices" v={String(p.devices)} />}
          </dl>
        )}
        {Number(svc.credit) > 0 && <p className="mt-3 text-sm text-ink-2">Credit <span className="font-mono text-ink">{kes(svc.credit)}</span>: used for your next renewal.</p>}
        <button onClick={onBuy} className={cx(primary, "mt-5")}>{live ? "Renew or change package" : "Buy a package"}</button>
        {detail.paybill && (
          <p className="mt-3 text-center text-xs text-muted">
            Or from the M-Pesa menu: {detail.paybill.kind === "till" ? "Buy Goods" : "Paybill"} <span className="font-mono text-ink-2">{detail.paybill.number}</span>
            {detail.paybill.kind !== "till" && <>, account <span className="font-mono text-ink-2">{detail.paybill.account}</span></>}
          </p>
        )}
      </section>

      {detail.health.state !== "no_package" && <HealthCard svc={svc} health={detail.health} isp={isp} onReport={onReport} />}

      <Usage svc={svc} detail={detail} />

      {svc.kind === "hotspot" && svc.username && (
        <section className="flex items-center gap-3 rounded-2xl border border-line-strong bg-surface px-5 py-4">
          <div className="min-w-0 flex-1">
            <p className="text-sm text-muted">Wi-Fi login (username and password)</p>
            <p className="font-mono text-xl font-medium tracking-[0.2em] text-ink">{svc.username}</p>
          </div>
          <p className="max-w-[45%] text-right text-xs text-ink-2">Type it under Login on the Wi-Fi page to use another phone.</p>
        </section>
      )}
    </div>
  );
}

const TONE: Record<Tone, string> = { good: "bg-led-green", warn: "bg-led-amber", bad: "bg-led-red", off: "bg-led-off" };
const HEALTH_WORD: Record<Health["state"], string> = {
  healthy: "Healthy", weak: "Unstable", unstable: "Unstable", offline: "Offline", outage: "Outage", paused: "Switched off", no_package: "No package",
};
const REPORT_AS: Record<Health["state"], string> = {
  healthy: "", weak: "device", unstable: "slow", offline: "no_internet", outage: "no_internet", paused: "payment", no_package: "payment",
};

/** "Is my internet OK?": one verdict from what Syltech watches (the provider's equipment, outages, reconnects,
 * signal), with the two ways to get help right there when it isn't. */
function HealthCard({ svc, health, isp, onReport }: { svc: Service; health: Health; isp: Account["isp"]; onReport: (category: string) => void }) {
  const ok = health.tone === "good";
  const since = health.since ? new Date(health.since).toLocaleString("en-KE", { weekday: "short", hour: "2-digit", minute: "2-digit" }) : "";
  return (
    <section aria-live="polite" className={cx("rounded-2xl border bg-surface px-5 py-5", health.tone === "bad" ? "border-led-red/50" : health.tone === "warn" ? "border-led-amber/50" : "border-line-strong")}>
      <div className="flex items-center justify-between gap-3">
        <h2 className="text-sm text-muted">{svc.kind === "pppoe" ? "Your connection" : "Wi-Fi status"}</h2>
        <span className="inline-flex items-center gap-1.5 text-sm font-medium text-ink">
          <span className="relative flex size-2.5">
            {health.tone === "bad" && <span className="absolute inset-0 animate-ping rounded-full bg-led-red opacity-60" />}
            <span className={cx("relative size-2.5 rounded-full", TONE[health.tone])} />
          </span>
          {HEALTH_WORD[health.state]}
        </span>
      </div>
      <p className="mt-1 text-lg font-semibold text-ink">{health.title}</p>
      <p className="mt-0.5 text-sm text-ink-2">{health.detail}{since ? ` Since ${since}.` : ""}</p>
      {ok ? (
        <p className="mt-3 text-sm text-ink-2">
          Something not right?{" "}
          {isp.support && <><a href={`tel:${isp.support}`} className="text-ink underline underline-offset-4">Call {localPhone(isp.support)}</a> or </>}
          <button onClick={() => onReport("")} className="text-ink underline underline-offset-4">report a problem</button>
        </p>
      ) : (
        <div className="mt-4 grid grid-cols-2 gap-2">
          {isp.support ? (
            <a href={`tel:${isp.support}`} className="inline-flex h-11 items-center justify-center gap-2 rounded-xl border border-line-strong text-sm font-medium text-ink hover:border-ink/40">
              <Phone size={15} aria-hidden />Call {isp.name.split(" ")[0]}
            </a>
          ) : <span />}
          <button onClick={() => onReport(REPORT_AS[health.state])} className="inline-flex h-11 items-center justify-center gap-2 rounded-xl bg-teal text-sm font-semibold text-teal-ink">
            <MessageSquare size={15} aria-hidden />Report it
          </button>
        </div>
      )}
    </section>
  );
}

function Fact({ icon, k, v }: { icon: ReactNode; k: string; v: string }) {
  return (
    <div>
      <dt className="inline-flex items-center gap-1 text-xs text-muted">{icon}{k}</dt>
      <dd className="mt-0.5 font-medium text-ink">{v}</dd>
    </div>
  );
}

function Usage({ svc, detail }: { svc: Service; detail: Detail }) {
  const now = useNow(60000);
  const total = detail.sessions.reduce((a, s) => a + s.down_bytes + s.up_bytes, 0);
  return (
    <section className="rounded-2xl border border-line-strong bg-surface px-5 py-5" aria-live="polite">
      <div className="flex items-center justify-between gap-3">
        <h2 className="font-medium text-ink">Right now</h2>
        <span className="inline-flex items-center gap-2 text-sm text-ink-2">
          <span className="relative flex size-2.5">
            {detail.online && <span className="absolute inset-0 animate-ping rounded-full bg-led-green opacity-60" />}
            <span className={cx("relative size-2.5 rounded-full", detail.online ? "bg-led-green" : "bg-led-off")} />
          </span>
          {detail.online ? `Online${detail.sessions.length > 1 ? ` on ${detail.sessions.length} devices` : ""}` : "Not connected"}
        </span>
      </div>
      {detail.online ? (
        <>
          <p className="mt-3 text-sm text-ink-2">Used this session <span className="font-mono text-ink">{bytes(total)}</span>
            {svc.package?.data_limit_mb ? <> of <span className="font-mono text-ink">{dataSize(svc.package.data_limit_mb)}</span></> : null}</p>
          {svc.package?.data_limit_mb ? (
            <div className="mt-2 h-1.5 overflow-hidden rounded-full bg-page">
              <div className="h-full rounded-full bg-teal transition-[width] duration-700" style={{ width: `${Math.min(100, (total / (svc.package.data_limit_mb * 1048576)) * 100)}%` }} />
            </div>
          ) : null}
          <ul className="mt-4 flex flex-col divide-y divide-line">
            {detail.sessions.map((s) => {
              const plan = (s.plan_kbps ?? svc.package?.download_kbps ?? 0) * 1000;
              const pct = plan ? Math.min(100, (s.down_bps / plan) * 100) : 0;
              return (
                <li key={s.mac || s.device} className="flex items-center gap-3 py-3">
                  <Smartphone size={18} className="shrink-0 text-ink-2" aria-hidden />
                  <div className="min-w-0 flex-1">
                    <p className="truncate text-sm font-medium text-ink">{s.device || s.maker || "Device"}</p>
                    <p className="text-xs text-muted">Connected {span(s.uptime * 1000)} · {bytes(s.down_bytes)} down · {bytes(s.up_bytes)} up</p>
                    <div className="mt-1.5 h-1 overflow-hidden rounded-full bg-page" aria-hidden><div className="h-full rounded-full bg-led-green transition-[width] duration-700" style={{ width: `${pct}%` }} /></div>
                  </div>
                  <span className="shrink-0 text-right font-mono text-sm tabular-nums text-ink">{mbps(Math.round(s.down_bps / 1000))}<span className="block text-[0.7rem] text-muted">now</span></span>
                </li>
              );
            })}
          </ul>
        </>
      ) : (
        <p className="mt-3 text-sm text-ink-2">
          {svc.last_seen_at ? `Last online ${span(now - new Date(svc.last_seen_at).getTime())} ago. ` : ""}
          {svc.state === "active" || svc.state === "expiring"
            ? svc.kind === "hotspot" ? "Join the Wi-Fi and your phone signs in by itself." : "Check your router is on. Still offline? Report it under Support."
            : "Buy a package to get back online."}
        </p>
      )}
    </section>
  );
}

/* ---- buy or renew ------------------------------------------------------------------------------------------ */

type Started = { id: string; direct: boolean; charged?: string; test_mode?: boolean; kind?: string; number?: string; account?: string; amount?: string };

function Buy({ svc, detail, token, onDone, onGuard }: { svc: Service; detail: Detail; token: string; onDone: (m: string) => void; onGuard: (e: unknown) => void }) {
  const [pkg, setPkg] = useState(svc.package && detail.packages.some((p) => p.id === svc.package!.id) ? svc.package.id : detail.packages[0]?.id ?? "");
  const [phone, setPhone] = useState(svc.phone ? localPhone(svc.phone) : "");
  const ways = detail.ways;
  const [method, setMethod] = useState<"prompt" | "direct">(ways.prompt || !ways.direct ? "prompt" : "direct");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [started, setStarted] = useState<Started | null>(null);
  const [status, setStatus] = useState<{ status: string; failure_reason: string; done: boolean } | null>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const chosen = detail.packages.find((p) => p.id === pkg);
  useEffect(() => () => { if (timer.current) clearTimeout(timer.current); }, []);

  function poll(id: string, n = 0) {
    timer.current = setTimeout(async () => {
      try {
        const s = await call<{ status: string; failure_reason: string; done: boolean }>(`/me/payments/${id}`, { token });
        setStatus(s);
        if (s.status === "paid" && s.done) return onDone(`Paid. ${chosen?.name ?? "Your package"} is on.`);
        if (s.status === "failed") return;
      } catch (e) { if (e instanceof SignedOut) return onGuard(e); }
      if (n < 400) poll(id, n + 1);
    }, n < 30 ? 2000 : 4000);
  }

  async function pay(e: FormEvent) {
    e.preventDefault();
    setErr("");
    setBusy(true);
    setStatus(null);
    try {
      const r = await call<Started>(`/me/services/${svc.id}/buy`, { token, body: { package_id: pkg, phone, method } });
      setStarted(r);
      poll(r.id);
    } catch (e2) { if (e2 instanceof SignedOut) onGuard(e2); else setErr((e2 as Error).message); } finally { setBusy(false); }
  }
  const reset = () => { if (timer.current) clearTimeout(timer.current); setStarted(null); setStatus(null); };

  if (!ways.prompt && !ways.direct) return <Box>Paying from here isn&rsquo;t available yet. Pay your provider directly, or use a voucher.</Box>;
  if (detail.packages.length === 0) return <Box>No packages are on sale right now. Please check back soon.</Box>;

  if (started) {
    const failed = status?.status === "failed";
    const paid = status?.status === "paid";
    return (
      <section className="rounded-2xl border border-line-strong bg-surface px-5 py-6 text-center" aria-live="polite">
        <span className={cx("mx-auto flex size-16 items-center justify-center rounded-full text-teal-ink transition-colors", failed ? "bg-red-soft text-led-red" : paid ? "bg-led-green" : "bg-teal")}>
          {failed ? <X size={28} /> : paid ? <Check size={28} strokeWidth={3} className="portal-pop" /> : <Smartphone size={26} className="portal-buzz" />}
        </span>
        <h2 className="mt-4 text-lg font-semibold text-ink">{failed ? "Payment didn’t go through" : paid ? "Paid. Switching it on…" : started.direct ? `Pay ${kes(started.amount ?? "0")} from the M-Pesa menu` : "Check your phone"}</h2>
        {failed ? <p className="mt-1 text-ink-2">{status?.failure_reason || "Please try again."}</p>
          : started.direct ? (
            <dl className="mx-auto mt-4 flex max-w-sm flex-col divide-y divide-line rounded-xl border border-line bg-page text-left">
              {[[started.kind === "till" ? "Buy Goods till" : "Paybill", started.number ?? ""], ...(started.kind === "till" ? [] : [["Account", started.account ?? ""]]), ["Amount", String(Number(started.amount))]].map(([k, v]) => (
                <div key={k} className="flex items-center justify-between px-4 py-2.5"><dt className="text-sm text-muted">{k}</dt><dd className="font-mono text-lg text-ink">{v}</dd></div>
              ))}
            </dl>
          ) : !paid && <p className="mt-1 text-ink-2">Enter your M-Pesa PIN to pay <span className="font-mono text-ink">{kes(started.charged ?? chosen?.price ?? 0)}</span> for {chosen?.name}.</p>}
        {started.test_mode && <p className="mt-2 text-xs text-warn-ink">Test mode: a token amount is charged.</p>}
        <button onClick={reset} className={cx("mt-6 h-11 w-full rounded-xl font-medium", failed ? "bg-teal text-teal-ink" : "border border-line-strong text-ink")}>{failed ? "Try again" : "Choose a different package"}</button>
      </section>
    );
  }

  return (
    <form onSubmit={pay} className="flex flex-col gap-4" noValidate>
      <fieldset>
        <legend className="mb-2 text-sm text-ink-2">Choose a package</legend>
        <div className="grid grid-cols-2 gap-2">
          {detail.packages.map((p) => (
            <label key={p.id} className={cx("flex cursor-pointer flex-col rounded-2xl border px-4 py-3.5 transition-colors",
              pkg === p.id ? "border-ink bg-surface-2" : "border-line-strong bg-surface hover:border-ink/40")}>
              <input type="radio" name="pkg" value={p.id} checked={pkg === p.id} onChange={() => setPkg(p.id)} className="sr-only" />
              <span className="flex items-start justify-between gap-2">
                <span className="font-medium text-ink">{p.name}</span>
                {svc.package?.id === p.id && <span className="shrink-0 text-[0.7rem] text-muted">yours</span>}
              </span>
              <span className="mt-0.5 text-xs text-muted">{duration(p)}{p.download_kbps ? ` · ${mbps(p.download_kbps)}` : ""}{p.data_limit_mb ? ` · ${dataSize(p.data_limit_mb)}` : ""}</span>
              <span className="mt-2 font-mono text-lg font-medium text-ink">{kes(p.price)}</span>
            </label>
          ))}
        </div>
      </fieldset>
      {ways.prompt && ways.direct && (
        <div className="grid grid-cols-2 gap-2" role="radiogroup" aria-label="How to pay">
          {([["prompt", "Prompt on my phone", "Just enter your PIN"], ["direct", "M-Pesa menu", ways.direct.kind === "till" ? "Buy Goods (till)" : "Paybill"]] as const).map(([v, t, sub]) => (
            <button key={v} type="button" role="radio" aria-checked={method === v} onClick={() => setMethod(v)}
              className={cx("flex flex-col rounded-xl border px-3.5 py-2.5 text-left transition-colors", method === v ? "border-ink bg-surface-2" : "border-line-strong bg-surface hover:border-ink/40")}>
              <span className="text-sm font-medium text-ink">{t}</span><span className="text-xs text-muted">{sub}</span>
            </button>
          ))}
        </div>
      )}
      <label className="flex flex-col gap-1.5">
        <span className="text-sm text-ink-2">{method === "direct" ? "The M-Pesa number you’ll pay from" : "M-Pesa number"}</span>
        <input className={input} type="tel" inputMode="tel" autoComplete="tel" placeholder="0712 345 678" value={phone} onChange={(e) => setPhone(e.target.value)} />
      </label>
      {svc.package && chosen && svc.package.id !== chosen.id && svc.state !== "expired" && svc.state !== "never" && (
        <p className="rounded-xl bg-surface px-3.5 py-2.5 text-sm text-ink-2">You&rsquo;ll move from {svc.package.name} to {chosen.name}.</p>
      )}
      {err && <p role="alert" className="text-sm text-danger-ink">{err}</p>}
      <button type="submit" className={primary} disabled={busy || !pkg || phone.replace(/\D/g, "").length < 9}>
        {busy ? "One moment…" : method === "direct" ? "Show me where to pay" : chosen ? `Pay ${kes(chosen.price)}` : "Pay"}
      </button>
    </form>
  );
}

/* ---- vouchers ------------------------------------------------------------------------------------------------ */

function Vouchers({ svc, token, onDone, onGuard }: { svc: Service; token: string; onDone: (m: string) => void; onGuard: (e: unknown) => void }) {
  const [list, setList] = useState<{ available: VoucherRow[]; used: VoucherRow[] } | null>(null);
  const [code, setCode] = useState("");
  const [busy, setBusy] = useState("");
  const [err, setErr] = useState("");
  useEffect(() => { call<{ available: VoucherRow[]; used: VoucherRow[] }>("/me/vouchers", { token }).then(setList).catch(onGuard); }, [token, onGuard]);
  async function use(c: string) {
    setErr("");
    setBusy(c);
    try {
      const r = await call<{ package: string; expires_at: string }>(`/me/services/${svc.id}/voucher`, { token, body: { code: c } });
      onDone(`Voucher used. ${r.package} is on until ${until(r.expires_at)}.`);
    } catch (e) { if (e instanceof SignedOut) onGuard(e); else setErr((e as Error).message); } finally { setBusy(""); }
  }
  const pretty = (c: string) => (c.length === 8 ? `${c.slice(0, 4)}-${c.slice(4)}` : c);
  const fits = (v: VoucherRow) => v.kind === svc.kind;
  return (
    <div className="flex flex-col gap-4">
      <form onSubmit={(e) => { e.preventDefault(); void use(code); }} className="rounded-2xl border border-line-strong bg-surface px-5 py-5" noValidate>
        <h2 className="font-medium text-ink">Have a voucher code?</h2>
        <p className="mt-1 text-sm text-ink-2">It goes on {svc.kind === "pppoe" ? "your home internet" : "your Wi-Fi"} ({svc.username || svc.mac}) straight away.</p>
        <input className={cx(input, "mt-4 text-center font-mono text-2xl tracking-[0.2em]")} autoCapitalize="characters" autoComplete="off" spellCheck={false}
          placeholder="ABCD-EFGH" value={code} onChange={(e) => { setCode(e.target.value.toUpperCase()); setErr(""); }} aria-label="Voucher code" />
        {err && <p role="alert" className="mt-2 text-sm text-danger-ink">{err}</p>}
        <button type="submit" className={cx(primary, "mt-3")} disabled={!!busy || code.replace(/[^A-Z0-9]/g, "").length < 6}>{busy && busy === code ? "Checking…" : "Use voucher"}</button>
      </form>

      <section className="rounded-2xl border border-line-strong bg-surface px-5 py-5">
        <h2 className="font-medium text-ink">Ready to use</h2>
        {!list ? <div className="mt-3 h-12 animate-pulse rounded-xl bg-page" /> : list.available.length === 0 ? (
          <p className="mt-2 text-sm text-ink-2">None right now. When your provider gives you a voucher (for a cash payment or a problem), it shows here.</p>
        ) : (
          <ul className="mt-3 flex flex-col divide-y divide-line">
            {list.available.map((v) => (
              <li key={v.code} className="flex items-center gap-3 py-3">
                <div className="min-w-0 flex-1">
                  <p className="font-mono text-lg tracking-[0.12em] text-ink">{pretty(v.code)}</p>
                  <p className="text-xs text-muted">{v.package} · {duration(v)}{v.valid_until ? ` · use by ${until(v.valid_until)}` : ""}</p>
                </div>
                {fits(v) ? (
                  <button onClick={() => use(v.code)} disabled={!!busy} className="h-10 shrink-0 rounded-xl bg-teal px-4 text-sm font-semibold text-teal-ink disabled:opacity-40">{busy === v.code ? "…" : "Use now"}</button>
                ) : <span className="shrink-0 text-xs text-muted">For {v.kind === "pppoe" ? "home internet" : "Wi-Fi"}</span>}
              </li>
            ))}
          </ul>
        )}
      </section>

      <section className="rounded-2xl border border-line-strong bg-surface px-5 py-5">
        <h2 className="font-medium text-ink">Used</h2>
        {!list ? null : list.used.length === 0 ? <p className="mt-2 text-sm text-ink-2">You haven&rsquo;t used a voucher yet.</p> : (
          <ul className="mt-3 flex flex-col divide-y divide-line">
            {list.used.map((v) => (
              <li key={v.code} className="flex items-center justify-between gap-3 py-2.5 text-sm">
                <span className="font-mono tracking-[0.1em] text-ink-2 line-through decoration-muted/60">{pretty(v.code)}</span>
                <span className="text-right text-xs text-muted">{v.package}{v.used_at ? ` · ${new Date(v.used_at).toLocaleDateString("en-KE", { day: "numeric", month: "short" })}` : ""}{v.used_on ? ` · ${v.used_on}` : ""}</span>
              </li>
            ))}
          </ul>
        )}
      </section>
    </div>
  );
}

/* ---- history ------------------------------------------------------------------------------------------------- */

const SOURCE = { payment: "M-Pesa", voucher: "Voucher", manual: "Added by your provider" } as const;

function History({ periods }: { periods: Period[] }) {
  if (periods.length === 0) return <Box>No packages yet. The ones you buy show here, with their M-Pesa receipts.</Box>;
  const day = (iso: string) => new Date(iso).toLocaleString("en-KE", { timeZone: "Africa/Nairobi", day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });
  const spent = periods.filter((p) => p.source === "payment").reduce((a, p) => a + Number(p.price), 0);
  return (
    <section className="rounded-2xl border border-line-strong bg-surface px-5 py-5">
      <div className="flex items-baseline justify-between gap-3">
        <h2 className="font-medium text-ink">Your packages</h2>
        {spent > 0 && <span className="text-sm text-muted">Paid by M-Pesa <span className="font-mono text-ink-2">{kes(spent)}</span></span>}
      </div>
      <ol className="mt-3 flex flex-col">
        {periods.map((p, i) => {
          const live = new Date(p.expires_at).getTime() > Date.now() && new Date(p.starts_at).getTime() <= Date.now();
          return (
            <li key={`${p.starts_at}-${i}`} className="relative flex gap-3 pb-4 pl-1 last:pb-0">
              <span className="relative flex flex-col items-center">
                <span className={cx("mt-1.5 size-2.5 shrink-0 rounded-full", live ? "bg-led-green" : "bg-line-strong")} />
                {i < periods.length - 1 && <span className="mt-1 w-px flex-1 bg-line" />}
              </span>
              <div className="min-w-0 flex-1">
                <div className="flex items-baseline justify-between gap-2">
                  <span className="font-medium text-ink">{p.package}{live && <span className="ml-2 text-xs font-normal text-led-green">now</span>}</span>
                  <span className="shrink-0 font-mono text-sm text-ink-2">{Number(p.price) > 0 ? kes(p.price) : "Free"}</span>
                </div>
                <p className="text-xs text-muted">{day(p.starts_at)} → {day(p.expires_at)}</p>
                <p className="text-xs text-muted">{SOURCE[p.source]}{p.receipt ? <> · receipt <span className="font-mono">{p.receipt}</span></> : null}</p>
              </div>
            </li>
          );
        })}
      </ol>
    </section>
  );
}

/* ---- support ------------------------------------------------------------------------------------------------- */

const CATEGORIES = [
  ["no_internet", "No internet"], ["slow", "Slow internet"], ["payment", "Payment or package"], ["device", "Device or Wi-Fi"], ["other", "Something else"],
] as const;
const TICKET_STATE = { open: ["Received", "bg-led-amber"], in_progress: ["Being worked on", "bg-teal"], resolved: ["Fixed", "bg-led-green"] } as const;

function Support({ acct, svc, token, onGuard, initialCat = "" }: { acct: Account; svc: Service; token: string; onGuard: (e: unknown) => void; initialCat?: string }) {
  const [list, setList] = useState<TicketRow[] | null>(null);
  const [cat, setCat] = useState<string>(initialCat);
  const box = useRef<HTMLTextAreaElement>(null);
  useEffect(() => { if (initialCat) box.current?.focus({ preventScroll: true }); }, [initialCat]);
  const [text, setText] = useState("");
  const [contact, setContact] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [sent, setSent] = useState(false);
  const load = useCallback(() => call<TicketRow[]>("/me/tickets", { token }).then(setList).catch(onGuard), [token, onGuard]);
  useEffect(() => { void load(); }, [load]);
  async function send(e: FormEvent) {
    e.preventDefault();
    setErr("");
    setBusy(true);
    try {
      await call("/me/tickets", { token, body: { service_id: svc.id, category: cat, description: text, contact } });
      setSent(true); setText(""); setCat(""); void load();
    } catch (e2) { if (e2 instanceof SignedOut) onGuard(e2); else setErr((e2 as Error).message); } finally { setBusy(false); }
  }
  return (
    <div className="flex flex-col gap-4">
      {acct.isp.support && (
        <a href={`tel:${acct.isp.support}`} className="flex items-center gap-4 rounded-2xl border border-line-strong bg-surface px-5 py-4 hover:border-ink/40">
          <span className="flex size-11 shrink-0 items-center justify-center rounded-full bg-teal text-teal-ink"><Phone size={19} /></span>
          <span className="min-w-0 flex-1">
            <span className="block font-medium text-ink">Call {acct.isp.name}</span>
            <span className="font-mono text-sm text-ink-2">{localPhone(acct.isp.support)}</span>
          </span>
        </a>
      )}
      {sent ? (
        <section className="portal-rise rounded-2xl border border-led-green/40 bg-surface px-5 py-6 text-center" role="status">
          <span className="mx-auto flex size-12 items-center justify-center rounded-full bg-led-green text-teal-ink"><Check size={24} strokeWidth={3} className="portal-pop" /></span>
          <h2 className="mt-3 text-lg font-semibold text-ink">Sent to {acct.isp.name}</h2>
          <p className="mt-1 text-sm text-ink-2">They&rsquo;ll look into it and may call you. You can follow it below.</p>
          <button onClick={() => setSent(false)} className="mt-4 text-sm text-ink-2 underline underline-offset-4">Report something else</button>
        </section>
      ) : (
        <form onSubmit={send} className="rounded-2xl border border-line-strong bg-surface px-5 py-5" noValidate>
          <h2 className="flex items-center gap-2 font-medium text-ink"><MessageSquare size={16} /> Report a problem</h2>
          <div className="mt-3 flex flex-wrap gap-2" role="radiogroup" aria-label="What's wrong">
            {CATEGORIES.map(([v, label]) => (
              <button key={v} type="button" role="radio" aria-checked={cat === v} onClick={() => setCat(v)}
                className={cx("h-9 rounded-full border px-3.5 text-sm transition-colors", cat === v ? "border-ink bg-ink text-page" : "border-line-strong text-ink-2 hover:text-ink")}>{label}</button>
            ))}
          </div>
          <label className="mt-4 flex flex-col gap-1.5">
            <span className="text-sm text-ink-2">What&rsquo;s happening?</span>
            <textarea ref={box} rows={4} maxLength={2000} value={text} onChange={(e) => setText(e.target.value)} placeholder="e.g. The red light on my router has been on since this morning."
              className="w-full rounded-xl border border-line-strong bg-page px-4 py-3 text-ink placeholder:text-muted/60 focus:border-ink focus:outline-none" />
          </label>
          <label className="mt-3 flex flex-col gap-1.5">
            <span className="text-sm text-ink-2">Number to call you on <span className="text-muted">(if not {svc.phone ? localPhone(svc.phone) : "the one on your account"})</span></span>
            <input className={input} type="tel" inputMode="tel" placeholder="Optional" value={contact} onChange={(e) => setContact(e.target.value)} />
          </label>
          {err && <p role="alert" className="mt-2 text-sm text-danger-ink">{err}</p>}
          <button type="submit" className={cx(primary, "mt-4")} disabled={busy || !cat || text.trim().length < 5}>{busy ? "Sending…" : "Send to support"}</button>
        </form>
      )}
      <section className="rounded-2xl border border-line-strong bg-surface px-5 py-5">
        <h2 className="font-medium text-ink">Your reports</h2>
        {!list ? <div className="mt-3 h-12 animate-pulse rounded-xl bg-page" /> : list.length === 0 ? <p className="mt-2 text-sm text-ink-2">Nothing reported. Good.</p> : (
          <ul className="mt-3 flex flex-col divide-y divide-line">
            {list.map((t) => {
              const [word, led] = TICKET_STATE[t.status];
              return (
                <li key={t.id} className="py-3">
                  <div className="flex items-center justify-between gap-3">
                    <span className="text-sm font-medium text-ink">{CATEGORIES.find(([v]) => v === t.category)?.[1] ?? "Problem"} <span className="font-mono text-xs font-normal text-muted">#{t.id}</span></span>
                    <span className="inline-flex shrink-0 items-center gap-1.5 text-xs text-ink-2"><span className={cx("size-2 rounded-full", led)} />{word}</span>
                  </div>
                  <p className="mt-0.5 line-clamp-2 text-sm text-ink-2">{t.description}</p>
                  <p className="mt-0.5 text-xs text-muted">{new Date(t.created_at).toLocaleString("en-KE", { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" })}{t.resolved_at ? ` · fixed ${new Date(t.resolved_at).toLocaleDateString("en-KE", { day: "numeric", month: "short" })}` : ""}</p>
                </li>
              );
            })}
          </ul>
        )}
      </section>
    </div>
  );
}

function Box({ children }: { children: ReactNode }) {
  return <p className="rounded-2xl border border-line-strong bg-surface px-5 py-4 text-sm text-ink-2">{children}</p>;
}

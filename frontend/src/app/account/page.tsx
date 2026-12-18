"use client";

import Link from "next/link";
import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import { Check, Home, LogOut, Plus, Wifi } from "lucide-react";

import { ServicePanel, Skeleton, type Tab } from "@/components/customer/service-panel";
import { CustomerThemePicker } from "@/components/theme-toggle";
import { cx } from "@/components/ui";
import { call, forgetProvider, keep, providers, readToken, saveToken, type ProviderRef, type Signed } from "@/lib/customer";
import { remembered, span } from "@/lib/portal";

/* The customer's dashboard: one sign-in, every provider they use, every service in one place. Signing in never
   asks who the provider is: Syltech finds it. Underneath, the API keeps one session per provider (each provider's
   data stays its own); this page holds them together. */

type State = "active" | "expiring" | "expired" | "never" | "disabled";
type Svc = { id: string; kind: "pppoe" | "hotspot"; username: string; mac: string; package: string; state: State; expires_at: string | null };
type Row = {
  ok: boolean;
  isp?: ProviderRef & { support: string };
  name?: string;
  network?: { state: "online" | "outage" | "unknown"; since: string | null };
  services?: Svc[];
};
type Pick = { slug: string; id: string; tab: Tab; n: number };

const input = "h-12 w-full rounded-xl border border-line-strong bg-page px-4 text-lg text-ink placeholder:text-muted/60 focus:border-ink focus:outline-none";
const primary = "h-12 w-full rounded-xl bg-teal font-semibold text-teal-ink transition-opacity disabled:opacity-40";
const live = (s: Svc) => s.state === "active" || s.state === "expiring";

export default function MyInternetPage() {
  const [list, setList] = useState<ProviderRef[] | null>(null);
  const [rows, setRows] = useState<Record<string, Row>>({});
  const [loaded, setLoaded] = useState(false);
  const [pick, setPick] = useState<Pick | null>(null);
  const [adding, setAdding] = useState(false);
  const [flash, setFlash] = useState("");
  const [from, setFrom] = useState("");  // came from a provider's Wi-Fi page: their code is ready to sign in
  const [sms, setSms] = useState(false);  // SMS-code sign-in: only when Syltech has switched it on
  useEffect(() => { call<{ sms: boolean }>("/sign-in-ways").then((w) => setSms(w.sms)).catch(() => setSms(false)); }, []);
  const panel = useRef<HTMLDivElement>(null);
  const addBox = useRef<HTMLDivElement>(null);

  const load = useCallback(async () => {
    const mine = providers();
    const signed = mine.filter((p) => readToken(p.slug));
    let next: Record<string, Row> = {};
    if (signed.length) {
      try {
        const res = await call<Row[]>("/accounts", { body: { tokens: signed.map((p) => readToken(p.slug)) } });
        next = Object.fromEntries(signed.map((p, i) => [p.slug, res[i]]));
        signed.forEach((p, i) => { if (!res[i]?.ok) saveToken(p.slug, ""); });  // that session ended
      } catch { setLoaded(true); return; }  // offline for a moment: keep what's on screen
    }
    setList(mine);
    setRows(next);
    setLoaded(true);
  }, []);

  useEffect(() => { setFrom(new URLSearchParams(window.location.search).get("from") ?? ""); void load(); }, [load]);
  useEffect(() => {  // is the network up, how much time is left: look again while the page is open
    const t = setInterval(() => { if (document.visibilityState === "visible") void load(); }, 60000);
    return () => clearInterval(t);
  }, [load]);
  useEffect(() => { if (!flash) return; const t = setTimeout(() => setFlash(""), 6000); return () => clearTimeout(t); }, [flash]);

  const signed = (list ?? []).filter((p) => rows[p.slug]?.ok);
  const signedOut = (list ?? []).filter((p) => !rows[p.slug]?.ok);

  // Which service the panel shows: keep the one picked, else the provider they came from, else one that's on
  useEffect(() => {
    if (!loaded) return;
    const all = signed.flatMap((p) => rows[p.slug].services!.map((s) => ({ slug: p.slug, s })));
    if (!all.length) { setPick(null); return; }
    setPick((cur) => {
      if (cur && all.some((x) => x.slug === cur.slug && x.s.id === cur.id)) return cur;
      const best = all.find((x) => x.slug === from) ?? all.find((x) => live(x.s)) ?? all[0];
      return { slug: best.slug, id: best.s.id, tab: "home", n: 0 };
    });
  }, [loaded, rows, from]); // eslint-disable-line react-hooks/exhaustive-deps

  function choose(slug: string, id: string, tab: Tab = "home") {
    setPick((cur) => ({ slug, id, tab, n: (cur?.n ?? 0) + 1 }));
    setTimeout(() => panel.current?.scrollIntoView({ behavior: "smooth", block: "start" }), 60);
  }

  function signedIn(accounts: Signed[]) {
    keep(accounts);
    setAdding(false);
    if (signed.length) setFlash(`Added ${accounts.map((a) => a.isp.name).join(" and ")}.`);
    window.scrollTo({ top: 0, behavior: "smooth" });
    void load();
  }

  function signOutAll() {
    (list ?? []).forEach((p) => saveToken(p.slug, ""));
    setPick(null);
    void load();
  }

  function addAnother() {
    setAdding(true);
    setTimeout(() => addBox.current?.scrollIntoView({ behavior: "smooth", block: "center" }), 60);
  }

  if (!loaded || list === null) return <Shell><Skeleton /></Shell>;

  if (!signed.length) {
    return (
      <Shell>
        <Brand />
        <SignInCard title="Sign in to your internet account"
          lead={`One account for every provider you use: see your packages, renew, check your connection and get help. Use the username and password your provider gave you${sms ? ", your Wi-Fi login code, or a code by SMS" : " or your Wi-Fi login code"}.`}
          prefill={from ? remembered(from) : ""} sms={sms} onSignedIn={signedIn} />
        {signedOut.length > 0 && (
          <p className="mt-4 text-center text-sm text-ink-2">
            Used on this device before: {signedOut.map((p) => p.name).join(", ")}.
          </p>
        )}
        <p className="mt-4 text-center text-sm text-ink-2">
          Looking for internet? <Link href="/find" className="text-ink underline underline-offset-4">Find a provider near you</Link>
        </p>
      </Shell>
    );
  }

  const name = signed.map((p) => rows[p.slug].name).find(Boolean) ?? "";
  const current = pick ? rows[pick.slug] : null;
  return (
    <Shell>
      <header className="mb-5 flex items-center gap-3">
        <span className="flex size-10 shrink-0 items-center justify-center rounded-xl bg-teal text-teal-ink"><Wifi size={20} /></span>
        <div className="min-w-0 flex-1">
          <h1 className="truncate text-lg font-semibold text-ink">Hi {name ? name.split(" ")[0] : "there"}</h1>
          <p className="text-sm text-muted">My internet</p>
        </div>
        <button onClick={signOutAll} aria-label="Sign out" title="Sign out" className="flex size-9 shrink-0 items-center justify-center rounded-lg text-ink-2 hover:bg-surface hover:text-ink"><LogOut size={17} /></button>
      </header>

      {flash && (
        <p className="portal-rise mb-4 flex items-center gap-2.5 rounded-xl border border-led-green/40 bg-surface px-4 py-3 text-sm text-ink" role="status">
          <span className="flex size-6 shrink-0 items-center justify-center rounded-full bg-led-green text-teal-ink"><Check size={14} strokeWidth={3} className="portal-pop" /></span>{flash}
        </p>
      )}

      <section aria-label="Your providers" className="flex flex-col gap-3">
        {signed.map((p) => (
          <ProviderCard key={p.slug} row={rows[p.slug]} pick={pick?.slug === p.slug ? pick.id : ""}
            onChoose={(id, tab) => choose(p.slug, id, tab)} />
        ))}
        {signedOut.map((p) => (
          <div key={p.slug} className="flex items-center justify-between gap-3 rounded-2xl border border-dashed border-line-strong px-5 py-3.5">
            <div className="min-w-0">
              <p className="truncate font-medium text-ink">{p.name}</p>
              <p className="text-sm text-muted">Signed out</p>
            </div>
            <div className="flex shrink-0 items-center gap-3 text-sm">
              <button onClick={() => { forgetProvider(p.slug); void load(); }} className="text-muted hover:text-ink">Remove</button>
              <button onClick={addAnother} className="font-medium text-ink underline underline-offset-4">Sign in</button>
            </div>
          </div>
        ))}
        {adding ? (
          <div ref={addBox}><SignInCard title="Add another provider" lead="Sign in with the details from that provider. We find them for you." sms={sms} onSignedIn={signedIn} onCancel={() => setAdding(false)} /></div>
        ) : (
          <button onClick={addAnother} className="inline-flex h-11 items-center justify-center gap-2 rounded-xl border border-dashed border-line-strong text-sm font-medium text-ink-2 hover:border-ink/40 hover:text-ink">
            <Plus size={16} aria-hidden />Add another provider
          </button>
        )}
      </section>

      <div ref={panel} className="mt-6 scroll-mt-4 border-t border-line pt-6">
        {pick && current?.ok && (
          <ServicePanel key={`${pick.slug}:${pick.id}:${pick.n}`} token={readToken(pick.slug)} serviceId={pick.id} initialTab={pick.tab}
            onSignedOut={() => { saveToken(pick.slug, ""); void load(); }} onChanged={() => void load()} />
        )}
      </div>
    </Shell>
  );
}

function Shell({ children }: { children: React.ReactNode }) {
  return (
    <main className="portal min-h-dvh bg-page text-ink">
      <div className="mx-auto flex min-h-dvh max-w-2xl flex-col px-4 pb-8 pt-4">
        <div className="mb-3 flex justify-end"><CustomerThemePicker /></div>
        {children}
        <p className="mt-auto pt-10 text-center text-xs text-muted">
          Powered by Syltech · <a href="/privacy" className="underline underline-offset-2 hover:text-ink">Privacy</a> · Run an internet business? <Link href="/login" className="underline underline-offset-2 hover:text-ink">ISP sign in</Link>
        </p>
      </div>
    </main>
  );
}

function Brand() {
  return (
    <header className="mb-6 flex items-center gap-3">
      <span className="flex size-10 shrink-0 items-center justify-center rounded-xl bg-teal text-teal-ink"><Wifi size={20} /></span>
      <div>
        <h1 className="text-lg font-semibold text-ink">My internet</h1>
        <p className="text-sm text-muted">Every provider you use, in one place</p>
      </div>
    </header>
  );
}

/* ---- one provider: network state and each service, pick one to see it below ---------------------------------- */

const NETWORK = { online: ["Network up", "bg-led-green"], outage: ["Outage near you", "bg-led-red"], unknown: ["", ""] } as const;

function ProviderCard({ row, pick, onChoose }: { row: Row; pick: string; onChoose: (id: string, tab?: Tab) => void }) {
  const [now] = useState(() => Date.now());
  const net = row.network ? NETWORK[row.network.state] : null;
  return (
    <div className="portal-rise rounded-2xl border border-line-strong bg-surface px-4 py-3.5">
      <div className="flex items-center justify-between gap-3 px-1">
        <p className="truncate font-semibold text-ink">{row.isp!.name}</p>
        {net && net[0] && (
          <span className="inline-flex shrink-0 items-center gap-1.5 text-sm text-ink-2">
            <span className="relative flex size-2.5">
              {row.network!.state === "outage" && <span className="absolute inset-0 animate-ping rounded-full bg-led-red opacity-60" />}
              <span className={cx("relative size-2.5 rounded-full", net[1])} />
            </span>
            {net[0]}
          </span>
        )}
      </div>
      <ul className="mt-2 flex flex-col gap-1.5">
        {row.services!.map((s) => {
          const on = live(s);
          const left = on && s.expires_at ? new Date(s.expires_at).getTime() - now : 0;
          const chosen = pick === s.id;
          return (
            <li key={s.id} className="flex items-center gap-2">
              <button onClick={() => onChoose(s.id)} aria-pressed={chosen}
                className={cx("flex min-w-0 flex-1 items-center gap-3 rounded-xl border px-3 py-2.5 text-left transition-colors",
                  chosen ? "border-ink bg-surface-2" : "border-transparent hover:bg-page")}>
                <span className="flex size-9 shrink-0 items-center justify-center rounded-lg bg-page text-ink-2">{s.kind === "pppoe" ? <Home size={16} /> : <Wifi size={16} />}</span>
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-sm font-medium text-ink">{s.kind === "pppoe" ? "Home internet" : "Wi-Fi"} <span className="font-mono text-xs font-normal text-muted">{s.username || s.mac}</span></span>
                  <span className="inline-flex items-center gap-1.5 text-sm text-ink-2">
                    <span className={cx("size-2 rounded-full", on ? (s.state === "expiring" ? "bg-led-amber" : "bg-led-green") : s.state === "disabled" ? "bg-led-off" : "bg-led-red")} />
                    {on ? `${s.package} · ${span(left)} left` : s.state === "disabled" ? "Switched off by the provider" : "No active package"}
                  </span>
                </span>
              </button>
              {!on && s.state !== "disabled" && (
                <button onClick={() => onChoose(s.id, "buy")} className="inline-flex h-9 shrink-0 items-center rounded-lg bg-teal px-3.5 text-sm font-semibold text-teal-ink">Buy</button>
              )}
            </li>
          );
        })}
      </ul>
    </div>
  );
}

/* ---- signing in: no provider to pick ----------------------------------------------------------------------------- */

function SignInCard({ title, lead, prefill = "", sms, onSignedIn, onCancel }: { title: string; lead: string; prefill?: string; sms: boolean; onSignedIn: (a: Signed[]) => void; onCancel?: () => void }) {
  const [picked, setWay] = useState<"login" | "sms">("login");
  const way = sms ? picked : "login";
  return (
    <section className="portal-rise rounded-2xl border border-line-strong bg-surface px-5 py-6">
      <div className="flex items-start justify-between gap-3">
        <h2 className="text-xl font-semibold text-ink">{title}</h2>
        {onCancel && <button onClick={onCancel} className="text-sm text-muted hover:text-ink">Cancel</button>}
      </div>
      <p className="mt-1 text-sm text-ink-2">{lead}</p>
      {sms && (
        <div role="tablist" className="mt-5 grid grid-cols-2 rounded-xl border border-line-strong bg-page p-1">
          {([["login", "Username"], ["sms", "SMS code"]] as const).map(([v, label]) => (
            <button key={v} role="tab" aria-selected={way === v} onClick={() => setWay(v)}
              className={cx("h-10 rounded-lg text-sm", way === v ? "bg-teal font-medium text-teal-ink" : "text-ink-2 hover:text-ink")}>{label}</button>
          ))}
        </div>
      )}
      <div className="mt-5">{way === "login" ? <ByLogin prefill={prefill} onSignedIn={onSignedIn} /> : <BySms onSignedIn={onSignedIn} />}</div>
    </section>
  );
}

function ByLogin({ prefill, onSignedIn }: { prefill: string; onSignedIn: (a: Signed[]) => void }) {
  const [username, setUsername] = useState(prefill);
  const [password, setPassword] = useState("");
  const [needsPassword, setNeedsPassword] = useState(false);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const pw = useRef<HTMLInputElement>(null);
  useEffect(() => { if (prefill) setUsername(prefill); }, [prefill]);
  async function go(e: FormEvent) {
    e.preventDefault();
    setErr("");
    setBusy(true);
    try {
      onSignedIn((await call<{ accounts: Signed[] }>("/sign-in", { body: { username: username.trim(), password } })).accounts);
    } catch (e2) {
      if ((e2 as { code?: string }).code === "password_required") { setNeedsPassword(true); setTimeout(() => pw.current?.focus(), 50); } else setErr((e2 as Error).message);
    } finally {
      setBusy(false);
    }
  }
  return (
    <form onSubmit={go} className="flex flex-col gap-4" noValidate>
      <label className="flex flex-col gap-1.5">
        <span className="text-sm text-ink-2">Username or Wi-Fi code</span>
        <input className={input} autoCapitalize="none" autoComplete="username" spellCheck={false} value={username} placeholder="jane.w or K7Q2MX"
          onChange={(e) => { setUsername(e.target.value); setErr(""); setNeedsPassword(false); setPassword(""); }} />
        <span className="text-xs text-muted">Wi-Fi customers: the username your provider gave you, or the code from your payment SMS, is all you need.</span>
      </label>
      {needsPassword && (
        <label className="portal-rise flex flex-col gap-1.5">
          <span className="text-sm text-ink-2">Password</span>
          <input ref={pw} className={input} type="password" autoComplete="current-password" value={password} onChange={(e) => { setPassword(e.target.value); setErr(""); }} />
          <span className="text-xs text-muted">Home internet accounts have one. Forgot it? Call your provider. Using a Wi-Fi code? Type the code again.</span>
        </label>
      )}
      {err && <p role="alert" className="text-sm text-danger-ink">{err}</p>}
      <button type="submit" className={primary} disabled={busy || username.trim().length < 3 || (needsPassword && !password)}>{busy ? "Signing in…" : "Sign in"}</button>
    </form>
  );
}

function BySms({ onSignedIn }: { onSignedIn: (a: Signed[]) => void }) {
  const [phone, setPhone] = useState("");
  const [sent, setSent] = useState(false);
  const [code, setCode] = useState("");
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  async function send(e?: FormEvent) {
    e?.preventDefault();
    setErr("");
    setBusy(true);
    try { await call("/sms-code", { body: { phone } }); setSent(true); } catch (e2) { setErr((e2 as Error).message); } finally { setBusy(false); }
  }
  async function verify(e: FormEvent) {
    e.preventDefault();
    setErr("");
    setBusy(true);
    try { onSignedIn((await call<{ accounts: Signed[] }>("/sms-code/verify", { body: { phone, code } })).accounts); } catch (e2) { setErr((e2 as Error).message); } finally { setBusy(false); }
  }
  if (!sent) {
    return (
      <form onSubmit={send} className="flex flex-col gap-4" noValidate>
        <label className="flex flex-col gap-1.5">
          <span className="text-sm text-ink-2">Phone number on your account</span>
          <input className={input} type="tel" inputMode="tel" autoComplete="tel" placeholder="0712 345 678" value={phone} onChange={(e) => setPhone(e.target.value)} />
          <span className="text-xs text-muted">Signs you in to every provider that has this number.</span>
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
      <p className="text-xs text-muted">No text in a minute? Your provider may not send SMS: use your username or Wi-Fi code instead.</p>
      {err && <p role="alert" className="text-sm text-danger-ink">{err}</p>}
      <button type="submit" className={primary} disabled={busy || code.length !== 6}>{busy ? "Checking…" : "Sign in"}</button>
      <div className="flex justify-between text-sm">
        <button type="button" onClick={() => { setSent(false); setCode(""); }} className="text-ink-2 underline underline-offset-4">Change number</button>
        <button type="button" onClick={() => send()} disabled={busy} className="text-ink-2 underline underline-offset-4">Send again</button>
      </div>
    </form>
  );
}

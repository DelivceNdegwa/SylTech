"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import { ArrowRight, Check, Home, Phone, Plus, Wifi } from "lucide-react";

import { cx } from "@/components/ui";
import { call, forgetProvider, keep, providers, readToken, type ProviderRef, type Signed } from "@/lib/customer";
import { localPhone, span } from "@/lib/portal";

/* "My internet account": every provider this phone has signed in to, whether their network is up and whether the
   customer has internet with them, and signing in without first saying who the provider is. */

type State = "active" | "expiring" | "expired" | "never" | "disabled";
type Row = {
  ok: boolean;
  isp?: ProviderRef & { support: string };
  name?: string;
  network?: { state: "online" | "outage" | "unknown"; since: string | null };
  services?: { id: string; kind: "pppoe" | "hotspot"; username: string; mac: string; package: string; state: State; expires_at: string | null }[];
};

const input = "h-12 w-full rounded-xl border border-line-strong bg-page px-4 text-lg text-ink placeholder:text-muted/60 focus:border-ink focus:outline-none";
const primary = "h-12 w-full rounded-xl bg-teal font-semibold text-teal-ink transition-opacity disabled:opacity-40";

export default function MyProvidersPage() {
  const router = useRouter();
  const [list, setList] = useState<ProviderRef[] | null>(null);  // null = not read yet
  const [rows, setRows] = useState<Record<string, Row>>({});
  const [loaded, setLoaded] = useState(false);
  const [adding, setAdding] = useState(false);
  const [flash, setFlash] = useState("");

  const load = useCallback(async () => {
    const mine = providers();
    setList(mine);
    const signed = mine.filter((p) => readToken(p.slug));
    if (!signed.length) { setRows({}); setLoaded(true); return; }
    try {
      const res = await call<Row[]>("/accounts", { body: { tokens: signed.map((p) => readToken(p.slug)) } });
      setRows(Object.fromEntries(signed.map((p, i) => [p.slug, res[i]])));
    } catch { /* keep what we had; the cards still link through */ }
    setLoaded(true);
  }, []);
  useEffect(() => { void load(); }, [load]);
  useEffect(() => {  // is the network up: look again while the page is open
    const t = setInterval(() => { if (document.visibilityState === "visible") void load(); }, 60000);
    return () => clearInterval(t);
  }, [load]);
  useEffect(() => { if (!flash) return; const t = setTimeout(() => setFlash(""), 6000); return () => clearTimeout(t); }, [flash]);

  function signedIn(accounts: Signed[]) {
    const first = !providers().length;
    keep(accounts);
    if (first && accounts.length === 1) { router.push(`/account/${accounts[0].isp.slug}`); return; }
    setAdding(false);
    setFlash(`Signed in to ${accounts.map((a) => a.isp.name).join(" and ")}.`);
    window.scrollTo({ top: 0, behavior: "smooth" });
    void load();
  }

  const empty = list !== null && list.length === 0;
  return (
    <main className="portal min-h-dvh bg-page text-ink">
      <div className="mx-auto flex min-h-dvh max-w-lg flex-col px-4 pb-8 pt-6">
        <header className="mb-6 flex items-center gap-3">
          <span className="flex size-10 shrink-0 items-center justify-center rounded-xl bg-teal text-teal-ink"><Wifi size={20} /></span>
          <div>
            <h1 className="text-lg font-semibold text-ink">My internet account</h1>
            <p className="text-sm text-muted">Every provider you use, in one place</p>
          </div>
        </header>

        {flash && (
          <p className="portal-rise mb-4 flex items-center gap-2.5 rounded-xl border border-led-green/40 bg-surface px-4 py-3 text-sm text-ink" role="status">
            <span className="flex size-6 shrink-0 items-center justify-center rounded-full bg-led-green text-teal-ink"><Check size={14} strokeWidth={3} className="portal-pop" /></span>{flash}
          </p>
        )}

        {list === null ? <Skeleton /> : empty ? (
          <SignInCard title="Sign in" lead="Use the username and password from your provider, the Wi-Fi login code from your payment SMS, or a code we text you. We find your provider." onSignedIn={signedIn} />
        ) : (
          <>
            <h2 className="mb-2 text-sm font-medium text-ink-2">Your providers</h2>
            <ul className="flex flex-col gap-3">
              {list.map((p) => (
                <ProviderCard key={p.slug} p={p} row={rows[p.slug]} loaded={loaded}
                  onRemove={() => { forgetProvider(p.slug); void load(); }} />
              ))}
            </ul>
            {adding ? (
              <div className="mt-4"><SignInCard title="Add another provider" lead="Sign in with your details there. We find the provider." onSignedIn={signedIn} onCancel={() => setAdding(false)} /></div>
            ) : (
              <button onClick={() => setAdding(true)} className="mt-4 inline-flex h-12 items-center justify-center gap-2 rounded-xl border border-dashed border-line-strong text-sm font-medium text-ink-2 hover:border-ink/40 hover:text-ink">
                <Plus size={16} aria-hidden />Add another provider
              </button>
            )}
          </>
        )}

        <p className="mt-6 text-center text-sm text-ink-2">
          Looking for internet? <Link href="/find" className="text-ink underline underline-offset-4">Find a provider near you</Link>
        </p>
        <p className="mt-auto pt-10 text-center text-xs text-muted">
          Run an internet business? <Link href="/login" className="underline underline-offset-2 hover:text-ink">ISP sign in</Link>
        </p>
      </div>
    </main>
  );
}

function Skeleton() {
  return <div className="flex flex-col gap-3" aria-busy="true">{[0, 1].map((i) => <div key={i} className="h-32 animate-pulse rounded-2xl bg-surface" />)}</div>;
}

/* ---- one provider ------------------------------------------------------------------------------------------- */

const NETWORK = {
  online: ["Network up", "bg-led-green"],
  outage: ["Outage near you", "bg-led-red"],
  unknown: ["", ""],
} as const;

function ProviderCard({ p, row, loaded, onRemove }: { p: ProviderRef; row?: Row; loaded: boolean; onRemove: () => void }) {
  const [now] = useState(() => Date.now());
  const signedOut = loaded && (!row || !row.ok);
  const net = row?.network ? NETWORK[row.network.state] : null;
  const href = `/account/${p.slug}`;
  return (
    <li className="portal-rise rounded-2xl border border-line-strong bg-surface px-5 py-4">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <Link href={href} className="block truncate text-lg font-semibold text-ink hover:underline hover:underline-offset-4">{row?.isp?.name ?? p.name}</Link>
          {row?.name && <p className="text-sm text-muted">{row.name}</p>}
        </div>
        {net && net[0] && (
          <span className="inline-flex shrink-0 items-center gap-1.5 pt-1 text-sm text-ink-2">
            <span className="relative flex size-2.5">
              {row?.network?.state === "outage" && <span className="absolute inset-0 animate-ping rounded-full bg-led-red opacity-60" />}
              <span className={cx("relative size-2.5 rounded-full", net[1])} />
            </span>
            {net[0]}
          </span>
        )}
      </div>

      {!loaded ? <div className="mt-3 h-10 animate-pulse rounded-xl bg-page" /> : signedOut ? (
        <div className="mt-3 flex items-center justify-between gap-3">
          <p className="text-sm text-ink-2">Signed out</p>
          <div className="flex items-center gap-3">
            <button onClick={onRemove} className="text-sm text-muted hover:text-ink">Remove</button>
            <Link href={href} className="inline-flex h-9 items-center rounded-lg bg-teal px-3.5 text-sm font-semibold text-teal-ink">Sign in</Link>
          </div>
        </div>
      ) : (
        <ul className="mt-3 flex flex-col divide-y divide-line border-t border-line">
          {row!.services!.map((s) => {
            const live = s.state === "active" || s.state === "expiring";
            const left = live && s.expires_at ? new Date(s.expires_at).getTime() - now : 0;
            return (
              <li key={s.id} className="flex items-center gap-3 py-3">
                <span className="flex size-9 shrink-0 items-center justify-center rounded-lg bg-page text-ink-2">{s.kind === "pppoe" ? <Home size={16} /> : <Wifi size={16} />}</span>
                <div className="min-w-0 flex-1">
                  <p className="truncate text-sm font-medium text-ink">{s.kind === "pppoe" ? "Home internet" : "Wi-Fi"} <span className="font-mono text-xs font-normal text-muted">{s.username || s.mac}</span></p>
                  <p className="inline-flex items-center gap-1.5 text-sm text-ink-2">
                    <span className={cx("size-2 rounded-full", live ? (s.state === "expiring" ? "bg-led-amber" : "bg-led-green") : s.state === "disabled" ? "bg-led-off" : "bg-led-red")} />
                    {live ? `${s.package} · ${span(left)} left` : s.state === "disabled" ? "Switched off by the provider" : "No active package"}
                  </p>
                </div>
                {live ? (
                  <Link href={`${href}?service=${s.id}`} aria-label="Open" className="flex size-9 shrink-0 items-center justify-center rounded-lg text-ink-2 hover:bg-page hover:text-ink"><ArrowRight size={17} /></Link>
                ) : s.state !== "disabled" ? (
                  <Link href={`${href}?tab=buy&service=${s.id}`} className="inline-flex h-9 shrink-0 items-center rounded-lg bg-teal px-3.5 text-sm font-semibold text-teal-ink">Buy a package</Link>
                ) : null}
              </li>
            );
          })}
        </ul>
      )}

      {!signedOut && (
        <div className="mt-1 flex items-center justify-between gap-3 border-t border-line pt-3 text-sm">
          {row?.isp?.support ? (
            <a href={`tel:${row.isp.support}`} className="inline-flex items-center gap-1.5 text-ink-2 hover:text-ink"><Phone size={14} aria-hidden /><span className="font-mono">{localPhone(row.isp.support)}</span></a>
          ) : <span />}
          <Link href={href} className="inline-flex items-center gap-1 font-medium text-ink hover:underline hover:underline-offset-4">Open account <ArrowRight size={15} aria-hidden /></Link>
        </div>
      )}
    </li>
  );
}

/* ---- signing in without naming the provider ------------------------------------------------------------------ */

function SignInCard({ title, lead, onSignedIn, onCancel }: { title: string; lead: string; onSignedIn: (a: Signed[]) => void; onCancel?: () => void }) {
  const [way, setWay] = useState<"login" | "sms">("login");
  return (
    <section className="portal-rise rounded-2xl border border-line-strong bg-surface px-5 py-6">
      <div className="flex items-start justify-between gap-3">
        <h2 className="text-xl font-semibold text-ink">{title}</h2>
        {onCancel && <button onClick={onCancel} className="text-sm text-muted hover:text-ink">Cancel</button>}
      </div>
      <p className="mt-1 text-sm text-ink-2">{lead}</p>
      <div role="tablist" className="mt-5 grid grid-cols-2 rounded-xl border border-line-strong bg-page p-1">
        {([["login", "Username"], ["sms", "SMS code"]] as const).map(([v, label]) => (
          <button key={v} role="tab" aria-selected={way === v} onClick={() => setWay(v)}
            className={cx("h-10 rounded-lg text-sm", way === v ? "bg-teal font-medium text-teal-ink" : "text-ink-2 hover:text-ink")}>{label}</button>
        ))}
      </div>
      <div className="mt-5">{way === "login" ? <ByLogin onSignedIn={onSignedIn} /> : <BySms onSignedIn={onSignedIn} />}</div>
    </section>
  );
}

function ByLogin({ onSignedIn }: { onSignedIn: (a: Signed[]) => void }) {
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [needsPassword, setNeedsPassword] = useState(false);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const pw = useRef<HTMLInputElement>(null);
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
        <span className="text-sm text-ink-2">Username or Wi-Fi login code</span>
        <input className={input} autoCapitalize="none" autoComplete="username" spellCheck={false} value={username} placeholder="jane.w or K7Q2MX"
          onChange={(e) => { setUsername(e.target.value); setErr(""); setNeedsPassword(false); setPassword(""); }} />
        <span className="text-xs text-muted">Wi-Fi customers: the code from your payment SMS is all you need.</span>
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
    <form onSubmit={verify} className="flex flex-col gap-4" noValidate>
      <label className="flex flex-col gap-1.5">
        <span className="text-sm text-ink-2">Code sent to {phone}</span>
        <input className={cx(input, "text-center font-mono tracking-[0.4em]")} inputMode="numeric" autoComplete="one-time-code" maxLength={6} value={code}
          onChange={(e) => { setCode(e.target.value.replace(/\D/g, "")); setErr(""); }} />
        <span className="text-xs text-muted">No text in a minute? Your provider may not send SMS: sign in with your username or Wi-Fi code instead.</span>
      </label>
      {err && <p role="alert" className="text-sm text-danger-ink">{err}</p>}
      <button type="submit" className={primary} disabled={busy || code.length !== 6}>{busy ? "Checking…" : "Sign in"}</button>
      <button type="button" onClick={() => { setSent(false); setCode(""); }} className="text-sm text-ink-2 underline underline-offset-4">Use another number</button>
    </form>
  );
}

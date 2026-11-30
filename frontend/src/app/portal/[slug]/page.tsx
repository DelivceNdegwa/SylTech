"use client";

import { useSearchParams } from "next/navigation";
import { Suspense, use, useEffect, useRef, useState, type FormEvent } from "react";
import { Check, Copy, Gauge, LayoutGrid, LogIn, Phone, RefreshCw, Smartphone, Ticket, Users, Wifi, X } from "lucide-react";

import { cx } from "@/components/ui";

type Pkg = {
  id: string; name: string; description: string; price: string; validity_value: number;
  validity_unit: "minutes" | "hours" | "days" | "months"; download_kbps: number; devices: number; data_limit_mb: number | null;
};
type Ways = { prompt: boolean; direct: { kind: "paybill" | "till"; number: string } | null };
type Portal = { isp: { name: string; slug: string; wifi_name?: string; support?: string }; payments: boolean; vouchers: boolean; packages: Pkg[]; ways?: Ways };
type Direct = { id: string; token: string; kind: "paybill" | "till"; number: string; account: string; amount: string };
type Status = { status: "queued" | "prompted" | "awaiting" | "paid" | "failed"; failure_reason: string; online: boolean; expires_at: string | null; package: string; username?: string };
type Device = { known: boolean; online: boolean; package: string; expires_at: string | null; ended_at: string | null; username: string };
type Tab = "buy" | "voucher" | "reconnect" | "login";
/** How they got online: the last screen words it to match. */
type Via = "paid" | "back" | "login";

const UNIT = { minutes: ["minute", "minutes"], hours: ["hour", "hours"], days: ["day", "days"], months: ["month", "months"] } as const;
const duration = (p: Pkg) => `${p.validity_value} ${UNIT[p.validity_unit][p.validity_value === 1 ? 0 : 1]}`;
const mbps = (k: number) => (k >= 1000 ? `${+(k / 1000).toFixed(1)} Mbps` : `${k} kbps`);
const kes = (v: string | number) => `KES ${Number(v).toLocaleString("en-KE", { maximumFractionDigits: 2 })}`;
const until = (iso: string) => new Date(iso).toLocaleString("en-KE", { timeZone: "Africa/Nairobi", weekday: "short", hour: "2-digit", minute: "2-digit" });
const localPhone = (p: string) => (p.startsWith("254") && p.length === 12 ? `0${p.slice(3, 6)} ${p.slice(6, 9)} ${p.slice(9)}` : p);
// The login code is kept on this phone so Login is filled in next time (the router forgets the phone; we don't).
const codeKey = (slug: string) => `syltech:login:${slug}`;
const remember = (slug: string, code?: string) => { if (code) try { localStorage.setItem(codeKey(slug), code); } catch { /* private mode */ } };
const remembered = (slug: string) => { try { return localStorage.getItem(codeKey(slug)) ?? ""; } catch { return ""; } };

async function call<T>(path: string, body?: unknown): Promise<T> {
  const res = await fetch(`/api/v1/portal/${path}`, {
    method: body ? "POST" : "GET", headers: body ? { "Content-Type": "application/json" } : {}, body: body ? JSON.stringify(body) : undefined,
  });
  const json = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(json?.error?.message ?? "Something went wrong. Try again.");
  return json as T;
}

export default function PortalPage({ params }: { params: Promise<{ slug: string }> }) {
  const { slug } = use(params);
  return <Suspense><Portal slug={slug} /></Suspense>;
}

function Portal({ slug }: { slug: string }) {
  const q = useSearchParams();
  const mac = q.get("mac") ?? "";
  const loginUrl = q.get("login") ?? "";
  const dst = q.get("dst") ?? "";
  const [data, setData] = useState<Portal | null>(null);
  const [loadError, setLoadError] = useState("");
  const [tab, setTab] = useState<Tab>("buy");
  const [online, setOnlineState] = useState<{ s: Status; via: Via } | null>(null);
  const [step, setStep] = useState(1);  // 1 choose · 2 pay (prompt sent) · 3 online
  const [ended, setEnded] = useState<Device | null>(null);  // bought here before; that package has ended

  useEffect(() => {
    call<Portal>(slug).then(setData).catch((e) => setLoadError(e.message));
  }, [slug]);
  // A device that bought here before: sign it straight back in while its package runs.
  useEffect(() => {
    if (!mac) return;
    call<Device>(`${slug}/device?mac=${encodeURIComponent(mac)}`).then((d) => {
      if (d.online) setOnlineState({ s: { status: "paid", failure_reason: "", online: true, expires_at: d.expires_at, package: d.package, username: d.username }, via: "back" });
      else if (d.known && d.ended_at) setEnded(d);
    }).catch(() => { /* just show the plans */ });
  }, [slug, mac]);

  const setOnline = (s: Status, via: Via = "paid") => { remember(slug, s.username); setOnlineState({ s, via }); };

  function goOnline() {
    // Hand the device back to the MikroTik hotspot with its login code (username = password), which lets it through.
    if (!loginUrl || !online) return;
    const code = online.s.username || mac;  // customers from before login codes: the MAC, no password
    const u = new URL(loginUrl);
    u.searchParams.set("username", code);
    u.searchParams.set("password", online.s.username ? code : "");
    if (dst) u.searchParams.set("dst", dst);
    window.location.href = u.toString();
  }

  const tabs: { id: Tab; label: string; icon: React.ReactNode }[] = [
    { id: "buy", label: "Plans", icon: <LayoutGrid size={16} /> },
    ...(data?.vouchers ? [{ id: "voucher" as Tab, label: "Voucher", icon: <Ticket size={16} /> }] : []),
    { id: "reconnect", label: "Reconnect", icon: <RefreshCw size={16} /> },
    { id: "login", label: "Login", icon: <LogIn size={16} /> },
  ];

  return (
    <main className="portal min-h-dvh bg-page text-ink">
      <div className="mx-auto flex min-h-dvh max-w-md flex-col px-4 pb-8 pt-6">
        <header className="mb-6 flex items-center gap-3">
          <span className="flex size-10 items-center justify-center rounded-xl bg-teal text-teal-ink"><Wifi size={20} /></span>
          <div className="min-w-0 flex-1">
            <h1 className="truncate text-lg font-semibold text-ink">{data?.isp.name ?? " "}</h1>
            <p className="text-sm text-muted">Wi-Fi</p>
          </div>
          {data?.isp.support && (
            <a href={`tel:${data.isp.support}`} className="flex shrink-0 flex-col items-end rounded-lg px-2 py-1 text-right hover:bg-surface">
              <span className="text-xs text-muted">Need help?</span>
              <span className="inline-flex items-center gap-1 font-mono text-sm text-ink"><Phone size={12} aria-hidden />{localPhone(data.isp.support)}</span>
            </a>
          )}
        </header>

        {loadError ? (
          <Note>{loadError}</Note>
        ) : !data ? (
          <div className="flex flex-col gap-2" aria-busy="true">{[0, 1, 2].map((i) => <div key={i} className="h-20 animate-pulse rounded-2xl bg-surface" />)}</div>
        ) : online ? (
          <>
            {mac && online.via === "paid" && <Steps at={3} />}
            <Online status={online.s} via={online.via} canContinue={!!loginUrl} onContinue={goOnline} />
          </>
        ) : (
          <>
            {!mac ? <SignInHere slug={slug} name={data.isp.name} wifi={data.isp.wifi_name || data.isp.name} /> : tab === "buy" && <Steps at={step} />}
            <div role="tablist" aria-label="Get online" className={cx("mb-4 grid rounded-xl border border-line-strong bg-surface p-1", tabs.length === 4 ? "grid-cols-4" : "grid-cols-3")}>
              {tabs.map((t) => (
                <button key={t.id} role="tab" aria-selected={tab === t.id} onClick={() => setTab(t.id)}
                  className={cx("flex h-14 flex-col items-center justify-center gap-1 rounded-lg text-xs transition-colors",
                    tab === t.id ? "bg-teal font-medium text-teal-ink" : "text-ink-2 hover:text-ink")}>
                  {t.icon}{t.label}
                </button>
              ))}
            </div>
            {tab === "buy" && ended && (
              <p className="portal-rise mb-4 rounded-xl bg-surface px-4 py-3 text-sm text-ink-2">
                <span className="font-medium text-ink">Welcome back.</span> Your {ended.package || "package"} ended {ended.ended_at ? until(ended.ended_at) : ""}. Pick a package to get back online.
              </p>
            )}
            {tab === "buy" ? (
              <Buy slug={slug} mac={mac} data={data} onOnline={setOnline} onStep={setStep} onVoucher={data.vouchers ? () => setTab("voucher") : undefined}
                onReconnect={() => setTab("reconnect")} />
            ) : tab === "voucher" ? (
              <Voucher slug={slug} mac={mac} onOnline={setOnline} />
            ) : tab === "reconnect" ? (
              <Reconnect slug={slug} mac={mac} onOnline={(s) => setOnline(s, "login")} />
            ) : (
              <Login slug={slug} mac={mac} onOnline={(s) => setOnline(s, "login")} />
            )}
          </>
        )}
        <p className="mt-auto pt-10 text-center text-xs text-muted">
          Powered by Syltech · <a href="/privacy" className="underline underline-offset-2 hover:text-ink">Privacy</a>
        </p>
      </div>
    </main>
  );
}

function Buy({ slug, mac, data, onOnline, onStep, onVoucher, onReconnect }: {
  slug: string; mac: string; data: Portal; onOnline: (s: Status) => void; onStep: (n: number) => void; onVoucher?: () => void; onReconnect: () => void;
}) {
  const [pkg, setPkg] = useState<string>(data.packages[0]?.id ?? "");
  const [phone, setPhone] = useState("");
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const [waiting, setWaiting] = useState<{ id: string; token: string; charged: string; test: boolean; direct?: Direct } | null>(null);
  const ways: Ways = data.ways ?? { prompt: true, direct: null };
  // Prompt on the phone, or pay the till/paybill from the M-Pesa menu (the ISP chooses which are offered)
  const [method, setMethod] = useState<"prompt" | "direct">(ways.prompt || !ways.direct ? "prompt" : "direct");
  const [status, setStatus] = useState<Status | null>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const chosen = data.packages.find((p) => p.id === pkg);
  const [slow, setSlow] = useState(false);  // no answer after 45 s: offer to resend or use a voucher
  useEffect(() => {
    onStep(waiting && status?.status !== "failed" ? 2 : 1);
    if (!waiting || waiting.direct || status?.status === "paid" || status?.status === "failed") { setSlow(false); return; }
    const t = setTimeout(() => setSlow(true), RESEND_AFTER * 1000);
    return () => clearTimeout(t);
  }, [waiting, status?.status, onStep]);

  useEffect(() => () => { if (timer.current) clearTimeout(timer.current); }, []);

  function poll(id: string, token: string, n = 0, max = 150) {
    timer.current = setTimeout(async () => {
      try {
        const s = await call<Status>(`${slug}/payments/${id}?token=${encodeURIComponent(token)}`);
        setStatus(s);
        if (s.online) return onOnline(s);
        if (s.status === "failed") return;
      } catch { /* keep trying */ }
      if (n < max) poll(id, token, n + 1, max);  // prompt ~9 minutes ("Send again" starts a fresh one); till/paybill ~30
    }, n < 30 ? 2000 : 4000);
  }

  async function pay(e: FormEvent) {
    e.preventDefault();
    setErr("");
    setBusy(true);
    setStatus(null);
    try {
      if (method === "direct") {
        const d = await call<Direct>(`${slug}/pay-direct`, { mac, phone, package_id: pkg });
        setWaiting({ id: d.id, token: d.token, charged: d.amount, test: false, direct: d });
        poll(d.id, d.token, 0, 460);
        return;
      }
      const r = await call<{ id: string; token: string; charged: string; test_mode: boolean }>(`${slug}/buy`, { mac, phone, package_id: pkg });
      setWaiting({ id: r.id, token: r.token, charged: r.charged, test: r.test_mode });
      poll(r.id, r.token);
    } catch (e2) {
      setErr((e2 as Error).message);
    } finally {
      setBusy(false);
    }
  }

  if (!data.payments) return <Note>This hotspot isn&rsquo;t taking M-Pesa payments right now.{data.vouchers ? " Use a voucher instead." : ""}</Note>;
  if (data.packages.length === 0) return <Note>No packages are on sale right now. Please check back soon.</Note>;

  if (waiting?.direct && status?.status !== "failed") {
    return <DirectWait d={waiting.direct} pkg={chosen?.name ?? ""} phone={phone} paid={status?.status === "paid"}
      onCancel={() => { if (timer.current) clearTimeout(timer.current); setWaiting(null); setStatus(null); }}
      onReconnect={() => { if (timer.current) clearTimeout(timer.current); onReconnect(); }} />;
  }

  if (waiting) {
    const failed = status?.status === "failed";
    return (
      <section className="rounded-2xl border border-line-strong bg-surface px-5 py-6 text-center" aria-live="polite">
        {failed ? (
          <>
            <span className="mx-auto flex size-14 items-center justify-center rounded-full bg-red-soft text-led-red"><X size={26} /></span>
            <h2 className="mt-4 text-lg font-semibold text-ink">Payment didn&rsquo;t go through</h2>
            <p className="mt-1 text-ink-2">{status?.failure_reason || "Please try again."}</p>
            <button onClick={() => { setWaiting(null); setStatus(null); }} className="mt-6 h-12 w-full rounded-xl bg-teal font-semibold text-teal-ink">Try again</button>
            <button onClick={onReconnect} className="mt-2 h-11 w-full rounded-xl text-sm text-ink-2 underline underline-offset-4">I paid and got an M-Pesa message</button>
          </>
        ) : (
          <>
            <WaitRing key={`ring-${waiting.id}`} seconds={RESEND_AFTER} paid={status?.status === "paid"} />
            <h2 className="mt-5 text-lg font-semibold text-ink">
              {status?.status === "paid" ? "Paid. Getting you online…" : status?.status === "prompted" ? "Check your phone" : "Sending the M-Pesa prompt…"}
            </h2>
            <p className="mt-1 text-ink-2">Enter your M-Pesa PIN to pay <span className="font-mono text-ink">{kes(waiting.charged)}</span> for {chosen?.name}.</p>
            {status?.status !== "paid" && (
              <ol className="mx-auto mt-4 flex max-w-xs flex-col gap-1.5 text-left text-sm text-ink-2">
                {["Unlock your phone", "Look for the M-Pesa pop-up", "Enter your PIN and press OK"].map((t, i) => (
                  <li key={t} className="portal-rise flex items-center gap-2.5" style={{ animationDelay: `${0.3 + i * 0.25}s` }}>
                    <span className="flex size-5 shrink-0 items-center justify-center rounded-full bg-page text-[0.7rem] font-semibold text-ink">{i + 1}</span>{t}
                  </li>
                ))}
              </ol>
            )}
            {waiting.test && <p className="mt-2 text-xs text-warn-ink">Test mode: a token amount is charged.</p>}
            {slug.startsWith("demo-") && (
              <a href="/dev/phone" target="_blank" rel="noopener" className="mt-3 inline-block text-sm text-ink underline underline-offset-4">
                Demo provider: answer on the test phone
              </a>
            )}
            {!slow && status?.status !== "paid" && <Countdown key={`count-${waiting.id}`} seconds={RESEND_AFTER} />}
            {slow && (
              <div className="mt-5 border-t border-line pt-4 text-left">
                <p className="text-sm font-medium text-ink">No prompt on your phone?</p>
                <p className="mt-1 text-sm text-ink-2">M-Pesa is sometimes slow. Make sure your phone is on and the number is right, then send it again. If the first prompt shows up later, ignore it so you don&rsquo;t pay twice.</p>
                <div className="mt-3 flex flex-col gap-2">
                  <button onClick={() => { if (timer.current) clearTimeout(timer.current); setWaiting(null); setStatus(null); setSlow(false); }}
                    className="h-11 rounded-xl border border-line-strong font-medium text-ink">Send the prompt again</button>
                  {onVoucher && <button onClick={onVoucher} className="h-11 rounded-xl text-sm text-ink-2 underline underline-offset-4">Use a voucher instead</button>}
                </div>
              </div>
            )}
          </>
        )}
      </section>
    );
  }

  return (
    <form onSubmit={pay} className="flex flex-col gap-4" noValidate>
      <fieldset className="flex flex-col gap-2">
        <legend className="mb-2 text-sm text-ink-2">Choose a package</legend>
        {data.packages.map((p) => (
          <label key={p.id} className={cx("flex cursor-pointer items-center gap-4 rounded-2xl border px-4 py-3.5 transition-colors",
            pkg === p.id ? "border-ink bg-surface-2" : "border-line-strong bg-surface hover:border-ink/40")}>
            <input type="radio" name="pkg" value={p.id} checked={pkg === p.id} onChange={() => setPkg(p.id)} className="sr-only" />
            <span className="min-w-0 flex-1">
              <span className="block font-medium text-ink">{p.name}</span>
              <span className="mt-0.5 flex flex-wrap gap-x-3 gap-y-0.5 text-xs text-muted">
                <span>{duration(p)}</span>
                <span className="inline-flex items-center gap-1"><Gauge size={12} />{mbps(p.download_kbps)}</span>
                {p.devices > 1 && <span className="inline-flex items-center gap-1"><Users size={12} />{p.devices} devices</span>}
                {p.data_limit_mb && <span>{p.data_limit_mb >= 1024 ? `${+(p.data_limit_mb / 1024).toFixed(1)} GB` : `${p.data_limit_mb} MB`}</span>}
              </span>
            </span>
            <span className="font-mono text-lg font-medium text-ink">{kes(p.price)}</span>
          </label>
        ))}
      </fieldset>
      {ways.prompt && ways.direct && (
        <fieldset className="flex flex-col gap-2">
          <legend className="mb-2 text-sm text-ink-2">How do you want to pay?</legend>
          <div className="grid grid-cols-2 gap-2">
            {([["prompt", "Prompt on my phone", "Just enter your PIN"], ["direct", `M-Pesa menu`, ways.direct.kind === "till" ? "Buy Goods (till)" : "Paybill"]] as const).map(([v, t, sub2]) => (
              <label key={v} className={cx("flex cursor-pointer flex-col rounded-xl border px-3.5 py-2.5 transition-colors",
                method === v ? "border-ink bg-surface-2" : "border-line-strong bg-surface hover:border-ink/40")}>
                <input type="radio" name="method" value={v} checked={method === v} onChange={() => setMethod(v)} className="sr-only" />
                <span className="text-sm font-medium text-ink">{t}</span>
                <span className="text-xs text-muted">{sub2}</span>
              </label>
            ))}
          </div>
        </fieldset>
      )}
      <label className="flex flex-col gap-1.5">
        <span className="text-sm text-ink-2">{method === "direct" ? "The M-Pesa number you\u2019ll pay from" : "M-Pesa number"}</span>
        <input type="tel" inputMode="tel" autoComplete="tel" placeholder="0712 345 678" value={phone} onChange={(e) => setPhone(e.target.value)}
          className="h-12 rounded-xl border border-line-strong bg-page px-4 text-lg text-ink placeholder:text-muted/70 focus:border-ink focus:outline-none" />
      </label>
      {err && <p role="alert" className="text-sm text-danger-ink">{err}</p>}
      {!mac && <NeedsWifi name={data.isp.name} what="pay" />}
      <button type="submit" disabled={busy || !mac || !pkg || phone.replace(/\D/g, "").length < 9}
        className="h-12 rounded-xl bg-teal font-semibold text-teal-ink transition-opacity disabled:opacity-40">
        {busy ? (method === "direct" ? "One moment…" : "Sending…") : method === "direct" ? "Show me where to pay" : chosen ? `Pay ${kes(chosen.price)}` : "Pay"}
      </button>
      <p className="text-center text-xs text-muted">
        {method === "direct" ? "We\u2019ll show you the number to pay. You\u2019re switched on as soon as it arrives." : "You\u2019ll get an M-Pesa prompt on your phone. No app needed."}
      </p>
    </form>
  );
}

function Voucher({ slug, mac, onOnline }: { slug: string; mac: string; onOnline: (s: Status) => void }) {
  const [code, setCode] = useState("");
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  async function redeem(e: FormEvent) {
    e.preventDefault();
    setErr("");
    setBusy(true);
    try {
      onOnline(await call<Status>(`${slug}/voucher`, { mac, code }));
    } catch (e2) {
      setErr((e2 as Error).message);
    } finally {
      setBusy(false);
    }
  }
  return (
    <form onSubmit={redeem} className="flex flex-col gap-4" noValidate>
      <label className="flex flex-col gap-1.5">
        <span className="text-sm text-ink-2">Voucher code</span>
        <input autoCapitalize="characters" autoComplete="off" spellCheck={false} placeholder="ABCD-EFGH" value={code}
          onChange={(e) => setCode(e.target.value.toUpperCase())}
          className="h-14 rounded-xl border border-line-strong bg-page px-4 text-center font-mono text-2xl tracking-[0.2em] text-ink placeholder:text-muted/50 focus:border-ink focus:outline-none" />
      </label>
      {err && <p role="alert" className="text-sm text-danger-ink">{err}</p>}
      {!mac && <NeedsWifi what="use a voucher" />}
      <button type="submit" disabled={busy || !mac || code.replace(/[^A-Z0-9]/g, "").length < 6}
        className="h-12 rounded-xl bg-teal font-semibold text-teal-ink disabled:opacity-40">{busy ? "Checking…" : "Use voucher"}</button>
    </form>
  );
}

/** One code field (login code or M-Pesa receipt) that signs this phone in: the shared shape of Login and Reconnect. */
function CodeForm({ title, body, label, placeholder, initial = "", min, action, mac, onSubmit }: {
  title: string; body: React.ReactNode; label: string; placeholder: string; initial?: string; min: number; action: string; mac: string;
  onSubmit: (code: string) => Promise<void>;
}) {
  const [code, setCode] = useState(initial);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => { if (initial) setCode((c) => c || initial); }, [initial]);
  async function go(e: FormEvent) {
    e.preventDefault();
    setErr("");
    setBusy(true);
    try { await onSubmit(code.replace(/\s/g, "")); } catch (e2) { setErr((e2 as Error).message); } finally { setBusy(false); }
  }
  return (
    <form onSubmit={go} className="portal-rise flex flex-col gap-4" noValidate>
      <div>
        <h2 className="text-lg font-semibold text-ink">{title}</h2>
        <p className="mt-1 text-sm text-ink-2">{body}</p>
      </div>
      <label className="flex flex-col gap-1.5">
        <span className="text-sm text-ink-2">{label}</span>
        <input autoCapitalize="characters" autoComplete="off" spellCheck={false} placeholder={placeholder} value={code}
          onChange={(e) => { setCode(e.target.value.toUpperCase()); setErr(""); }} aria-invalid={!!err}
          className={cx("h-14 rounded-xl border bg-page px-4 text-center font-mono text-2xl tracking-[0.2em] text-ink placeholder:text-muted/50 focus:outline-none",
            err ? "border-danger-ink" : "border-line-strong focus:border-ink")} />
      </label>
      {err && <p role="alert" className="text-sm text-danger-ink">{err}</p>}
      {!mac && <NeedsWifi what="sign in" />}
      <button type="submit" disabled={busy || !mac || code.replace(/[^A-Z0-9]/g, "").length < min}
        className="h-12 rounded-xl bg-teal font-semibold text-teal-ink disabled:opacity-40">{busy ? "Checking…" : action}</button>
    </form>
  );
}

function Login({ slug, mac, onOnline }: { slug: string; mac: string; onOnline: (s: Status) => void }) {
  const [saved, setSaved] = useState("");
  useEffect(() => setSaved(remembered(slug)), [slug]);
  return (
    <CodeForm title="Sign in with your login" mac={mac} min={4} initial={saved} label="Username" placeholder="K7Q2MX" action="Sign in"
      body={<>Use it on another phone, or when this one asks again. It&rsquo;s in your payment SMS and on the screen after you paid. Your password is the same, so just this.</>}
      onSubmit={async (username) => onOnline(await call<Status>(`${slug}/login`, { username }))} />
  );
}

function Reconnect({ slug, mac, onOnline }: { slug: string; mac: string; onOnline: (s: Status) => void }) {
  return (
    <CodeForm title="Reconnect" mac={mac} min={8} label="M-Pesa receipt" placeholder="QJI5HNTXYZ" action="Connect now"
      body={<>Already paid? Type the code at the start of your M-Pesa message, and we&rsquo;ll put you back on what you bought.</>}
      onSubmit={async (receipt) => onOnline(await call<Status>(`${slug}/reconnect`, { receipt }))} />
  );
}

/** The last step of the journey, shown live: paid ✓ → connecting this phone → online, then the phone is handed
 * back to the hotspot (which now knows it) by itself, or with "Start browsing". First-timers learn what happens
 * next time. */
function Online({ status, via, canContinue, onContinue }: { status: Status; via: Via; canContinue: boolean; onContinue: () => void }) {
  const [stage, setStage] = useState(0);  // 0 paid · 1 connecting · 2 online
  useEffect(() => {
    const a = setTimeout(() => setStage(1), 700);
    const b = setTimeout(() => setStage(2), 2200);
    const c = canContinue ? setTimeout(onContinue, 4200) : undefined;  // hand back to the router automatically
    return () => { clearTimeout(a); clearTimeout(b); if (c) clearTimeout(c); };
  }, [canContinue, onContinue]);
  const first = { paid: "Payment received", back: `Welcome back: your ${status.package || "package"} is still running`, login: "Found your package" }[via];
  const rows: [string, number][] = [[first, 0], ["Connecting this phone to the internet", 1], ["You're online", 2]];
  return (
    <section className="rounded-2xl border border-led-green/40 bg-surface px-5 py-7" aria-live="polite">
      <span className={cx("mx-auto flex size-16 items-center justify-center rounded-full text-teal-ink transition-colors duration-500", stage === 2 ? "bg-led-green" : "bg-teal")}>
        {stage === 2 ? <Check size={30} strokeWidth={3} className="portal-pop" /> : <Wifi size={28} className="portal-pulse" />}
      </span>
      <h2 className="mt-5 text-center text-xl font-semibold text-ink">{stage === 2 ? "You’re online" : "Getting you online…"}</h2>
      <p className="mt-1 text-center text-ink-2">{status.package}{status.expires_at ? ` · until ${until(status.expires_at)}` : ""}</p>
      <ol className="mx-auto mt-5 flex max-w-xs flex-col gap-2.5">
        {rows.map(([label, n]) => (
          <li key={label} className={cx("flex items-center gap-2.5 text-sm transition-opacity duration-500", stage >= n ? "opacity-100" : "opacity-35")}>
            <span className={cx("flex size-5 shrink-0 items-center justify-center rounded-full", stage > n || (n === 2 && stage === 2) ? "bg-led-green text-teal-ink" : stage === n ? "border-2 border-teal" : "border border-line-strong")}>
              {(stage > n || (n === 2 && stage === 2)) ? <Check size={12} strokeWidth={3} /> : stage === n ? <span className="size-1.5 animate-pulse rounded-full bg-teal" /> : null}
            </span>
            <span className={stage === n ? "text-ink" : "text-ink-2"}>{label}</span>
          </li>
        ))}
      </ol>
      {canContinue && (
        <button onClick={onContinue} className="mt-6 h-12 w-full rounded-xl bg-teal font-semibold text-teal-ink">Start browsing</button>
      )}
      {status.username && (
        <div className="portal-rise mt-4 flex items-center gap-3 rounded-xl border border-line bg-page px-4 py-3" style={{ animationDelay: "0.6s" }}>
          <div className="min-w-0 flex-1">
            <p className="text-xs text-muted">Your login (username and password)</p>
            <p className="font-mono text-xl font-medium tracking-[0.2em] text-ink">{status.username}</p>
          </div>
          <CopyBtn text={status.username} label="login" />
        </div>
      )}
      <p className="mt-3 rounded-xl bg-page px-3.5 py-2.5 text-xs text-ink-2">
        <span className="font-medium text-ink">Next time:</span> just join the Wi-Fi. This phone stays online until your package ends.
        {status.username ? " On another phone, open Login and type the code above." : " When it ends, this page opens again so you can renew."}
      </p>
    </section>
  );
}

const RESEND_AFTER = 45;  // seconds before "No prompt on your phone?" offers to send again

/** A ring that fills while we wait for the PIN, so the wait has a visible end; turns green when paid. */
/** Paying the till/paybill from the M-Pesa menu: exactly what to press, then wait (up to 30 minutes) for it. */
function DirectWait({ d, pkg, phone, paid, onCancel, onReconnect }: { d: Direct; pkg: string; phone: string; paid: boolean; onCancel: () => void; onReconnect?: () => void }) {
  const till = d.kind === "till";
  const rows: [string, string, boolean][] = [
    ["Go to", `M-Pesa → Lipa na M-Pesa → ${till ? "Buy Goods and Services" : "Pay Bill"}`, false],
    [till ? "Till number" : "Business number", d.number, true],
    ...(till ? [] : [["Account number", d.account, true] as [string, string, boolean]]),
    ["Amount", String(Number(d.amount)), true],
  ];
  return (
    <section className="rounded-2xl border border-line-strong bg-surface px-5 py-6" aria-live="polite">
      {paid ? (
        <div className="text-center">
          <WaitRing seconds={1} paid />
          <h2 className="mt-5 text-lg font-semibold text-ink">Paid. Getting you online…</h2>
        </div>
      ) : (
        <>
          <h2 className="text-lg font-semibold text-ink">Pay {kes(d.amount)} for {pkg}</h2>
          <p className="mt-1 text-sm text-ink-2">From <span className="font-mono text-ink">{phone}</span>, on your phone&rsquo;s M-Pesa menu:</p>
          <dl className="mt-4 flex flex-col divide-y divide-line rounded-xl border border-line bg-page">
            {rows.map(([k, v, copy], i) => (
              <div key={k} className="portal-rise flex items-center gap-3 px-4 py-3" style={{ animationDelay: `${0.1 + i * 0.15}s` }}>
                <dt className="w-32 shrink-0 text-sm text-muted">{k}</dt>
                <dd className={cx("min-w-0 flex-1", copy ? "font-mono text-lg font-medium tracking-wide text-ink" : "text-sm text-ink")}>{v}</dd>
                {copy && <CopyBtn text={v} label={k} />}
              </div>
            ))}
          </dl>
          <p className="mt-3 text-sm text-ink-2">Then enter your PIN. Keep this page open.</p>
          <div className="mt-5 flex items-center gap-3 rounded-xl bg-page px-4 py-3">
            <span className="relative flex size-3 shrink-0">
              <span className="absolute inset-0 animate-ping rounded-full bg-teal opacity-60" />
              <span className="relative size-3 rounded-full bg-teal" />
            </span>
            <p className="text-sm text-ink-2">Waiting for your payment. You&rsquo;re switched on the moment it arrives.</p>
          </div>
          <p className="mt-3 text-xs text-muted">
            {till ? "Pay from the number above so we know it\u2019s you. " : "Type the account number exactly so we know it\u2019s you. "}
            Pay within 30 minutes. If you pay less than the amount, it won&rsquo;t switch you on.
          </p>
          <button onClick={onCancel} className="mt-4 h-11 w-full rounded-xl border border-line-strong text-sm font-medium text-ink">Choose a different package</button>
          {onReconnect && <button onClick={onReconnect} className="mt-2 h-10 w-full text-sm text-ink-2 underline underline-offset-4">Paid but still waiting? Use your M-Pesa receipt</button>}
        </>
      )}
    </section>
  );
}

function CopyBtn({ text, label }: { text: string; label: string }) {
  const [done, setDone] = useState(false);
  return (
    <button type="button" aria-label={`Copy ${label}`} onClick={() => {
      navigator.clipboard?.writeText(text).then(() => { setDone(true); setTimeout(() => setDone(false), 1500); }).catch(() => {});
    }} className="flex size-9 shrink-0 items-center justify-center rounded-lg text-ink-2 hover:bg-surface-2 hover:text-ink">
      {done ? <Check size={16} className="text-led-green" /> : <Copy size={16} />}
    </button>
  );
}

function WaitRing({ seconds, paid }: { seconds: number; paid: boolean }) {
  const r = 34, len = 2 * Math.PI * r;
  return (
    <span className="relative mx-auto flex size-20 items-center justify-center" aria-hidden>
      <svg viewBox="0 0 80 80" className="absolute inset-0 -rotate-90">
        <circle cx="40" cy="40" r={r} fill="none" stroke="var(--line-strong)" strokeWidth="4" />
        <circle cx="40" cy="40" r={r} fill="none" stroke={paid ? "var(--led-green)" : "var(--teal)"} strokeWidth="4" strokeLinecap="round"
          strokeDasharray={len} className={paid ? "" : "portal-ring"}
          style={{ strokeDashoffset: paid ? 0 : undefined, animationDuration: `${seconds}s`, ["--ring-len" as string]: `${len}` }} />
      </svg>
      <span className={cx("flex size-14 items-center justify-center rounded-full text-teal-ink transition-colors duration-500", paid ? "bg-led-green" : "bg-teal")}>
        {paid ? <Check size={26} strokeWidth={3} className="portal-pop" /> : <Smartphone size={24} className="portal-buzz" />}
      </span>
    </span>
  );
}

/** "You can send it again in 0:32": the wait has a known end. */
function Countdown({ seconds }: { seconds: number }) {
  const [left, setLeft] = useState(seconds);
  useEffect(() => {
    const started = Date.now();
    const t = setInterval(() => setLeft(Math.max(0, seconds - Math.floor((Date.now() - started) / 1000))), 500);
    return () => clearInterval(t);
  }, [seconds]);
  return (
    <p className="mt-5 text-sm text-muted" aria-live="off">
      No prompt yet? You can send it again in <span className="font-mono tabular-nums text-ink">0:{String(left).padStart(2, "0")}</span>
    </p>
  );
}

/** Where the customer is: choose → pay → online. */
function Steps({ at }: { at: number }) {
  const steps = ["Choose a package", "Pay with M-Pesa", "You're online"];
  return (
    <ol className="mb-5 grid grid-cols-3 gap-2" aria-label="Steps">
      {steps.map((s, i) => {
        const n = i + 1;
        return (
          <li key={s} aria-current={n === at ? "step" : undefined} className="flex flex-col gap-1.5">
            <span className={cx("h-1 rounded-full", n <= at ? "bg-teal" : "bg-line-strong")} />
            <span className={cx("text-xs", n === at ? "font-medium text-ink" : n < at ? "text-ink-2" : "text-muted")}>{n}. {s}</span>
          </li>
        );
      })}
    </ol>
  );
}

/** Why Pay / Use voucher are off when the page was opened from the website: the package goes to the device on the
 * provider's Wi-Fi, and only the hotspot's sign-in tells us which one that is. */
function NeedsWifi({ name, what }: { name?: string; what: string }) {
  return (
    <p className="rounded-xl bg-surface px-3.5 py-2.5 text-sm text-ink-2">
      To {what}, first connect this phone to {name ? `${name}’s` : "the provider’s"} Wi-Fi with mobile data off (the steps above), then tap
      {" "}<span className="text-ink">I&rsquo;m connected: sign in</span>. Your package goes to the device you&rsquo;re using on that Wi-Fi.
    </p>
  );
}

// Every Syltech hotspot answers on this name inside its own Wi-Fi (hotspot dns-name, docs/HOTSPOT_PORTAL.md).
const HOTSPOT_LOGIN = process.env.NEXT_PUBLIC_HOTSPOT_LOGIN || "http://login.wifi/login";

/** Opened from the website rather than the Wi-Fi: how to connect, in order (mobile data off, find the Wi-Fi by its
 * name, connect, sign in), with a tick-off for each step so nobody has to guess what comes next. */
function SignInHere({ slug, name, wifi }: { slug: string; name: string; wifi: string }) {
  const href = slug.startsWith("demo-") ? `/dev/hotspot?join=${encodeURIComponent(slug)}` : HOTSPOT_LOGIN;
  const [done, setDone] = useState(0);  // how many steps they've ticked
  const steps: { title: React.ReactNode; body: string }[] = [
    { title: "Turn off mobile data", body: "So your phone signs in through the Wi-Fi. Turn it back on once you're online." },
    { title: <>Find the Wi-Fi called <span className="whitespace-nowrap">&ldquo;{wifi}&rdquo;</span></>, body: "Open your phone's Wi-Fi settings and look for it in the list." },
    { title: "Connect to it", body: "Tap it. There's no password." },
    { title: "Sign in", body: `A sign-in page opens by itself (or tap the “Sign in to network” notification). Choose a package and pay with M-Pesa or a voucher.` },
  ];
  return (
    <section className="mb-4 rounded-2xl border border-line-strong bg-surface px-4 py-4" aria-labelledby="howto">
      <p id="howto" className="font-medium text-ink">How to get online with {name}</p>
      <ol className="mt-3 flex flex-col gap-1">
        {steps.map((st, i) => {
          const ticked = i < done, current = i === done;
          return (
            <li key={i}>
              <button type="button" onClick={() => setDone(ticked ? i : i + 1)} aria-pressed={ticked}
                className={cx("flex w-full gap-3 rounded-xl px-2 py-2 text-left transition-colors", current && "bg-page")}>
                <span className={cx("mt-0.5 flex size-6 shrink-0 items-center justify-center rounded-full text-xs font-semibold transition-colors",
                  ticked ? "bg-led-green text-teal-ink" : current ? "bg-teal text-teal-ink" : "border border-line-strong text-ink-2")}>
                  {ticked ? <Check size={13} strokeWidth={3} /> : i + 1}
                </span>
                <span className={cx(ticked && "opacity-60")}>
                  <span className="block text-sm font-medium text-ink">{st.title}</span>
                  {!ticked && <span className="block text-sm text-ink-2">{st.body}</span>}
                </span>
              </button>
            </li>
          );
        })}
      </ol>
      <p className="mt-1 px-2 text-xs text-muted">Tap a step when you&rsquo;ve done it.</p>
      <a href={href} className={cx("mt-3 flex h-12 items-center justify-center gap-2 rounded-xl font-semibold transition-colors",
        done >= 3 ? "bg-teal text-teal-ink" : "border border-line-strong text-ink")}>
        <Wifi size={17} aria-hidden /> I&rsquo;m connected: sign in
      </a>
      <p className="mt-2 text-xs text-muted">This only works while you&rsquo;re connected to &ldquo;{wifi}&rdquo; with mobile data off.</p>
    </section>
  );
}

function Note({ children }: { children: React.ReactNode }) {
  return <p className="mb-4 rounded-xl border border-line-strong bg-surface px-4 py-3 text-sm text-ink-2">{children}</p>;
}

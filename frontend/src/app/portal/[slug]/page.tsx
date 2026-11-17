"use client";

import { useSearchParams } from "next/navigation";
import { Suspense, use, useEffect, useRef, useState, type FormEvent } from "react";
import { Check, Gauge, Smartphone, Ticket, Users, Wifi, X } from "lucide-react";

import { cx } from "@/components/ui";

type Pkg = {
  id: string; name: string; description: string; price: string; validity_value: number;
  validity_unit: "minutes" | "hours" | "days" | "months"; download_kbps: number; devices: number; data_limit_mb: number | null;
};
type Portal = { isp: { name: string; slug: string }; payments: boolean; vouchers: boolean; packages: Pkg[] };
type Status = { status: "queued" | "prompted" | "paid" | "failed"; failure_reason: string; online: boolean; expires_at: string | null; package: string };

const UNIT = { minutes: ["minute", "minutes"], hours: ["hour", "hours"], days: ["day", "days"], months: ["month", "months"] } as const;
const duration = (p: Pkg) => `${p.validity_value} ${UNIT[p.validity_unit][p.validity_value === 1 ? 0 : 1]}`;
const mbps = (k: number) => (k >= 1000 ? `${+(k / 1000).toFixed(1)} Mbps` : `${k} kbps`);
const kes = (v: string | number) => `KES ${Number(v).toLocaleString("en-KE", { maximumFractionDigits: 2 })}`;
const until = (iso: string) => new Date(iso).toLocaleString("en-KE", { timeZone: "Africa/Nairobi", weekday: "short", hour: "2-digit", minute: "2-digit" });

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
  const [tab, setTab] = useState<"buy" | "voucher">("buy");
  const [online, setOnline] = useState<Status | null>(null);
  const [step, setStep] = useState(1);  // 1 choose · 2 pay (prompt sent) · 3 online

  useEffect(() => {
    call<Portal>(slug).then(setData).catch((e) => setLoadError(e.message));
  }, [slug]);

  function goOnline() {
    // Hand the device back to the MikroTik hotspot, which now knows this MAC and lets it through.
    if (!loginUrl) return;
    const u = new URL(loginUrl);
    u.searchParams.set("username", mac);
    u.searchParams.set("password", "");
    if (dst) u.searchParams.set("dst", dst);
    window.location.href = u.toString();
  }

  return (
    <main className="portal min-h-dvh bg-page text-ink">
      <div className="mx-auto flex min-h-dvh max-w-md flex-col px-4 pb-8 pt-6">
        <header className="mb-6 flex items-center gap-3">
          <span className="flex size-10 items-center justify-center rounded-xl bg-teal text-teal-ink"><Wifi size={20} /></span>
          <div className="min-w-0">
            <h1 className="truncate text-lg font-semibold text-ink">{data?.isp.name ?? " "}</h1>
            <p className="text-sm text-muted">Wi-Fi</p>
          </div>
        </header>

        {loadError ? (
          <Note>{loadError}</Note>
        ) : !data ? (
          <div className="flex flex-col gap-2" aria-busy="true">{[0, 1, 2].map((i) => <div key={i} className="h-20 animate-pulse rounded-2xl bg-surface" />)}</div>
        ) : online ? (
          <Online status={online} canContinue={!!loginUrl} onContinue={goOnline} />
        ) : (
          <>
            {!mac ? <SignInHere slug={slug} name={data.isp.name} /> : <Steps at={step} />}
            {data.vouchers && (
              <div role="tablist" className="mb-4 grid grid-cols-2 rounded-xl border border-line-strong bg-surface p-1">
                {(["buy", "voucher"] as const).map((t) => (
                  <button key={t} role="tab" aria-selected={tab === t} onClick={() => setTab(t)}
                    className={cx("flex h-10 items-center justify-center gap-2 rounded-lg text-sm", tab === t ? "bg-teal font-medium text-teal-ink" : "text-ink-2")}>
                    {t === "buy" ? <><Smartphone size={15} /> Pay with M-Pesa</> : <><Ticket size={15} /> I have a voucher</>}
                  </button>
                ))}
              </div>
            )}
            {tab === "buy" ? (
              <Buy slug={slug} mac={mac} data={data} onOnline={setOnline} onStep={setStep} onVoucher={data.vouchers ? () => setTab("voucher") : undefined} />
            ) : (
              <Voucher slug={slug} mac={mac} onOnline={setOnline} />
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

function Buy({ slug, mac, data, onOnline, onStep, onVoucher }: {
  slug: string; mac: string; data: Portal; onOnline: (s: Status) => void; onStep: (n: number) => void; onVoucher?: () => void;
}) {
  const [pkg, setPkg] = useState<string>(data.packages[0]?.id ?? "");
  const [phone, setPhone] = useState("");
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const [waiting, setWaiting] = useState<{ id: string; token: string; charged: string; test: boolean } | null>(null);
  const [status, setStatus] = useState<Status | null>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const chosen = data.packages.find((p) => p.id === pkg);
  const [slow, setSlow] = useState(false);  // no answer after 45 s: offer to resend or use a voucher
  useEffect(() => {
    onStep(waiting && status?.status !== "failed" ? 2 : 1);
    if (!waiting || status?.status === "paid" || status?.status === "failed") { setSlow(false); return; }
    const t = setTimeout(() => setSlow(true), 45_000);
    return () => clearTimeout(t);
  }, [waiting, status?.status, onStep]);

  useEffect(() => () => { if (timer.current) clearTimeout(timer.current); }, []);

  function poll(id: string, token: string, n = 0) {
    timer.current = setTimeout(async () => {
      try {
        const s = await call<Status>(`${slug}/payments/${id}?token=${encodeURIComponent(token)}`);
        setStatus(s);
        if (s.online) return onOnline(s);
        if (s.status === "failed") return;
      } catch { /* keep trying */ }
      if (n < 150) poll(id, token, n + 1);  // ~9 minutes; "Send again" starts a fresh one
    }, n < 30 ? 2000 : 4000);
  }

  async function pay(e: FormEvent) {
    e.preventDefault();
    setErr("");
    setBusy(true);
    setStatus(null);
    try {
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
          </>
        ) : (
          <>
            <span className="relative mx-auto flex size-16 items-center justify-center">
              <span className="absolute inset-0 animate-ping rounded-full bg-teal/20" />
              <span className="relative flex size-14 items-center justify-center rounded-full bg-teal text-teal-ink"><Smartphone size={24} /></span>
            </span>
            <h2 className="mt-5 text-lg font-semibold text-ink">Check your phone</h2>
            <p className="mt-1 text-ink-2">Enter your M-Pesa PIN to pay <span className="font-mono text-ink">{kes(waiting.charged)}</span> for {chosen?.name}.</p>
            {waiting.test && <p className="mt-2 text-xs text-warn-ink">Test mode: a token amount is charged.</p>}
            {slug.startsWith("demo-") && (
              <a href="/dev/phone" target="_blank" rel="noopener" className="mt-3 inline-block text-sm text-ink underline underline-offset-4">
                Demo provider: answer on the test phone
              </a>
            )}
            <p className="mt-5 text-sm text-muted">{status?.status === "paid" ? "Paid. Connecting you…" : status?.status === "prompted" ? "Waiting for your PIN…" : "Sending the prompt…"}</p>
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
      <label className="flex flex-col gap-1.5">
        <span className="text-sm text-ink-2">M-Pesa number</span>
        <input type="tel" inputMode="tel" autoComplete="tel" placeholder="0712 345 678" value={phone} onChange={(e) => setPhone(e.target.value)}
          className="h-12 rounded-xl border border-line-strong bg-page px-4 text-lg text-ink placeholder:text-muted/70 focus:border-ink focus:outline-none" />
      </label>
      {err && <p role="alert" className="text-sm text-danger-ink">{err}</p>}
      {!mac && <NeedsWifi name={data.isp.name} what="pay" />}
      <button type="submit" disabled={busy || !mac || !pkg || phone.replace(/\D/g, "").length < 9}
        className="h-12 rounded-xl bg-teal font-semibold text-teal-ink transition-opacity disabled:opacity-40">
        {busy ? "Sending…" : chosen ? `Pay ${kes(chosen.price)}` : "Pay"}
      </button>
      <p className="text-center text-xs text-muted">You&rsquo;ll get an M-Pesa prompt on your phone. No app needed.</p>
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

function Online({ status, canContinue, onContinue }: { status: Status; canContinue: boolean; onContinue: () => void }) {
  useEffect(() => {
    if (!canContinue) return;
    const t = setTimeout(onContinue, 2500); // hand back to the router automatically
    return () => clearTimeout(t);
  }, [canContinue, onContinue]);
  return (
    <section className="rounded-2xl border border-led-green/40 bg-surface px-5 py-8 text-center" aria-live="polite">
      <span className="mx-auto flex size-16 items-center justify-center rounded-full bg-led-green text-teal-ink"><Check size={30} strokeWidth={3} /></span>
      <h2 className="mt-5 text-xl font-semibold text-ink">You&rsquo;re online</h2>
      <p className="mt-1 text-ink-2">{status.package}{status.expires_at ? ` · until ${until(status.expires_at)}` : ""}</p>
      {canContinue && <button onClick={onContinue} className="mt-6 h-12 w-full rounded-xl bg-teal font-semibold text-teal-ink">Start browsing</button>}
    </section>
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
      To {what}, connect this phone to {name ? `${name}’s` : "the provider’s"} Wi-Fi (not mobile data), then tap
      {" "}<span className="text-ink">Sign in on this phone</span> above. Your package goes to the device you&rsquo;re using on that Wi-Fi.
    </p>
  );
}

// Every Syltech hotspot answers on this name inside its own Wi-Fi (hotspot dns-name, docs/HOTSPOT_PORTAL.md).
const HOTSPOT_LOGIN = process.env.NEXT_PUBLIC_HOTSPOT_LOGIN || "http://login.wifi/login";

/** Opened from the website rather than the Wi-Fi: how to get online, step by step, and the shortcut button. */
function SignInHere({ slug, name }: { slug: string; name: string }) {
  const href = slug.startsWith("demo-") ? `/dev/hotspot?join=${encodeURIComponent(slug)}` : HOTSPOT_LOGIN;
  const steps: [string, string][] = [
    [`Join “${name}” Wi-Fi`, "In your phone's Wi-Fi settings. No password needed."],
    ["Tap “Sign in to network”", "Your phone shows it by itself (a notification or pop-up) and opens this page. Nothing yet? Turn mobile data off for a moment: some phones use it instead of the Wi-Fi."],
    ["Choose a package and pay", "Pay with M-Pesa (you'll get a prompt for your PIN) or use a voucher. You're online straight away."],
  ];
  return (
    <section className="mb-4 rounded-2xl border border-line-strong bg-surface px-4 py-4">
      <p className="font-medium text-ink">How to get online</p>
      <ol className="mt-3 flex flex-col gap-3">
        {steps.map(([title, body], i) => (
          <li key={title} className="flex gap-3">
            <span className="flex size-6 shrink-0 items-center justify-center rounded-full bg-teal text-xs font-semibold text-teal-ink">{i + 1}</span>
            <span><span className="block text-sm font-medium text-ink">{title}</span><span className="block text-sm text-ink-2">{body}</span></span>
          </li>
        ))}
      </ol>
      <a href={href} className="mt-4 flex h-12 items-center justify-center gap-2 rounded-xl bg-teal font-semibold text-teal-ink">
        <Wifi size={17} aria-hidden /> Already on their Wi-Fi? Sign in
      </a>
      <p className="mt-2 text-xs text-muted">This button only works while you&rsquo;re connected to {name}&rsquo;s Wi-Fi, with mobile data off.</p>
    </section>
  );
}

function Note({ children }: { children: React.ReactNode }) {
  return <p className="mb-4 rounded-xl border border-line-strong bg-surface px-4 py-3 text-sm text-ink-2">{children}</p>;
}

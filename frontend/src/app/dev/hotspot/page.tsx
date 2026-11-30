"use client";

import Link from "next/link";
import { Suspense, useEffect, useState } from "react";
import { useSearchParams } from "next/navigation";
import { Check, RefreshCw, Smartphone, Wifi, X } from "lucide-react";

import { Alert, Button, cx, Spinner } from "@/components/ui";
import { dev, randomMac } from "../bench";

type Provider = { name: string; slug: string; demo: boolean; sites: string[] };
type Verdict = { provider: string; allowed: boolean; package: string; expires_at: string | null };

const DEVICE_KEY = "syltech-test-device";

export default function HotspotPage() {
  return <Suspense fallback={<Spinner />}><Hotspot /></Suspense>;
}

/**
 * Stands in for a MikroTik hotspot. Without `username` it is the Wi-Fi list: pick a provider and "join",
 * which opens its portal the way the router's login page would. With `username` (the portal sends the
 * device back here after paying) it is the router deciding whether to let that device online.
 */
function Hotspot() {
  const q = useSearchParams();
  const signingIn = q.get("username");
  return signingIn ? <SignIn slug={q.get("isp") ?? ""} user={signingIn} password={q.get("password") ?? ""} /> : <Join />;
}

function useDevice(): [string, () => void] {
  const [mac, setMac] = useState("");
  useEffect(() => {
    let m = "";
    try { m = localStorage.getItem(DEVICE_KEY) ?? ""; } catch { /* private mode */ }
    if (!m) { m = randomMac(); try { localStorage.setItem(DEVICE_KEY, m); } catch { /* ignore */ } }
    setMac(m);
  }, []);
  const fresh = () => { const m = randomMac(); try { localStorage.setItem(DEVICE_KEY, m); } catch { /* ignore */ } setMac(m); };
  return [mac, fresh];
}

function Join() {
  const [providers, setProviders] = useState<Provider[] | null>(null);
  const [err, setErr] = useState("");
  const [mac, fresh] = useDevice();
  const want = useSearchParams().get("join");
  useEffect(() => { dev<Provider[]>("providers").then(setProviders).catch((e) => setErr(e.message)); }, []);
  // "Sign in on this phone" from a demo provider's page: join its Wi-Fi straight away, as a real hotspot would
  useEffect(() => {
    const p = want && mac ? providers?.find((x) => x.slug === want) : undefined;
    if (p) join(p);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [want, mac, providers]);

  function join(p: Provider) {
    const here = window.location.origin;
    const back = `${here}/dev/hotspot?isp=${encodeURIComponent(p.slug)}`;
    const u = new URL(`/portal/${p.slug}`, here);
    u.searchParams.set("mac", mac);
    u.searchParams.set("ip", "10.5.50.23");
    u.searchParams.set("login", back);
    u.searchParams.set("dst", `${here}/`);
    window.location.href = u.toString();
  }

  return (
    <>
      <h1 className="mt-3 text-3xl font-semibold tracking-tight">Hotspot simulator</h1>
      <p className="mt-2 text-ink-2">Join a provider&rsquo;s Wi-Fi as a phone would. You&rsquo;ll land on its sign-in page, pay or use a voucher, and come back here, where the &ldquo;router&rdquo; checks whether your device may go online.</p>

      <section className="panel mt-6 flex items-center justify-between gap-4 px-4 py-3">
        <div className="flex min-w-0 items-center gap-3">
          <Smartphone size={18} className="shrink-0 text-ink-2" aria-hidden />
          <div className="min-w-0">
            <p className="text-sm text-ink-2">This test device</p>
            <p className="truncate font-mono text-sm">{mac || " "}</p>
          </div>
        </div>
        <Button variant="ghost" onClick={fresh} className="h-9 shrink-0 px-3"><RefreshCw size={15} aria-hidden /> New device</Button>
      </section>

      {err && <div className="mt-6"><Alert>{err}</Alert></div>}
      {!providers && !err && <div className="mt-8"><Spinner label="Looking for Wi-Fi" /></div>}
      {providers && (
        <ul className="mt-6 flex flex-col gap-2" aria-label="Wi-Fi networks">
          {providers.map((p) => (
            <li key={p.slug}>
              <button onClick={() => join(p)} disabled={!mac}
                className="panel flex w-full items-center gap-4 px-4 py-4 text-left transition-colors hover:border-line-strong">
                <Wifi size={20} className="shrink-0 text-ink-2" aria-hidden />
                <span className="min-w-0 flex-1">
                  <span className="block font-medium">{p.name}</span>
                  <span className="block truncate text-sm text-muted">{p.sites.join(" · ")}</span>
                </span>
                <span className={cx("shrink-0 font-mono text-xs", p.demo ? "text-muted" : "text-warn-ink")}>{p.demo ? "demo" : "real routers"}</span>
              </button>
            </li>
          ))}
        </ul>
      )}
      <p className="mt-8 text-sm text-muted">Paying with M-Pesa? Keep the <Link href="/dev/phone" target="_blank" className="text-ink underline underline-offset-4">test phone</Link> open in another tab to answer the prompt.</p>
    </>
  );
}

function SignIn({ slug, user, password }: { slug: string; user: string; password: string }) {
  const [mac] = useDevice();
  const [v, setV] = useState<Verdict | null>(null);
  const [err, setErr] = useState("");
  const [origin, setOrigin] = useState("");
  useEffect(() => setOrigin(window.location.origin), []);
  useEffect(() => {
    dev<Verdict>(`hotspot/${encodeURIComponent(slug)}?username=${encodeURIComponent(user)}&password=${encodeURIComponent(password)}`).then(setV).catch((e) => setErr(e.message));
  }, [slug, user, password]);
  const until = v?.expires_at ? new Date(v.expires_at).toLocaleString("en-KE", { weekday: "short", hour: "2-digit", minute: "2-digit" }) : "";
  return (
    <>
      <h1 className="mt-3 text-3xl font-semibold tracking-tight">The router&rsquo;s answer</h1>
      <p className="mt-2 font-mono text-sm text-ink-2">Signing in as {user} · device {mac}</p>
      {err && <div className="mt-6"><Alert>{err}</Alert></div>}
      {!v && !err && <div className="mt-8"><Spinner label="Signing in" /></div>}
      {v && (
        <section className="panel mt-6 px-5 py-6">
          <span className={cx("flex size-12 items-center justify-center rounded-full", v.allowed ? "bg-led-green/15 text-led-green" : "bg-red-soft text-led-red")}>
            {v.allowed ? <Check size={24} /> : <X size={24} />}
          </span>
          <h2 className="mt-4 text-xl font-semibold">{v.allowed ? `You're online with ${v.provider}` : `${v.provider} didn't let this device in`}</h2>
          <p className="mt-1 text-ink-2">{v.allowed ? `${v.package}, until ${until}.` : "Wrong login, or no package running. Go back and pay, use a voucher, or sign in again."}</p>
        </section>
      )}
      <div className="mt-6 flex flex-wrap gap-2">
        <Link href="/dev/hotspot" className="inline-flex h-10 items-center rounded-md border border-line-strong px-4 text-sm hover:border-ink/40">Back to the Wi-Fi list</Link>
        {slug && origin && <Link href={`/portal/${slug}?mac=${encodeURIComponent(mac)}&login=${encodeURIComponent(`${origin}/dev/hotspot?isp=${slug}`)}`} className="inline-flex h-10 items-center rounded-md px-4 text-sm text-ink-2 hover:text-ink">Open the sign-in page again</Link>}
      </div>
    </>
  );
}

"use client";

import { useRef, useState } from "react";
import { Gauge } from "lucide-react";

import { Speedometer } from "@/components/speedometer";
import { Alert, Button, cx, Led } from "@/components/ui";
import { ApiError } from "@/lib/api";
import { type Measured, mbps, type Progress, runSpeedTest, type SpeedTestOut, verdict } from "@/lib/speedtest";

/** Runs the test on this device and shows the result against the package (burst and steady speed). `start` makes
 * the test on the server (so the router starts watching), `submit` saves what the device measured. */
export function SpeedTestRunner({ start, submit, refresh, onDone, label = "Start the test", disabled }: {
  start: () => Promise<SpeedTestOut>; submit: (id: number, m: Measured) => Promise<SpeedTestOut>;
  refresh?: (id: number) => Promise<SpeedTestOut>; onDone?: () => void; label?: string; disabled?: boolean;
}) {
  const [p, setP] = useState<Progress | null>(null);
  const [result, setResult] = useState<SpeedTestOut | null>(null);
  const [err, setErr] = useState("");
  const [planOf, setPlanOf] = useState<SpeedTestOut["plan"] | null>(null);
  const [offNet, setOffNet] = useState(false);
  const answer = useRef<((go: boolean) => void) | null>(null);

  async function go() {
    setErr(""); setResult(null);
    try {
      const t = await start();
      setPlanOf(t.plan);
      if (t.network?.on === false) { // the device's internet doesn't come through the ISP's routers
        setOffNet(true);
        const goOn = await new Promise<boolean>((r) => { answer.current = r; });
        setOffNet(false);
        if (!goOn) return;
      }
      const m = await runSpeedTest(t.plan, setP);
      let done = await submit(t.id, m);
      setResult(done); setP(null);
      onDone?.();
      for (let i = 0; refresh && i < 8 && /still running/.test(done.router_check); i++) {
        await new Promise((r) => setTimeout(r, 6000)); // the router check finishes a little after the browser
        done = await refresh(t.id);
        setResult(done);
      }
      onDone?.();
    } catch (e) {
      setP(null);
      setErr(e instanceof ApiError ? e.message : e instanceof Error ? e.message : "The test didn't finish. Try again.");
    }
  }

  const running = p !== null;
  const plan = planOf;
  // the plan's mark on the dial: download plan while downloading, upload plan while uploading
  const planMbps = (phase: Progress["phase"]) => {
    const k = phase === "upload" ? plan?.up_kbps : plan?.down_kbps;
    return k ? k / 1000 : null;
  };
  // one bar for the whole test: delay is quick, download about 60%, upload the rest
  const step = (x: Progress) => x.phase === "latency" ? 0.04 : x.phase === "download" ? 0.05 + x.fraction * 0.55
    : x.phase === "upload" ? 0.6 + x.fraction * 0.38 : 1;
  return (
    <div className="flex flex-col gap-4">
      {offNet && (
        <div className="panel px-5 py-5" role="alertdialog" aria-label="This device isn't on your network">
          <p className="font-medium text-ink">This device isn&apos;t on your network</p>
          <p className="mt-1 text-sm text-ink-2">Its internet isn&apos;t coming through your routers (for example, it&apos;s on another Wi-Fi, a cable or mobile data), so the test would measure that connection, not this package. Connect it to your Wi-Fi or line, sign in, then start again.</p>
          <div className="mt-4 flex flex-wrap gap-2">
            <Button onClick={() => answer.current?.(false)}>OK, I&apos;ll switch</Button>
            <Button variant="ghost" onClick={() => answer.current?.(true)}>Test this connection anyway</Button>
          </div>
        </div>
      )}
      {!running && !result && !offNet && (
        <div className="panel flex flex-col items-center px-5 py-6">
          <Speedometer mbps={0} label="ready" />
          <button type="button" onClick={go} disabled={disabled}
            className="mt-4 inline-flex h-14 items-center gap-2 rounded-full bg-teal px-8 text-base font-medium text-teal-ink transition hover:bg-teal-hover active:scale-[0.98] disabled:cursor-not-allowed disabled:opacity-50">
            <Gauge size={18} /> {label}
          </button>
        </div>
      )}
      {!running && result && <Button onClick={go} disabled={disabled} className="self-start"><Gauge size={16} /> Test again</Button>}
      {running && (
        <div className="panel px-5 py-6" aria-live="polite" data-tour="speed-dial">
          <Speedometer mbps={p.phase === "download" || p.phase === "upload" ? p.kbps / 1000 : 0}
            label={p.phase === "upload" ? "upload" : p.phase === "download" ? "download" : p.phase === "latency" ? "checking the delay" : "saving"}
            tone={p.phase === "upload" ? "ink" : "teal"} planMbps={planMbps(p.phase)} />
          <div className="mx-auto mt-2 h-1 max-w-[340px] overflow-hidden rounded-full bg-line">
            <span className="block h-full bg-ink/60 transition-[width] duration-700" style={{ width: `${Math.round(step(p) * 100)}%` }} />
          </div>
          <dl className="mx-auto mt-5 grid max-w-[340px] grid-cols-3 gap-2 text-center">
            {[["Delay", p.latency_ms != null ? `${p.latency_ms} ms` : p.phase === "latency" ? "…" : "—", p.phase === "latency"],
              ["Download", p.down_kbps != null ? mbps(p.down_kbps) : p.phase === "download" ? mbps(p.kbps) : "—", p.phase === "download"],
              ["Upload", p.phase === "upload" ? mbps(p.kbps) : "—", p.phase === "upload"]].map(([k, val, on]) => (
              <div key={k as string}>
                <dt className={cx("text-xs", on ? "text-ink" : "text-muted")}>{k}</dt>
                <dd className={cx("mt-0.5 font-mono text-sm tabular-nums", on ? "text-ink" : "text-ink-2")}>{val}</dd>
              </div>
            ))}
          </dl>
        </div>
      )}
      {err && <Alert>{err}</Alert>}
      {result && <SpeedResult t={result} />}
    </div>
  );
}

function Spark({ values, plan }: { values: number[]; plan?: number | null }) {
  const max = Math.max(...values, plan ?? 0, 1);
  return (
    <div className="relative mt-4 flex h-16 items-end gap-[3px]" role="img" aria-label="Speed each second">
      {plan ? <span className="absolute inset-x-0 border-t-2 border-dashed border-led-amber" style={{ bottom: `${(plan / max) * 100}%` }} /> : null}
      {values.map((v, i) => <span key={i} className="flex-1 rounded-t-[2px] bg-ink/70" style={{ height: `${Math.max(2, (v / max) * 100)}%` }} />)}
    </div>
  );
}

export function SpeedResult({ t }: { t: SpeedTestOut }) {
  const v = verdict(t);
  return (
    <section className="panel px-5 py-5">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <h3 className="font-medium text-ink">{t.subscriber?.name ?? t.package?.name ?? t.login}</h3>
        <span className="text-xs text-muted">{new Date(t.created_at).toLocaleString("en-KE")}{t.server ? ` · via Cloudflare ${t.server}` : ""}</span>
      </div>
      <dl className="mt-4 grid grid-cols-2 gap-4 sm:grid-cols-4">
        <div><dt className="label-mono">Download</dt><dd className="readout mt-1 text-2xl text-ink">{mbps(t.down_kbps)}</dd>
          <dd className="text-xs text-muted">steady{t.plan.down_kbps ? ` · plan ${mbps(t.plan.down_kbps)}` : ""}</dd></div>
        <div><dt className="label-mono">Burst peak</dt><dd className="readout mt-1 text-2xl text-ink">{mbps(t.peak_down_kbps)}</dd>
          <dd className="text-xs text-muted">{t.plan.burst_down_kbps ? `burst ${mbps(t.plan.burst_down_kbps)}` : "no burst on this package"}</dd></div>
        <div><dt className="label-mono">Upload</dt><dd className="readout mt-1 text-2xl text-ink">{mbps(t.up_kbps)}</dd>
          <dd className="text-xs text-muted">{t.plan.up_kbps ? `plan ${mbps(t.plan.up_kbps)}` : ""}{t.peak_up_kbps ? ` · peak ${mbps(t.peak_up_kbps)}` : ""}</dd></div>
        <div><dt className="label-mono">Delay</dt><dd className="readout mt-1 text-2xl text-ink">{t.latency_ms ?? "—"} ms</dd>
          <dd className="text-xs text-muted">{t.jitter_ms != null ? `jitter ${t.jitter_ms} ms` : ""}</dd></div>
      </dl>
      {(t.samples.down?.length ?? 0) > 1 && (
        <div className="mt-2"><Spark values={t.samples.down!} plan={t.plan.down_kbps} />
          <p className="mt-1 text-xs text-muted">Download each second; the dashed line is the plan. A tall start then a drop is the burst.</p></div>
      )}
      <ul className="mt-4 flex flex-col gap-1.5 text-sm">
        {v.map((x) => <li key={x.text}><Led color={x.tone}><span className="text-ink-2">{x.text}</span></Led></li>)}
        <li><Led color={t.network?.on === false ? "amber" : /wasn't|may not|no device/.test(t.router_check) ? "amber" : t.router_peak_down_kbps != null ? "green" : /wasn't|may not|no device/.test(t.router_check) ? "amber" : "off"}>
          <span className={cx("text-ink-2")}>{t.router_check}{t.router ? ` (${t.router})` : ""}</span></Led></li>
      </ul>
    </section>
  );
}

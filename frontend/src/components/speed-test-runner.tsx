"use client";

import { useState } from "react";
import { Gauge } from "lucide-react";

import { Alert, Button, cx, Led } from "@/components/ui";
import { ApiError } from "@/lib/api";
import { type Measured, mbps, type Progress, runSpeedTest, type SpeedTestOut, verdict } from "@/lib/speedtest";

const PHASE = { latency: "Checking the delay…", download: "Downloading…", upload: "Uploading…", done: "Saving…" };

/** Runs the test on this device and shows the result against the package (burst and steady speed). `start` makes
 * the test on the server (so the router starts watching), `submit` saves what the device measured. */
export function SpeedTestRunner({ start, submit, refresh, onDone, label = "Start the test", disabled }: {
  start: () => Promise<SpeedTestOut>; submit: (id: number, m: Measured) => Promise<SpeedTestOut>;
  refresh?: (id: number) => Promise<SpeedTestOut>; onDone?: () => void; label?: string; disabled?: boolean;
}) {
  const [p, setP] = useState<Progress | null>(null);
  const [result, setResult] = useState<SpeedTestOut | null>(null);
  const [err, setErr] = useState("");

  async function go() {
    setErr(""); setResult(null);
    try {
      const t = await start();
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
  return (
    <div className="flex flex-col gap-4">
      {!running && <Button onClick={go} disabled={disabled} className="self-start"><Gauge size={16} /> {result ? "Test again" : label}</Button>}
      {running && (
        <div className="panel px-5 py-5" aria-live="polite">
          <p className="label-mono">{PHASE[p.phase]}</p>
          <p className="readout mt-2 text-4xl text-ink">{p.phase === "download" || p.phase === "upload" ? mbps(p.kbps) : "…"}</p>
          <div className="mt-3 h-1.5 overflow-hidden rounded-full bg-line"><span className="block h-full bg-ink transition-[width] duration-700" style={{ width: `${Math.round(p.fraction * 100)}%` }} /></div>
          {p.samples.length > 1 && <Spark values={p.samples} />}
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
        <li><Led color={t.router_peak_down_kbps != null ? "green" : /wasn't|may not|no device/.test(t.router_check) ? "amber" : "off"}>
          <span className={cx("text-ink-2")}>{t.router_check}{t.router ? ` (${t.router})` : ""}</span></Led></li>
      </ul>
    </section>
  );
}

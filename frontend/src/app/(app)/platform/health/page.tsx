"use client";

import { useEffect, useState } from "react";

import { PercentChart } from "@/components/health-chart";
import { Sparkline } from "@/components/sparkline";
import { Readout, TileHead } from "@/components/telemetry";
import { Alert, Led, PageHeader, Segmented, Spinner } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { timeAgo } from "@/lib/routers";

/** Platform → Health: the server and syld now, the last 30 days, crashes and alerts (super admins and tech staff). */

type Sample = {
  at: string; cpu: number; mem_used: number; mem_total: number; swap_used: number; disk_used: number; disk_total: number;
  load1: number; syld_mem: number; syld_limit: number; heap: number; goroutines: number; db_conns: number; db_ok: boolean; db_ms: number;
};
type Call = { at: string; route: string; status: number; ms: number; message?: string };
type Endpoint = { route: string; calls: number; errors: number; slow: number; total_ms: number; max_ms: number };
type Health = {
  syld: { now: Sample | null; hour: Sample[]; started_at: string; version: string; cpus: number; go_version: string;
    endpoints: Endpoint[]; slow: Call[]; failed: Call[] };
  postgres: { ok: boolean; size: number; connections: number; longest_query_s: number; version: string };
  crashes: { id: number; at: string; kind: string; place: string; message: string }[];
  alerts: { id: number; kind: string; title: string; detail: string; opened_at: string; resolved_at: string | null }[];
  starts_7d: number;
};
type Point = { at: string; cpu: number; cpu_max: number; mem_used: number; mem_total: number; disk_used: number; disk_total: number;
  syld_mem: number; requests: number; errors: number; slow: number };
type Range = "24h" | "7d" | "30d";

const pct = (part: number, whole: number) => (whole ? (100 * part) / whole : 0);
function size(b: number): string {
  if (b < 1 << 30) return `${Math.round(b / (1 << 20))} MB`;
  return `${(b / (1 << 30)).toFixed(1)} GB`;
}
function uptime(iso: string): string {
  const m = Math.floor((Date.now() - new Date(iso).getTime()) / 60000);
  if (m < 60) return `${m} min`;
  if (m < 48 * 60) return `${Math.floor(m / 60)} h ${m % 60} min`;
  return `${Math.floor(m / 1440)} days`;
}
const when = (iso: string) =>
  new Date(iso).toLocaleString("en-KE", { timeZone: "Africa/Nairobi", day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });
const level = (p: number, warn: number, bad: number) => (p >= bad ? "red" : p >= warn ? "amber" : "green");

export default function HealthPage() {
  const [h, setH] = useState<Health | null>(null);
  const [error, setError] = useState("");
  const [range, setRange] = useState<Range>("24h");
  const [points, setPoints] = useState<Point[] | null>(null);

  useEffect(() => {
    let alive = true;
    const load = () =>
      api<Health>("/platform/health")
        .then((d) => alive && (setH(d), setError("")))
        .catch((e) => alive && setError(e instanceof ApiError ? e.message : "Couldn't reach the server."));
    load();
    const t = setInterval(load, 15_000);
    return () => { alive = false; clearInterval(t); };
  }, []);

  useEffect(() => {
    let alive = true;
    setPoints(null);
    api<{ points: Point[] }>(`/platform/health/history?range=${range}`)
      .then((d) => alive && setPoints(d.points))
      .catch(() => alive && setPoints([]));
    return () => { alive = false; };
  }, [range]);

  if (!h) return error ? <Alert>{error}</Alert> : <Spinner label="Loading server health" />;

  const s = h.syld.now;
  const open = h.alerts.filter((a) => !a.resolved_at);
  const memP = s ? pct(s.mem_used, s.mem_total) : 0;
  const diskP = s ? pct(s.disk_used, s.disk_total) : 0;
  const hour = h.syld.hour;
  const from = points?.length ? when(points[0].at) : "";
  const to = points?.length ? when(points[points.length - 1].at) : "";

  return (
    <>
      <PageHeader title="Health"
        description="The server and syld right now, refreshed every 15 seconds. Problems are emailed to super admins and tech staff when they start and when they clear." />
      {error && <div className="mb-4"><Alert tone="amber">{error} Showing the last figures.</Alert></div>}
      {open.length > 0 && (
        <div className="mb-4 flex flex-col gap-2" data-tour="p-health-alerts">
          {open.map((a) => <Alert key={a.id}><strong>{a.title}</strong> since {timeAgo(a.opened_at)}. {a.detail}</Alert>)}
        </div>
      )}

      <div className="grid gap-1.5 sm:grid-cols-2 xl:grid-cols-4" data-tour="p-health-now">
        <section className="panel px-5 py-5">
          <TileHead title="CPU" note={`${h.syld.cpus} cores · load ${s?.load1.toFixed(2) ?? "–"}`} />
          <div className="mt-3"><Readout value={s ? s.cpu.toFixed(0) : "–"} unit="% busy" size="lg" /></div>
          <Sparkline className="mt-3 text-ink" values={hour.map((x) => x.cpu)} height={40} label="CPU over the last hour" />
        </section>
        <section className="panel px-5 py-5">
          <TileHead title="Memory" note={s ? `of ${size(s.mem_total)}` : ""} />
          <div className="mt-3"><Readout value={s ? size(s.mem_used) : "–"} unit="in use" size="lg" /></div>
          <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-sm">
            <Led color={level(memP, 75, 85)}>{memP.toFixed(0)}% used</Led>
            {s && s.swap_used > 32 << 20 && <Led color="amber">{size(s.swap_used)} in swap</Led>}
          </div>
          <Sparkline className="mt-3" values={hour.map((x) => pct(x.mem_used, x.mem_total))} height={28} label="Memory over the last hour" />
        </section>
        <section className="panel px-5 py-5">
          <TileHead title="Disk" note={s ? `of ${size(s.disk_total)}` : ""} />
          <div className="mt-3"><Readout value={s ? size(s.disk_used) : "–"} unit="used" size="lg" /></div>
          <div className="mt-2 text-sm"><Led color={level(diskP, 75, 85)}>{diskP.toFixed(0)}% used · {s ? size(s.disk_total - s.disk_used) : "–"} free</Led></div>
          <p className="mt-2 text-sm text-muted">Database: {size(h.postgres.size)}.</p>
        </section>
        <section className="panel px-5 py-5">
          <TileHead title="syld" note={h.syld.version ? h.syld.version.slice(0, 7) : h.syld.go_version} />
          <div className="mt-3"><Readout value={s ? size(s.syld_mem) : "–"} unit={s?.syld_limit ? `of ${size(s.syld_limit)}` : "memory"} size="lg" /></div>
          <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-sm">
            <Led color="green">up {uptime(h.syld.started_at)}</Led>
            <Led color={h.postgres.ok ? "green" : "red"}>{h.postgres.ok ? `Postgres ${s ? s.db_ms.toFixed(1) : "–"} ms` : "Postgres not answering"}</Led>
          </div>
          <p className="mt-2 text-sm text-muted">
            {s?.goroutines ?? "–"} goroutines · {h.postgres.connections} database connections · {h.starts_7d} start{h.starts_7d === 1 ? "" : "s"} in 7 days
          </p>
        </section>
      </div>

      <section className="panel mt-1.5 px-5 py-5" data-tour="p-health-history">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <TileHead title="Over time" note="one point per minute is kept 30 days" />
          <Segmented label="Range" value={range} onChange={setRange}
            options={[{ value: "24h", label: "24 hours" }, { value: "7d", label: "7 days" }, { value: "30d", label: "30 days" }]} />
        </div>
        {points === null ? <Spinner label="Loading history" /> : (
          <div className="mt-5 grid gap-6 lg:grid-cols-3">
            <div><p className="mb-2 label-mono">CPU busy (average)</p>
              <PercentChart label="CPU" alertAt={90} from={from} to={to} points={points.map((p) => ({ at: p.at, value: p.cpu }))} /></div>
            <div><p className="mb-2 label-mono">Memory in use (most)</p>
              <PercentChart label="Memory" alertAt={85} from={from} to={to} points={points.map((p) => ({ at: p.at, value: pct(p.mem_used, p.mem_total) }))} /></div>
            <div><p className="mb-2 label-mono">Disk used</p>
              <PercentChart label="Disk" alertAt={85} from={from} to={to} points={points.map((p) => ({ at: p.at, value: pct(p.disk_used, p.disk_total) }))} /></div>
          </div>
        )}
        {points && points.length > 0 && (
          <p className="mt-4 text-sm text-muted">
            In this range: {points.reduce((a, p) => a + p.requests, 0).toLocaleString()} API requests,{" "}
            {points.reduce((a, p) => a + p.errors, 0)} server errors, {points.reduce((a, p) => a + p.slow, 0)} slower than a second.
          </p>
        )}
      </section>

      <div className="mt-1.5 grid gap-1.5 xl:grid-cols-2">
        <section className="panel px-5 py-5" data-tour="p-health-crashes">
          <TileHead title="Crashes" note="kept 90 days" />
          {h.crashes.length === 0 ? <p className="mt-3 text-sm text-muted">None on record.</p> : (
            <ul className="mt-3 flex flex-col divide-y divide-line">
              {h.crashes.map((c) => <CrashItem key={c.id} crash={c} />)}
            </ul>
          )}
        </section>
        <section className="panel px-5 py-5">
          <TileHead title="Alerts sent" note="last 20" />
          {h.alerts.length === 0 ? <p className="mt-3 text-sm text-muted">No alerts yet.</p> : (
            <ul className="mt-3 flex flex-col divide-y divide-line">
              {h.alerts.map((a) => (
                <li key={a.id} className="py-2.5">
                  <div className="flex items-baseline justify-between gap-3">
                    <Led color={a.resolved_at ? "off" : "red"}>{a.title}</Led>
                    <span className="shrink-0 label-mono">{when(a.opened_at)}</span>
                  </div>
                  <p className="mt-1 text-sm text-muted">
                    {a.resolved_at ? `Cleared ${when(a.resolved_at)}.` : "Still open."} {a.kind === "crash" ? a.detail : ""}
                  </p>
                </li>
              ))}
            </ul>
          )}
        </section>
      </div>

      <section className="panel mt-1.5 px-5 py-5" data-tour="p-health-endpoints">
        <TileHead title="API endpoints" note={`since syld started, ${timeAgo(h.syld.started_at)}`} />
        {h.syld.endpoints.length === 0 ? <p className="mt-3 text-sm text-muted">No requests yet.</p> : (
          <div className="mt-3 overflow-x-auto">
            <table className="w-full text-sm">
              <thead><tr className="text-left label-mono">
                <th className="py-2 pr-4 font-normal">Endpoint (busiest first)</th><th className="py-2 pr-4 text-right font-normal">Calls</th>
                <th className="py-2 pr-4 text-right font-normal">Average</th><th className="py-2 pr-4 text-right font-normal">Slowest</th>
                <th className="py-2 pr-4 text-right font-normal">Over 1 s</th><th className="py-2 text-right font-normal">Errors</th>
              </tr></thead>
              <tbody className="divide-y divide-line">
                {h.syld.endpoints.map((e) => (
                  <tr key={e.route}>
                    <td className="py-2 pr-4 font-mono text-[0.8rem] text-ink">{e.route.replace("/api/v1", "")}</td>
                    <td className="py-2 pr-4 text-right font-mono">{e.calls.toLocaleString()}</td>
                    <td className="py-2 pr-4 text-right font-mono">{(e.total_ms / e.calls).toFixed(0)} ms</td>
                    <td className="py-2 pr-4 text-right font-mono">{e.max_ms.toFixed(0)} ms</td>
                    <td className={`py-2 pr-4 text-right font-mono ${e.slow ? "text-warn-ink" : "text-muted"}`}>{e.slow}</td>
                    <td className={`py-2 text-right font-mono ${e.errors ? "text-danger-ink" : "text-muted"}`}>{e.errors}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {(h.syld.failed.length > 0 || h.syld.slow.length > 0) && (
          <div className="mt-5 grid gap-6 lg:grid-cols-2">
            <CallList title="Recent server errors" calls={h.syld.failed} />
            <CallList title="Recent slow requests" calls={h.syld.slow} />
          </div>
        )}
      </section>
    </>
  );
}

function CallList({ title, calls }: { title: string; calls: Call[] }) {
  return (
    <div>
      <p className="label-mono">{title}</p>
      {calls.length === 0 ? <p className="mt-2 text-sm text-muted">None since syld started.</p> : (
        <ul className="mt-2 flex flex-col gap-1.5 text-sm">
          {calls.slice(0, 10).map((c, i) => (
            <li key={i} className="flex items-baseline justify-between gap-3">
              <span className="min-w-0 truncate font-mono text-[0.8rem] text-ink" title={c.message || c.route}>
                {c.route.replace("/api/v1", "")}{c.message ? ` — ${c.message}` : ""}
              </span>
              <span className="shrink-0 label-mono">{c.status} · {c.ms.toFixed(0)} ms · {timeAgo(c.at)}</span>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

const KIND = { request: "During a request", job: "In a background job", stopped: "syld stopped" } as Record<string, string>;

function CrashItem({ crash }: { crash: Health["crashes"][number] }) {
  const [stack, setStack] = useState<string | null>(null);
  return (
    <li className="py-2.5">
      <details onToggle={(e) => {
        if ((e.currentTarget as HTMLDetailsElement).open && stack === null) {
          setStack("");
          api<{ stack: string }>(`/platform/health/crashes/${crash.id}`).then((d) => setStack(d.stack || "No stack trace was recorded."))
            .catch(() => setStack("Couldn't load the stack trace."));
        }
      }}>
        <summary className="cursor-pointer list-none">
          <div className="flex items-baseline justify-between gap-3">
            <span className="text-sm text-ink">{KIND[crash.kind] ?? crash.kind}{crash.place ? ` · ${crash.place.replace("/api/v1", "")}` : ""}</span>
            <span className="shrink-0 label-mono">{when(crash.at)}</span>
          </div>
          <p className="mt-1 line-clamp-2 text-sm text-muted">{crash.message}</p>
        </summary>
        <pre className="mt-2 max-h-80 overflow-auto rounded-md bg-page p-3 text-[0.75rem] leading-relaxed text-ink-2">{stack || "Loading…"}</pre>
      </details>
    </li>
  );
}

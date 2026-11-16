"use client";

import Link from "next/link";
import { useEffect, useState } from "react";

import { api } from "@/lib/api";
import { dur, type DayDown, type Incident, type IncidentPage, SEVERITY_LABEL, SEVERITY_PAST, type Severity } from "@/lib/analytics";
import { cx } from "@/components/ui";

const SEV_DOT: Record<Severity, string> = { low: "bg-led-amber", high: "bg-led-red", critical: "bg-led-red" };

/** Downtime per day as bars: an empty day is a thin full-height "up" bar, downtime fills from the top in red. */
export function DailyBars({ days, height = 64 }: { days: DayDown[]; height?: number }) {
  const worst = Math.max(3600, ...days.map((d) => d.down_s));
  return (
    <div className="flex items-end gap-[2px]" style={{ height }} role="img"
      aria-label={`Downtime per day: ${days.filter((d) => d.down_s > 0).length} of ${days.length} days had an outage`}>
      {days.map((d) => {
        const h = d.down_s ? Math.max(8, (d.down_s / worst) * 100) : 0;
        return (
          <div key={d.date} className="group relative h-full min-w-[3px] flex-1 rounded-[2px] bg-led-green/25"
            title={`${new Date(d.date).toLocaleDateString("en-KE", { day: "numeric", month: "short" })}: ${d.down_s ? `down ${dur(d.down_s)}` : "no downtime"}`}>
            {h > 0 && <div className="absolute inset-x-0 top-0 rounded-[2px] bg-led-red" style={{ height: `${h}%` }} />}
          </div>
        );
      })}
    </div>
  );
}

/** Outage starts by hour of day: spot patterns (evening power cuts, a nightly reboot). */
export function HourBars({ hours }: { hours: number[] }) {
  const max = Math.max(1, ...hours);
  const peak = hours.indexOf(Math.max(...hours));
  return (
    <div>
      <div className="flex h-12 items-end gap-[3px]" role="img" aria-label={hours.some(Boolean) ? `Most outages start around ${peak}:00` : "No outages in this period"}>
        {hours.map((n, h) => (
          <div key={h} className={cx("flex-1 rounded-[2px]", n ? "bg-ink-2" : "bg-line")} style={{ height: `${Math.max(6, (n / max) * 100)}%` }} title={`${h}:00, ${n} outage${n === 1 ? "" : "s"}`} />
        ))}
      </div>
      <div className="mt-1 flex justify-between font-mono text-[0.65rem] text-muted"><span>00</span><span>06</span><span>12</span><span>18</span><span>23</span></div>
    </div>
  );
}

export function SeverityTag({ s, over = false }: { s: Severity; over?: boolean }) {
  return (
    <span className={cx("inline-flex items-center gap-1.5 rounded-full px-2 py-0.5 text-xs font-medium",
      s === "critical" ? "bg-red-soft text-danger-ink" : s === "high" ? "bg-red-soft text-danger-ink" : "bg-amber-soft text-warn-ink")}>
      <span className={cx("size-1.5 rounded-full", SEV_DOT[s], s === "critical" && !over && "animate-pulse")} />{(over ? SEVERITY_PAST : SEVERITY_LABEL)[s]}
    </span>
  );
}

/** The downtime log, newest first, with "Show more" (keyset pages from the API). */
export function IncidentLog({ routerId, state = "all", showRouter = true }: { routerId?: string; state?: "open" | "closed" | "all"; showRouter?: boolean }) {
  const [items, setItems] = useState<Incident[] | null>(null);
  const [next, setNext] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const base = `/analytics/incidents?limit=15&state=${state}${routerId ? `&router_id=${routerId}` : ""}`;

  useEffect(() => {
    let alive = true;
    api<IncidentPage>(base).then((p) => { if (alive) { setItems(p.items); setNext(p.next); } }).catch(() => alive && setItems([]));
    return () => { alive = false; };
  }, [base]);

  async function more() {
    if (!next) return;
    setBusy(true);
    try {
      const p = await api<IncidentPage>(`${base}&before=${encodeURIComponent(next)}`);
      setItems((x) => [...(x ?? []), ...p.items]);
      setNext(p.next);
    } finally { setBusy(false); }
  }

  if (!items) return <div className="h-32 animate-pulse rounded-md bg-surface-2" />;
  if (!items.length) return <p className="py-6 text-center text-sm text-muted">No outages recorded.</p>;
  return (
    <div>
      <div className="overflow-x-auto">
        <table className="w-full min-w-[560px] text-sm">
          <thead>
            <tr className="border-b border-line text-left text-xs text-muted">
              {showRouter && <th className="py-2 pr-3 font-normal">Router</th>}
              <th className="py-2 pr-3 font-normal">Went down</th>
              <th className="py-2 pr-3 font-normal">Down for</th>
              <th className="py-2 pr-3 font-normal">Customers</th>
              <th className="py-2 font-normal">Urgency</th>
            </tr>
          </thead>
          <tbody>
            {items.map((i) => (
              <tr key={i.id} className="border-b border-line last:border-0">
                {showRouter && (
                  <td className="py-2.5 pr-3">
                    <Link href={`/routers/${i.router_id}`} className="font-medium text-ink hover:underline">{i.router}</Link>
                    {i.site && <span className="block text-xs text-muted">{i.site}</span>}
                  </td>
                )}
                <td className="py-2.5 pr-3 text-ink-2">{new Date(i.started_at).toLocaleString("en-KE", { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" })}</td>
                <td className="py-2.5 pr-3 font-mono tabular-nums">
                  {dur(i.duration_s)}{!i.ended_at && <span className="ml-2 font-sans text-xs text-danger-ink">ongoing</span>}
                </td>
                <td className="py-2.5 pr-3 tabular-nums text-ink-2">{i.customers || "—"}</td>
                <td className="py-2.5">{i.cause === "error" ? <span className="text-xs text-ink-2">Refusing Syltech</span> : <SeverityTag s={i.severity} over={!!i.ended_at} />}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {next && (
        <button onClick={more} disabled={busy} className="mt-3 w-full rounded-md border border-line py-2 text-sm text-ink-2 hover:border-line-strong hover:text-ink disabled:opacity-60">
          {busy ? "Loading…" : "Show more"}
        </button>
      )}
    </div>
  );
}

/** Top of the dashboard: routers down right now, most urgent first. Renders nothing when all is well. */
export function DownNow({ items }: { items: Incident[] | null }) {
  const [, tick] = useState(0);
  useEffect(() => { const t = setInterval(() => tick((n) => n + 1), 30_000); return () => clearInterval(t); }, []);
  if (!items?.length) return null;
  const crit = items.some((i) => i.severity !== "low");
  return (
    <section aria-label="Routers down" className={cx("rounded-[6px] border px-4 py-3", crit ? "border-led-red/50 bg-red-soft" : "border-led-amber/40 bg-amber-soft")}>
      <p className={cx("text-sm font-medium", crit ? "text-danger-ink" : "text-warn-ink")}>
        {items.length === 1 ? "1 router is down" : `${items.length} routers are down`}
      </p>
      <ul className="mt-2 flex flex-col divide-y divide-line/60">
        {items.slice(0, 6).map((i) => {
          const secs = Math.max(i.duration_s, (Date.now() - new Date(i.started_at).getTime()) / 1000);
          return (
            <li key={i.id} className="flex flex-wrap items-center gap-x-4 gap-y-1 py-2 text-sm">
              <SeverityTag s={i.severity} />
              <Link href={`/routers/${i.router_id}`} className="font-medium text-ink hover:underline">{i.router}</Link>
              {i.site && <span className="text-ink-2">{i.site}</span>}
              <span className="font-mono tabular-nums text-ink-2">{dur(secs)}</span>
              {i.customers > 0 && <span className="text-ink-2">{i.customers} customers affected</span>}
              <Link href={`/routers/${i.router_id}`} className="ml-auto text-xs text-ink underline underline-offset-4">Open router</Link>
            </li>
          );
        })}
      </ul>
      {items.length > 6 && <Link href="/analytics/availability" className="mt-1 inline-block text-xs text-ink underline underline-offset-4">See all {items.length}</Link>}
    </section>
  );
}

"use client";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import { Suspense, useMemo, useState } from "react";

import { DownloadCsv } from "@/components/download-csv";
import { CustomerHealth } from "@/components/customer-health";
import { DailyBars, DownNow, HourBars, IncidentLog } from "@/components/reliability";
import { cx, Led, PageHeader, Segmented, Spinner } from "@/components/ui";
import { api } from "@/lib/api";
import { type AvailGroup, type Availability, dur, type Incident, pctText, pctTone } from "@/lib/analytics";
import { usePoll } from "@/lib/routers";

type Days = "7" | "30" | "90";

export default function AvailabilityPage() {
  return <Suspense fallback={<Spinner />}><Availability /></Suspense>;
}

function Availability() {
  const q = useSearchParams();
  const nav = useRouter();
  const tab = q.get("tab") === "customers" ? "customers" : "routers";
  return (
    <div className="flex flex-col gap-5">
      <PageHeader title="Service availability"
        description={tab === "routers" ? "How reliably your routers keep customers online. Built from every outage Syltech has recorded."
          : "How your customers' connections are doing right now: who's online, who's struggling, and what's set up wrong."} />
      <div role="tablist" aria-label="Service availability" className="-mt-3 flex gap-1 border-b border-line">
        {([["routers", "Routers"], ["customers", "Customers"]] as const).map(([k, label]) => (
          <button key={k} role="tab" aria-selected={tab === k} data-tour={`avail-tab-${k}`}
            onClick={() => nav.replace(k === "routers" ? "/analytics/availability" : "/analytics/availability?tab=customers")}
            className={cx("-mb-px border-b-2 px-4 py-2.5 text-sm transition-colors", tab === k ? "border-ink font-medium text-ink" : "border-transparent text-ink-2 hover:text-ink")}>
            {label}
          </button>
        ))}
      </div>
      {tab === "routers" ? <RoutersView /> : <CustomerHealth />}
    </div>
  );
}

function RoutersView() {
  const [days, setDays] = useState<Days>("30");
  const [site, setSite] = useState("");
  const { data } = usePoll(() => api<Availability>(`/analytics/availability?days=${days}`), 60_000, [days], `avail:${days}`);
  const { data: down } = usePoll(() => api<Incident[]>("/analytics/down-now"), 15_000, [], "down-now");
  const rows = useMemo(() => (data?.routers ?? []).filter((r) => !site || r.site === site), [data, site]);

  return (
    <div className="flex flex-col gap-5">
      <div className="flex justify-end">
        <Segmented label="Period" value={days} onChange={setDays} options={[{ value: "7", label: "7 days" }, { value: "30", label: "30 days" }, { value: "90", label: "90 days" }]} />
      </div>

      <DownNow items={down} />

      {/* at a glance */}
      <section data-tour="avail-summary" className="grid gap-1.5 sm:grid-cols-2 xl:grid-cols-4" aria-label="Summary">
        <Tile label="Availability" value={pctText(data?.summary.availability ?? null)} tone={pctTone(data?.summary.availability ?? null)} hint={`Across ${data?.summary.routers ?? "…"} routers`} />
        <Tile label="Down right now" value={String(down?.length ?? "…")} tone={down?.length ? "red" : "green"} hint={down?.length ? "See the list above" : "Everything is up"} />
        <Tile label="Outages" value={String(data?.summary.outages ?? "…")} hint={`${data ? dur(data.summary.down_s) : "…"} offline in total`} />
        <Tile label="Typical time to recover" value={data?.summary.outages ? dur(data.summary.mttr_s) : "—"} hint="Average length of an outage" />
      </section>

      <section className="panel px-5 py-4">
        <div className="flex flex-wrap items-baseline justify-between gap-2">
          <h2 className="font-medium">Downtime by day</h2>
          <span className="text-xs text-muted">Green: no downtime. Red: how long the fleet was down that day.</span>
        </div>
        <div className="mt-4">{data ? <DailyBars days={data.daily} /> : <div className="h-16 animate-pulse rounded bg-surface-2" />}</div>
      </section>

      <div className="grid gap-1.5 xl:grid-cols-[minmax(0,1.6fr)_minmax(0,1fr)]">
        {/* per router */}
        <section className="panel px-5 py-4" aria-label="Routers">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <h2 className="font-medium">Routers, least reliable first</h2>
            {data && data.by_site.length > 1 && (
              <select value={site} onChange={(e) => setSite(e.target.value)} aria-label="Filter by area"
                className="h-9 rounded-md border border-line-strong bg-page px-2 text-sm text-ink">
                <option value="">All areas</option>
                {data.by_site.map((s) => <option key={s.name} value={s.name}>{s.name}</option>)}
              </select>
            )}
          </div>
          <div className="mt-3 overflow-x-auto">
            <table className="w-full min-w-[520px] text-sm">
              <thead>
                <tr className="border-b border-line text-left text-xs text-muted">
                  <th className="py-2 pr-3 font-normal">Router</th>
                  <th className="py-2 pr-3 font-normal">Availability</th>
                  <th className="py-2 pr-3 font-normal">Outages</th>
                  <th className="py-2 pr-3 font-normal">Downtime</th>
                  <th className="py-2 font-normal">Longest</th>
                </tr>
              </thead>
              <tbody>
                {!data && <tr><td colSpan={5}><div className="my-2 h-24 animate-pulse rounded bg-surface-2" /></td></tr>}
                {data && rows.length === 0 && <tr><td colSpan={5} className="py-6 text-center text-muted">No routers being monitored.</td></tr>}
                {rows.map((r) => (
                  <tr key={r.id} className="border-b border-line last:border-0">
                    <td className="py-2.5 pr-3">
                      <Link href={`/routers/${r.id}`} className="font-medium hover:underline">{r.name}</Link>
                      <span className="block text-xs text-muted">{r.site} · {r.model}</span>
                    </td>
                    <td className="py-2.5 pr-3"><Led color={pctTone(r.availability)}><span className="font-mono tabular-nums text-ink">{pctText(r.availability)}</span></Led></td>
                    <td className="py-2.5 pr-3 tabular-nums">{r.outages}</td>
                    <td className="py-2.5 pr-3 font-mono tabular-nums text-ink-2">{r.down_s ? dur(r.down_s) : "—"}</td>
                    <td className="py-2.5 font-mono tabular-nums text-ink-2">{r.longest_s ? dur(r.longest_s) : "—"}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>

        {/* factors */}
        <div className="flex flex-col gap-1.5">
          <Breakdown title="By area" hint="Is it the location? Power and backhaul differ by area." groups={data?.by_site} />
          <Breakdown title="By router model" hint="Is it the hardware?" groups={data?.by_model} />
          <section className="panel px-5 py-4">
            <h2 className="font-medium">When outages start</h2>
            <p className="text-xs text-muted">By hour of day. A cluster often means power cuts or a scheduled reboot.</p>
            <div className="mt-3">{data ? <HourBars hours={data.hours} /> : <div className="h-12 animate-pulse rounded bg-surface-2" />}</div>
          </section>
        </div>
      </div>

      <section data-tour="downtime-log" className="panel px-5 py-4">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div>
            <h2 className="font-medium">Downtime log</h2>
            <p className="text-xs text-muted">Every outage, newest first. Short blips are recorded but don&rsquo;t send alerts.</p>
          </div>
          <DownloadCsv table="outages" params={{ days }} />
        </div>
        <div className="mt-3"><IncidentLog /></div>
      </section>
    </div>
  );
}

function Tile({ label, value, hint, tone }: { label: string; value: string; hint?: string; tone?: "green" | "amber" | "red" | "off" }) {
  return (
    <div className="panel px-5 py-4">
      <p className="text-sm text-ink-2">{label}</p>
      <p className={cx("readout mt-2 text-[2rem]", tone === "red" ? "text-danger-ink" : tone === "amber" ? "text-warn-ink" : "text-ink")}>{value}</p>
      {hint && <p className="mt-1 text-xs text-muted">{hint}</p>}
    </div>
  );
}

function Breakdown({ title, hint, groups }: { title: string; hint: string; groups?: AvailGroup[] }) {
  return (
    <section className="panel px-5 py-4">
      <h2 className="font-medium">{title}</h2>
      <p className="text-xs text-muted">{hint}</p>
      <ul className="mt-3 flex flex-col gap-2">
        {!groups && <li className="h-16 animate-pulse rounded bg-surface-2" />}
        {groups?.slice(0, 6).map((g) => (
          <li key={g.name} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 text-sm">
            <span className="truncate">{g.name} <span className="text-xs text-muted">· {g.routers} router{g.routers === 1 ? "" : "s"}</span></span>
            <span className="font-mono tabular-nums">{pctText(g.availability)}</span>
            <span className="col-span-2 mt-1 h-1.5 overflow-hidden rounded-full bg-line">
              <span className={cx("block h-full rounded-full", { green: "bg-led-green", amber: "bg-led-amber", red: "bg-led-red", off: "bg-led-off" }[pctTone(g.availability)])}
                style={{ width: `${Math.max(2, Math.min(100, ((g.availability ?? 0) - 90) * 10))}%` }} />
            </span>
          </li>
        ))}
      </ul>
    </section>
  );
}

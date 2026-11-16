"use client";

import { useEffect, useState } from "react";
import { ChevronLeft, ChevronRight, Search } from "lucide-react";

import { Tile } from "@/components/bars";
import { Led, PageHeader, Segmented, Spinner } from "@/components/ui";
import { api } from "@/lib/api";
import { usePoll } from "@/lib/routers";
import { relative } from "@/lib/subscribers";

type Status = "all" | "down" | "online" | "setup" | "off";
type Row = { id: string; name: string; site: string; status: string; enabled: boolean; model: string; ros_version: string; last_seen_at: string | null; down_since: string | null; isp: string; isp_slug: string };
type Net = { counts: { total: number; online: number; down: number; setup: number; off: number; isps_down: number }; total: number; page: number; page_size: number; items: Row[] };

const LED = { online: "green", offline: "red", error: "red", pending: "amber", connecting: "amber" } as const;
const WORD: Record<string, string> = { online: "Online", offline: "Down", error: "Needs attention", pending: "Not connected yet", connecting: "Connecting" };

function downFor(iso: string) {
  const s = Math.max(60, (Date.now() - new Date(iso).getTime()) / 1000);
  if (s < 3600) return `${Math.round(s / 60)} min`;
  if (s < 86400) return `${Math.floor(s / 3600)} h ${Math.round((s % 3600) / 60)} min`;
  return `${Math.floor(s / 86400)} d ${Math.floor((s % 86400) / 3600)} h`;
}

/** Platform → Network: every ISP's routers, the ones down first. */
export default function NetworkPage() {
  const [status, setStatus] = useState<Status>("down");
  const [q, setQ] = useState("");
  const [term, setTerm] = useState("");
  const [page, setPage] = useState(1);
  useEffect(() => { const t = setTimeout(() => { setTerm(q.trim()); setPage(1); }, 300); return () => clearTimeout(t); }, [q]);
  const url = `/platform/network?status=${status}&page=${page}&page_size=50${term ? `&q=${encodeURIComponent(term)}` : ""}`;
  const { data } = usePoll(() => api<Net>(url), 30_000, [url], `net:${url}`);
  const c = data?.counts;
  const pages = data ? Math.max(1, Math.ceil(data.total / data.page_size)) : 1;
  return (
    <div className="flex flex-col gap-5">
      <PageHeader title="Network" description="Every ISP's routers in one place. Down routers come first, longest outage at the top." />
      <section className="grid gap-1.5 sm:grid-cols-2 xl:grid-cols-4" aria-label="Summary">
        <Tile label="Routers" value={c ? String(c.total) : "…"} hint={c ? `${c.off} switched off by their ISP` : " "} />
        <Tile label="Online" value={c ? String(c.online) : "…"} tone={c && c.online ? "green" : undefined} />
        <Tile label="Down now" value={c ? String(c.down) : "…"} tone={c?.down ? "red" : undefined} hint={c ? `At ${c.isps_down} ISP${c.isps_down === 1 ? "" : "s"}` : " "} />
        <Tile label="Not connected yet" value={c ? String(c.setup) : "…"} tone={c?.setup ? "amber" : undefined} hint="Added but the setup script isn't on yet" />
      </section>
      <section className="panel">
        <div className="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
          <Segmented label="Show" value={status} onChange={(v) => { setStatus(v); setPage(1); }}
            options={[{ value: "down", label: "Down" }, { value: "setup", label: "Not connected" }, { value: "online", label: "Online" }, { value: "off", label: "Switched off" }, { value: "all", label: "All" }]} />
          <label className="relative ml-auto w-full sm:w-64">
            <span className="sr-only">Search</span>
            <Search size={15} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted" aria-hidden />
            <input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Router, area or ISP"
              className="h-9 w-full rounded-lg border border-line-strong bg-page pl-9 pr-3 text-sm text-ink placeholder:text-muted/80 focus:border-teal focus:outline-none" />
          </label>
        </div>
        {!data ? <div className="p-5"><Spinner label="Loading" /></div> : data.items.length === 0 ? (
          <p className="px-5 py-10 text-center text-sm text-muted">{status === "down" ? "Nothing is down. Every router is answering." : "No routers match."}</p>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full min-w-[760px] text-left text-sm">
              <thead className="text-xs text-muted">
                <tr className="border-b border-line">
                  <th className="px-5 py-2.5 font-normal">Router</th>
                  <th className="px-3 py-2.5 font-normal">ISP</th>
                  <th className="px-3 py-2.5 font-normal">Status</th>
                  <th className="px-3 py-2.5 font-normal">Down for</th>
                  <th className="px-3 py-2.5 font-normal">Last seen</th>
                  <th className="px-5 py-2.5 font-normal">Model</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-line">
                {data.items.map((r) => (
                  <tr key={r.id}>
                    <td className="px-5 py-2.5"><span className="font-medium text-ink">{r.name}</span><span className="block text-xs text-muted">{r.site || "No area set"}</span></td>
                    <td className="px-3 py-2.5 text-ink-2">{r.isp}</td>
                    <td className="px-3 py-2.5">{r.enabled ? <Led color={LED[r.status as keyof typeof LED] ?? "off"}>{WORD[r.status] ?? r.status}</Led> : <Led color="off">Switched off</Led>}</td>
                    <td className="px-3 py-2.5 font-mono tabular-nums text-ink">{r.down_since && r.enabled ? downFor(r.down_since) : "—"}</td>
                    <td className="px-3 py-2.5 text-ink-2">{r.last_seen_at ? relative(r.last_seen_at) : "Never"}</td>
                    <td className="px-5 py-2.5 text-ink-2">{r.model || "—"}<span className="block text-xs text-muted">{r.ros_version}</span></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {pages > 1 && (
          <nav className="flex items-center justify-between border-t border-line px-5 py-3 text-sm text-ink-2" aria-label="Pages">
            <span>Page {page} of {pages}</span>
            <span className="flex gap-1">
              <button className="rounded-md border border-line-strong p-2 disabled:opacity-40" disabled={page <= 1} onClick={() => setPage(page - 1)} aria-label="Previous page"><ChevronLeft size={15} /></button>
              <button className="rounded-md border border-line-strong p-2 disabled:opacity-40" disabled={page >= pages} onClick={() => setPage(page + 1)} aria-label="Next page"><ChevronRight size={15} /></button>
            </span>
          </nav>
        )}
      </section>
    </div>
  );
}

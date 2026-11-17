"use client";

import { useEffect, useState } from "react";
import { Search } from "lucide-react";

import { DownloadCsv } from "@/components/download-csv";
import { Pager } from "@/components/pager";
import { cx, Spinner } from "@/components/ui";
import { api } from "@/lib/api";
import { usePoll } from "@/lib/routers";

type Row = { id: number; at: string; who: string; category: string; action: string; what: string; details: string; ip: string; isp: string };
type Page = { items: Row[]; page: number; page_size: number; total: number; more: boolean; categories: Record<string, string> };
type Person = { id: string; name: string };


const day = (iso: string) => new Date(iso).toLocaleDateString("en-KE", { weekday: "long", day: "numeric", month: "long" });

/**
 * Who did what, newest first, grouped by day. Filter by area (routers, payments…), person, dates or a word.
 * Backend: apps/audit/api.py. `platform` adds the ISP column and an ISP filter is left to the search box.
 */
export function ActivityLog({ endpoint, platform = false, download }: { endpoint: string; platform?: boolean; download?: string }) {
  const [category, setCategory] = useState("");
  const [actor, setActor] = useState("");
  const [since, setSince] = useState("");
  const [until, setUntil] = useState("");
  const [q, setQ] = useState("");
  const [term, setTerm] = useState("");
  const [page, setPage] = useState(1);
  const [people, setPeople] = useState<Person[]>([]);
  useEffect(() => { const t = setTimeout(() => setTerm(q.trim()), 300); return () => clearTimeout(t); }, [q]);
  useEffect(() => { void api<Person[]>(`${endpoint}/people`).then(setPeople).catch(() => {}); }, [endpoint]);
  const params = { category, actor, since, until, q: term };
  const query = Object.entries(params).filter(([, v]) => v).map(([k, v]) => `${k}=${encodeURIComponent(v)}`).join("&");
  useEffect(() => setPage(1), [query]);
  const url = `${endpoint}?page=${page}&page_size=50${query ? `&${query}` : ""}`;
  const { data } = usePoll(() => api<Page>(url), 30_000, [url], `act:${url}`);

  // group the page's rows by day
  const groups: [string, Row[]][] = [];
  for (const r of data?.items ?? []) {
    const d = day(r.at);
    if (groups.at(-1)?.[0] !== d) groups.push([d, []]);
    groups.at(-1)![1].push(r);
  }
  const input = "h-9 rounded-md border border-line-strong bg-page px-2 text-sm text-ink focus:border-teal focus:outline-none";

  return (
    <section className="panel" aria-label="Activity">
      <div className="flex flex-wrap items-end gap-2 border-b border-line px-5 py-3" data-tour="activity-filters">
        <label className="flex flex-col gap-1 text-xs text-muted">Area
          <select value={category} onChange={(e) => setCategory(e.target.value)} className={input}>
            <option value="">Everything</option>
            {Object.entries(data?.categories ?? {}).map(([k, l]) => <option key={k} value={k}>{l}</option>)}
          </select>
        </label>
        <label className="flex flex-col gap-1 text-xs text-muted">Who
          <select value={actor} onChange={(e) => setActor(e.target.value)} className={cx(input, "max-w-48")}>
            <option value="">Anyone</option>
            {people.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
          </select>
        </label>
        <label className="flex flex-col gap-1 text-xs text-muted">From
          <input type="date" value={since} max={until || undefined} onChange={(e) => setSince(e.target.value)} className={input} />
        </label>
        <label className="flex flex-col gap-1 text-xs text-muted">To
          <input type="date" value={until} min={since || undefined} onChange={(e) => setUntil(e.target.value)} className={input} />
        </label>
        <label className="relative ml-auto w-full sm:w-60">
          <span className="sr-only">Search</span>
          <Search size={15} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted" aria-hidden />
          <input value={q} onChange={(e) => setQ(e.target.value)} placeholder={platform ? "Name, ISP or what" : "Name or what"}
            className="h-9 w-full rounded-lg border border-line-strong bg-page pl-9 pr-3 text-sm text-ink placeholder:text-muted/80 focus:border-teal focus:outline-none" />
        </label>
        {download && <DownloadCsv table={download} params={params} />}
      </div>

      {!data ? <div className="p-5"><Spinner label="Loading activity" /></div> : data.items.length === 0 ? (
        <p className="px-5 py-10 text-center text-sm text-ink-2">{query ? "Nothing matches these filters." : "Nothing has happened here yet."}</p>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full min-w-[760px] text-left text-sm">
            <thead className="sr-only"><tr><th>Time</th><th>Who</th><th>What</th>{platform && <th>ISP</th>}<th>Where from</th></tr></thead>
            {groups.map(([d, list]) => (
              <tbody key={d} className="divide-y divide-line">
                <tr><th colSpan={platform ? 5 : 4} scope="colgroup" className="bg-surface-2/60 px-5 py-1.5 text-left text-xs font-normal text-muted">{d}</th></tr>
                {list.map((r) => (
                  <tr key={r.id} className="align-top">
                    <td className="w-24 whitespace-nowrap px-5 py-2.5 font-mono text-xs tabular-nums text-muted" title={new Date(r.at).toLocaleString()}>
                      {new Date(r.at).toLocaleTimeString("en-KE", { hour: "2-digit", minute: "2-digit" })}
                    </td>
                    <td className="w-48 px-3 py-2.5 text-ink">{r.who}</td>
                    <td className="px-3 py-2.5">
                      <span className="text-ink-2">{r.what}</span>
                      {r.details && <span className="mt-0.5 block text-xs text-muted">{r.details}</span>}
                    </td>
                    {platform && <td className="w-40 px-3 py-2.5 text-ink-2">{r.isp || <span className="text-muted">Syltech</span>}</td>}
                    <td className="w-32 px-5 py-2.5 font-mono text-xs text-muted">{r.ip || ""}</td>
                  </tr>
                ))}
              </tbody>
            ))}
          </table>
        </div>
      )}
      {data && (
        <>
          <Pager page={page} pageSize={data.page_size} total={data.total} onPage={setPage} noun="events" className="border-t border-line" />
          {data.more && <p className="px-5 pb-3 text-xs text-muted">Showing the latest {data.total.toLocaleString()}. Narrow by date or area to go further back, or download.</p>}
        </>
      )}
    </section>
  );
}



"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import { ChevronLeft, ChevronRight, Plus, Search, Users } from "lucide-react";

import { DownloadCsv } from "@/components/download-csv";
import { Alert, cx, EmptyState, Led, PageHeader, Spinner } from "@/components/ui";
import { api, ApiError, money } from "@/lib/api";
import { usePoll } from "@/lib/routers";
import { useSession } from "@/lib/session";
import { displayName, login, relative, STATE_LABEL, STATE_LED, type SubscriberPage, type SubState } from "@/lib/subscribers";

const KINDS = [{ value: "", label: "All" }, { value: "pppoe", label: "PPPoE" }, { value: "hotspot", label: "Hotspot" }];
const STATES: SubState[] = ["active", "expiring", "expired", "never", "disabled"];

const addLink = "inline-flex h-10 items-center gap-2 rounded-lg bg-teal px-4 text-[0.9rem] font-semibold text-teal-ink hover:bg-teal-hover";

export default function SubscribersPage() {
  const { isp } = useSession();
  const [kind, setKind] = useState("");
  const [state, setState] = useState<SubState | "">("");
  useEffect(() => { // linked from Analytics → Customers ("see who")
    const s = new URLSearchParams(window.location.search).get("state") as SubState | null;
    if (s && STATES.includes(s)) setState(s);
  }, []);
  const [typed, setTyped] = useState("");
  const [q, setQ] = useState("");
  const [page, setPage] = useState(1);
  useEffect(() => {
    const t = setTimeout(() => { setQ(typed.trim()); setPage(1); }, 250);
    return () => clearTimeout(t);
  }, [typed]);

  const params = new URLSearchParams({ page: String(page), page_size: "50" });
  if (kind) params.set("kind", kind);
  if (state) params.set("state", state);
  if (q) params.set("q", q);
  const path = `/subscribers?${params}`;
  const { data, error } = usePoll(() => api<SubscriberPage>(path), 20000, [path], `subs:${path}`);
  const canAdd = ["owner", "admin", "support"].includes(isp?.role ?? "");
  const pages = data ? Math.max(1, Math.ceil(data.total / data.page_size)) : 1;

  return (
    <>
      <PageHeader title="Subscribers" description="Everyone who buys internet from you: PPPoE homes and businesses, and hotspot devices."
        actions={canAdd ? <Link href="/subscribers/new" className={addLink}><Plus size={17} /> Add a subscriber</Link> : undefined} />

      <div className="mb-4 flex flex-wrap items-center gap-3">
        <div role="tablist" aria-label="Type" className="inline-flex rounded-lg border border-line-strong bg-page p-1">
          {KINDS.map((k) => (
            <button key={k.value} role="tab" aria-selected={kind === k.value} onClick={() => { setKind(k.value); setPage(1); }}
              className={cx("h-8 rounded-md px-3.5 text-sm", kind === k.value ? "bg-ink font-medium text-page" : "text-ink-2 hover:text-ink")}>
              {k.label}
            </button>
          ))}
        </div>
        <label className="relative min-w-60 flex-1 sm:max-w-sm">
          <span className="sr-only">Search</span>
          <Search size={16} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted" />
          <input value={typed} onChange={(e) => setTyped(e.target.value)} placeholder="Name, username, phone or MAC"
            className="h-10 w-full rounded-lg border border-line-strong bg-page pl-9 pr-3 text-sm text-ink placeholder:text-muted/80 focus:border-teal focus:outline-none focus:ring-3 focus:ring-teal/20" />
        </label>
        <DownloadCsv table="subscribers" params={{ kind, state, q }} className="sm:ml-auto" />
      </div>

      <div data-tour="filters" className="mb-4 flex flex-wrap gap-2" aria-label="Filter by status">
        <Chip on={state === ""} onClick={() => { setState(""); setPage(1); }} label="Everyone" count={data?.counts.total} />
        {STATES.map((s) => (
          <Chip key={s} on={state === s} onClick={() => { setState(s); setPage(1); }} label={STATE_LABEL[s]} count={data?.counts[s]} led={STATE_LED[s]} />
        ))}
      </div>

      {error instanceof ApiError && <div className="mb-4"><Alert>{error.message}</Alert></div>}

      {!data ? (
        <Spinner label="Loading subscribers" />
      ) : data.counts.total === 0 && !q && !state ? (
        <EmptyState icon={<Users size={22} />} title="No subscribers yet"
          body="Add a PPPoE customer with a username, or a hotspot device by its MAC address, and give them a package. Syltech puts them on your router."
          action={canAdd ? <Link href="/subscribers/new" className={addLink}><Plus size={17} /> Add a subscriber</Link> : undefined} />
      ) : data.items.length === 0 ? (
        <section className="panel px-6 py-10 text-center text-ink-2">Nobody matches. Try another search or status.</section>
      ) : (
        <>
          <ul data-tour="sub-list" className="flex flex-col gap-2 sm:hidden">
            {data.items.map((s) => (
              <li key={s.id} className="panel">
                <Link href={`/subscribers/${s.id}`} className="block px-4 py-3.5">
                  <div className="flex items-center justify-between gap-3">
                    <span className="truncate font-medium text-ink">{displayName(s)}</span>
                    <Led color={STATE_LED[s.state]}>{STATE_LABEL[s.state]}</Led>
                  </div>
                  <p className="mt-1 truncate text-sm text-muted">
                    {s.kind === "pppoe" ? "PPPoE" : "Hotspot"} · {login(s)}{s.package ? ` · ${s.package.name}` : ""}{s.expires_at ? ` · ends ${relative(s.expires_at)}` : ""}
                  </p>
                </Link>
              </li>
            ))}
          </ul>
          <section data-tour="sub-list" className="panel hidden overflow-x-auto sm:block">
            <table className="w-full min-w-[880px] text-left text-sm">
              <thead className="text-muted">
                <tr className="border-b border-line">
                  <th scope="col" className="px-5 py-3 font-medium">Subscriber</th>
                  <th scope="col" className="px-5 py-3 font-medium">Status</th>
                  <th scope="col" className="px-5 py-3 font-medium">Package</th>
                  <th scope="col" className="px-5 py-3 font-medium">Service ends</th>
                  <th scope="col" className="px-5 py-3 font-medium">Router</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-line">
                {data.items.map((s) => (
                  <tr key={s.id} className="transition-colors hover:bg-teal-soft/40">
                    <td className="px-5 py-3.5">
                      <Link href={`/subscribers/${s.id}`} className="font-medium text-ink hover:text-teal">{displayName(s)}</Link>
                      <div className="font-mono text-xs text-muted">{s.kind === "pppoe" ? "PPPoE" : "Hotspot"} · {login(s)}{(s.services ?? 1) > 1 && <span className="font-sans"> · {s.services} services</span>}</div>
                    </td>
                    <td className="px-5 py-3.5"><Led color={STATE_LED[s.state]}>{STATE_LABEL[s.state]}</Led></td>
                    <td className="px-5 py-3.5 text-ink-2">{s.package ? <>{s.package.name} <span className="text-muted">· {money(s.package.price)}</span></> : <span className="text-muted">–</span>}</td>
                    <td className={cx("px-5 py-3.5", s.state === "expiring" ? "text-led-amber" : s.state === "expired" ? "text-danger-ink" : "text-ink-2")}>{relative(s.expires_at)}</td>
                    <td className="px-5 py-3.5 text-ink-2">{s.router?.name ?? (s.kind === "hotspot" ? "All hotspot routers" : "–")}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </section>
          {pages > 1 && (
            <nav className="mt-4 flex items-center justify-between text-sm text-ink-2" aria-label="Pages">
              <span>{data.total.toLocaleString()} subscribers · page {page} of {pages}</span>
              <span className="flex gap-1">
                <button className="rounded-md border border-line-strong p-2 disabled:opacity-40" disabled={page <= 1} onClick={() => setPage(page - 1)} aria-label="Previous page"><ChevronLeft size={16} /></button>
                <button className="rounded-md border border-line-strong p-2 disabled:opacity-40" disabled={page >= pages} onClick={() => setPage(page + 1)} aria-label="Next page"><ChevronRight size={16} /></button>
              </span>
            </nav>
          )}
        </>
      )}
    </>
  );
}

function Chip({ on, onClick, label, count, led }: { on: boolean; onClick: () => void; label: string; count?: number; led?: "green" | "amber" | "red" | "off" }) {
  return (
    <button onClick={onClick} aria-pressed={on}
      className={cx("inline-flex h-8 items-center gap-2 rounded-full border px-3 text-sm transition-colors",
        on ? "border-ink bg-ink text-page" : "border-line-strong text-ink-2 hover:text-ink")}>
      {led && <span className={cx("size-1.5 rounded-full", { green: "bg-led-green", amber: "bg-led-amber", red: "bg-led-red", off: "bg-led-off" }[led])} />}
      {label}
      {count !== undefined && <span className={cx("font-mono text-xs", on ? "text-page/60" : "text-muted")}>{count.toLocaleString()}</span>}
    </button>
  );
}

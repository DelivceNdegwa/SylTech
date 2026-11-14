"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import { ChevronLeft, ChevronRight, RefreshCw, Search } from "lucide-react";

import { Alert, Button, cx, Led, PageHeader, Spinner } from "@/components/ui";
import { api, ApiError, money } from "@/lib/api";
import { day, INVOICE_STATUS, type Invoice, type InvoiceStatus, monthName } from "@/lib/billing";
import { usePoll } from "@/lib/routers";

type Page = {
  items: Invoice[]; total: number; page: number; page_size: number;
  summary: { outstanding: string; overdue: string; overdue_count: number; accruing: string; failed_count: number; collected_this_month: string };
};
const FILTERS: { v: string; l: string }[] = [
  { v: "", l: "All" }, { v: "overdue", l: "Overdue" }, { v: "due", l: "Due" }, { v: "partially_paid", l: "Partly paid" },
  { v: "failed", l: "Payment failed" }, { v: "paid", l: "Paid" }, { v: "accruing", l: "This month" }, { v: "reversed", l: "Reversed" },
];

export default function ReceivablesPage() {
  const [filter, setFilter] = useState("");
  const [typed, setTyped] = useState("");
  const [q, setQ] = useState("");
  const [page, setPage] = useState(1);
  const [rolling, setRolling] = useState(false);
  useEffect(() => { const t = setTimeout(() => { setQ(typed.trim()); setPage(1); }, 250); return () => clearTimeout(t); }, [typed]);
  const params = new URLSearchParams({ page: String(page), page_size: "50" });
  if (filter === "overdue") params.set("overdue", "true");
  else if (filter) params.set("status", filter);
  if (q) params.set("q", q);
  const path = `/platform/billing/invoices?${params}`;
  const { data, error, refresh } = usePoll(() => api<Page>(path), 30000, [path], `recv:${path}`);
  const s = data?.summary;
  const pages = data ? Math.max(1, Math.ceil(data.total / data.page_size)) : 1;

  async function roll() {
    setRolling(true);
    try { await api("/platform/billing/roll", { method: "POST" }); refresh(); } finally { setRolling(false); }
  }

  return (
    <>
      <PageHeader title="Billing" description="What ISPs owe Syltech: monthly invoices from the PPPoE and hotspot tariffs, payments, and anything that needs a hand."
        actions={<Button variant="secondary" loading={rolling} onClick={roll}><RefreshCw size={15} /> Update invoices now</Button>} />
      {error instanceof ApiError && <div className="mb-4"><Alert>{error.message}</Alert></div>}
      {s && (
        <section className="mb-4 grid gap-1.5 sm:grid-cols-4">
          <Tile label="Outstanding" value={money(s.outstanding)} sub="due, partly paid or failed" />
          <Tile label="Overdue" value={money(s.overdue)} sub={`${s.overdue_count} invoice${s.overdue_count === 1 ? "" : "s"} past the due date`} tone={s.overdue_count ? "red" : undefined} />
          <Tile label="Collected this month" value={money(s.collected_this_month)} sub="after reversals" />
          <Tile label="This month so far" value={money(s.accruing)} sub="running total, fixed at month end" />
        </section>
      )}
      <div className="mb-4 flex flex-wrap items-center gap-3">
        <div className="flex flex-wrap gap-1.5">
          {FILTERS.map((f) => (
            <button key={f.v} onClick={() => { setFilter(f.v); setPage(1); }} aria-pressed={filter === f.v}
              className={cx("h-8 rounded-full border px-3 text-sm", filter === f.v ? "border-white bg-white text-black" : "border-line-strong text-ink-2 hover:text-white")}>
              {f.l}{f.v === "failed" && s?.failed_count ? ` · ${s.failed_count}` : ""}
            </button>
          ))}
        </div>
        <label className="relative min-w-56 flex-1 sm:max-w-xs">
          <span className="sr-only">Search</span>
          <Search size={16} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted" />
          <input value={typed} onChange={(e) => setTyped(e.target.value)} placeholder="ISP or invoice number"
            className="h-9 w-full rounded-lg border border-line-strong bg-black pl-9 pr-3 text-sm text-ink placeholder:text-muted/80 focus:border-teal focus:outline-none" />
        </label>
      </div>
      {!data ? <Spinner label="Loading invoices" /> : data.items.length === 0 ? (
        <section className="panel px-6 py-10 text-center text-ink-2">No invoices{filter || q ? " match" : " yet. They open automatically every month"}.</section>
      ) : (
        <>
          <section className="panel overflow-x-auto">
            <table className="w-full min-w-[900px] text-left text-sm">
              <thead className="text-muted"><tr className="border-b border-line">
                <th scope="col" className="px-5 py-3 font-medium">ISP</th><th scope="col" className="px-5 py-3 font-medium">Month</th>
                <th scope="col" className="px-5 py-3 font-medium">Customers</th><th scope="col" className="px-5 py-3 font-medium">Amount</th>
                <th scope="col" className="px-5 py-3 font-medium">Balance</th><th scope="col" className="px-5 py-3 font-medium">Status</th>
              </tr></thead>
              <tbody className="divide-y divide-line">
                {data.items.map((i) => (
                  <tr key={i.id} className="hover:bg-teal-soft/40">
                    <td className="px-5 py-3.5"><Link href={`/platform/billing/${i.id}`} className="font-medium text-white hover:text-teal">{i.isp.name}</Link><div className="font-mono text-xs text-muted">{i.number}</div></td>
                    <td className="px-5 py-3.5 text-ink-2">{monthName(i.period_start)}<div className="text-xs text-muted">due {day(i.due_date)}</div></td>
                    <td className="px-5 py-3.5 text-ink-2">{i.pppoe_count} PPPoE · {i.hotspot_count} hotspot</td>
                    <td className="px-5 py-3.5 font-mono text-ink">{money(i.amount)}</td>
                    <td className={cx("px-5 py-3.5 font-mono", Number(i.balance) > 0 && !["accruing", "reversed"].includes(i.status) ? "text-led-amber" : "text-ink-2")}>{i.status === "reversed" ? "–" : money(i.balance)}</td>
                    <td className="px-5 py-3.5"><Led color={i.overdue ? "red" : INVOICE_STATUS[i.status as InvoiceStatus].led}>{i.overdue ? "Overdue" : INVOICE_STATUS[i.status as InvoiceStatus].label}</Led>
                      {i.status_reason && <div className="max-w-56 truncate text-xs text-muted" title={i.status_reason}>{i.status_reason}</div>}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </section>
          {pages > 1 && (
            <nav className="mt-4 flex items-center justify-between text-sm text-ink-2" aria-label="Pages">
              <span>{data.total} invoices · page {page} of {pages}</span>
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

function Tile({ label, value, sub, tone }: { label: string; value: string; sub: string; tone?: "red" }) {
  return (
    <div className="panel px-5 py-4">
      <p className="label-mono">{label}</p>
      <p className={cx("readout mt-2 text-2xl", tone === "red" ? "text-led-red" : "text-white")}>{value}</p>
      <p className="mt-1 text-xs text-muted">{sub}</p>
    </div>
  );
}

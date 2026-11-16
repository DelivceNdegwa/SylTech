"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import { ChevronLeft, ChevronRight, CreditCard, Search } from "lucide-react";

import { DownloadCsv } from "@/components/download-csv";
import { Alert, Button, cx, EmptyState, Led, PageHeader, Spinner } from "@/components/ui";
import { api, ApiError, money } from "@/lib/api";
import { usePoll } from "@/lib/routers";
import { fmtDate, phoneLocal } from "@/lib/subscribers";

type Row = {
  id: string; gateway: string; purpose: string; phone: string; amount: string; charged_amount: string | null; test_mode: boolean;
  status: "queued" | "prompted" | "paid" | "failed"; receipt: string | null; failure_reason: string; created_at: string;
  paid_at: string | null; reference: string; customer: { id: string; name: string; kind: string } | null; package: string; fulfil_error: string;
  paybill: { account: string; payer: string; needs_customer?: boolean; renewed?: number; credit_after?: string } | null;
};
type Page = {
  items: Row[]; total: number; page: number; page_size: number;
  summary: { today_amount: string | null; today_count: number; month_amount: string | null; month_count: number; failed_today: number; waiting: number; undelivered: number; needs_customer: number };
};

const STATUS = {
  paid: { led: "green", label: "Paid" },
  failed: { led: "red", label: "Failed" },
  prompted: { led: "amber", label: "Waiting for PIN" },
  queued: { led: "amber", label: "Sending" },
} as const;
const FILTERS = [{ v: "", l: "All" }, { v: "paid", l: "Paid" }, { v: "failed", l: "Failed" }, { v: "prompted", l: "Waiting" }, { v: "match", l: "Needs a customer" }];

/** What a paybill payment did: renewed the package, or went to credit. */
function paybillNote(r: Row): string {
  const p = r.paybill;
  if (!p) return "";
  if (p.needs_customer) return `Account “${p.account || "blank"}” matched nobody`;
  const renewed = p.renewed ?? 0;
  const credit = Number(p.credit_after ?? 0);
  return [renewed ? `Renewed ${renewed}×` : "Added to credit", credit ? `credit ${money(credit)}` : ""].filter(Boolean).join(" · ");
}

export default function PaymentsPage() {
  const [status, setStatus] = useState("");
  const [typed, setTyped] = useState("");
  const [q, setQ] = useState("");
  const [page, setPage] = useState(1);
  useEffect(() => { const t = setTimeout(() => { setQ(typed.trim()); setPage(1); }, 250); return () => clearTimeout(t); }, [typed]);
  const params = new URLSearchParams({ page: String(page), page_size: "50" });
  if (status === "match") params.set("needs_customer", "true");
  else if (status) params.set("status", status);
  if (q) params.set("q", q);
  const path = `/isp/payments/transactions?${params}`;
  const { data, error, refresh } = usePoll(() => api<Page>(path), 10000, [path], `tx:${path}`);
  const [assigning, setAssigning] = useState<Row | null>(null);
  const pages = data ? Math.max(1, Math.ceil(data.total / data.page_size)) : 1;
  const s = data?.summary;

  return (
    <>
      <PageHeader title="Payments" description="Every M-Pesa payment from your customers, as it happens. Paid packages switch on by themselves." />
      {error instanceof ApiError && <div className="mb-4"><Alert>{error.message}</Alert></div>}
      {s && (
        <section data-tour="pay-summary" className="mb-4 grid gap-1.5 sm:grid-cols-4">
          <Tile label="Collected today" value={money(s.today_amount ?? 0)} sub={`${s.today_count} payment${s.today_count === 1 ? "" : "s"}`} />
          <Tile label="This month" value={money(s.month_amount ?? 0)} sub={`${s.month_count} payment${s.month_count === 1 ? "" : "s"}`} />
          <Tile label="Failed today" value={String(s.failed_today)} sub="wrong PIN, cancelled, no funds" tone={s.failed_today ? "amber" : undefined} />
          <Tile label="In progress" value={String(s.waiting)} sub="waiting for the customer" />
        </section>
      )}
      {s && s.needs_customer > 0 && status !== "match" && (
        <div className="mb-4"><Alert tone="amber">
          {s.needs_customer} paybill payment{s.needs_customer === 1 ? "" : "s"} used an account number that matches no customer.{" "}
          <button className="underline underline-offset-4" onClick={() => { setStatus("match"); setPage(1); }}>Assign {s.needs_customer === 1 ? "it" : "them"}</button>
        </Alert></div>
      )}
      {assigning && <Assign row={assigning} onClose={() => setAssigning(null)} onDone={() => { setAssigning(null); refresh(); }} />}
      {s && s.undelivered > 0 && (
        <div className="mb-4"><Alert tone="amber">{s.undelivered} paid payment{s.undelivered === 1 ? "" : "s"} couldn&rsquo;t switch the package on automatically. Syltech keeps retrying; check the rows marked below.</Alert></div>
      )}
      <div className="mb-4 flex flex-wrap items-center gap-3">
        <div data-tour="pay-status" className="inline-flex rounded-lg border border-line-strong bg-page p-1" role="tablist" aria-label="Status">
          {FILTERS.map((f) => (
            <button key={f.v} role="tab" aria-selected={status === f.v} onClick={() => { setStatus(f.v); setPage(1); }}
              className={cx("h-8 rounded-md px-3.5 text-sm", status === f.v ? "bg-ink font-medium text-page" : "text-ink-2 hover:text-ink")}>{f.l}</button>
          ))}
        </div>
        <label className="relative min-w-60 flex-1 sm:max-w-sm">
          <span className="sr-only">Search payments</span>
          <Search size={16} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted" />
          <input value={typed} onChange={(e) => setTyped(e.target.value)} placeholder="Phone, M-Pesa receipt or reference"
            className="h-10 w-full rounded-lg border border-line-strong bg-page pl-9 pr-3 text-sm text-ink placeholder:text-muted/80 focus:border-teal focus:outline-none focus:ring-3 focus:ring-teal/20" />
        </label>
        <DownloadCsv table="payments" params={{ status: status !== "match" && status, needs_customer: status === "match" && "true", q }} className="sm:ml-auto" />
      </div>

      {!data ? <Spinner label="Loading payments" /> : data.total === 0 && !q && !status ? (
        <EmptyState icon={<CreditCard size={22} />} title="No payments yet"
          body="When customers pay by M-Pesa (on the hotspot page, or from a prompt you send), they show up here instantly."
          action={<Link href="/settings/payments" className="inline-flex h-10 items-center rounded-lg bg-teal px-4 text-[0.9rem] font-semibold text-teal-ink hover:bg-teal-hover">Set up payments</Link>} />
      ) : data.items.length === 0 ? (
        <section className="panel px-6 py-10 text-center text-ink-2">No payments match.</section>
      ) : (
        <>
          <ul className="flex flex-col gap-2 sm:hidden">
            {data.items.map((r) => (
              <li key={r.id} className="panel px-4 py-3.5">
                <div className="flex items-center justify-between gap-3">
                  <span className="font-mono text-ink">{money(r.amount)}</span>
                  <Led color={STATUS[r.status].led}>{STATUS[r.status].label}</Led>
                </div>
                <p className="mt-1 truncate text-sm text-muted">{r.customer?.name ?? r.paybill?.payer ?? phoneLocal(r.phone)}{r.package ? ` · ${r.package}` : ""} · {fmtDate(r.created_at)}</p>
                {r.paybill && <p className="mt-0.5 text-xs text-ink-2">Paybill · {paybillNote(r)}</p>}
                {r.paybill?.needs_customer && <Button variant="secondary" className="mt-2 h-8 px-3 text-sm" onClick={() => setAssigning(r)}>Assign to a customer</Button>}
              </li>
            ))}
          </ul>
          <section className="panel hidden overflow-x-auto sm:block">
            <table className="w-full min-w-[960px] text-left text-sm">
              <thead className="text-muted"><tr className="border-b border-line">
                <th scope="col" className="px-5 py-3 font-medium">When</th>
                <th scope="col" className="px-5 py-3 font-medium">Customer</th>
                <th scope="col" className="px-5 py-3 font-medium">For</th>
                <th scope="col" className="px-5 py-3 font-medium">Amount</th>
                <th scope="col" className="px-5 py-3 font-medium">Status</th>
                <th scope="col" className="px-5 py-3 font-medium">Receipt</th>
              </tr></thead>
              <tbody className="divide-y divide-line">
                {data.items.map((r) => (
                  <tr key={r.id}>
                    <td className="px-5 py-3.5 text-ink-2">{fmtDate(r.created_at)}</td>
                    <td className="px-5 py-3.5">
                      {r.customer ? <Link href={`/subscribers/${r.customer.id}`} className="text-ink hover:text-teal">{r.customer.name}</Link>
                        : r.paybill?.needs_customer ? <Button variant="secondary" className="h-8 px-3 text-sm" onClick={() => setAssigning(r)}>Assign</Button>
                        : <span className="text-ink-2">{r.purpose === "test" ? "Test" : "–"}</span>}
                      <div className="font-mono text-xs text-muted">{r.paybill?.payer || phoneLocal(r.phone)}</div>
                    </td>
                    <td className="px-5 py-3.5 text-ink-2">
                      {r.paybill ? <>Account <span className="font-mono text-ink">{r.paybill.account || "–"}</span><div className={cx("text-xs", r.paybill.needs_customer ? "text-warn-ink" : "text-muted")}>{paybillNote(r)}</div></>
                        : r.package || (r.purpose === "test" ? "Test prompt" : r.reference)}
                    </td>
                    <td className="px-5 py-3.5 font-mono text-ink">
                      {money(r.amount)}
                      {r.test_mode && <div className="font-sans text-xs text-led-amber">test · charged {money(r.charged_amount ?? 0)}</div>}
                    </td>
                    <td className="px-5 py-3.5">
                      <Led color={STATUS[r.status].led} blink={r.status === "prompted"}>{STATUS[r.status].label}</Led>
                      {r.status === "failed" && <div className="mt-0.5 max-w-56 text-xs text-muted">{r.failure_reason}</div>}
                      {r.fulfil_error && <div className="mt-0.5 max-w-56 text-xs text-led-amber">Not switched on yet: {r.fulfil_error}</div>}
                    </td>
                    <td className="px-5 py-3.5 font-mono text-ink-2">{r.receipt ?? "–"}<div className="font-sans text-xs text-muted">{r.gateway === "kopokopo" ? "Kopo Kopo" : r.paybill ? "M-Pesa paybill" : "M-Pesa"}</div></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </section>
          {pages > 1 && (
            <nav className="mt-4 flex items-center justify-between text-sm text-ink-2" aria-label="Pages">
              <span>{data.total.toLocaleString()} payments · page {page} of {pages}</span>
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

function Tile({ label, value, sub, tone }: { label: string; value: string; sub: string; tone?: "amber" }) {
  return (
    <div className="panel px-5 py-4">
      <p className="label-mono">{label}</p>
      <p className={cx("readout mt-2 text-2xl", tone === "amber" ? "text-led-amber" : "text-ink")}>{value}</p>
      <p className="mt-1 text-xs text-muted">{sub}</p>
    </div>
  );
}

/** Pick the customer a paybill payment belongs to (the account number they typed matched nobody). */
function Assign({ row, onClose, onDone }: { row: Row; onClose: () => void; onDone: () => void }) {
  type Who = { id: string; full_name: string; username: string; phone: string; kind: string; package: { name: string } | null };
  const [find, setFind] = useState(row.paybill?.account ?? "");
  const [found, setFound] = useState<Who[] | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [err, setErr] = useState("");
  useEffect(() => {
    const t = setTimeout(() => api<{ items: Who[] }>(`/subscribers?page_size=8&q=${encodeURIComponent(find.trim())}`)
      .then((p) => setFound(p.items)).catch(() => setFound([])), 250);
    return () => clearTimeout(t);
  }, [find]);
  async function pick(w: Who) {
    setBusy(w.id); setErr("");
    try { await api(`/isp/payments/transactions/${row.id}/assign`, { method: "POST", body: { subscriber_id: w.id } }); onDone(); }
    catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't reach Syltech."); setBusy(null); }
  }
  return (
    <div className="fixed inset-0 z-50 grid place-items-end bg-black/50 sm:place-items-center sm:p-6" role="dialog" aria-modal="true" aria-labelledby="assign-h">
      <div className="panel w-full max-w-lg rounded-b-none px-6 py-5 sm:rounded-b-[inherit]">
        <h2 id="assign-h" className="text-lg font-medium text-ink">Whose payment is this?</h2>
        <p className="mt-1 text-sm text-ink-2">
          {money(row.amount)} from {row.paybill?.payer || "a customer"} · receipt <span className="font-mono">{row.receipt}</span> · account typed: <span className="font-mono text-ink">{row.paybill?.account || "blank"}</span>.
          It goes to their credit and renews their package if it covers it.
        </p>
        {err && <div className="mt-3"><Alert>{err}</Alert></div>}
        <label className="relative mt-4 block">
          <span className="sr-only">Find the customer</span>
          <Search size={16} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted" />
          <input autoFocus value={find} onChange={(e) => setFind(e.target.value)} placeholder="Name, username or phone"
            className="h-10 w-full rounded-lg border border-line-strong bg-page pl-9 pr-3 text-sm text-ink focus:border-teal focus:outline-none" />
        </label>
        <ul className="mt-2 max-h-72 divide-y divide-line overflow-y-auto">
          {found === null ? <li className="py-4"><Spinner label="Searching" /></li> : found.length === 0 ? <li className="py-4 text-sm text-muted">Nobody matches.</li> : found.map((w) => (
            <li key={w.id} className="flex items-center justify-between gap-3 py-2.5 text-sm">
              <span className="min-w-0">
                <span className="block truncate text-ink">{w.full_name || w.username || phoneLocal(w.phone)}</span>
                <span className="block truncate text-xs text-muted">{w.kind === "pppoe" ? w.username : "Hotspot"}{w.package ? ` · ${w.package.name}` : ""}{w.phone ? ` · ${phoneLocal(w.phone)}` : ""}</span>
              </span>
              <Button className="h-8 px-3 text-sm" loading={busy === w.id} disabled={busy !== null} onClick={() => pick(w)}>This one</Button>
            </li>
          ))}
        </ul>
        <div className="mt-4 flex justify-end"><Button variant="ghost" onClick={onClose}>Cancel</Button></div>
      </div>
    </div>
  );
}

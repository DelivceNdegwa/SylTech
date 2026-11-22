"use client";

import Link from "next/link";
import { ChevronRight } from "lucide-react";

import { DownloadCsv } from "@/components/download-csv";
import { Alert, cx, Led, SectionIntro, Spinner } from "@/components/ui";
import { api, ApiError, money } from "@/lib/api";
import { day, INVOICE_STATUS, type Invoice, monthName } from "@/lib/billing";
import { usePoll } from "@/lib/routers";
import { useSession } from "@/lib/session";

type Overview = { current: Invoice; invoices: Invoice[]; outstanding: string };

export default function IspBillingPage() {
  const { isp } = useSession();
  const { data, error } = usePoll(() => api<Overview>("/isp/billing"), 60000, [], "isp-billing");
  if (error instanceof ApiError) return <Alert>{error.message}</Alert>;
  if (!data) return <Spinner label="Loading billing" />;
  const c = data.current;
  const owed = Number(data.outstanding);
  const firstOpen = data.invoices.find((i) => ["due", "partially_paid", "failed"].includes(i.status));
  return (
    <div data-tour="billing" className="flex flex-col gap-4">
      <SectionIntro title="Your Syltech bill" body="Syltech charges monthly by your active customers: the PPPoE tariff for PPPoE customers plus the hotspot tariff for hotspot users. You only pay for what you serve." />
      {isp?.trial && !isp.trial.paid && !(owed > 0 && firstOpen) && (
        <Link data-tour="trial-pay" href={Number(c.amount) > 0 ? `/settings/billing/${c.id}` : "/tickets/syltech"} className={cx("panel flex flex-wrap items-center justify-between gap-3 px-5 py-4",
          isp.trial.over ? "border-led-amber/50! bg-amber-soft/40 hover:border-led-amber!" : "hover:border-ink/30")}>
          <span>
            <span className="font-medium text-ink">{isp.trial.over ? "Your free trial has ended" : "You're on a free trial"}</span>
            <span className="ml-2 text-sm text-ink-2">{Number(c.amount) > 0
              ? <>Pay this month&rsquo;s bill so far ({money(c.amount)}) to {isp.trial.over ? "unlock your dashboard" : "keep going when it ends"}.</>
              : <>Nothing to pay yet (no active customers this month). Ask Syltech to switch you to a paid account.</>}</span>
          </span>
          <span className="inline-flex items-center gap-1 text-sm text-ink">{Number(c.amount) > 0 ? "Pay now" : "Ask Syltech"} <ChevronRight size={16} /></span>
        </Link>
      )}
      {owed > 0 && firstOpen && (
        <Link href={`/settings/billing/${firstOpen.id}`} className="panel flex flex-wrap items-center justify-between gap-3 border-led-amber/50! bg-amber-soft/40 px-5 py-4 hover:border-led-amber!">
          <span><span className="font-medium text-ink">{money(owed)} to pay</span><span className="ml-2 text-sm text-ink-2">{firstOpen.overdue ? "Overdue" : `Due ${day(firstOpen.due_date)}`}</span></span>
          <span className="inline-flex items-center gap-1 text-sm text-ink">Pay now <ChevronRight size={16} /></span>
        </Link>
      )}
      <section className="panel px-6 py-5">
        <div className="flex flex-wrap items-baseline justify-between gap-2">
          <h3 className="font-medium text-ink">{monthName(c.period_start)} so far</h3>
          <span className="text-sm text-muted">Final amount fixed on {day(c.period_end)} · due {day(c.due_date)}</span>
        </div>
        <div className="mt-4 grid gap-3 sm:grid-cols-3">
          <Figure label="PPPoE customers" value={c.pppoe_count.toLocaleString()} sub={`${money(c.pppoe_fee)}${c.pppoe_band ? ` · band ${c.pppoe_band}` : ""}`} />
          <Figure label="Hotspot users" value={c.hotspot_count.toLocaleString()} sub={`${money(c.hotspot_fee)}${c.hotspot_band ? ` · band ${c.hotspot_band}` : ""}`} />
          <Figure label="Estimated bill" value={money(c.amount)} sub="if nothing changes" strong />
        </div>
      </section>
      <section className="panel overflow-x-auto">
        <div className="flex items-center justify-between gap-3 px-5 pt-4">
          <h3 className="label-mono">Invoices</h3>
          <DownloadCsv table="invoices" />
        </div>
        {data.invoices.length === 0 ? <p className="px-5 py-5 text-sm text-muted">Your first invoice is issued at the end of this month.</p> : (
          <table className="mt-2 w-full min-w-[620px] text-left text-sm">
            <thead className="text-muted"><tr className="border-b border-line">
              <th scope="col" className="px-5 py-2.5 font-medium">Month</th><th scope="col" className="px-5 py-2.5 font-medium">Amount</th>
              <th scope="col" className="px-5 py-2.5 font-medium">Balance</th><th scope="col" className="px-5 py-2.5 font-medium">Status</th>
            </tr></thead>
            <tbody className="divide-y divide-line">
              {data.invoices.map((i) => (
                <tr key={i.id} className="hover:bg-teal-soft/40">
                  <td className="px-5 py-3"><Link href={`/settings/billing/${i.id}`} className="text-ink hover:text-teal">{monthName(i.period_start)}</Link><div className="font-mono text-xs text-muted">{i.number}</div></td>
                  <td className="px-5 py-3 font-mono text-ink-2">{money(i.amount)}</td>
                  <td className={cx("px-5 py-3 font-mono", Number(i.balance) > 0 && i.status !== "reversed" ? "text-led-amber" : "text-ink-2")}>{i.status === "reversed" ? "–" : money(i.balance)}</td>
                  <td className="px-5 py-3"><Led color={i.overdue ? "red" : INVOICE_STATUS[i.status].led}>{i.overdue ? "Overdue" : INVOICE_STATUS[i.status].label}</Led></td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </section>
    </div>
  );
}

function Figure({ label, value, sub, strong }: { label: string; value: string; sub: string; strong?: boolean }) {
  return (
    <div className={cx("rounded-md border px-4 py-3", strong ? "border-ink/40" : "border-line")}>
      <p className="label-mono">{label}</p>
      <p className="readout mt-1.5 text-2xl text-ink">{value}</p>
      <p className="mt-1 text-xs text-muted">{sub}</p>
    </div>
  );
}

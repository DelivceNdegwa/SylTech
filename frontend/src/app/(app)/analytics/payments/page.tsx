"use client";

import Link from "next/link";
import { useState } from "react";

import { Bars, Ranked, Tile } from "@/components/bars";
import { Alert, PageHeader, Segmented } from "@/components/ui";
import { api, money } from "@/lib/api";
import { usePoll } from "@/lib/routers";

type Payments = {
  days: number;
  revenue: { total: string; mpesa: string; vouchers: string; manual: string; hotspot: string; pppoe: string; sales: number };
  payments: { attempts: number; paid: number; failed: number; pending: number; undelivered: number; collected: string; success_rate: number | null; average: string | null };
  daily: { date: string; revenue: string; sales: number; paid: number; failed: number }[];
  packages: { name: string; revenue: string; sales: number }[];
  failures: { code: string; n: number; reason: string }[];
  gateways: { gateway: string; attempts: number; paid: number }[];
};

const GATEWAY = { mpesa: "M-Pesa (Daraja)", kopokopo: "Kopo Kopo" } as Record<string, string>;
const day = (d: string) => new Date(d).toLocaleDateString("en-KE", { weekday: "short", day: "numeric", month: "short" });

export default function PaymentsAnalytics() {
  const [days, setDays] = useState<"7" | "30" | "90">("30");
  const { data: d } = usePoll(() => api<Payments>(`/analytics/payments?days=${days}`), 60_000, [days], `an-pay:${days}`);
  const rate = d?.payments.success_rate ?? null;
  const total = Number(d?.revenue.total ?? 0);
  const split = d ? [
    { name: "M-Pesa", value: Number(d.revenue.mpesa), text: money(d.revenue.mpesa), tone: "green" as const },
    { name: "Vouchers", value: Number(d.revenue.vouchers), text: money(d.revenue.vouchers) },
    { name: "Added by staff", value: Number(d.revenue.manual), text: money(d.revenue.manual) },
  ].filter((r) => r.value > 0) : [];

  return (
    <div className="flex flex-col gap-5">
      <PageHeader title="Payments" description="What customers paid, how, and why some payments didn't go through."
        actions={<Segmented label="Period" value={days} onChange={setDays} options={[{ value: "7", label: "7 days" }, { value: "30", label: "30 days" }, { value: "90", label: "90 days" }]} />} />

      {!!d?.payments.undelivered && (
        <Alert tone="amber">
          {d.payments.undelivered === 1 ? "1 customer paid" : `${d.payments.undelivered} customers paid`} but the package wasn&rsquo;t switched on yet. Syltech keeps retrying; check <Link href="/payments" className="underline underline-offset-4">Payments</Link> if it doesn&rsquo;t clear.
        </Alert>
      )}

      <section data-tour="paya-summary" className="grid gap-1.5 sm:grid-cols-2 xl:grid-cols-4" aria-label="Summary">
        <Tile label="Sales" value={d ? money(d.revenue.total) : "…"} hint={d ? `${d.revenue.sales} packages sold` : " "} />
        <Tile label="Collected by M-Pesa" value={d ? money(d.payments.collected) : "…"} hint={d?.payments.average ? `${money(d.payments.average)} on average` : "No payments yet"} />
        <Tile label="Payments that went through" value={rate === null ? "—" : `${rate}%`} tone={rate === null ? undefined : rate >= 80 ? "green" : rate >= 60 ? "amber" : "red"}
          hint={d ? `${d.payments.paid} of ${d.payments.paid + d.payments.failed} finished prompts` : " "} />
        <Tile label="Didn't go through" value={d ? String(d.payments.failed) : "…"} hint={d?.payments.pending ? `${d.payments.pending} still waiting for the customer` : "See the reasons below"} />
      </section>

      <section className="panel px-5 py-4">
        <div className="flex flex-wrap items-baseline justify-between gap-2">
          <h2 className="font-medium">Sales by day</h2>
          <span className="text-xs text-muted">{d ? `${money(total)} over ${d.days} days` : ""}</span>
        </div>
        <div className="mt-4">
          {d ? <Bars summary={`Sales per day over ${d.days} days`} bars={d.daily.map((x) => ({ key: x.date, value: Number(x.revenue), tone: "green", label: `${day(x.date)}: ${money(x.revenue)}, ${x.sales} sold` }))} />
            : <div className="h-[72px] animate-pulse rounded bg-surface-2" />}
        </div>
        <h3 className="mt-6 text-sm font-medium text-ink-2">M-Pesa prompts that failed, by day</h3>
        <div className="mt-2">
          {d && <Bars height={36} summary="Failed payments per day" bars={d.daily.map((x) => ({ key: x.date, value: x.failed, tone: "red", label: `${day(x.date)}: ${x.paid} paid, ${x.failed} failed` }))} />}
        </div>
      </section>

      <div className="grid gap-1.5 lg:grid-cols-3">
        <section className="panel px-5 py-4">
          <h2 className="font-medium">Best-selling packages</h2>
          <div className="mt-3">
            <Ranked empty="No sales in this period." rows={(d?.packages ?? []).map((p) => ({ name: p.name, value: Number(p.revenue), text: `${money(p.revenue)} · ${p.sales}` }))} />
          </div>
        </section>
        <section className="panel px-5 py-4">
          <h2 className="font-medium">Why payments failed</h2>
          <p className="text-xs text-muted">Most are the customer cancelling or not answering, not a fault.</p>
          <div className="mt-3">
            <Ranked empty="No failed payments in this period." rows={(d?.failures ?? []).map((f) => ({ name: f.reason, value: f.n, text: String(f.n), tone: "red" }))} />
          </div>
        </section>
        <section className="panel px-5 py-4">
          <h2 className="font-medium">How customers paid</h2>
          <div className="mt-3"><Ranked empty="Nothing sold in this period." rows={split} /></div>
          {d && d.gateways.length > 0 && (
            <ul className="mt-5 border-t border-line pt-3 text-sm">
              {d.gateways.map((g) => (
                <li key={g.gateway} className="flex justify-between py-1"><span className="text-ink-2">{GATEWAY[g.gateway] ?? g.gateway}</span>
                  <span className="font-mono tabular-nums">{g.paid}/{g.attempts} paid</span></li>
              ))}
            </ul>
          )}
        </section>
      </div>
    </div>
  );
}

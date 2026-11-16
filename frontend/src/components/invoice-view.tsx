"use client";

import { cx, Led } from "@/components/ui";
import { money } from "@/lib/api";
import { day, ENTRY_LABEL, INVOICE_STATUS, type InvoiceDetail, METHOD_LABEL, monthName } from "@/lib/billing";
import { fmtDate } from "@/lib/subscribers";

/** Invoice breakdown + ledger, shared by the ISP and platform views. */
export function InvoiceView({ inv, onReverse }: { inv: InvoiceDetail; onReverse?: (entryId: number) => void }) {
  const st = INVOICE_STATUS[inv.status];
  return (
    <div className="flex flex-col gap-4">
      <section className="panel px-6 py-5">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div>
            <p className="label-mono">{inv.number}</p>
            <h2 className="mt-1 text-xl font-medium text-ink">{monthName(inv.period_start)}</h2>
            <p className="text-sm text-muted">{inv.isp.name} · {day(inv.period_start)} – {day(inv.period_end)} · due {day(inv.due_date)}</p>
          </div>
          <div className="text-right">
            <Led color={inv.overdue ? "red" : st.led}>{inv.overdue ? "Overdue" : st.label}</Led>
            {inv.status_reason && <p className="mt-1 max-w-64 text-xs text-muted">{inv.status_reason}</p>}
          </div>
        </div>
        <table className="mt-5 w-full text-sm">
          <tbody className="divide-y divide-line">
            <Line label="PPPoE customers" count={inv.pppoe_count} band={inv.pppoe_band} fee={inv.pppoe_fee} />
            <Line label="Hotspot users" count={inv.hotspot_count} band={inv.hotspot_band} fee={inv.hotspot_fee} />
            {Number(inv.sms_fee ?? 0) > 0 && (
              <tr>
                <td className="py-2.5 text-ink">SMS</td>
                <td className="py-2.5 text-muted"><span className="font-mono text-ink-2">{(inv.sms_units ?? 0).toLocaleString()}</span> units · KES {inv.sms_rate} each</td>
                <td className="py-2.5 text-right font-mono text-ink">{money(inv.sms_fee ?? "0")}</td>
              </tr>
            )}
            {Number(inv.staff_fee ?? 0) > 0 && (
              <tr>
                <td className="py-2.5 text-ink">Team</td>
                <td className="py-2.5 text-muted"><span className="font-mono text-ink-2">{inv.staff_count}</span> staff · KES {inv.staff_rate} each per month</td>
                <td className="py-2.5 text-right font-mono text-ink">{money(inv.staff_fee ?? "0")}</td>
              </tr>
            )}
          </tbody>
          <tfoot>
            <tr className="border-t border-line-strong"><td className="pt-3 text-ink" colSpan={2}>Total</td><td className="pt-3 text-right font-mono text-ink">{money(inv.amount, inv.currency)}</td></tr>
            <tr><td className="pt-1 text-muted" colSpan={2}>Paid</td><td className="pt-1 text-right font-mono text-ink-2">{money(inv.amount_paid, inv.currency)}</td></tr>
            <tr><td className="pt-1 font-medium text-ink" colSpan={2}>Balance</td><td className={cx("pt-1 text-right font-mono font-medium", Number(inv.balance) > 0 && inv.status !== "accruing" ? "text-led-amber" : "text-ink")}>{money(inv.balance, inv.currency)}</td></tr>
          </tfoot>
        </table>
      </section>
      <section className="panel overflow-x-auto">
        <h3 className="label-mono px-5 pt-4">History</h3>
        {inv.entries.length === 0 ? <p className="px-5 py-5 text-sm text-muted">Nothing yet.</p> : (
          <ul className="mt-2 divide-y divide-line">
            {inv.entries.map((e) => (
              <li key={e.id} className="flex flex-wrap items-start justify-between gap-3 px-5 py-3 text-sm">
                <div className="min-w-0">
                  <p className={cx("text-ink", e.kind === "payment_failed" && "text-danger-ink", e.kind === "reversal" && "text-led-amber")}>
                    {ENTRY_LABEL[e.kind]}
                    {e.kind === "status" && <span className="text-ink-2"> · {INVOICE_STATUS[e.from_status as keyof typeof INVOICE_STATUS]?.label ?? e.from_status} → {INVOICE_STATUS[e.to_status as keyof typeof INVOICE_STATUS]?.label ?? e.to_status}</span>}
                  </p>
                  <p className="text-xs text-muted">
                    {fmtDate(e.at)} · {e.actor}{e.method ? ` · ${METHOD_LABEL[e.method] ?? e.method}` : ""}{e.reference && !e.reference.startsWith("entry:") ? ` · ${e.reference}` : ""}
                  </p>
                  {e.reason && <p className="mt-0.5 text-xs text-ink-2">{e.reason}</p>}
                </div>
                <div className="flex items-center gap-3">
                  {Number(e.amount) > 0 && e.kind !== "status" && <span className={cx("font-mono", e.kind === "payment" ? "text-led-green" : "text-ink-2")}>{e.kind === "reversal" ? "−" : ""}{money(e.amount, inv.currency)}</span>}
                  {onReverse && e.reversible && <button onClick={() => onReverse(e.id)} className="text-xs text-ink-2 underline underline-offset-4 hover:text-ink">Reverse</button>}
                </div>
              </li>
            ))}
          </ul>
        )}
      </section>
    </div>
  );
}

function Line({ label, count, band, fee }: { label: string; count: number; band: string; fee: string }) {
  return (
    <tr>
      <td className="py-2.5 text-ink">{label}</td>
      <td className="py-2.5 text-muted"><span className="font-mono text-ink-2">{count.toLocaleString()}</span> active{band ? ` · band ${band}` : ""}</td>
      <td className="py-2.5 text-right font-mono text-ink">{money(fee)}</td>
    </tr>
  );
}

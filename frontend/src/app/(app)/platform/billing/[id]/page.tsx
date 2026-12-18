"use client";

import Link from "next/link";
import { useState } from "react";
import { ArrowLeft } from "lucide-react";

import { InvoiceView } from "@/components/invoice-view";
import { Alert, Button, SelectField, Spinner, TextField } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { INVOICE_STATUS, type InvoiceDetail, type InvoiceStatus, METHOD_LABEL, monthName } from "@/lib/billing";
import { forget, usePoll } from "@/lib/routers";
import { usePathParam } from "@/lib/route-param";

export default function PlatformInvoicePage() {
  const id = usePathParam("/platform/billing/");
  const { data, error, setData } = usePoll(() => api<InvoiceDetail>(`/platform/billing/invoices/${id}`), 30000, [id], `pinv:${id}`);
  const [reversing, setReversing] = useState<number | null>(null);
  const changed = (d: InvoiceDetail) => { forget("recv:"); setData(d); };
  if (error instanceof ApiError) return <Alert>{error.message}</Alert>;
  if (!data) return <Spinner label="Loading invoice" />;
  return (
    <div className="max-w-5xl">
      <Link href="/platform/billing" className="mb-6 inline-flex items-center gap-1.5 text-sm text-ink-2 hover:text-ink"><ArrowLeft size={15} /> Billing</Link>
      <h1 className="mb-5 text-2xl font-semibold text-ink">{data.isp.name} · {monthName(data.period_start)}</h1>
      <div className="grid gap-4 lg:grid-cols-[minmax(0,1fr)_340px]">
        <div className="flex flex-col gap-4">
          {reversing !== null && <ReverseForm entryId={reversing} onDone={(d) => { setReversing(null); changed(d); }} onCancel={() => setReversing(null)} />}
          <InvoiceView inv={data} onReverse={setReversing} />
        </div>
        <div className="flex flex-col gap-4">
          {data.status !== "reversed" && data.status !== "accruing" && <RecordPayment id={id} onDone={changed} />}
          <ChangeStatus inv={data} onDone={changed} />
        </div>
      </div>
    </div>
  );
}

function RecordPayment({ id, onDone }: { id: string; onDone: (d: InvoiceDetail) => void }) {
  const [amount, setAmount] = useState("");
  const [method, setMethod] = useState("bank");
  const [reference, setReference] = useState("");
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  async function save() {
    setBusy(true);
    setErr("");
    try {
      onDone(await api<InvoiceDetail>(`/platform/billing/invoices/${id}/payments`, { method: "POST", body: { amount, method, reference, reason: note } }));
      setAmount(""); setReference(""); setNote("");
    } catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't reach Syltech."); } finally { setBusy(false); }
  }
  return (
    <section className="panel flex flex-col gap-3 px-5 py-4">
      <h3 className="label-mono">Record a payment</h3>
      <p className="text-xs text-muted">For money that arrived outside Syltech (cash, bank, a manual M-Pesa).</p>
      {err && <Alert>{err}</Alert>}
      <div className="grid grid-cols-2 gap-3">
        <TextField label="Amount (KES)" inputMode="decimal" value={amount} onChange={(e) => setAmount(e.target.value)} />
        <SelectField label="How" value={method} onChange={(e) => setMethod(e.target.value)}>
          {Object.entries(METHOD_LABEL).map(([k, v]) => <option key={k} value={k}>{v}</option>)}
        </SelectField>
      </div>
      <TextField label="Reference" placeholder="Receipt or bank ref" value={reference} onChange={(e) => setReference(e.target.value)} />
      <TextField label="Note" placeholder="Optional" value={note} onChange={(e) => setNote(e.target.value)} />
      <Button loading={busy} disabled={!(Number(amount) > 0)} onClick={save}>Record payment</Button>
    </section>
  );
}

function ChangeStatus({ inv, onDone }: { inv: InvoiceDetail; onDone: (d: InvoiceDetail) => void }) {
  const [status, setStatus] = useState<InvoiceStatus>(inv.status === "accruing" ? "due" : inv.status);
  const [reason, setReason] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  async function save() {
    setBusy(true);
    setErr("");
    try { onDone(await api<InvoiceDetail>(`/platform/billing/invoices/${inv.id}/status`, { method: "POST", body: { status, reason } })); setReason(""); }
    catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't reach Syltech."); } finally { setBusy(false); }
  }
  const options = (Object.keys(INVOICE_STATUS) as InvoiceStatus[]).filter((s) => s !== "accruing");
  return (
    <section className="panel flex flex-col gap-3 px-5 py-4">
      <h3 className="label-mono">Change status</h3>
      <p className="text-xs text-muted">For when something went wrong. The reason is shown to the ISP and kept in the history.</p>
      {err && <Alert>{err}</Alert>}
      <SelectField label="New status" value={status} onChange={(e) => setStatus(e.target.value as InvoiceStatus)}>
        {options.map((s) => <option key={s} value={s}>{INVOICE_STATUS[s].label}</option>)}
      </SelectField>
      <TextField label="Reason (required)" value={reason} onChange={(e) => setReason(e.target.value)} placeholder="e.g. Paid by cheque on 3 Dec" />
      <Button variant="secondary" loading={busy} disabled={reason.trim().length < 3 || status === inv.status} onClick={save}>Change to {INVOICE_STATUS[status].label}</Button>
    </section>
  );
}

function ReverseForm({ entryId, onDone, onCancel }: { entryId: number; onDone: (d: InvoiceDetail) => void; onCancel: () => void }) {
  const [reason, setReason] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  async function go() {
    setBusy(true);
    setErr("");
    try { onDone(await api<InvoiceDetail>(`/platform/billing/entries/${entryId}/reverse`, { method: "POST", body: { reason } })); }
    catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't reach Syltech."); setBusy(false); }
  }
  return (
    <section className="panel flex flex-col gap-3 border-led-amber/50! px-5 py-4">
      <h3 className="font-medium text-ink">Reverse this payment</h3>
      <p className="text-sm text-ink-2">The amount comes off what&rsquo;s been paid and the invoice goes back to owing it. Use when money bounced or was refunded.</p>
      {err && <Alert>{err}</Alert>}
      <TextField label="Reason (required)" value={reason} onChange={(e) => setReason(e.target.value)} placeholder="e.g. M-Pesa reversal ref QK12…" autoFocus />
      <div className="flex gap-2"><Button variant="danger" loading={busy} disabled={reason.trim().length < 3} onClick={go}>Reverse payment</Button><Button variant="ghost" onClick={onCancel}>Cancel</Button></div>
    </section>
  );
}

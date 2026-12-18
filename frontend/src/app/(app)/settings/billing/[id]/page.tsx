"use client";

import Link from "next/link";
import { useState } from "react";
import { ArrowLeft, Check, Copy, Smartphone } from "lucide-react";

import { InvoiceView } from "@/components/invoice-view";
import { Alert, Button, cx, Spinner, TextField } from "@/components/ui";
import { api, ApiError, money } from "@/lib/api";
import type { InvoiceDetail } from "@/lib/billing";
import { forget, usePoll } from "@/lib/routers";
import { useSession } from "@/lib/session";
import { phoneLocal } from "@/lib/subscribers";
import { usePathParam } from "@/lib/route-param";

type Tx = { id: string; status: "queued" | "prompted" | "awaiting" | "paid" | "failed"; failure_reason: string; charged_amount: string | null; test_mode: boolean };
type Ways = { prompt: boolean; direct: { kind: "paybill" | "till"; number: string } | null };
type Direct = { id: string; kind: "paybill" | "till"; number: string; account: string; amount: string };

export default function IspInvoicePage() {
  const id = usePathParam("/settings/billing/");
  const { user, isp } = useSession();
  const { data, error, refresh } = usePoll(() => api<InvoiceDetail>(`/isp/billing/invoices/${id}`), 30000, [id], `invoice:${id}`);
  const { data: billing } = usePoll(() => api<{ ways?: Ways }>("/isp/billing"), 600000, [], "isp-billing");
  const ways: Ways = billing?.ways ?? { prompt: true, direct: null };
  const [method, setMethod] = useState<"prompt" | "direct" | null>(null);
  const how = method ?? (ways.prompt || !ways.direct ? "prompt" : "direct");
  const [phone, setPhone] = useState(user.phone ? phoneLocal(user.phone) : "");
  const [tx, setTx] = useState<Tx | null>(null);
  const [direct, setDirect] = useState<Direct | null>(null);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const canPay = ["owner", "admin", "finance"].includes(isp?.role ?? "");

  function follow(txId: string, n = 0, max = 60) {
    setTimeout(async () => {
      try {
        const t = await api<Tx>(`/isp/billing/payments/${txId}`);
        setTx(t);
        if (t.status === "paid" || t.status === "failed") { forget("isp-billing"); refresh(); return; }
      } catch { /* keep trying */ }
      if (n < max) follow(txId, n + 1, max);
    }, n < 20 ? 2000 : 4000);
  }
  async function pay() {
    setBusy(true);
    setErr("");
    try {
      if (how === "direct") {
        const d = await api<Direct>(`/isp/billing/invoices/${id}/pay-direct`, { method: "POST", body: { phone } });
        setDirect(d);
        setTx({ id: d.id, status: "awaiting", failure_reason: "", charged_amount: d.amount, test_mode: false });
        follow(d.id, 0, 460);  // up to ~30 minutes
      } else {
        const t = await api<Tx>(`/isp/billing/invoices/${id}/pay`, { method: "POST", body: { phone } });
        setTx(t);
        follow(t.id);
      }
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : "Couldn't reach Syltech.");
    } finally {
      setBusy(false);
    }
  }

  if (error instanceof ApiError) return <Alert>{error.message}</Alert>;
  if (!data) return <Spinner label="Loading invoice" />;
  // A free-trial ISP can pay this month's bill early: that ends the trial (and lifts a trial lock)
  const early = data.status === "accruing" && !!isp?.trial && !isp.trial.paid;
  const open = (["due", "partially_paid", "failed"].includes(data.status) || early) && Number(data.balance) > 0;
  const done = tx?.status === "paid";
  return (
    <div className="flex flex-col gap-4">
      <Link href="/settings/billing" className="inline-flex items-center gap-1.5 text-sm text-ink-2 hover:text-ink"><ArrowLeft size={15} /> Billing</Link>
      {open && canPay && (
        <section data-tour="invoice-pay" className="panel flex flex-col gap-3 px-6 py-5">
          <h3 className="font-medium text-ink">Pay {money(data.balance, data.currency)} by M-Pesa</h3>
          {early && <p className="-mt-1 text-sm text-ink-2">Paying this month&rsquo;s bill so far ends your free trial. Anything more this month is added to the final bill.</p>}
          {err && <Alert>{err}</Alert>}
          {done ? (
            <p className="text-sm text-led-green" aria-live="polite">
              Paid. Thank you.{early && <> <button className="underline underline-offset-4" onClick={() => window.location.assign("/overview")}>Open your dashboard</button></>}
            </p>
          ) : direct && tx?.status === "awaiting" ? (
            <DirectSteps d={direct} phone={phone} onCancel={() => { setDirect(null); setTx(null); }} />
          ) : tx && tx.status !== "failed" ? (
            <p className="text-sm" aria-live="polite">
              <span className="text-ink-2">{tx.status === "prompted" ? "Enter your M-Pesa PIN on your phone…" : "Sending the prompt…"}</span>
              {tx.test_mode && <span className="ml-2 text-led-amber">(test mode: KES {Number(tx.charged_amount)})</span>}
            </p>
          ) : (
            <>
              {ways.prompt && ways.direct && (
                <div className="grid max-w-md grid-cols-2 gap-2" role="radiogroup" aria-label="How to pay">
                  {([["prompt", "Prompt on my phone", "Enter your PIN"], ["direct", "M-Pesa menu", ways.direct.kind === "till" ? `Buy Goods · till ${ways.direct.number}` : `Paybill ${ways.direct.number}`]] as const).map(([v, t, sub]) => (
                    <button key={v} type="button" role="radio" aria-checked={how === v} onClick={() => setMethod(v)}
                      className={cx("flex flex-col rounded-lg border px-3.5 py-2.5 text-left", how === v ? "border-teal bg-teal-soft" : "border-line-strong hover:border-ink/40")}>
                      <span className="text-sm font-medium text-ink">{t}</span>
                      <span className="text-xs text-ink-2">{sub}</span>
                    </button>
                  ))}
                </div>
              )}
              <div className="flex flex-wrap items-end gap-3">
                <TextField label={how === "direct" ? "The M-Pesa number you'll pay from" : "M-Pesa number"} type="tel" className="w-60" value={phone} onChange={(e) => setPhone(e.target.value)} />
                <Button loading={busy} disabled={phone.replace(/\D/g, "").length < 9} onClick={pay}>
                  {how === "direct" ? "Show me where to pay" : <><Smartphone size={15} /> Send prompt</>}
                </Button>
                {tx?.status === "failed" && <p className="w-full text-sm text-danger-ink">{tx.failure_reason}</p>}
              </div>
              {ways.direct?.kind === "paybill" && (
                <p className="text-xs text-muted">Or any time: Paybill {ways.direct.number}, account {data.number.replace(/[^A-Za-z0-9]/g, "")}.</p>
              )}
            </>
          )}
        </section>
      )}
      <InvoiceView inv={data} />
    </div>
  );
}

/** Paying Syltech's till/paybill from the M-Pesa menu: what to press, then wait (up to 30 minutes). */
function DirectSteps({ d, phone, onCancel }: { d: Direct; phone: string; onCancel: () => void }) {
  const till = d.kind === "till";
  const rows: [string, string, boolean][] = [
    ["Go to", `M-Pesa → Lipa na M-Pesa → ${till ? "Buy Goods and Services" : "Pay Bill"}`, false],
    [till ? "Till number" : "Business number", d.number, true],
    ...(till ? [] : [["Account number", d.account, true] as [string, string, boolean]]),
    ["Amount", String(Number(d.amount)), true],
  ];
  return (
    <div className="flex flex-col gap-3" aria-live="polite">
      <p className="text-sm text-ink-2">From <span className="font-mono text-ink">{phone}</span>:</p>
      <dl className="flex max-w-lg flex-col divide-y divide-line rounded-lg border border-line bg-page">
        {rows.map(([k, v, copy]) => (
          <div key={k} className="flex items-center gap-3 px-4 py-2.5">
            <dt className="w-36 shrink-0 text-sm text-muted">{k}</dt>
            <dd className={cx("min-w-0 flex-1", copy ? "font-mono text-base font-medium text-ink" : "text-sm text-ink")}>{v}</dd>
            {copy && <CopyBtn text={v} label={k} />}
          </div>
        ))}
      </dl>
      <p className="inline-flex items-center gap-2 text-sm text-ink-2">
        <span className="size-4 animate-spin rounded-full border-2 border-led-amber border-r-transparent" />
        Waiting for your payment. The invoice updates by itself when it arrives (pay within 30 minutes).
      </p>
      <div><Button variant="ghost" className="h-9" onClick={onCancel}>Pay another way</Button></div>
    </div>
  );
}

function CopyBtn({ text, label }: { text: string; label: string }) {
  const [done, setDone] = useState(false);
  return (
    <button type="button" aria-label={`Copy ${label}`} className="text-ink-2 hover:text-ink"
      onClick={() => navigator.clipboard?.writeText(text).then(() => { setDone(true); setTimeout(() => setDone(false), 1500); }).catch(() => {})}>
      {done ? <Check size={15} className="text-led-green" /> : <Copy size={15} />}
    </button>
  );
}

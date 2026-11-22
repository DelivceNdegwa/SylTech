"use client";

import Link from "next/link";
import { use, useState } from "react";
import { ArrowLeft, Smartphone } from "lucide-react";

import { InvoiceView } from "@/components/invoice-view";
import { Alert, Button, Spinner, TextField } from "@/components/ui";
import { api, ApiError, money } from "@/lib/api";
import type { InvoiceDetail } from "@/lib/billing";
import { forget, usePoll } from "@/lib/routers";
import { useSession } from "@/lib/session";
import { phoneLocal } from "@/lib/subscribers";

type Tx = { id: string; status: "queued" | "prompted" | "paid" | "failed"; failure_reason: string; charged_amount: string | null; test_mode: boolean };

export default function IspInvoicePage({ params }: { params: Promise<{ id: string }> }) {
  const { id } = use(params);
  const { user, isp } = useSession();
  const { data, error, refresh } = usePoll(() => api<InvoiceDetail>(`/isp/billing/invoices/${id}`), 30000, [id], `invoice:${id}`);
  const [phone, setPhone] = useState(user.phone ? phoneLocal(user.phone) : "");
  const [tx, setTx] = useState<Tx | null>(null);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const canPay = ["owner", "admin", "finance"].includes(isp?.role ?? "");

  function follow(txId: string, n = 0) {
    setTimeout(async () => {
      try {
        const t = await api<Tx>(`/isp/billing/payments/${txId}`);
        setTx(t);
        if (t.status === "paid" || t.status === "failed") { forget("isp-billing"); refresh(); return; }
      } catch { /* keep trying */ }
      if (n < 60) follow(txId, n + 1);
    }, n < 20 ? 2000 : 4000);
  }
  async function pay() {
    setBusy(true);
    setErr("");
    try {
      const t = await api<Tx>(`/isp/billing/invoices/${id}/pay`, { method: "POST", body: { phone } });
      setTx(t);
      follow(t.id);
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
  return (
    <div className="flex flex-col gap-4">
      <Link href="/settings/billing" className="inline-flex items-center gap-1.5 text-sm text-ink-2 hover:text-ink"><ArrowLeft size={15} /> Billing</Link>
      {open && canPay && (
        <section className="panel flex flex-col gap-3 px-6 py-5">
          <h3 className="font-medium text-ink">Pay {money(data.balance, data.currency)} by M-Pesa</h3>
          {early && <p className="-mt-1 text-sm text-ink-2">Paying this month&rsquo;s bill so far ends your free trial. Anything more this month is added to the final bill.</p>}
          {err && <Alert>{err}</Alert>}
          {tx && tx.status !== "failed" ? (
            <p className="text-sm" aria-live="polite">
              {tx.status === "paid" ? <span className="text-led-green">Paid. Thank you.{early && <> <button className="underline underline-offset-4" onClick={() => window.location.assign("/overview")}>Open your dashboard</button></>}</span> : <span className="text-ink-2">{tx.status === "prompted" ? "Enter your M-Pesa PIN on your phone…" : "Sending the prompt…"}</span>}
              {tx.test_mode && <span className="ml-2 text-led-amber">(test mode: KES {Number(tx.charged_amount)})</span>}
            </p>
          ) : (
            <div className="flex flex-wrap items-end gap-3">
              <TextField label="M-Pesa number" type="tel" className="w-60" value={phone} onChange={(e) => setPhone(e.target.value)} />
              <Button loading={busy} disabled={phone.replace(/\D/g, "").length < 9} onClick={pay}><Smartphone size={15} /> Send prompt</Button>
              {tx?.status === "failed" && <p className="w-full text-sm text-danger-ink">{tx.failure_reason}</p>}
            </div>
          )}
        </section>
      )}
      <InvoiceView inv={data} />
    </div>
  );
}

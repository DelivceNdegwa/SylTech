"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import { Check, Copy } from "lucide-react";

import { api, ApiError } from "@/lib/api";

type Urls = { shortcode: string; kind: string; confirmation_url: string; validation_url: string; stk_callback_note: string; c2b_registered_at: string | null; c2b_error: string };

export const MPESA_GUIDE = "/guides/m-pesa-stk-push-and-paybill-setup";

function CopyRow({ label, value }: { label: string; value: string }) {
  const [done, setDone] = useState(false);
  return (
    <div className="flex flex-col gap-1">
      <span className="text-xs text-muted">{label}</span>
      <div className="flex items-center gap-2">
        <code className="min-w-0 flex-1 truncate rounded-md border border-line bg-page px-2.5 py-2 font-mono text-xs text-ink" title={value}>{value}</code>
        <button type="button" aria-label={`Copy ${label}`} onClick={() => { void navigator.clipboard.writeText(value).then(() => { setDone(true); setTimeout(() => setDone(false), 1500); }); }}
          className="grid size-9 shrink-0 place-items-center rounded-md border border-line-strong text-ink-2 hover:text-ink">
          {done ? <Check size={15} /> : <Copy size={15} />}
        </button>
      </div>
    </div>
  );
}

/**
 * The ISP's own M-Pesa callback addresses (made for their paybill/till), to paste into the Daraja portal or send
 * to Safaricom when going live. STK push needs nothing registered.
 */
export function SafaricomUrls() {
  const [u, setU] = useState<Urls | null>(null);
  const [missing, setMissing] = useState("");
  useEffect(() => {
    api<Urls>("/isp/payments/safaricom-urls").then(setU)
      .catch((e) => setMissing(e instanceof ApiError ? e.message : "Couldn't load your addresses."));
  }, []);
  return (
    <section className="panel mt-4 flex flex-col gap-4 px-5 py-4" data-tour="safaricom-urls" aria-labelledby="saf-h">
      <div>
        <h2 id="saf-h" className="font-medium">Your addresses for Safaricom</h2>
        <p className="mt-1 text-sm text-ink-2">
          Made for your {u ? `${u.kind} ${u.shortcode}` : "paybill or till"} only. If Safaricom asks for callback or confirmation URLs
          (going live on Daraja, or registering paybill payments by email), give them these.{" "}
          <Link href={MPESA_GUIDE} className="text-ink underline underline-offset-2">Step-by-step guide</Link>
        </p>
      </div>
      {missing ? <p className="text-sm text-muted">{missing}</p> : !u ? null : (
        <>
          <div className="grid gap-3">
            <CopyRow label="Confirmation URL (paybill / till payments)" value={u.confirmation_url} />
            <CopyRow label="Validation URL" value={u.validation_url} />
          </div>
          <p className="text-sm text-ink-2"><span className="text-ink">STK push (payment prompts):</span> {u.stk_callback_note}</p>
        </>
      )}
      <p className="border-t border-line pt-3 text-sm text-ink-2">
        Stuck with Safaricom or Daraja? <Link href="/tickets/syltech?new=payments&from=settings" className="text-ink underline underline-offset-2">Ask Syltech support</Link> and we&rsquo;ll help you finish it.
      </p>
    </section>
  );
}

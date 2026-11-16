"use client";

import { useEffect, useState } from "react";

import { Alert, Button, cx, SelectField, TextField } from "@/components/ui";
import { dev } from "../bench";

type Prompt = { id: string; provider: string; phone: string; amount: string; charged: string; reference: string;
  status: "queued" | "prompted" | "paid" | "failed"; failure_reason: string; created_at: string };

const ANSWERS: [string, string][] = [["pay", "Enter PIN and pay"], ["cancel", "Cancel"], ["wrong_pin", "Wrong PIN"], ["no_funds", "Not enough money"]];

/** Stands in for the customer's phone: M-Pesa prompts from demo providers arrive here to be answered. */
type Sms = { id: number; provider: string; to: string; body: string; purpose: string; created_at: string };

export default function PhonePage() {
  const [prompts, setPrompts] = useState<Prompt[] | null>(null);
  const [inbox, setInbox] = useState<Sms[]>([]);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState("");

  useEffect(() => {
    let alive = true;
    const load = () => {
      dev<Sms[]>("sms").then((m) => alive && setInbox(m)).catch(() => {});
      return dev<Prompt[]>("phone").then((p) => { if (alive) { setPrompts(p); setErr(""); } }).catch((e) => alive && setErr(e.message));
    };
    load();
    const t = setInterval(() => { if (!document.hidden) load(); }, 1500);
    return () => { alive = false; clearInterval(t); };
  }, []);

  async function answer(p: Prompt, a: string) {
    setBusy(p.id + a);
    try {
      const done = await dev<Prompt>(`phone/${p.id}`, { answer: a });
      setPrompts((ps) => ps?.map((x) => (x.id === done.id ? done : x)) ?? null);
    } catch (e) { setErr((e as Error).message); } finally { setBusy(""); }
  }

  const waiting = prompts?.filter((p) => p.status === "prompted" || p.status === "queued") ?? [];
  const past = prompts?.filter((p) => p.status === "paid" || p.status === "failed") ?? [];
  return (
    <>
      <h1 className="mt-3 text-3xl font-semibold tracking-tight">Test phone</h1>
      <p className="mt-2 text-ink-2">M-Pesa prompts from demo providers arrive here instead of a real phone. Answer one, and the hotspot page updates as it would after a real payment.</p>
      {err && <div className="mt-6"><Alert>{err}</Alert></div>}

      <section className="mt-6" aria-live="polite">
        {prompts && waiting.length === 0 && <p className="panel px-5 py-8 text-center text-ink-2">No prompts waiting. Pay on a demo provider&rsquo;s hotspot page and it appears here.</p>}
        {waiting.map((p) => (
          <article key={p.id} className="panel mb-2 px-5 py-5">
            <p className="label-mono">M-Pesa · {p.phone}</p>
            <p className="mt-2 text-lg">Pay <span className="font-semibold">KES {Number(p.charged).toLocaleString()}</span> to {p.provider} for {p.reference}?</p>
            {p.charged !== p.amount && <p className="mt-1 text-sm text-muted">Test mode: the package costs KES {Number(p.amount).toLocaleString()}.</p>}
            <div className="mt-4 flex flex-wrap gap-2">
              {ANSWERS.map(([a, label], i) => (
                <Button key={a} variant={i === 0 ? "primary" : "ghost"} disabled={!!busy} onClick={() => answer(p, a)} className="h-10 px-4">
                  {busy === p.id + a ? "…" : label}
                </Button>
              ))}
            </div>
          </article>
        ))}
      </section>

      <PayBill />

      <Mailbox />

      <section className="mt-8">
        <h2 className="text-sm font-medium text-ink-2">Messages</h2>
        <p className="text-xs text-muted">SMS sent by demo providers: receipts, reminders, broadcasts and alerts.</p>
        <ul className="mt-2 flex flex-col gap-2">
          {inbox.length === 0 && <li className="text-sm text-muted">None yet.</li>}
          {inbox.map((m) => (
            <li key={m.id} className="panel px-4 py-3 text-sm">
              <p className="label-mono">{m.provider} → {m.to} · {m.purpose} · {new Date(m.created_at).toLocaleTimeString("en-KE", { hour: "2-digit", minute: "2-digit" })}</p>
              <p className="mt-1 whitespace-pre-wrap">{m.body}</p>
            </li>
          ))}
        </ul>
      </section>

      {past.length > 0 && (
        <section className="mt-8">
          <h2 className="text-sm font-medium text-ink-2">Answered</h2>
          <ul className="mt-2 divide-y divide-line border-y border-line">
            {past.map((p) => (
              <li key={p.id} className="flex items-baseline justify-between gap-4 py-3 text-sm">
                <span className="min-w-0 truncate">{p.provider} · {p.reference} · KES {Number(p.amount).toLocaleString()}</span>
                <span className={cx("shrink-0 font-mono text-xs", p.status === "paid" ? "text-led-green" : "text-danger-ink")}>{p.status === "paid" ? "paid" : p.failure_reason || "failed"}</span>
              </li>
            ))}
          </ul>
        </section>
      )}
    </>
  );
}

/** "Lipa na M-Pesa → Paybill" from this phone: pays a demo provider's paybill with an account number, no prompt. */
function PayBill() {
  const [providers, setProviders] = useState<{ name: string; slug: string; demo: boolean }[]>([]);
  const [slug, setSlug] = useState("");
  const [account, setAccount] = useState("");
  const [amount, setAmount] = useState("");
  const [busy, setBusy] = useState(false);
  const [out, setOut] = useState<{ receipt: string; paybill: string; matched: boolean; renewed: number; credit_after: string } | null>(null);
  const [err, setErr] = useState("");
  useEffect(() => {
    dev<{ name: string; slug: string; demo: boolean }[]>("providers").then((p) => {
      const demos = p.filter((x) => x.demo);
      setProviders(demos);
      setSlug((s) => s || demos[0]?.slug || "");
    }).catch(() => {});
  }, []);
  async function pay(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true); setErr(""); setOut(null);
    try { setOut(await dev("paybill", { slug, account: account.trim(), amount: Number(amount) })); }
    catch (e2) { setErr((e2 as Error).message); } finally { setBusy(false); }
  }
  return (
    <section className="mt-8">
      <h2 className="text-sm font-medium text-ink-2">Pay bill (no prompt)</h2>
      <form onSubmit={pay} className="panel mt-2 flex flex-col gap-4 px-5 py-5">
        <p className="text-sm text-ink-2">Like Lipa na M-Pesa → Paybill → business number → account → amount. Use a home customer&rsquo;s PPPoE username as the account, or anything else to see an unmatched payment.</p>
        {err && <Alert>{err}</Alert>}
        <div className="grid gap-4 sm:grid-cols-3">
          <SelectField label="Business" value={slug} onChange={(e) => setSlug(e.target.value)}>
            {providers.map((p) => <option key={p.slug} value={p.slug}>{p.name}</option>)}
          </SelectField>
          <TextField label="Account number" value={account} onChange={(e) => setAccount(e.target.value)} placeholder="e.g. home3" />
          <TextField label="Amount (KES)" inputMode="numeric" value={amount} onChange={(e) => setAmount(e.target.value.replace(/\D/g, ""))} />
        </div>
        <div className="flex flex-wrap items-center gap-3">
          <Button type="submit" loading={busy} disabled={!slug || !amount}>Send money</Button>
          {out && (
            <span className="text-sm text-ink-2" aria-live="polite">
              {out.receipt} confirmed to paybill {out.paybill}. {out.matched
                ? `${out.renewed ? `Renewed ${out.renewed}×` : "Added to credit"}; credit now KES ${Number(out.credit_after).toLocaleString()}.`
                : "No customer has that account: it waits under Payments → Needs a customer."}
            </span>
          )}
        </div>
      </form>
    </section>
  );
}

/** Development has no mail server: every email is recorded and shown here (links work). */
function Mailbox() {
  type Mail = { id: number; to: string; subject: string; text: string; kind: string; status: string; created_at: string };
  const [mail, setMail] = useState<Mail[]>([]);
  const [open, setOpen] = useState<number | null>(null);
  useEffect(() => {
    let alive = true;
    const load = () => dev<Mail[]>("mail").then((m) => alive && setMail(m)).catch(() => {});
    load();
    const t = setInterval(() => { if (!document.hidden) load(); }, 3000);
    return () => { alive = false; clearInterval(t); };
  }, []);
  const linkify = (line: string) => line.split(/(https?:\/\/\S+)/g).map((part, i) =>
    /^https?:\/\//.test(part) ? <a key={i} href={part} className="break-all text-ink underline underline-offset-4">{part}</a> : part);
  return (
    <section className="mt-8">
      <h2 className="text-sm font-medium text-ink-2">Email</h2>
      {mail.length === 0 ? <p className="panel mt-2 px-5 py-6 text-center text-sm text-muted">No emails yet. Invite staff, use &ldquo;Forgot password&rdquo;, or wait for an alert.</p> : (
        <ul className="panel mt-2 divide-y divide-line">
          {mail.map((m) => (
            <li key={m.id} className="px-5 py-3">
              <button className="w-full text-left" onClick={() => setOpen(open === m.id ? null : m.id)} aria-expanded={open === m.id}>
                <span className="flex items-baseline justify-between gap-3">
                  <span className="truncate font-medium text-ink">{m.subject}</span>
                  <span className="shrink-0 text-xs text-muted">{new Date(m.created_at).toLocaleTimeString()}</span>
                </span>
                <span className="block truncate text-xs text-muted">to {m.to} · {m.kind}{m.status !== "sent" ? ` · ${m.status}` : ""}</span>
              </button>
              {open === m.id && <pre className="mt-2 whitespace-pre-wrap font-sans text-sm text-ink-2">{m.text.split("\n").map((l, i) => <span key={i}>{linkify(l)}{"\n"}</span>)}</pre>}
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

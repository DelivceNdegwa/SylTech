"use client";

import Link from "next/link";
import { useEffect, useState, type FormEvent } from "react";
import { Ban, Download, Plus, Ticket } from "lucide-react";

import { DownloadCsv } from "@/components/download-csv";
import { DetourLink } from "@/components/detour-banner";
import { Alert, Button, EmptyState, PageHeader, SelectField, Spinner, TextField } from "@/components/ui";
import { api, ApiError, money } from "@/lib/api";
import { takeReturn } from "@/lib/detour";
import { type PackageList, validity } from "@/lib/packages";
import { usePoll } from "@/lib/routers";
import { useSession } from "@/lib/session";
import { fmtDate } from "@/lib/subscribers";

type Batch = {
  id: string; name: string; purpose: "sale" | "cash" | "mpesa_issue" | "goodwill"; unit_price: string | null; issued_to: string; note: string; package: { id: string; name: string; kind: string; price: string }; count: number;
  used: number; unused: number; void: number; valid_until: string | null; created_at: string; created_by: string;
};
type Codes = { items: { code: string; status: string; used_at: string | null; used_by: string }[]; total: number };

export default function VouchersPage() {
  const { isp } = useSession();
  const enabled = !!isp?.addons.vouchers;
  const canMake = ["owner", "admin"].includes(isp?.role ?? "");
  const { data, error, refresh } = usePoll(() => api<Batch[]>("/vouchers/batches"), 30000, [], "voucher-batches");
  const [making, setMaking] = useState(false);
  const [issuing, setIssuing] = useState(false);
  const [open, setOpen] = useState<string | null>(null);
  const [restore, setRestore] = useState<Draft | null>(null);
  // Back from making a package for a voucher: reopen the form with it chosen.
  useEffect(() => {
    const back = takeReturn<Draft>();
    if (!back.draft) return;
    setRestore({ ...back.draft, pkg: back.made("package") ?? back.draft.pkg });
    if (back.draft.form === "issue") setIssuing(true); else setMaking(true);
  }, []);
  const canIssue = ["owner", "admin", "support"].includes(isp?.role ?? "");

  if (!enabled) {
    return (
      <>
        <PageHeader title="Vouchers" />
        <EmptyState icon={<Ticket size={22} />} title="Vouchers are switched off"
          body="Vouchers are prepaid codes you print and sell in shops. Customers type the code on the hotspot page instead of paying by M-Pesa."
          action={canMake ? <Link href="/settings" className="inline-flex h-10 items-center rounded-lg bg-teal px-4 text-[0.9rem] font-semibold text-teal-ink">Switch on in Settings</Link> : undefined} />
      </>
    );
  }
  return (
    <>
      <PageHeader title="Vouchers" description="Prepaid codes for a package. Print them, sell them, and customers type the code on your hotspot page."
        actions={
          <>
            <DownloadCsv table="vouchers" label="Download codes" className="h-10" />
            {canIssue && !issuing && <Button data-tour="voucher-issue" variant="secondary" onClick={() => { setIssuing(true); setMaking(false); }}><Ticket size={16} /> Issue one voucher</Button>}
            {canMake && !making && <Button data-tour="voucher-make" onClick={() => { setMaking(true); setIssuing(false); }}><Plus size={17} /> Make vouchers</Button>}
          </>
        } />
      {issuing && <IssueOne initial={restore?.form === "issue" ? restore : null} onDone={refresh} onClose={() => setIssuing(false)} />}
      {making && <MakeBatch initial={restore?.form === "batch" ? restore : null} onDone={() => { setMaking(false); refresh(); }} onCancel={() => setMaking(false)} />}
      {error instanceof ApiError && <Alert>{error.message}</Alert>}
      {!data ? <Spinner label="Loading vouchers" /> : data.length === 0 && !making ? (
        <EmptyState icon={<Ticket size={22} />} title="No vouchers yet" body="Make a batch for one of your packages, e.g. 100 one-hour codes."
          action={canMake ? <Button onClick={() => setMaking(true)}><Plus size={17} /> Make vouchers</Button> : undefined} />
      ) : (
        <ul className="flex flex-col gap-2">
          {data.map((b) => (
            <li key={b.id} className="panel">
              <div className="flex flex-wrap items-center gap-x-6 gap-y-2 px-5 py-4">
                <div className="min-w-0 flex-1">
                  <p className="font-medium text-ink">
                    {b.name}
                    {b.purpose !== "sale" && <span className="ml-2 rounded border border-line-strong px-1.5 py-0.5 align-middle text-[11px] font-normal text-ink-2">{PURPOSE[b.purpose]}</span>}
                  </p>
                  <p className="text-sm text-muted">
                    {b.package.name} · {b.purpose === "sale" ? `${money(b.package.price)} each` : `${money(b.unit_price ?? 0)} taken`} · {fmtDate(b.created_at)}{b.created_by ? ` by ${b.created_by}` : ""}{b.valid_until ? ` · use by ${fmtDate(b.valid_until)}` : ""}
                  </p>
                  {b.note && <p className="text-xs text-ink-2">{b.note}</p>}
                </div>
                <div className="w-48">
                  <div className="flex justify-between text-xs text-muted"><span>{b.used} used</span><span>{b.unused} left</span></div>
                  <div className="mt-1 flex h-1.5 overflow-hidden rounded-full bg-line-strong" aria-label={`${b.used} of ${b.count} used`}>
                    <div className="bg-teal" style={{ width: `${(b.used / b.count) * 100}%` }} />
                    <div className="bg-led-red/50" style={{ width: `${(b.void / b.count) * 100}%` }} />
                  </div>
                </div>
                <div className="flex gap-1">
                  <Button variant="ghost" className="h-8 px-2.5" onClick={() => setOpen(open === b.id ? null : b.id)}>{open === b.id ? "Hide codes" : "Codes"}</Button>
                  {canMake && <a href={`/api/v1/vouchers/batches/${b.id}/codes.csv`} className="inline-flex h-8 items-center gap-1.5 rounded-lg px-2.5 text-sm text-ink-2 hover:bg-surface-2 hover:text-ink"><Download size={14} /> CSV</a>}
                  {canMake && b.unused > 0 && <VoidButton batch={b} onDone={refresh} />}
                </div>
              </div>
              {open === b.id && <CodeList batchId={b.id} />}
            </li>
          ))}
        </ul>
      )}
    </>
  );
}

const PURPOSE = { sale: "Cards to sell", cash: "Paid in cash", mpesa_issue: "M-Pesa problem", goodwill: "Goodwill" } as const;

/** One code for one customer: paid cash, M-Pesa didn't go through, or goodwill. Shown once, big, to pass on. */
function IssueOne({ initial, onDone, onClose }: { initial: Draft | null; onDone: () => void; onClose: () => void }) {
  const { data: packages } = usePoll(() => api<PackageList>("/packages"), 120000, [], "packages");
  const [pkg, setPkg] = useState(initial?.pkg ?? "");
  const [purpose, setPurpose] = useState<"cash" | "mpesa_issue" | "goodwill">(initial?.purpose ?? "cash");
  const [amount, setAmount] = useState(initial?.amount ?? "");
  const [who, setWho] = useState(initial?.who ?? "");
  const [note, setNote] = useState(initial?.note ?? "");
  const [until, setUntil] = useState(initial?.until ?? "");
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const [code, setCode] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);
  const options = (packages?.items ?? []).filter((p) => p.is_active);
  const chosen = options.find((p) => p.id === pkg);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setErr("");
    try {
      const r = await api<{ code: string }>("/vouchers/issue", { method: "POST", body: {
        package_id: pkg, purpose, amount_received: purpose === "cash" && amount ? amount : null, issued_to: who, note,
        valid_until: until ? new Date(`${until}:00+03:00`).toISOString() : null } });
      setCode(r.code);
      onDone();
    } catch (e2) {
      setErr(e2 instanceof ApiError ? e2.message : "Couldn't reach Syltech.");
    } finally {
      setBusy(false);
    }
  }

  if (code) {
    const pretty = `${code.slice(0, 4)}-${code.slice(4)}`;
    const message = `Your ${chosen?.name ?? "internet"} voucher: ${pretty}. Connect to the Wi-Fi and enter it on the sign-in page.`;
    return (
      <section className="panel mb-4 flex flex-col items-center gap-3 px-6 py-6 text-center" aria-live="polite">
        <p className="label-mono">Voucher for {who || chosen?.name}</p>
        <p className="readout select-all text-4xl tracking-[0.15em] text-ink sm:text-5xl">{pretty}</p>
        <p className="max-w-md text-sm text-ink-2">Give this to the customer (SMS or WhatsApp). They type it on the hotspot sign-in page, or you can use it on their account under Subscribers. It works once.</p>
        <div className="flex flex-wrap justify-center gap-2">
          <Button variant="secondary" onClick={async () => { try { await navigator.clipboard.writeText(message); setCopied(true); } catch { /* blocked */ } }}>{copied ? "Copied" : "Copy message"}</Button>
          <Button onClick={() => { setCode(null); setCopied(false); setWho(""); setNote(""); setAmount(""); }}>Issue another</Button>
          <Button variant="ghost" onClick={onClose}>Done</Button>
        </div>
      </section>
    );
  }

  return (
    <form data-tour="issue-form" onSubmit={submit} className="panel mb-4 flex flex-col gap-4 px-6 py-5" noValidate>
      <div>
        <h2 className="font-medium text-ink">Issue one voucher</h2>
        <p className="text-sm text-muted">For a customer who paid in cash, whose M-Pesa payment didn&rsquo;t switch on, or as goodwill. They can use it even if they&rsquo;ve never connected before.</p>
      </div>
      {err && <Alert>{err}</Alert>}
      <div className="flex flex-wrap gap-2" role="radiogroup" aria-label="Why">
        {(["cash", "mpesa_issue", "goodwill"] as const).map((p) => (
          <button key={p} type="button" role="radio" aria-checked={purpose === p} onClick={() => setPurpose(p)}
            className={"h-9 rounded-full border px-3.5 text-sm " + (purpose === p ? "border-ink bg-ink text-page" : "border-line-strong text-ink-2 hover:text-ink")}>{PURPOSE[p]}</button>
        ))}
      </div>
      <div className="grid gap-4 sm:grid-cols-3">
        <SelectField label="Package" className="sm:col-span-2" value={pkg} onChange={(e) => setPkg(e.target.value)}>
          <option value="" disabled>Choose a package</option>
          {options.map((p) => <option key={p.id} value={p.id}>{p.kind === "hotspot" ? "Hotspot" : "PPPoE"} · {p.name} · {money(p.price)} · {validity(p)}</option>)}
        </SelectField>
        {purpose === "cash" ? (
          <TextField label="Cash received (KES)" inputMode="decimal" value={amount} placeholder={chosen ? String(Number(chosen.price)) : ""} onChange={(e) => setAmount(e.target.value)} />
        ) : (
          <div className="flex flex-col justify-end pb-3 text-sm text-muted">Recorded as KES 0{purpose === "mpesa_issue" ? " (the M-Pesa money is already counted)" : ""}.</div>
        )}
      </div>
      <DetourLink to="/packages/new?kind=hotspot" label="the voucher" className="-mt-2"
        draft={() => ({ form: "issue", pkg, purpose, amount, who, note, until })}>+ New package, then come back</DetourLink>
      <div className="grid gap-4 sm:grid-cols-3">
        <TextField label="For" placeholder="Name or phone" value={who} onChange={(e) => setWho(e.target.value)}
          hint="A phone number puts it in their account, ready to use." />
        <TextField label={purpose === "cash" ? "Note (optional)" : "What happened"} placeholder={purpose === "mpesa_issue" ? "e.g. Paid QKX12AB, not activated" : ""}
          value={note} onChange={(e) => setNote(e.target.value)} />
        <TextField label="Use by (optional)" type="datetime-local" value={until} onChange={(e) => setUntil(e.target.value)} />
      </div>
      <div className="flex gap-2">
        <Button type="submit" loading={busy} disabled={!pkg || (purpose !== "cash" && !note.trim())}>Create code</Button>
        <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
      </div>
    </form>
  );
}

function MakeBatch({ initial, onDone, onCancel }: { initial: Draft | null; onDone: () => void; onCancel: () => void }) {
  const { data: packages } = usePoll(() => api<PackageList>("/packages"), 120000, [], "packages");
  const [pkg, setPkg] = useState(initial?.pkg ?? "");
  const [count, setCount] = useState(initial?.count ?? "50");
  const [name, setName] = useState(initial?.name ?? "");
  const [until, setUntil] = useState(initial?.until ?? "");
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const options = (packages?.items ?? []).filter((p) => p.is_active);
  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setErr("");
    try {
      await api("/vouchers/batches", { method: "POST", body: { package_id: pkg, count: Number(count), name, valid_until: until ? new Date(`${until}:00+03:00`).toISOString() : null } });
      onDone();
    } catch (e2) {
      setErr(e2 instanceof ApiError ? e2.message : "Couldn't reach Syltech.");
      setBusy(false);
    }
  }
  return (
    <form onSubmit={submit} className="panel mb-4 flex flex-col gap-4 px-6 py-5" noValidate>
      <h2 className="label-mono">New batch</h2>
      {err && <Alert>{err}</Alert>}
      <div className="grid gap-4 sm:grid-cols-4">
        <SelectField label="Package" className="sm:col-span-2" value={pkg} onChange={(e) => setPkg(e.target.value)}>
          <option value="" disabled>Choose a package</option>
          {options.map((p) => <option key={p.id} value={p.id}>{p.kind === "hotspot" ? "Hotspot" : "PPPoE"} · {p.name} · {money(p.price)} · {validity(p)}</option>)}
        </SelectField>
        <TextField label="Number of codes" inputMode="numeric" value={count} onChange={(e) => setCount(e.target.value.replace(/\D/g, ""))}
          hint="Each code gives one customer the package, once. Up to 1,000." />
        <TextField label="Use by (optional)" type="datetime-local" value={until} onChange={(e) => setUntil(e.target.value)}
          hint="Unused codes stop working after this. The package time starts when a code is used." />
      </div>
      <DetourLink to="/packages/new?kind=hotspot" label="the voucher batch" className="-mt-2"
        draft={() => ({ form: "batch", pkg, count, name, until })}>+ New package, then come back</DetourLink>
      <TextField label="Name" placeholder="e.g. Mama Njeri's shop, November" value={name} onChange={(e) => setName(e.target.value)} hint="Optional; helps you track who sells which cards." />
      <div className="flex gap-2">
        <Button type="submit" loading={busy} disabled={!pkg || !Number(count)}>Make {Number(count) || ""} codes</Button>
        <Button type="button" variant="ghost" onClick={onCancel}>Cancel</Button>
      </div>
    </form>
  );
}

function CodeList({ batchId }: { batchId: string }) {
  const { data } = usePoll(() => api<Codes>(`/vouchers/batches/${batchId}/codes?page_size=500`), 600000, [batchId]);
  if (!data) return <div className="border-t border-line px-5 py-4"><Spinner label="Loading codes" /></div>;
  return (
    <div className="border-t border-line px-5 py-4">
      <ul className="grid grid-cols-2 gap-1.5 sm:grid-cols-4 lg:grid-cols-6">
        {data.items.map((c) => (
          <li key={c.code} className={"rounded-md border px-2.5 py-1.5 text-center font-mono text-sm " + (c.status === "unused" ? "border-line-strong text-ink" : "border-line text-muted line-through")}
            title={c.status === "used" ? `Used ${fmtDate(c.used_at)}${c.used_by ? ` by ${c.used_by}` : ""}` : c.status}>
            {c.code.slice(0, 4)}-{c.code.slice(4)}
          </li>
        ))}
      </ul>
    </div>
  );
}

function VoidButton({ batch, onDone }: { batch: Batch; onDone: () => void }) {
  const [confirm, setConfirm] = useState(false);
  const [busy, setBusy] = useState(false);
  if (!confirm) return <Button variant="ghost" className="h-8 px-2.5" onClick={() => setConfirm(true)}><Ban size={14} /> Cancel unused</Button>;
  return (
    <span className="flex items-center gap-1">
      <Button variant="danger" className="h-8 px-2.5" loading={busy} onClick={async () => { setBusy(true); await api(`/vouchers/batches/${batch.id}/void`, { method: "POST" }); onDone(); }}>
        Cancel {batch.unused}
      </Button>
      <Button variant="ghost" className="h-8 px-2" onClick={() => setConfirm(false)}>Keep</Button>
    </span>
  );
}

type Draft = {
  form: "issue" | "batch"; pkg: string; until?: string;
  purpose?: "cash" | "mpesa_issue" | "goodwill"; amount?: string; who?: string; note?: string;
  count?: string; name?: string;
};

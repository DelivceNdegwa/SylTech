"use client";

import Link from "next/link";
import { useState, type FormEvent } from "react";
import { Ban, Download, Plus, Ticket } from "lucide-react";

import { Alert, Button, EmptyState, PageHeader, SelectField, Spinner, TextField } from "@/components/ui";
import { api, ApiError, money } from "@/lib/api";
import { type PackageList, validity } from "@/lib/packages";
import { usePoll } from "@/lib/routers";
import { useSession } from "@/lib/session";
import { fmtDate } from "@/lib/subscribers";

type Batch = {
  id: string; name: string; package: { id: string; name: string; kind: string; price: string }; count: number;
  used: number; unused: number; void: number; valid_until: string | null; created_at: string; created_by: string;
};
type Codes = { items: { code: string; status: string; used_at: string | null; used_by: string }[]; total: number };

export default function VouchersPage() {
  const { isp } = useSession();
  const enabled = !!isp?.addons.vouchers;
  const canMake = ["owner", "admin"].includes(isp?.role ?? "");
  const { data, error, refresh } = usePoll(() => api<Batch[]>("/vouchers/batches"), 30000, [], "voucher-batches");
  const [making, setMaking] = useState(false);
  const [open, setOpen] = useState<string | null>(null);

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
        actions={canMake && !making ? <Button onClick={() => setMaking(true)}><Plus size={17} /> Make vouchers</Button> : undefined} />
      {making && <MakeBatch onDone={() => { setMaking(false); refresh(); }} onCancel={() => setMaking(false)} />}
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
                  <p className="font-medium text-white">{b.name}</p>
                  <p className="text-sm text-muted">{b.package.name} · {money(b.package.price)} each · made {fmtDate(b.created_at)}{b.created_by ? ` by ${b.created_by}` : ""}{b.valid_until ? ` · valid until ${fmtDate(b.valid_until)}` : ""}</p>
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

function MakeBatch({ onDone, onCancel }: { onDone: () => void; onCancel: () => void }) {
  const { data: packages } = usePoll(() => api<PackageList>("/packages"), 120000, [], "packages");
  const [pkg, setPkg] = useState("");
  const [count, setCount] = useState("50");
  const [name, setName] = useState("");
  const [until, setUntil] = useState("");
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const options = (packages?.items ?? []).filter((p) => p.is_active);
  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setErr("");
    try {
      await api("/vouchers/batches", { method: "POST", body: { package_id: pkg, count: Number(count), name, valid_until: until ? new Date(`${until}T23:59:59+03:00`).toISOString() : null } });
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
        <TextField label="How many" inputMode="numeric" value={count} onChange={(e) => setCount(e.target.value.replace(/\D/g, ""))} hint="Up to 1,000" />
        <TextField label="Valid until" type="date" value={until} onChange={(e) => setUntil(e.target.value)} hint="Optional" />
      </div>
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
          <li key={c.code} className={"rounded-md border px-2.5 py-1.5 text-center font-mono text-sm " + (c.status === "unused" ? "border-line-strong text-white" : "border-line text-muted line-through")}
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

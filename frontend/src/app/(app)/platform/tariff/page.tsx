"use client";

import { redirect } from "next/navigation";
import { useEffect, useState } from "react";
import { Plus, Trash2 } from "lucide-react";

import Link from "next/link";

import { Alert, Button, PageHeader, Spinner, TextField } from "@/components/ui";
import { api, ApiError, money, type Band, type Tariff } from "@/lib/api";
import { useSession } from "@/lib/session";

type Row = { up_to: string; fee: string; rate: string; open: boolean };

const toRows = (bands: Band[]): Row[] =>
  bands.map((b) => ({
    up_to: b.up_to?.toString() ?? "",
    fee: String(Number(b.monthly_fee)),
    rate: String(Number(b.per_subscriber)),
    open: b.up_to === null,
  }));

const feeFor = (r: Row, subscribers: number) => Number(r.fee || 0) + Number(r.rate || 0) * subscribers;

type Kind = "pppoe" | "hotspot";
const KIND_TEXT: Record<Kind, { tab: string; who: string }> = {
  pppoe: { tab: "PPPoE customers", who: "active PPPoE customers (service not expired)" },
  hotspot: { tab: "Hotspot users", who: "active hotspot users (devices that bought in the last 30 days)" },
};

export default function TariffPage() {
  const { user } = useSession();
  if (!user.is_platform_admin) redirect("/overview");
  return <Tabs />;
}

function Tabs() {
  const [all, setAll] = useState<Tariff | null>(null);
  const [kind, setKind] = useState<Kind | "addons">("pppoe");
  const [error, setError] = useState("");
  useEffect(() => {
    api<Tariff>("/platform/tariff").then(setAll).catch((e) => setError(e instanceof ApiError ? e.message : "Couldn't load the tariff."));
  }, []);
  if (!all) return error ? <Alert>{error}</Alert> : <Spinner label="Loading tariff" />;
  return (
    <div className="max-w-5xl">
      <PageHeader title="Tariff"
        description="What an ISP pays Syltech each month. There are two tariffs: one for PPPoE customers and one for hotspot users. An ISP pays both, each for its own count; a type with no active customers costs nothing." />
      <div role="tablist" aria-label="Tariff" className="mb-5 flex gap-1 border-b border-line">
        {([...(Object.keys(KIND_TEXT) as Kind[]), "addons"] as const).map((k) => (
          <button key={k} role="tab" aria-selected={kind === k} onClick={() => setKind(k)}
            className={"-mb-px border-b-2 px-4 py-2.5 text-sm transition-colors " + (kind === k ? "border-ink font-medium text-ink" : "border-transparent text-ink-2 hover:text-ink")}>
            {k === "addons" ? "Paid add-ons" : KIND_TEXT[k].tab}
          </button>
        ))}
      </div>
      {kind === "addons" ? <AddonRates /> : <Inner key={kind} kind={kind} saved={all[kind]} onSaved={setAll} />}
    </div>
  );
}

function Inner({ kind, saved, onSaved }: { kind: Kind; saved: Band[]; onSaved: (t: Tariff) => void }) {
  const [rows, setRows] = useState<Row[]>(toRows(saved));
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [saving, setSaving] = useState(false);

  // Each band starts one above the previous band's end.
  const starts = rows.map((_, i) => (i === 0 ? 0 : Number(rows[i - 1].up_to || 0) + 1));
  const last = rows[rows.length - 1];
  const problem = (() => {
    if (!rows.length) return "Add at least one band.";
    for (let i = 0; i < rows.length; i++) {
      const r = rows[i];
      if (r.fee.trim() === "" || Number(r.fee) < 0) return `Band ${i + 1}: enter a base fee of 0 or more.`;
      if (r.rate.trim() === "" || Number(r.rate) < 0) return `Band ${i + 1}: enter a per-subscriber rate of 0 or more.`;
      if (r.open) {
        if (i !== rows.length - 1) return "Only the last band can be “and above”.";
        continue;
      }
      if (!r.up_to || Number(r.up_to) < starts[i]) return `Band ${i + 1}: must end at ${starts[i]} or higher.`;
    }
    return "";
  })();
  const dirty = JSON.stringify(rows) !== JSON.stringify(toRows(saved));

  const update = (i: number, patch: Partial<Row>) => setRows((rs) => rs.map((r, j) => (j === i ? { ...r, ...patch } : r)));

  function addBand() {
    const prevEnd = last && !last.open ? Number(last.up_to || 0) : null;
    setRows((rs) => [
      ...rs.map((r, j) => (j === rs.length - 1 && r.open ? { ...r, open: false, up_to: String(starts[j] + 49) } : r)),
      { up_to: prevEnd !== null ? String(prevEnd + 50) : "", fee: last?.fee ?? "", rate: last?.rate ?? "0", open: false },
    ]);
  }

  async function save() {
    setSaving(true);
    setError("");
    setNotice("");
    try {
      const body = { kind, bands: rows.map((r) => ({ up_to: r.open ? null : Number(r.up_to), monthly_fee: Number(r.fee), per_subscriber: Number(r.rate) })) };
      const t = await api<Tariff>("/platform/tariff", { method: "PUT", body });
      onSaved(t);
      setNotice(`${KIND_TEXT[kind].tab} tariff saved. Every ISP's monthly fee now follows the new bands.`);
    } catch (e) {
      setError(e instanceof ApiError ? e.message : "Couldn't save the tariff.");
    } finally {
      setSaving(false);
    }
  }

  const currency = saved[0]?.currency ?? "KES";

  return (
    <div>
      <p className="mb-4 max-w-3xl text-sm text-ink-2">Priced by the number of {KIND_TEXT[kind].who}. If an ISP grows past the last band, the last band&rsquo;s fee applies until you add a higher one.</p>
      <div className="mb-4 flex flex-col gap-2" aria-live="polite">
        {notice && <Alert tone="teal">{notice}</Alert>}
        {error && <Alert>{error}</Alert>}
      </div>

      <section className="panel">
        <div className="overflow-x-auto">
        <div className="min-w-[760px]">
        <div className="grid grid-cols-[minmax(0,0.6fr)_minmax(0,1.2fr)_minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)_auto] items-center gap-3 border-b border-line px-5 py-3 label-mono">
          <span>From</span><span>To (subscribers)</span><span>Base fee ({currency})</span><span>Per subscriber</span><span>At band end</span><span className="w-9" />
        </div>
        <ul>
          {rows.map((r, i) => (
            <li key={i} className="grid grid-cols-[minmax(0,0.6fr)_minmax(0,1.2fr)_minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)_auto] items-center gap-3 border-b border-line px-5 py-3 last:border-0">
              <span className="font-mono text-ink-2">{starts[i].toLocaleString()}</span>
              <div className="flex flex-wrap items-center gap-2">
                {r.open ? (
                  <span className="font-mono text-ink">and above</span>
                ) : (
                  <input type="number" min={starts[i]} inputMode="numeric" aria-label={`Band ${i + 1}: up to how many subscribers`}
                    value={r.up_to} onChange={(e) => update(i, { up_to: e.target.value })}
                    className="h-10 w-28 rounded-lg border border-line-strong bg-page px-3 font-mono text-ink focus:border-teal focus:outline-none" />
                )}
                {i === rows.length - 1 && (
                  <label className="flex items-center gap-1.5 text-xs text-muted">
                    <input type="checkbox" checked={r.open} onChange={(e) => update(i, { open: e.target.checked })} />
                    and above
                  </label>
                )}
              </div>
              <input type="number" min={0} step="any" inputMode="decimal" aria-label={`Band ${i + 1}: base monthly fee`}
                value={r.fee} onChange={(e) => update(i, { fee: e.target.value })}
                className="h-10 w-full rounded-lg border border-line-strong bg-page px-3 font-mono text-ink focus:border-teal focus:outline-none" />
              <input type="number" min={0} step="any" inputMode="decimal" aria-label={`Band ${i + 1}: fee per subscriber`}
                value={r.rate} onChange={(e) => update(i, { rate: e.target.value })}
                className="h-10 w-full rounded-lg border border-line-strong bg-page px-3 font-mono text-ink focus:border-teal focus:outline-none" />
              <span className="font-mono text-sm text-ink-2" title="What an ISP at the top of this band pays">
                {r.open ? "—" : money(feeFor(r, Number(r.up_to || 0)), currency)}
              </span>
              <button type="button" onClick={() => setRows((rs) => rs.filter((_, j) => j !== i))} disabled={rows.length === 1}
                aria-label={`Remove band ${i + 1}`}
                className="grid size-9 place-items-center rounded-lg text-muted hover:bg-ink/5 hover:text-led-red disabled:opacity-30 disabled:hover:bg-transparent">
                <Trash2 size={16} />
              </button>
            </li>
          ))}
        </ul>
        </div>
        </div>
        <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line px-5 py-4">
          <button type="button" onClick={addBand}
            className="inline-flex items-center gap-1.5 text-sm text-ink-2 hover:text-ink">
            <Plus size={16} /> Add a band
          </button>
          <div className="flex items-center gap-3">
            {problem && <span className="text-sm text-led-amber">{problem}</span>}
            <Button onClick={save} loading={saving} disabled={!dirty || !!problem}>Save tariff</Button>
          </div>
        </div>
      </section>

      {!problem && rows.length > 0 && (
        <p className="mt-4 text-sm text-muted">
          Monthly fee = base fee + per-subscriber rate × subscribers. Use a rate of 0 for a flat band.
          Example: an ISP with {starts[rows.length - 1] + 25} subscribers pays{" "}
          <span className="font-mono text-ink">{money(feeFor(last, starts[rows.length - 1] + 25), currency)}</span> a month.
        </p>
      )}
    </div>
  );
}

/** Rates for add-ons billed on top of the tariff. ISPs see them before switching one on. */
function AddonRates() {
  const { user } = useSession();
  const canEdit = user.platform_access?.tariff === "write";
  const [fee, setFee] = useState<string | null>(null);
  const [saved, setSaved] = useState("");
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    api<{ staff_monthly_fee: string }>("/platform/addon-pricing").then((p) => { setFee(String(Number(p.staff_monthly_fee))); setSaved(String(Number(p.staff_monthly_fee))); })
      .catch((e) => setErr(e instanceof ApiError ? e.message : "Couldn't load the rates."));
  }, []);
  if (fee === null) return err ? <Alert>{err}</Alert> : <Spinner label="Loading" />;
  async function save() {
    setBusy(true); setErr("");
    try { const p = await api<{ staff_monthly_fee: string }>("/platform/addon-pricing", { method: "PUT", body: { staff_monthly_fee: fee || "0" } }); setSaved(String(Number(p.staff_monthly_fee))); }
    catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't save."); } finally { setBusy(false); }
  }
  return (
    <div className="flex max-w-2xl flex-col gap-4">
      <section className="panel px-6 py-5">
        <h2 className="font-medium text-ink">Team</h2>
        <p className="mt-1 text-sm text-ink-2">Per staff member (not the owner) per month, while the ISP has Team switched on. Applies to this month&rsquo;s invoices from now.</p>
        {err && <div className="mt-3"><Alert>{err}</Alert></div>}
        <div className="mt-4 flex flex-wrap items-end gap-3">
          <TextField label="KES per staff member per month" inputMode="decimal" className="w-64" disabled={!canEdit}
            value={fee} onChange={(e) => setFee(e.target.value.replace(/[^\d.]/g, ""))} />
          {canEdit && <Button className="mb-0.5" loading={busy} disabled={fee === saved || fee === ""} onClick={save}>Save rate</Button>}
        </div>
      </section>
      <section className="panel px-6 py-5">
        <h2 className="font-medium text-ink">SMS</h2>
        <p className="mt-1 text-sm text-ink-2">The fee per SMS unit is set with the SMS providers. <Link href="/platform/sms" className="underline underline-offset-4">Platform → SMS</Link></p>
      </section>
    </div>
  );
}

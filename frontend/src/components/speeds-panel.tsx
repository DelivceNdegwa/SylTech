"use client";

import { useState, type FormEvent } from "react";
import { Gauge, Pencil, Plus, Trash2 } from "lucide-react";

import { Alert, Button, EmptyState, Spinner, TextField } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { type Bandwidth, speed } from "@/lib/packages";
import { usePoll } from "@/lib/routers";

const toKbps = (mbps: string) => Math.round(Number(mbps) * 1000);
const toMbps = (kbps: number | null) => (kbps === null ? "" : String(+(kbps / 1000).toFixed(3)));

export function SpeedsPanel({ canEdit, onChanged }: { canEdit: boolean; onChanged?: () => void }) {
  const { data, error, refresh } = usePoll(() => api<Bandwidth[]>("/bandwidths"), 60000, [], "bandwidths");
  const [editing, setEditing] = useState<Bandwidth | "new" | null>(null);
  const [err, setErr] = useState("");

  async function remove(b: Bandwidth) {
    setErr("");
    try {
      await api(`/bandwidths/${b.id}`, { method: "DELETE" });
      refresh();
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : "Couldn't reach Syltech.");
    }
  }

  if (error instanceof ApiError) return <Alert>{error.message}</Alert>;
  if (!data) return <Spinner label="Loading speeds" />;

  return (
    <div className="flex flex-col gap-4">
      <p className="max-w-2xl text-ink-2">
        A speed is a download and upload limit you reuse across packages. Change a speed here and every package
        using it is updated on your routers.
      </p>
      {err && <Alert>{err}</Alert>}
      {editing && (
        <SpeedForm initial={editing === "new" ? null : editing}
          onDone={() => { setEditing(null); refresh(); onChanged?.(); }} onCancel={() => setEditing(null)} />
      )}
      {data.length === 0 && !editing ? (
        <EmptyState icon={<Gauge size={22} />} title="No speeds yet"
          body="Start with the speeds you sell, like 2 Mbps for hotspot and 5 or 10 Mbps for homes."
          action={canEdit ? <Button onClick={() => setEditing("new")}><Plus size={17} /> Add a speed</Button> : undefined} />
      ) : (
        <>
          <section className="panel overflow-x-auto">
            <table className="w-full min-w-[640px] text-left text-sm">
              <thead className="text-muted">
                <tr className="border-b border-line">
                  <th scope="col" className="px-5 py-3 font-medium">Name</th>
                  <th scope="col" className="px-5 py-3 font-medium">Download</th>
                  <th scope="col" className="px-5 py-3 font-medium">Upload</th>
                  <th scope="col" className="px-5 py-3 font-medium">Burst</th>
                  <th scope="col" className="px-5 py-3 font-medium">Used by</th>
                  {canEdit && <th scope="col" className="px-5 py-3"><span className="sr-only">Actions</span></th>}
                </tr>
              </thead>
              <tbody className="divide-y divide-line">
                {data.map((b) => (
                  <tr key={b.id}>
                    <td className="px-5 py-3.5 font-medium text-white">{b.name}
                      <div className="font-mono text-xs font-normal text-muted">{b.rate_limit}</div>
                    </td>
                    <td className="px-5 py-3.5 text-ink">{speed(b.download_kbps)}</td>
                    <td className="px-5 py-3.5 text-ink-2">{speed(b.upload_kbps)}</td>
                    <td className="px-5 py-3.5 text-ink-2">
                      {b.burst_download_kbps ? `${speed(b.burst_download_kbps)} for ${b.burst_seconds}s` : <span className="text-muted">Off</span>}
                    </td>
                    <td className="px-5 py-3.5 text-ink-2">{b.packages} package{b.packages === 1 ? "" : "s"}</td>
                    {canEdit && (
                      <td className="px-5 py-3.5 text-right">
                        <Button variant="ghost" className="h-8 px-2" onClick={() => setEditing(b)} aria-label={`Edit ${b.name}`}><Pencil size={15} /></Button>
                        <Button variant="ghost" className="h-8 px-2" onClick={() => remove(b)} disabled={b.packages > 0}
                          title={b.packages > 0 ? "In use by packages" : undefined} aria-label={`Delete ${b.name}`}><Trash2 size={15} /></Button>
                      </td>
                    )}
                  </tr>
                ))}
              </tbody>
            </table>
          </section>
          {canEdit && !editing && (
            <div><Button variant="secondary" onClick={() => setEditing("new")}><Plus size={17} /> Add a speed</Button></div>
          )}
        </>
      )}
    </div>
  );
}

/** `embedded`: rendered inside another form (HTML forbids nested forms), so it's a group, not a form. */
export function SpeedForm({ initial, onDone, onCancel, embedded }: { initial: Bandwidth | null; onDone: (b: Bandwidth) => void; onCancel: () => void; embedded?: boolean }) {
  const [name, setName] = useState(initial?.name ?? "");
  const [down, setDown] = useState(toMbps(initial?.download_kbps ?? null));
  const [up, setUp] = useState(toMbps(initial?.upload_kbps ?? null));
  const [burst, setBurst] = useState(!!initial?.burst_download_kbps);
  const [bDown, setBDown] = useState(toMbps(initial?.burst_download_kbps ?? null));
  const [bUp, setBUp] = useState(toMbps(initial?.burst_upload_kbps ?? null));
  const [bTime, setBTime] = useState(initial?.burst_seconds ? String(initial.burst_seconds) : "10");
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [formError, setFormError] = useState("");
  const [saving, setSaving] = useState(false);

  async function submit(e?: FormEvent) {
    e?.preventDefault();
    setErrors({});
    setFormError("");
    setSaving(true);
    const body = {
      name: name.trim() || `${down} Mbps`,
      download_kbps: toKbps(down),
      upload_kbps: toKbps(up),
      burst_download_kbps: burst ? toKbps(bDown) : null,
      burst_upload_kbps: burst ? toKbps(bUp) : null,
      burst_seconds: burst ? Number(bTime) : null,
    };
    try {
      const saved = await api<Bandwidth>(initial ? `/bandwidths/${initial.id}` : "/bandwidths", { method: initial ? "PUT" : "POST", body });
      onDone(saved);
    } catch (err) {
      if (err instanceof ApiError) {
        const f = err.fieldErrors();
        setErrors(f);
        if (!Object.keys(f).length || f.non_field) setFormError(f.non_field ?? err.message);
      } else setFormError("Couldn't reach Syltech.");
      setSaving(false);
    }
  }

  const Wrapper = (embedded ? "div" : "form") as "form";
  // Inside another form, Enter must save the speed, not submit the outer form.
  const keys = (e: React.KeyboardEvent) => {
    if (embedded && e.key === "Enter" && (e.target as HTMLElement).tagName === "INPUT") {
      e.preventDefault();
      e.stopPropagation();
      if (down && up) submit();
    }
  };

  return (
    <Wrapper onSubmit={submit} onKeyDown={keys} className="panel flex flex-col gap-5 px-5 py-5" noValidate={embedded ? undefined : true} role={embedded ? "group" : undefined} aria-label={embedded ? "New speed" : undefined}>
      <h3 className="label-mono">{initial ? `Edit ${initial.name}` : "New speed"}</h3>
      {formError && <Alert>{formError}</Alert>}
      <div className="grid gap-4 sm:grid-cols-3">
        <TextField label="Download (Mbps)" inputMode="decimal" required value={down} onChange={(e) => setDown(e.target.value)} error={errors.download_kbps} placeholder="5" autoFocus />
        <TextField label="Upload (Mbps)" inputMode="decimal" required value={up} onChange={(e) => setUp(e.target.value)} error={errors.upload_kbps} placeholder="2" />
        <TextField label="Name" value={name} onChange={(e) => setName(e.target.value)} error={errors.name}
          placeholder={down ? `${down} Mbps` : "e.g. Home 5 Mbps"} hint="Optional" />
      </div>
      <label className="flex items-center gap-2.5 text-sm text-ink">
        <input type="checkbox" checked={burst} onChange={(e) => setBurst(e.target.checked)} className="size-4 accent-white" />
        Burst: let pages load faster for a few seconds
      </label>
      {burst && (
        <div className="grid gap-4 sm:grid-cols-3">
          <TextField label="Burst download (Mbps)" inputMode="decimal" value={bDown} onChange={(e) => setBDown(e.target.value)} error={errors.burst_download_kbps} />
          <TextField label="Burst upload (Mbps)" inputMode="decimal" value={bUp} onChange={(e) => setBUp(e.target.value)} error={errors.burst_upload_kbps} />
          <TextField label="For (seconds)" inputMode="numeric" value={bTime} onChange={(e) => setBTime(e.target.value)} error={errors.burst_seconds} />
        </div>
      )}
      <div className="flex gap-2">
        <Button type={embedded ? "button" : "submit"} onClick={embedded ? () => submit() : undefined} loading={saving} disabled={!down || !up}>{initial ? "Save speed" : "Add speed"}</Button>
        <Button type="button" variant="ghost" onClick={onCancel}>Cancel</Button>
      </div>
    </Wrapper>
  );
}

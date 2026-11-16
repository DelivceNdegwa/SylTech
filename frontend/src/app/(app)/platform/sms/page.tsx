"use client";

import { useEffect, useState } from "react";
import { Check, Plus, Trash2, X } from "lucide-react";

import { Drawer } from "@/components/customer-tickets";
import { Alert, Button, cx, PageHeader, SelectField, Spinner, TextField } from "@/components/ui";
import { api, ApiError } from "@/lib/api";

type Field = { key: string; label: string };
type Provider = {
  id: string; name: string; website: string; method: "GET" | "POST"; url: string; body_format: "json" | "form" | "query";
  headers: Record<string, string>; params: Record<string, unknown>; secret_fields: Field[]; sender_label: string;
  phone_format: "254" | "+254" | "0"; success_path: string; success_values: string[]; message_id_path: string; error_path: string;
  notes: string; status: "draft" | "verified" | "disabled"; builtin: boolean; version: number; in_use: number;
  last_test_at: string | null; last_test_ok: boolean | null; last_test_message: string; last_test_version: number | null; verified_at: string | null;
};
type Draft = Omit<Provider, "id" | "status" | "builtin" | "version" | "in_use" | "last_test_at" | "last_test_ok" | "last_test_message" | "last_test_version" | "verified_at"> & { id?: string };
type TestResult = { ok: boolean; message: string; status?: number | null; response?: string; request?: { method?: string; url?: string; headers?: Record<string, string>; body?: string } };

const EMPTY: Draft = {
  name: "", website: "", method: "POST", url: "https://", body_format: "json", headers: {},
  params: { to: "{{to}}", message: "{{message}}", from: "{{sender}}" }, secret_fields: [{ key: "api_key", label: "API key" }],
  sender_label: "Sender ID", phone_format: "254", success_path: "", success_values: [], message_id_path: "", error_path: "", notes: "",
};
const STATUS = { draft: ["Draft", "bg-amber-soft text-warn-ink"], verified: ["Verified", "bg-teal-soft text-ink"], disabled: ["Switched off", "bg-surface-2 text-ink-2"] } as const;

export default function PlatformSms() {
  const [items, setItems] = useState<Provider[] | null>(null);
  const [editing, setEditing] = useState<Draft | null>(null);
  const [testing, setTesting] = useState<Provider | null>(null);
  const [err, setErr] = useState("");
  const reload = () => api<Provider[]>("/platform/sms/providers").then(setItems).catch((e) => setErr(e.message));
  useEffect(() => { reload(); }, []);

  async function status(p: Provider, s: Provider["status"]) {
    setErr("");
    try { await api(`/platform/sms/providers/${p.id}/status`, { method: "POST", body: { status: s } }); reload(); }
    catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't change it."); }
  }

  return (
    <div className="flex max-w-5xl flex-col gap-5">
      <PageHeader title="SMS" description="SMS companies ISPs can send through, described without code. A provider reaches ISPs only after a real test passes and you verify it."
        actions={<Button onClick={() => setEditing({ ...EMPTY })}><Plus size={15} /> Add a provider</Button>} />
      {err && <Alert>{err}</Alert>}
      <Pricing />
      <section className="panel overflow-hidden">
        {!items ? <div className="p-5"><Spinner /></div> : (
          <ul className="divide-y divide-line">
            {items.map((p) => {
              const tested = p.last_test_ok && p.last_test_version === p.version;
              return (
                <li key={p.id} className="flex flex-wrap items-center gap-x-4 gap-y-2 px-5 py-4">
                  <div className="min-w-0 flex-1">
                    <p className="flex flex-wrap items-center gap-2 font-medium">
                      {p.name}
                      <span className={cx("rounded-full px-2 py-0.5 text-xs font-medium", STATUS[p.status][1])}>{STATUS[p.status][0]}</span>
                      {p.builtin && <span className="text-xs text-muted">built in</span>}
                    </p>
                    <p className="truncate font-mono text-xs text-muted">{p.method} {p.url} · v{p.version}</p>
                    <p className="mt-0.5 text-xs text-ink-2">
                      {p.last_test_at ? `${tested ? "Test passed" : p.last_test_ok ? "Passed on an older version" : "Last test failed"}: ${p.last_test_message}` : "Not tested yet"}
                      {p.in_use ? ` · used by ${p.in_use} ISP${p.in_use === 1 ? "" : "s"}` : ""}
                    </p>
                  </div>
                  <div className="flex flex-wrap gap-1.5">
                    <Button variant="secondary" className="h-9" onClick={() => setTesting(p)}>Test</Button>
                    <Button variant="ghost" className="h-9" onClick={() => setEditing(p)}>Edit</Button>
                    {p.status !== "verified" && <Button className="h-9" disabled={!tested} title={tested ? "" : "Pass a test with this version first"} onClick={() => status(p, "verified")}><Check size={15} /> Verify</Button>}
                    {p.status === "verified" && <Button variant="ghost" className="h-9" onClick={() => status(p, "disabled")}>Switch off</Button>}
                    {p.status === "disabled" && <Button variant="ghost" className="h-9" onClick={() => status(p, "draft")}>Back to draft</Button>}
                  </div>
                </li>
              );
            })}
          </ul>
        )}
      </section>
      {editing && <Editor initial={editing} onClose={() => setEditing(null)} onSaved={() => { setEditing(null); reload(); }} />}
      {testing && <Tester p={testing} onClose={() => { setTesting(null); reload(); }} />}
    </div>
  );
}

function Pricing() {
  const [fee, setFee] = useState("");
  const [saved, setSaved] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => { api<{ fee_per_unit: string }>("/platform/sms/pricing").then((p) => { setFee(String(p.fee_per_unit)); setSaved(String(p.fee_per_unit)); }).catch(() => {}); }, []);
  async function save() {
    setBusy(true);
    try { const p = await api<{ fee_per_unit: string }>("/platform/sms/pricing", { method: "PUT", body: { fee_per_unit: fee || "0" } }); setFee(String(p.fee_per_unit)); setSaved(String(p.fee_per_unit)); } finally { setBusy(false); }
  }
  return (
    <section className="panel flex flex-wrap items-end gap-4 px-5 py-4">
      <div className="min-w-0 flex-1">
        <h2 className="font-medium">Syltech fee per SMS unit</h2>
        <p className="text-sm text-ink-2">Added to each ISP&rsquo;s monthly invoice for customer messages and broadcasts (160 characters = 1 unit). Alerts to ISPs and tests are free.</p>
      </div>
      <div className="w-32"><TextField label="KES per unit" inputMode="decimal" value={fee} onChange={(e) => setFee(e.target.value.replace(/[^\d.]/g, ""))} /></div>
      <Button variant="secondary" loading={busy} disabled={fee === saved} onClick={save}>Save</Button>
    </section>
  );
}

/* ---- editor ------------------------------------------------------------------------------------- */

function Pairs({ label, value, onChange, hint }: { label: string; value: Record<string, unknown>; onChange: (v: Record<string, string>) => void; hint?: string }) {
  const rows = Object.entries(value).map(([k, v]) => [k, typeof v === "string" ? v : JSON.stringify(v)] as [string, string]);
  const set = (next: [string, string][]) => onChange(Object.fromEntries(next.filter(([k]) => k !== "" || true)));
  return (
    <fieldset className="flex flex-col gap-1.5">
      <legend className="mb-1 text-sm font-medium">{label}</legend>
      {hint && <p className="-mt-1 mb-1 text-xs text-muted">{hint}</p>}
      {rows.map(([k, v], i) => (
        <div key={i} className="flex gap-1.5">
          <input aria-label={`${label} name`} value={k} onChange={(e) => set(rows.map((r, j) => (j === i ? [e.target.value, r[1]] : r)))} placeholder="name"
            className="h-9 w-40 rounded-md border border-line-strong bg-page px-2 font-mono text-xs text-ink" />
          <input aria-label={`${label} value`} value={v} onChange={(e) => set(rows.map((r, j) => (j === i ? [r[0], e.target.value] : r)))} placeholder="value or {{placeholder}}"
            className="h-9 min-w-0 flex-1 rounded-md border border-line-strong bg-page px-2 font-mono text-xs text-ink" />
          <button type="button" aria-label="Remove" onClick={() => set(rows.filter((_, j) => j !== i))} className="px-1.5 text-ink-2 hover:text-ink"><Trash2 size={14} /></button>
        </div>
      ))}
      <button type="button" onClick={() => set([...rows, ["", ""]])} className="w-fit text-xs text-ink-2 underline underline-offset-4 hover:text-ink">Add a row</button>
    </fieldset>
  );
}

function Editor({ initial, onClose, onSaved }: { initial: Draft; onClose: () => void; onSaved: () => void }) {
  const [d, setD] = useState<Draft>(initial);
  const [curl, setCurl] = useState("");
  const [busy, setBusy] = useState("");
  const [err, setErr] = useState("");
  const up = <K extends keyof Draft>(k: K, v: Draft[K]) => setD((x) => ({ ...x, [k]: v }));

  async function importCurl() {
    setBusy("curl"); setErr("");
    try {
      const out = await api<Partial<Draft>>("/platform/sms/parse-curl", { method: "POST", body: { command: curl } });
      setD((x) => ({ ...x, ...out }));
      setCurl("");
    } catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't read that command."); } finally { setBusy(""); }
  }
  async function save() {
    setBusy("save"); setErr("");
    const body = { ...d, success_values: d.success_values.filter(Boolean) };
    try {
      if (d.id) await api(`/platform/sms/providers/${d.id}`, { method: "PUT", body });
      else await api("/platform/sms/providers", { method: "POST", body });
      onSaved();
    } catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't save."); } finally { setBusy(""); }
  }

  return (
    <Drawer title={d.id ? `Edit ${initial.name}` : "Add a provider"} onClose={onClose}>
      <div className="flex flex-col gap-5">
        {d.id && <Alert tone="amber">Changing how requests are built sends a verified provider back to draft until it passes a new test.</Alert>}
        <section className="flex flex-col gap-2 rounded-lg bg-surface-2 p-3">
          <label htmlFor="curl" className="text-sm font-medium">Start from the provider&rsquo;s example</label>
          <textarea id="curl" value={curl} onChange={(e) => setCurl(e.target.value)} rows={4} placeholder={"curl -X POST https://api.example.com/sms \\\n  -H 'apiKey: KEY' -d 'to=254700000000&message=Hi'"}
            className="rounded-md border border-line-strong bg-page px-3 py-2 font-mono text-xs text-ink" />
          <p className="text-xs text-muted">Paste their curl example. Then swap the real values for {"{{to}}"}, {"{{message}}"}, {"{{sender}}"} and {"{{secret.<key>}}"}. Nothing pasted here is ever run.</p>
          <Button variant="secondary" className="h-9 w-fit" disabled={!curl.trim()} loading={busy === "curl"} onClick={importCurl}>Fill in from this</Button>
        </section>
        <div className="grid gap-3 sm:grid-cols-2">
          <TextField label="Name" value={d.name} onChange={(e) => up("name", e.target.value)} />
          <TextField label="Website" value={d.website} onChange={(e) => up("website", e.target.value)} placeholder="https://" />
        </div>
        <TextField label="Address (https)" value={d.url} onChange={(e) => up("url", e.target.value)} className="font-mono" />
        <div className="grid gap-3 sm:grid-cols-3">
          <SelectField label="Method" value={d.method} onChange={(e) => up("method", e.target.value as Draft["method"])}><option>POST</option><option>GET</option></SelectField>
          <SelectField label="Fields sent as" value={d.body_format} onChange={(e) => up("body_format", e.target.value as Draft["body_format"])}>
            <option value="json">JSON body</option><option value="form">Form body</option><option value="query">Query string</option>
          </SelectField>
          <SelectField label="Phone number as" value={d.phone_format} onChange={(e) => up("phone_format", e.target.value as Draft["phone_format"])}>
            <option value="254">2547XXXXXXXX</option><option value="+254">+2547XXXXXXXX</option><option value="0">07XXXXXXXX</option>
          </SelectField>
        </div>
        <fieldset className="flex flex-col gap-1.5">
          <legend className="mb-1 text-sm font-medium">What ISPs must enter</legend>
          <p className="-mt-1 mb-1 text-xs text-muted">Each becomes a field on the ISP&rsquo;s SMS settings, stored encrypted. Use it as {"{{secret.<key>}}"}.</p>
          {d.secret_fields.map((f, i) => (
            <div key={i} className="flex gap-1.5">
              <input aria-label="Key" value={f.key} onChange={(e) => up("secret_fields", d.secret_fields.map((x, j) => (j === i ? { ...x, key: e.target.value.toLowerCase().replace(/[^a-z0-9_]/g, "") } : x)))} placeholder="api_key"
                className="h-9 w-40 rounded-md border border-line-strong bg-page px-2 font-mono text-xs text-ink" />
              <input aria-label="Label" value={f.label} onChange={(e) => up("secret_fields", d.secret_fields.map((x, j) => (j === i ? { ...x, label: e.target.value } : x)))} placeholder="API key"
                className="h-9 min-w-0 flex-1 rounded-md border border-line-strong bg-page px-2 text-sm text-ink" />
              <button type="button" aria-label="Remove" onClick={() => up("secret_fields", d.secret_fields.filter((_, j) => j !== i))} className="px-1.5 text-ink-2 hover:text-ink"><Trash2 size={14} /></button>
            </div>
          ))}
          <button type="button" onClick={() => up("secret_fields", [...d.secret_fields, { key: "", label: "" }])} className="w-fit text-xs text-ink-2 underline underline-offset-4 hover:text-ink">Add a credential</button>
        </fieldset>
        <TextField label="What the sender is called" value={d.sender_label} onChange={(e) => up("sender_label", e.target.value)} hint="Shown to ISPs, e.g. Sender ID or Short code. Used as {{sender}}." />
        <Pairs label="Headers" value={d.headers} onChange={(v) => up("headers", v)} />
        <Pairs label="Fields" value={d.params} onChange={(v) => up("params", v)} hint="Must include {{to}} and {{message}}." />
        <fieldset className="grid gap-3 sm:grid-cols-2">
          <legend className="mb-2 text-sm font-medium">Reading the answer</legend>
          <TextField label="Success is at (path)" value={d.success_path} onChange={(e) => up("success_path", e.target.value)} placeholder="responses.0.respose-code" hint="Empty: any 2xx answer counts." />
          <TextField label="…and equals" value={d.success_values.join(", ")} onChange={(e) => up("success_values", e.target.value.split(",").map((x) => x.trim()))} placeholder="200, Success" />
          <TextField label="Message ID at" value={d.message_id_path} onChange={(e) => up("message_id_path", e.target.value)} placeholder="responses.0.messageid" />
          <TextField label="Error text at" value={d.error_path} onChange={(e) => up("error_path", e.target.value)} placeholder="responses.0.response-description" />
        </fieldset>
        <label className="flex flex-col gap-1.5 text-sm">
          <span className="font-medium">Notes for ISPs</span>
          <textarea value={d.notes} onChange={(e) => up("notes", e.target.value)} rows={2} maxLength={2000} className="rounded-lg border border-line-strong bg-page px-3 py-2 text-ink" />
        </label>
        {err && <Alert>{err}</Alert>}
        <div className="flex justify-end gap-2"><Button variant="ghost" onClick={onClose}>Cancel</Button><Button loading={busy === "save"} onClick={save}>Save</Button></div>
      </div>
    </Drawer>
  );
}

/* ---- tester ------------------------------------------------------------------------------------- */

function Tester({ p, onClose }: { p: Provider; onClose: () => void }) {
  const [secrets, setSecrets] = useState<Record<string, string>>({});
  const [sender, setSender] = useState("");
  const [to, setTo] = useState("");
  const [busy, setBusy] = useState(false);
  const [res, setRes] = useState<TestResult | null>(null);
  async function run() {
    setBusy(true); setRes(null);
    try { setRes(await api<TestResult>(`/platform/sms/providers/${p.id}/test`, { method: "POST", body: { secrets, sender, to } })); }
    catch (e) { setRes({ ok: false, message: e instanceof ApiError ? e.message : "The test couldn't run." }); } finally { setBusy(false); }
  }
  return (
    <Drawer title={`Test ${p.name}`} onClose={onClose}>
      <div className="flex flex-col gap-4">
        <p className="text-sm text-ink-2">Act as an ISP: use credentials from a real account. They&rsquo;re used for this one request and never saved.</p>
        {p.secret_fields.map((f) => <TextField key={f.key} label={f.label} type="password" autoComplete="off" value={secrets[f.key] ?? ""} onChange={(e) => setSecrets((s) => ({ ...s, [f.key]: e.target.value }))} />)}
        <TextField label={p.sender_label} value={sender} onChange={(e) => setSender(e.target.value)} />
        <TextField label="Send to" value={to} onChange={(e) => setTo(e.target.value)} placeholder="0712 345 678" />
        <Button loading={busy} disabled={to.replace(/\D/g, "").length < 9} onClick={run}>Send test SMS</Button>
        {res && (
          <div className="flex flex-col gap-3">
            <div className={cx("flex gap-2 rounded-lg px-3 py-2.5 text-sm", res.ok ? "bg-teal-soft text-ink" : "bg-red-soft text-danger-ink")}>
              {res.ok ? <Check size={16} className="mt-0.5 shrink-0" /> : <X size={16} className="mt-0.5 shrink-0" />}
              <span>{res.ok ? "Passed. " : "Failed. "}{res.message}{res.ok && " You can verify it now."}</span>
            </div>
            {res.request?.url && (
              <details className="text-xs"><summary className="cursor-pointer text-ink-2">Request sent (credentials hidden)</summary>
                <pre className="mt-2 overflow-x-auto whitespace-pre-wrap rounded-lg bg-surface-2 p-3 font-mono">{`${res.request.method} ${res.request.url}\n${Object.entries(res.request.headers ?? {}).map(([k, v]) => `${k}: ${v}`).join("\n")}\n\n${res.request.body ?? ""}`}</pre>
              </details>
            )}
            {res.response && (
              <details className="text-xs" open={!res.ok}><summary className="cursor-pointer text-ink-2">Provider&rsquo;s answer{res.status ? ` (${res.status})` : ""}</summary>
                <pre className="mt-2 overflow-x-auto whitespace-pre-wrap rounded-lg bg-surface-2 p-3 font-mono">{res.response}</pre>
              </details>
            )}
          </div>
        )}
      </div>
    </Drawer>
  );
}

"use client";

import Link from "next/link";
import { useEffect, useState, type FormEvent } from "react";
import { Check, RotateCcw, Send, X } from "lucide-react";

import { DownloadCsv } from "@/components/download-csv";
import { Alert, Button, cx, SectionIntro, SelectField, Spinner, TextField, Toggle } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { REPORT_KEY } from "@/lib/support";
import { useSession } from "@/lib/session";

type Provider = { id: string; name: string; website: string; secret_fields: { key: string; label: string }[]; sender_label: string; notes: string };
type Config = {
  provider_id: string | null; provider_name: string; secret_fields: { key: string; label: string }[]; secrets_set: string[];
  sender_label: string; sender_id: string; enabled: boolean; system_alerts: boolean; alert_phone: string; ready: boolean;
  sms_addon: boolean; last_test_at: string | null; last_test_ok: boolean | null; last_test_message: string;
};
type Tpl = { id: number | null; action: string; name: string; when: string; body: string; default_body: string; enabled: boolean; custom: boolean };
type Templates = { actions: Tpl[]; custom: Tpl[]; placeholders: Record<string, string> };
type Msg = { id: number; to: string; body: string; units: number; purpose: string; action: string; status: string; error: string; created_at: string; sent_at: string | null };
type Usage = { sent: number; failed: number; billable_units: number; fee_per_unit: string; fee: string; currency: string };

const TABS = [["config", "Configuration"], ["templates", "Messages"], ["sent", "Sent"]] as const;
type Tab = (typeof TABS)[number][0];

export default function SmsSettings() {
  const [tab, setTab] = useState<Tab>("config");
  return (
    <div className="flex flex-col gap-6">
      <div data-tour="sms-tabs" role="tablist" aria-label="SMS" className="inline-flex w-fit rounded-lg border border-line-strong bg-page p-1">
        {TABS.map(([k, label]) => (
          <button key={k} data-tour={`sms-tab-${k}`} role="tab" aria-selected={tab === k} onClick={() => setTab(k)}
            className={cx("h-8 rounded-md px-3.5 text-sm transition-colors", tab === k ? "bg-ink font-medium text-page" : "text-ink-2 hover:text-ink")}>{label}</button>
        ))}
      </div>
      {tab === "config" ? <Configuration /> : tab === "templates" ? <TemplatesTab /> : <Sent />}
    </div>
  );
}

/* ---- configuration ------------------------------------------------------------------------------- */

function Configuration() {
  const { isp } = useSession();
  const canEdit = !!isp && ["owner", "admin"].includes(isp.role);
  const [cfg, setCfg] = useState<Config | null>(null);
  const [providers, setProviders] = useState<Provider[] | null>(null);
  const [providerId, setProviderId] = useState("");
  const [secrets, setSecrets] = useState<Record<string, string>>({});
  const [sender, setSender] = useState("");
  const [enabled, setEnabled] = useState(true);
  const [alerts, setAlerts] = useState(true);
  const [alertPhone, setAlertPhone] = useState("");
  const [busy, setBusy] = useState("");
  const [err, setErr] = useState("");
  const [saved, setSaved] = useState(false);
  const [testTo, setTestTo] = useState("");
  const [test, setTest] = useState<{ ok: boolean; message: string } | null>(null);
  const [usage, setUsage] = useState<Usage | null>(null);

  function load(c: Config) {
    setCfg(c); setProviderId(c.provider_id ?? ""); setSender(c.sender_id); setEnabled(c.enabled);
    setAlerts(c.system_alerts); setAlertPhone(c.alert_phone); setSecrets({});
  }
  useEffect(() => {
    api<Config>("/isp/sms/config").then(load).catch((e) => setErr(e.message));
    api<Provider[]>("/isp/sms/providers").then(setProviders).catch(() => setProviders([]));
    api<Usage>("/isp/sms/usage").then(setUsage).catch(() => {});
  }, []);

  const chosen = providers?.find((p) => p.id === providerId);
  const switching = !!cfg && providerId !== (cfg.provider_id ?? "");
  const fields = chosen?.secret_fields ?? [];

  async function save(e: FormEvent) {
    e.preventDefault();
    setBusy("save"); setErr(""); setSaved(false);
    try {
      load(await api<Config>("/isp/sms/config", { method: "PUT", body: { provider_id: providerId || null, secrets, sender_id: sender, enabled, system_alerts: alerts, alert_phone: alertPhone } }));
      setSaved(true); setTest(null);
    } catch (e2) { setErr(e2 instanceof ApiError ? e2.message : "Couldn't save. Try again."); } finally { setBusy(""); }
  }

  async function runTest() {
    setBusy("test"); setTest(null);
    try {
      setTest(await api<{ ok: boolean; message: string }>("/isp/sms/config/test", { method: "POST", body: { to: testTo } }));
      setCfg(await api<Config>("/isp/sms/config"));
    } catch (e) { setTest({ ok: false, message: e instanceof ApiError ? e.message : "The test couldn't run." }); } finally { setBusy(""); }
  }

  if (!cfg || !providers) return err ? <Alert>{err}</Alert> : <Spinner />;
  return (
    <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_320px]">
      <form onSubmit={save} className="flex flex-col gap-6">
        {!cfg.sms_addon && (
          <Alert tone="amber">SMS is switched off for your business, so automatic messages and broadcasts won&rsquo;t go out. Switch it on in <Link href="/settings" className="underline underline-offset-4">General</Link>. Alerts to you still work once set up.</Alert>
        )}
        <section data-tour="sms-config" className="panel px-5 py-5">
          <SectionIntro title="Your SMS provider" body="Syltech sends your messages through your own account with an SMS company. Pick yours and enter the details from their dashboard." />
          {providers.length === 0 ? (
            <p className="text-sm text-ink-2">No providers are available yet. Syltech is setting them up; check back soon.</p>
          ) : (
            <div className="flex flex-col gap-4">
              <SelectField label="Provider" value={providerId} onChange={(e) => { setProviderId(e.target.value); setSecrets({}); }} disabled={!canEdit}>
                <option value="">Choose…</option>
                {providers.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
              </SelectField>
              {chosen?.notes && <p className="-mt-2 text-xs text-muted">{chosen.notes}</p>}
              {fields.map((f) => {
                const set = !switching && cfg.secrets_set.includes(f.key);
                return (
                  <TextField key={f.key} label={f.label} type="password" autoComplete="off" disabled={!canEdit}
                    value={secrets[f.key] ?? ""} onChange={(e) => setSecrets((s) => ({ ...s, [f.key]: e.target.value }))}
                    placeholder={set ? "Saved. Type to replace." : ""} hint={set ? "Stored encrypted. Syltech never shows it again." : undefined} />
                );
              })}
              {chosen && <TextField label={chosen.sender_label} value={sender} onChange={(e) => setSender(e.target.value)} maxLength={40} disabled={!canEdit}
                hint="Exactly as registered with your provider, e.g. MTAANI_WIFI." />}
            </div>
          )}
        </section>

        <section className="panel flex flex-col gap-5 px-5 py-5">
          <SectionIntro title="Sending" />
          <Toggle label="Send SMS" hint="Off: nothing goes out, not even alerts. Your settings are kept." checked={enabled} onChange={setEnabled} disabled={!canEdit} />
          <Toggle label="Alerts to me" hint="An SMS when a router has been down long enough to be critical, and when a broadcast has finished. Free: not counted on your bill."
            checked={alerts} onChange={setAlerts} disabled={!canEdit} />
          {alerts && <TextField label="Send alerts to" value={alertPhone} onChange={(e) => setAlertPhone(e.target.value)} placeholder="Your number (the owner's if empty)" maxLength={20} disabled={!canEdit} />}
        </section>

        {err && <Alert>{err}</Alert>}
        {canEdit && (
          <div className="flex items-center justify-end gap-3">
            {saved && <span className="inline-flex items-center gap-1.5 text-sm text-ink-2"><Check size={15} /> Saved</span>}
            <Button type="submit" loading={busy === "save"}>Save</Button>
          </div>
        )}
      </form>

      <aside className="flex flex-col gap-1.5">
        <section className="panel px-5 py-5">
          <h2 className="font-medium">Test it</h2>
          <p className="mt-1 text-sm text-ink-2">Send a real SMS with your saved details.</p>
          {cfg.last_test_at && !test && (
            <p className={cx("mt-3 text-sm", cfg.last_test_ok ? "text-ink-2" : "text-danger-ink")}>
              Last test {cfg.last_test_ok ? "worked" : "failed"}: {cfg.last_test_message}
            </p>
          )}
          <div className="mt-3 flex flex-col gap-2">
            <TextField label="Send to" value={testTo} onChange={(e) => setTestTo(e.target.value)} placeholder="0712 345 678" />
            <Button variant="secondary" onClick={runTest} loading={busy === "test"} disabled={!cfg.ready || testTo.replace(/\D/g, "").length < 9 || !canEdit}>
              <Send size={15} /> Send test
            </Button>
            {!cfg.ready && <p className="text-xs text-muted">Save a provider, every credential and a sender ID first.</p>}
          </div>
          {test && (
            <div className={cx("mt-3 flex gap-2 rounded-lg px-3 py-2.5 text-sm", test.ok ? "bg-teal-soft text-ink" : "bg-red-soft text-danger-ink")}>
              {test.ok ? <Check size={16} className="mt-0.5 shrink-0" /> : <X size={16} className="mt-0.5 shrink-0" />}
              <span>{test.ok ? "It works. " : "It didn't go through. "}{test.message}</span>
            </div>
          )}
          {((test && !test.ok) || (!test && cfg.last_test_at && cfg.last_test_ok === false)) && (
            <button className="mt-2 text-sm text-ink underline underline-offset-4" onClick={() => {
              const message = test?.message ?? cfg.last_test_message;
              try {
                sessionStorage.setItem(REPORT_KEY, JSON.stringify({
                  title: `SMS test fails with ${cfg.provider_name || "my provider"}`, category: "sms",
                  description: `The test SMS didn't go through: ${message}`,
                  context: { sms_test: { provider: cfg.provider_name, sender_id: cfg.sender_id, message, at: new Date().toISOString() } },
                }));
              } catch { /* storage blocked: they describe it themselves */ }
              window.location.href = "/tickets/syltech";
            }}>Report this to Syltech</button>
          )}
        </section>
        {usage && (
          <section className="panel px-5 py-5">
            <h2 className="font-medium">This month</h2>
            <dl className="mt-3 grid grid-cols-2 gap-y-1.5 text-sm">
              <dt className="text-ink-2">Sent</dt><dd className="text-right tabular-nums">{usage.sent}</dd>
              <dt className="text-ink-2">Failed</dt><dd className="text-right tabular-nums">{usage.failed}</dd>
              <dt className="text-ink-2">Billable units</dt><dd className="text-right tabular-nums">{usage.billable_units}</dd>
              <dt className="text-ink-2">Syltech fee</dt><dd className="text-right tabular-nums">KES {usage.fee}</dd>
            </dl>
            <p className="mt-3 text-xs text-muted">KES {usage.fee_per_unit} per SMS unit (160 characters), added to your monthly invoice. Your provider bills you separately for sending.</p>
          </section>
        )}
      </aside>
    </div>
  );
}

/* ---- templates ------------------------------------------------------------------------------------ */

function TemplatesTab() {
  const [data, setData] = useState<Templates | null>(null);
  const [err, setErr] = useState("");
  const [adding, setAdding] = useState(false);
  const reload = () => api<Templates>("/isp/sms/templates").then(setData).catch((e) => setErr(e.message));
  useEffect(() => { reload(); }, []);
  if (!data) return err ? <Alert>{err}</Alert> : <Spinner />;
  return (
    <div className="flex flex-col gap-6">
      <section>
        <SectionIntro title="Automatic messages" body="Sent by Syltech when something happens. Edit the wording or switch any of them off." />
        <div className="flex flex-col gap-1.5">{data.actions.map((t) => <TemplateCard key={t.action} t={t} placeholders={data.placeholders} onSaved={reload} />)}</div>
      </section>
      <section>
        <div className="flex items-end justify-between gap-3">
          <SectionIntro title="Your templates" body="Ready-made messages for broadcasts: offers, maintenance notices, holiday hours." />
          {!adding && <Button variant="secondary" className="mb-5" onClick={() => setAdding(true)}>New template</Button>}
        </div>
        <div className="flex flex-col gap-1.5">
          {adding && <TemplateCard t={{ id: null, action: "", name: "", when: "", body: "", default_body: "", enabled: true, custom: true }} placeholders={data.placeholders} onSaved={() => { setAdding(false); reload(); }} onCancel={() => setAdding(false)} />}
          {data.custom.map((t) => <TemplateCard key={t.id} t={t} placeholders={data.placeholders} onSaved={reload} />)}
          {!adding && data.custom.length === 0 && <p className="text-sm text-muted">None yet.</p>}
        </div>
      </section>
    </div>
  );
}

function segments(text: string) {
  // eslint-disable-next-line no-control-regex
  const gsm = /^[\x0A\x0D\x20-\x7E£¥èéùìòÇØøÅåΔ_ΦΓΛΩΠΨΣΘΞÆæßÉ¤¡ÄÖÑÜ§¿äöñüà€]*$/.test(text);
  const n = text.length;
  return gsm ? (n <= 160 ? 1 : Math.ceil(n / 153)) : (n <= 70 ? 1 : Math.ceil(n / 67));
}

function TemplateCard({ t, placeholders, onSaved, onCancel }: { t: Tpl; placeholders: Record<string, string>; onSaved: () => void; onCancel?: () => void }) {
  const [body, setBody] = useState(t.body);
  const [name, setName] = useState(t.name);
  const [enabled, setEnabled] = useState(t.enabled);
  const [editing, setEditing] = useState(t.id === null && t.custom);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const dirty = body !== t.body || enabled !== t.enabled || name !== t.name;

  async function save(nextEnabled = enabled) {
    setBusy(true); setErr("");
    try {
      if (!t.custom) await api(`/isp/sms/templates/action/${t.action}`, { method: "PUT", body: { body, enabled: nextEnabled } });
      else if (t.id === null) await api("/isp/sms/templates/custom", { method: "POST", body: { name, body } });
      else await api(`/isp/sms/templates/custom/${t.id}`, { method: "PUT", body: { name, body } });
      setEditing(false); onSaved();
    } catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't save."); } finally { setBusy(false); }
  }
  async function remove() {
    if (t.id === null) return onCancel?.();
    await api(`/isp/sms/templates/custom/${t.id}`, { method: "DELETE" }); onSaved();
  }

  return (
    <article className="panel px-5 py-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          {t.custom && editing ? <TextField label="Name" value={name} onChange={(e) => setName(e.target.value)} maxLength={60} /> : <h3 className="font-medium">{t.name}</h3>}
          {t.when && <p className="text-sm text-ink-2">{t.when}</p>}
        </div>
        {!t.custom && <Toggle label={enabled ? "On" : "Off"} checked={enabled} onChange={(v) => { setEnabled(v); if (!editing) save(v); }} />}
      </div>
      {editing ? (
        <div className="mt-3 flex flex-col gap-2">
          <textarea value={body} onChange={(e) => setBody(e.target.value)} rows={3} maxLength={640} aria-label="Message"
            className="rounded-lg border border-line-strong bg-page px-3 py-2 text-sm text-ink focus:border-ink/40 focus:outline-none" />
          <p className="text-xs text-muted">{body.length} characters · {segments(body)} SMS unit{segments(body) === 1 ? "" : "s"} (before names are filled in)</p>
          <div className="flex flex-wrap gap-1.5" aria-label="Insert a placeholder">
            {Object.entries(placeholders).map(([k, v]) => (
              <button key={k} type="button" title={v} onClick={() => setBody((b) => `${b}${b.endsWith(" ") || !b ? "" : " "}{{${k}}}`)}
                className="rounded-full border border-line px-2 py-0.5 font-mono text-xs text-ink-2 hover:border-line-strong hover:text-ink">{`{{${k}}}`}</button>
            ))}
          </div>
          {err && <Alert>{err}</Alert>}
          <div className="flex flex-wrap justify-end gap-2">
            {!t.custom && body !== t.default_body && <Button variant="ghost" className="h-9" onClick={() => setBody(t.default_body)}><RotateCcw size={14} /> Use the default</Button>}
            <Button variant="ghost" className="h-9" onClick={() => { if (t.id === null) onCancel?.(); else { setBody(t.body); setName(t.name); setEditing(false); } }}>Cancel</Button>
            <Button className="h-9" loading={busy} disabled={!dirty || !body.trim() || (t.custom && name.trim().length < 2)} onClick={() => save()}>Save</Button>
          </div>
        </div>
      ) : (
        <div className="mt-2 flex flex-wrap items-end justify-between gap-3">
          <p className="max-w-2xl whitespace-pre-wrap rounded-lg bg-surface-2 px-3 py-2 text-sm text-ink-2">{t.body}</p>
          <div className="flex gap-1">
            <Button variant="ghost" className="h-9" onClick={() => setEditing(true)}>Edit</Button>
            {t.custom && <Button variant="ghost" className="h-9" onClick={remove}>Delete</Button>}
          </div>
        </div>
      )}
    </article>
  );
}

/* ---- sent log ------------------------------------------------------------------------------------- */

const PURPOSE: Record<string, string> = { action: "Automatic", broadcast: "Broadcast", system: "Alert to you", test: "Test" };

function Sent() {
  const [items, setItems] = useState<Msg[] | null>(null);
  const [next, setNext] = useState<number | null>(null);
  const [busy, setBusy] = useState(false);
  useEffect(() => { api<{ items: Msg[]; next: number | null }>("/isp/sms/messages?limit=30").then((p) => { setItems(p.items); setNext(p.next); }).catch(() => setItems([])); }, []);
  async function more() {
    if (!next) return;
    setBusy(true);
    try { const p = await api<{ items: Msg[]; next: number | null }>(`/isp/sms/messages?limit=30&before=${next}`); setItems((x) => [...(x ?? []), ...p.items]); setNext(p.next); } finally { setBusy(false); }
  }
  if (!items) return <Spinner />;
  return (
    <section className="panel overflow-hidden">
      <div className="flex justify-end border-b border-line px-4 py-2.5"><DownloadCsv table="sms" /></div>
      <div className="overflow-x-auto">
        <table className="w-full min-w-[680px] text-sm">
          <thead><tr className="border-b border-line text-left text-xs text-muted">
            <th className="px-4 py-2 font-normal">To</th><th className="px-4 py-2 font-normal">Message</th><th className="px-4 py-2 font-normal">Kind</th>
            <th className="px-4 py-2 font-normal">Status</th><th className="px-4 py-2 font-normal">When</th></tr></thead>
          <tbody>
            {items.length === 0 && <tr><td colSpan={5} className="px-4 py-10 text-center text-muted">No messages yet.</td></tr>}
            {items.map((m) => (
              <tr key={m.id} className="border-b border-line align-top last:border-0">
                <td className="px-4 py-3 font-mono text-xs">{m.to}</td>
                <td className="max-w-md px-4 py-3 text-ink-2"><span className="line-clamp-2">{m.body}</span>{m.units > 1 && <span className="text-xs text-muted">{m.units} units</span>}</td>
                <td className="px-4 py-3 text-ink-2">{PURPOSE[m.purpose] ?? m.purpose}</td>
                <td className="px-4 py-3">{m.status === "sent" ? <span className="text-ink">Sent</span> : m.status === "failed" ? <span className="text-danger-ink" title={m.error}>Failed{m.error && <span className="block max-w-[220px] text-xs">{m.error}</span>}</span> : <span className="text-ink-2">Sending…</span>}</td>
                <td className="px-4 py-3 text-ink-2">{new Date(m.created_at).toLocaleString("en-KE", { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" })}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {next && <button onClick={more} disabled={busy} className="w-full border-t border-line py-2.5 text-sm text-ink-2 hover:text-ink">{busy ? "Loading…" : "Show more"}</button>}
    </section>
  );
}

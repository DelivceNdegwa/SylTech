"use client";

import { useState } from "react";
import { CalendarClock, KeyRound, RotateCw, ShieldCheck, Timer } from "lucide-react";

import { Alert, Button, cx, SectionIntro, Segmented, Spinner, TextField, Toggle } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { timeAgo, usePoll } from "@/lib/routers";

type Period = "off" | "daily" | "weekly" | "monthly";
type Security = {
  rotation_period: Period;
  rotation_time: string;
  last_rotation_at: string | null;
  next_rotation_at: string | null;
  owners_protected: number;
  retired_keys_waiting: number;
  destroyed_keys: number;
  grace_hours: number;
  recent: { owner_label: string; trigger: string; reencrypted: number; error: string; actor: string; at: string }[];
};

const fmt = (iso: string | null) =>
  iso ? new Date(iso).toLocaleString("en-KE", { timeZone: "Africa/Nairobi", weekday: "short", day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" }) : "–";

export default function PlatformSecurityPage() {
  const [fast, setFast] = useState(false);
  const { data, error, setData, refresh } = usePoll(() => api<Security>("/platform/security"), fast ? 3000 : 30000, [], "platform-security");
  if (error instanceof ApiError) return <Alert>{error.message}</Alert>;
  if (!data) return <Spinner label="Loading security settings" />;
  return (
    <div>
      <SectionIntro title="Key protection" body="How Syltech protects the payment keys ISPs (and Syltech) store here." />
      <Explainer data={data} />
      <Schedule key={data.rotation_period + data.rotation_time} data={data} onSaved={setData} />
      <RotateNow onQueued={() => { setFast(true); setTimeout(() => { setFast(false); refresh(); }, 20000); }} />
      <History data={data} />
      <CustomerSignIn />
    </div>
  );
}

function Explainer({ data }: { data: Security }) {
  const tiles = [
    { icon: ShieldCheck, value: data.owners_protected, label: "owners with their own key", sub: "each ISP + Syltech" },
    { icon: Timer, value: data.retired_keys_waiting, label: "old keys in grace period", sub: `destroyed after ${data.grace_hours} h` },
    { icon: KeyRound, value: data.destroyed_keys, label: "old keys destroyed", sub: "can never be used again" },
  ];
  return (
    <section className="mb-4 grid gap-1.5 sm:grid-cols-3">
      {tiles.map((t) => (
        <div key={t.label} className="panel flex items-center gap-4 px-5 py-4">
          <t.icon size={20} className="text-led-green" />
          <div>
            <div className="readout text-3xl text-ink">{t.value}</div>
            <div className="text-sm text-ink-2">{t.label}</div>
            <div className="text-xs text-muted">{t.sub}</div>
          </div>
        </div>
      ))}
      <p className="text-sm text-muted sm:col-span-3">
        Every ISP&rsquo;s payment keys are encrypted with that ISP&rsquo;s own key, and those keys are locked by a master key that never touches the database.
        Rotating replaces each owner&rsquo;s key and re-encrypts their secrets; payments in progress keep working.
      </p>
    </section>
  );
}

function Schedule({ data, onSaved }: { data: Security; onSaved: (d: Security) => void }) {
  const [period, setPeriod] = useState<Period>(data.rotation_period);
  const [at, setAt] = useState(data.rotation_time);
  const [saving, setSaving] = useState(false);
  const [err, setErr] = useState("");
  const dirty = period !== data.rotation_period || at !== data.rotation_time;

  async function save() {
    setSaving(true);
    setErr("");
    try {
      onSaved(await api<Security>("/platform/security", { method: "PUT", body: { rotation_period: period, rotation_time: at } }));
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : "Couldn't reach Syltech.");
    } finally {
      setSaving(false);
    }
  }

  return (
    <section className="panel mb-4 flex flex-col gap-5 px-6 py-6">
      <div className="flex items-start gap-3">
        <CalendarClock size={20} className="mt-0.5 text-ink" />
        <div>
          <h2 className="font-medium text-ink">Automatic key rotation</h2>
          <p className="text-sm text-muted">Applies to every ISP automatically. Times are Nairobi time; pick a quiet hour.</p>
        </div>
      </div>
      {err && <Alert>{err}</Alert>}
      <div className="flex flex-wrap items-end gap-4">
        <div className="flex flex-col gap-1.5">
          <span className="text-sm font-medium text-ink">How often</span>
          <Segmented label="Rotation period" value={period} onChange={setPeriod}
            options={[{ value: "daily", label: "Daily" }, { value: "weekly", label: "Weekly" }, { value: "monthly", label: "Monthly" }, { value: "off", label: "Off" }]} />
        </div>
        <TextField label="At" type="time" className="w-36" value={at} disabled={period === "off"} onChange={(e) => setAt(e.target.value)} />
        <Button onClick={save} loading={saving} disabled={!dirty}>Save schedule</Button>
      </div>
      {period === "off" && <Alert tone="amber">With rotation off, keys only change when you rotate them manually.</Alert>}
      <dl className="grid gap-3 border-t border-line pt-4 text-sm sm:grid-cols-2">
        <div>
          <dt className="label-mono">Next rotation</dt>
          <dd className={cx("mt-1", data.next_rotation_at ? "text-ink" : "text-muted")}>{data.rotation_period === "off" ? "Not scheduled" : fmt(data.next_rotation_at)}</dd>
        </div>
        <div>
          <dt className="label-mono">Last scheduled rotation</dt>
          <dd className="mt-1 text-ink-2">{data.last_rotation_at ? `${fmt(data.last_rotation_at)} (${timeAgo(data.last_rotation_at)})` : "Not yet"}</dd>
        </div>
      </dl>
    </section>
  );
}

function RotateNow({ onQueued }: { onQueued: () => void }) {
  const [confirm, setConfirm] = useState(false);
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState("");
  async function go() {
    setBusy(true);
    setMsg("");
    try {
      await api("/platform/security/rotate-now", { method: "POST" });
      setMsg("Rotation started. The log below updates as each owner finishes.");
      onQueued();
    } catch (e) {
      setMsg(e instanceof ApiError ? e.message : "Couldn't reach Syltech.");
    } finally {
      setBusy(false);
      setConfirm(false);
    }
  }
  return (
    <section className="panel mb-4 flex flex-wrap items-center justify-between gap-4 px-6 py-5">
      <div>
        <h2 className="font-medium text-ink">Rotate all keys now</h2>
        <p className="text-sm text-muted">Use after a suspected leak, or whenever you like. Safe while payments are running.</p>
        {msg && <p className="mt-2 text-sm text-led-green">{msg}</p>}
      </div>
      {confirm ? (
        <span className="flex items-center gap-2">
          <Button variant="danger" loading={busy} onClick={go}><RotateCw size={15} /> Yes, rotate every key</Button>
          <Button variant="ghost" onClick={() => setConfirm(false)}>Cancel</Button>
        </span>
      ) : (
        <Button variant="secondary" onClick={() => setConfirm(true)}><RotateCw size={15} /> Rotate now</Button>
      )}
    </section>
  );
}

/** Platform switch: customers signing in to their account with a code texted to their phone (off by default). */
function CustomerSignIn() {
  const { data, error, setData } = usePoll(() => api<{ sms: boolean }>("/platform/security/customer-sign-in"), 60000, [], "customer-sign-in");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  async function change(sms: boolean) {
    setBusy(true);
    setErr("");
    try { setData(await api<{ sms: boolean }>("/platform/security/customer-sign-in", { method: "PUT", body: { sms } })); }
    catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't reach Syltech."); }
    finally { setBusy(false); }
  }
  return (
    <section data-tour="customer-sign-in" className="panel mt-4 flex flex-col gap-3 px-6 py-5">
      <h2 className="font-medium text-ink">Customer sign-in</h2>
      {error instanceof ApiError ? <Alert>{error.message}</Alert> : !data ? <Spinner label="Loading" /> : (
        <Toggle checked={data.sms} disabled={busy} onChange={change} label="Customers can sign in with an SMS code"
          hint="Off: customers sign in with their username and password or their Wi-Fi login code. On: they can also ask for a 6-digit code by SMS, sent through their provider's SMS account (the provider pays for each text)." />
      )}
      {err && <Alert>{err}</Alert>}
    </section>
  );
}

function History({ data }: { data: Security }) {
  return (
    <section className="panel overflow-x-auto">
      <h2 className="label-mono px-5 pt-4">Recent rotations</h2>
      {data.recent.length === 0 ? (
        <p className="px-5 py-6 text-sm text-muted">No rotations yet.</p>
      ) : (
        <table className="mt-2 w-full min-w-[560px] text-left text-sm">
          <thead className="text-muted">
            <tr className="border-b border-line">
              <th scope="col" className="px-5 py-2.5 font-medium">Owner</th>
              <th scope="col" className="px-5 py-2.5 font-medium">How</th>
              <th scope="col" className="px-5 py-2.5 font-medium">Secrets re-encrypted</th>
              <th scope="col" className="px-5 py-2.5 font-medium">When</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-line">
            {data.recent.map((r, i) => (
              <tr key={i}>
                <td className="px-5 py-3 text-ink">{r.owner_label}</td>
                <td className="px-5 py-3 text-ink-2">{r.trigger === "scheduled" ? "Scheduled" : `Manual${r.actor ? ` · ${r.actor}` : ""}`}</td>
                <td className={cx("px-5 py-3", r.error ? "text-danger-ink" : "text-ink-2")}>{r.error ? `Failed: ${r.error}` : r.reencrypted}</td>
                <td className="px-5 py-3 text-ink-2">{fmt(r.at)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </section>
  );
}

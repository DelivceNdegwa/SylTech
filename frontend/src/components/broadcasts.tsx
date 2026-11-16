"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import { Send } from "lucide-react";

import { DetourLink } from "@/components/detour-banner";
import { Alert, Button, cx, SelectField } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { takeReturn } from "@/lib/detour";
import { usePoll } from "@/lib/routers";

type Broadcast = { id: number; body: string; audience_label: string; status: "queued" | "sending" | "done" | "failed"; total: number; sent: number; failed: number; created_at: string; finished_at: string | null };
type Tpl = { id: number | null; name: string; body: string; custom: boolean };
type Option = { id: string; name: string };

const WHO = { all: "All customers", pppoe: "Home (PPPoE)", hotspot: "Hotspot" } as const;
const STATE = { active: "Paying now", expiring: "Running out within 3 days", expired: "Lapsed in the last 30 days", all: "Anyone with a package" } as const;

/** Write one message to many customers. It's sent in the background; you're told when it's done. */
export function Broadcasts() {
  const [kind, setKind] = useState<keyof typeof WHO>("all");
  const [state, setState] = useState<keyof typeof STATE>("active");
  const [routerId, setRouterId] = useState("");
  const [packageId, setPackageId] = useState("");
  const [body, setBody] = useState("");
  const [preview, setPreview] = useState<{ recipients: number; sample: string; units: number; excluded_note: string } | null>(null);
  const [confirm, setConfirm] = useState(false);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [routers, setRouters] = useState<Option[]>([]);
  const [packages, setPackages] = useState<Option[]>([]);
  const [templates, setTemplates] = useState<Tpl[]>([]);
  const [ready, setReady] = useState<boolean | null>(null);
  const sending = (b: Broadcast[] | null | undefined) => !!b?.some((x) => x.status === "queued" || x.status === "sending");
  const [fast, setFast] = useState(false);
  const { data: history, refresh } = usePoll(() => api<{ items: Broadcast[] }>("/isp/sms/broadcasts?limit=20").then((p) => p.items), fast ? 3000 : 30000, [fast], "broadcasts");
  useEffect(() => setFast(sending(history)), [history]);

  // Back from setting up SMS: keep the message they were writing.
  useEffect(() => {
    const d = takeReturn<{ kind: keyof typeof WHO; state: keyof typeof STATE; routerId: string; packageId: string; body: string }>().draft;
    if (d) { setKind(d.kind); setState(d.state); setRouterId(d.routerId); setPackageId(d.packageId); setBody(d.body); }
  }, []);

  useEffect(() => {
    api<{ items: Option[] }>("/routers?page_size=100&enabled=true").then((p) => setRouters(p.items)).catch(() => {});
    api<{ items: Option[] }>("/packages?page_size=100").then((p) => setPackages(p.items)).catch(() => {});
    api<{ custom: Tpl[] }>("/isp/sms/templates").then((t) => setTemplates(t.custom)).catch(() => {});
    api<{ ready: boolean; sms_addon: boolean }>("/isp/sms/config").then((c) => setReady(c.ready && c.sms_addon)).catch(() => setReady(false));
  }, []);

  const audience = { kind, state, router_id: routerId || null, package_id: packageId || null };
  const label = [WHO[kind], STATE[state].toLowerCase(), routerId && `on ${routers.find((r) => r.id === routerId)?.name}`, packageId && `on ${packages.find((p) => p.id === packageId)?.name}`].filter(Boolean).join(", ");
  useEffect(() => {
    setConfirm(false);
    const t = setTimeout(() => api<typeof preview>("/isp/sms/broadcasts/preview", { method: "POST", body: { audience, body } }).then(setPreview).catch(() => setPreview(null)), 350);
    return () => clearTimeout(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [kind, state, routerId, packageId, body]);

  async function send() {
    setBusy(true); setErr("");
    try {
      await api("/isp/sms/broadcasts", { method: "POST", body: { audience, body, label } });
      setBody(""); setConfirm(false); setFast(true); refresh();
    } catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't start the broadcast."); } finally { setBusy(false); }
  }

  return (
    <div className="grid gap-1.5 lg:grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)]">
      <section data-tour="broadcast-form" className="panel flex flex-col gap-4 px-5 py-5">
        <div>
          <h2 className="font-medium">New broadcast</h2>
          <p className="text-sm text-ink-2">One SMS to many customers: an offer, planned maintenance, new packages.</p>
        </div>
        {ready === false && (
          <Alert tone="amber">
            SMS isn&rsquo;t set up yet. Your message is kept while you do it.{" "}
            <DetourLink to="/settings/sms" label="your broadcast" draft={() => ({ kind, state, routerId, packageId, body })}>Set up SMS, then come back</DetourLink>
          </Alert>
        )}
        <div className="grid gap-3 sm:grid-cols-2">
          <SelectField label="Who" value={kind} onChange={(e) => setKind(e.target.value as typeof kind)}>
            {Object.entries(WHO).map(([k, v]) => <option key={k} value={k}>{v}</option>)}
          </SelectField>
          <SelectField label="Which" value={state} onChange={(e) => setState(e.target.value as typeof state)}>
            {Object.entries(STATE).map(([k, v]) => <option key={k} value={k}>{v}</option>)}
          </SelectField>
          <SelectField label="Area (router)" value={routerId} onChange={(e) => setRouterId(e.target.value)}>
            <option value="">All areas</option>
            {routers.map((r) => <option key={r.id} value={r.id}>{r.name}</option>)}
          </SelectField>
          <SelectField label="Package" value={packageId} onChange={(e) => setPackageId(e.target.value)}>
            <option value="">Any package</option>
            {packages.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
          </SelectField>
        </div>
        <div className="flex flex-col gap-1.5">
          <div className="flex items-center justify-between gap-3">
            <label htmlFor="bc-body" className="text-sm font-medium">Message</label>
            {templates.length > 0 && (
              <select aria-label="Start from a template" defaultValue="" onChange={(e) => { const t = templates.find((x) => String(x.id) === e.target.value); if (t) setBody(t.body); }}
                className="h-8 rounded-md border border-line-strong bg-page px-2 text-sm text-ink">
                <option value="" disabled>Use a template…</option>
                {templates.map((t) => <option key={t.id} value={String(t.id)}>{t.name}</option>)}
              </select>
            )}
          </div>
          <textarea id="bc-body" value={body} onChange={(e) => setBody(e.target.value)} rows={4} maxLength={640} placeholder="Hi {{name}}, this weekend get the Full Day package for KES 40…"
            className="rounded-lg border border-line-strong bg-page px-3 py-2 text-sm text-ink placeholder:text-muted focus:border-ink/40 focus:outline-none" />
          <p className="text-xs text-muted">{"{{name}}"} and {"{{package}}"} are filled in per customer. <Link href="/settings/sms" className="underline underline-offset-4">Templates</Link></p>
        </div>
        {preview && (
          <div className="rounded-lg bg-surface-2 px-4 py-3 text-sm">
            <p><span className="font-medium">{preview.recipients}</span> {preview.recipients === 1 ? "customer" : "customers"} will get it{preview.units ? `, ${preview.units} SMS unit${preview.units === 1 ? "" : "s"} each` : ""}.</p>
            {preview.sample && <p className="mt-2 whitespace-pre-wrap text-ink-2">&ldquo;{preview.sample}&rdquo;</p>}
            <p className="mt-2 text-xs text-muted">{preview.excluded_note}</p>
          </div>
        )}
        {err && <Alert>{err}</Alert>}
        <div className="flex flex-wrap items-center justify-end gap-2">
          {confirm ? (
            <>
              <span className="text-sm text-ink-2">Send to {preview?.recipients} customers? This can&rsquo;t be undone.</span>
              <Button variant="ghost" onClick={() => setConfirm(false)}>Cancel</Button>
              <Button loading={busy} onClick={send}><Send size={15} /> Send now</Button>
            </>
          ) : (
            <Button disabled={!ready || !body.trim() || !preview?.recipients} onClick={() => setConfirm(true)}><Send size={15} /> Review and send</Button>
          )}
        </div>
      </section>

      <section className="panel px-5 py-5">
        <h2 className="font-medium">Sent broadcasts</h2>
        <p className="text-sm text-ink-2">They go out in the background; you get an alert when each one is done.</p>
        <ul className="mt-4 flex flex-col divide-y divide-line">
          {history?.length === 0 && <li className="py-6 text-center text-sm text-muted">None yet.</li>}
          {history?.map((b) => {
            const done = b.sent + b.failed;
            return (
              <li key={b.id} className="py-3">
                <p className="line-clamp-2 text-sm">{b.body}</p>
                <p className="mt-1 text-xs text-muted">{b.audience_label} · {new Date(b.created_at).toLocaleString("en-KE", { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" })}</p>
                <div className="mt-2 flex items-center gap-3">
                  <span className="h-1.5 flex-1 overflow-hidden rounded-full bg-line">
                    <span className={cx("block h-full rounded-full", b.failed && b.status === "done" ? "bg-led-amber" : "bg-led-green")} style={{ width: `${b.total ? Math.round((done / b.total) * 100) : 0}%` }} />
                  </span>
                  <span className="shrink-0 font-mono text-xs tabular-nums text-ink-2">
                    {b.status === "done" ? `${b.sent} sent${b.failed ? `, ${b.failed} failed` : ""}` : b.status === "queued" ? "Starting…" : `${done}/${b.total}`}
                  </span>
                </div>
              </li>
            );
          })}
        </ul>
      </section>
    </div>
  );
}

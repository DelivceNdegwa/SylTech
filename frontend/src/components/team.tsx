"use client";

import { useState } from "react";
import { Check, Copy, MessageCircle } from "lucide-react";

import { Alert, Button, cx, TextField } from "@/components/ui";
import { ApiError } from "@/lib/api";

export type Role = { value: string; label: string; body: string };

export const ISP_ROLES: Role[] = [
  { value: "admin", label: "Admin", body: "Everything day to day: routers, packages, customers, settings and the team (not other admins)." },
  { value: "support", label: "Customer support", body: "Customers, tickets and vouchers. Sees payments to answer “I paid but…” calls." },
  { value: "finance", label: "Finance", body: "Payments, the Syltech bill and money analytics." },
  { value: "technician", label: "Technician", body: "Routers, service availability and tickets." },
];

export const PLATFORM_ROLES: Role[] = [
  { value: "super_admin", label: "Super admin", body: "Everything, including staff and their roles." },
  { value: "network_admin", label: "Network admin", body: "Every ISP's routers and outages, and the ISP list." },
  { value: "tech", label: "Tech", body: "Integrations: SMS providers, payment and security settings. Sees the network." },
  { value: "support", label: "Customer support", body: "ISPs and site content. Can look up billing and the network to help." },
  { value: "finance", label: "Finance", body: "Billing, the tariff and plans, SMS and Team pricing." },
];

/** Choose a role, each with what it can do in plain words. */
export function RolePicker({ roles, value, onChange, disabled }: { roles: Role[]; value: string; onChange: (v: string) => void; disabled?: (v: string) => boolean }) {
  return (
    <fieldset>
      <legend className="mb-2 text-sm font-medium text-ink">Role</legend>
      <div className="grid gap-2 sm:grid-cols-2">
        {roles.map((r) => {
          const on = value === r.value;
          const off = disabled?.(r.value) ?? false;
          return (
            <label key={r.value} className={cx("rounded-lg border px-3.5 py-2.5 transition-colors",
              off ? "cursor-not-allowed opacity-50" : "cursor-pointer",
              on ? "border-teal bg-teal-soft" : "border-line-strong hover:border-teal/50")}>
              <input type="radio" name="role" className="sr-only" checked={on} disabled={off} onChange={() => onChange(r.value)} />
              <span className="block text-sm font-medium text-ink">{r.label}</span>
              <span className="mt-0.5 block text-xs text-ink-2">{r.body}</span>
            </label>
          );
        })}
      </div>
    </fieldset>
  );
}

/** Name + email + role, then hand the invitation link to the inviter. */
export function InviteForm({ roles, defaultRole, disabled, note, onInvite }: {
  roles: Role[]; defaultRole: string; disabled?: (v: string) => boolean; note?: React.ReactNode;
  onInvite: (body: { full_name: string; email: string; role: string }) => Promise<void>;
}) {
  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [role, setRole] = useState(defaultRole);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [fields, setFields] = useState<Record<string, string>>({});
  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true); setErr(""); setFields({});
    try {
      await onInvite({ full_name: name.trim(), email: email.trim(), role });
      setName(""); setEmail("");
    } catch (e2) {
      if (e2 instanceof ApiError) { const f = e2.fieldErrors(); setFields(f); if (!Object.keys(f).length) setErr(e2.message); }
      else setErr("Couldn't reach Syltech.");
    } finally { setBusy(false); }
  }
  return (
    <form data-tour="team-invite" onSubmit={submit} className="panel flex flex-col gap-4 px-5 py-5" noValidate>
      <h2 className="font-medium text-ink">Invite someone</h2>
      {err && <Alert>{err}</Alert>}
      <div className="grid gap-4 sm:grid-cols-2">
        <TextField label="Name" autoComplete="off" value={name} onChange={(e) => setName(e.target.value)} error={fields.full_name} />
        <TextField label="Email" type="email" autoComplete="off" value={email} onChange={(e) => setEmail(e.target.value)} error={fields.email}
          hint="They sign in with this." />
      </div>
      <RolePicker roles={roles} value={role} onChange={setRole} disabled={disabled} />
      <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line pt-4">
        <p className="text-xs text-muted">{note}</p>
        <Button type="submit" loading={busy} disabled={name.trim().length < 2 || !email.includes("@")}>Invite</Button>
      </div>
    </form>
  );
}

/** The one-time link, shown once to the inviter: copy it or send it on WhatsApp. */
export function InviteLink({ name, workspace, path, token, onClose }: { name: string; workspace: string; path: string; token: string; onClose: () => void }) {
  const [copied, setCopied] = useState(false);
  const link = `${typeof window !== "undefined" ? window.location.origin : ""}${path}?t=${encodeURIComponent(token)}`;
  const message = `Hi ${name.split(" ")[0]}, you've been added to ${workspace} on Syltech. Set your password here (the link works once, for 3 days): ${link}`;
  return (
    <section className="panel flex flex-col gap-3 border-teal/50 px-5 py-5" aria-live="polite">
      <div className="flex items-start justify-between gap-3">
        <div>
          <h2 className="font-medium text-ink">Send {name.split(" ")[0]} their link</h2>
          <p className="text-sm text-ink-2">They open it, choose a password, and they&rsquo;re in. It works once and lasts 3 days. It won&rsquo;t be shown again, but you can make a new one.</p>
        </div>
        <button onClick={onClose} className="text-sm text-ink-2 underline underline-offset-4 hover:text-ink">Done</button>
      </div>
      <p className="select-all break-all rounded-md border border-line-strong bg-page px-3 py-2 font-mono text-xs text-ink">{link}</p>
      <div className="flex flex-wrap gap-2">
        <Button variant="secondary" onClick={async () => { try { await navigator.clipboard.writeText(message); setCopied(true); } catch { /* blocked */ } }}>
          {copied ? <Check size={15} /> : <Copy size={15} />} {copied ? "Copied" : "Copy message"}
        </Button>
        <a href={`https://wa.me/?text=${encodeURIComponent(message)}`} target="_blank" rel="noreferrer"
          className="inline-flex h-10 items-center gap-2 rounded-lg border border-line-strong px-4 text-sm text-ink hover:border-ink-2">
          <MessageCircle size={15} /> Send on WhatsApp
        </a>
      </div>
    </section>
  );
}

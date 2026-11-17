"use client";

import { useState } from "react";

import { InviteForm, InviteLink, PLATFORM_ROLES } from "@/components/team";
import { Alert, Button, cx, Led, PageHeader, Spinner } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { usePoll } from "@/lib/routers";
import { useSession } from "@/lib/session";
import { relative } from "@/lib/subscribers";

type Staff = { id: string; email: string; full_name: string; role: string; role_label: string; is_active: boolean; joined: boolean; last_login: string | null };

export default function StaffPage() {
  const { user } = useSession();
  const { data, refresh } = usePoll(() => api<Staff[]>("/platform/staff"), 60_000, [], "platform-staff");
  const [link, setLink] = useState<{ name: string; token: string } | null>(null);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState<string | null>(null);

  async function act(s: Staff, fn: () => Promise<unknown>) {
    setBusy(s.id); setErr("");
    try { await fn(); refresh(); } catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't reach Syltech."); } finally { setBusy(null); }
  }

  return (
    <div className="flex max-w-4xl flex-col gap-4">
      <PageHeader title="Staff" description="Syltech's own team. Each role sees only its part of the platform; a change applies at once (they're signed out and back in with the new menu)." />
      {err && <Alert>{err}</Alert>}
      {link && <InviteLink name={link.name} workspace="the Syltech platform" path="/platform/join" token={link.token} onClose={() => setLink(null)} />}
      <InviteForm roles={PLATFORM_ROLES} defaultRole="support" note="Platform accounts are separate from ISP accounts: use their Syltech email."
        onInvite={async (body) => {
          const r = await api<{ staff: Staff; token: string }>("/platform/staff", { method: "POST", body });
          setLink({ name: r.staff.full_name, token: r.token });
          refresh();
        }} />
      <section className="panel" aria-label="Staff members">
        {!data ? <div className="p-5"><Spinner label="Loading staff" /></div> : (
          <ul className="divide-y divide-line">
            {data.map((s) => {
              const me = s.id === user.id;
              return (
                <li key={s.id} className={cx("flex flex-wrap items-center gap-x-4 gap-y-2 px-5 py-3.5", !s.is_active && "opacity-60")}>
                  <div className="min-w-0 flex-1">
                    <p className="truncate font-medium text-ink">{s.full_name}{me && <span className="ml-1.5 text-xs font-normal text-muted">(you)</span>}</p>
                    <p className="truncate text-xs text-muted">{s.email}</p>
                  </div>
                  <span className="text-xs text-ink-2">
                    {!s.is_active ? <Led color="off">No access</Led> : s.joined ? <Led color="green">{s.last_login ? `Last in ${relative(s.last_login)}` : "Joined"}</Led> : <Led color="amber">Invited</Led>}
                  </span>
                  {me ? (
                    <span className="w-44 text-sm text-ink-2" title="Nobody can change their own role">{s.role_label}</span>
                  ) : (
                    <select aria-label={`Role for ${s.full_name}`} value={s.role} disabled={busy === s.id || !s.is_active}
                      onChange={(e) => act(s, () => api(`/platform/staff/${s.id}`, { method: "PATCH", body: { role: e.target.value } }))}
                      className="h-9 w-44 rounded-md border border-line-strong bg-page px-2 text-sm text-ink">
                      {PLATFORM_ROLES.map((r) => <option key={r.value} value={r.value}>{r.label}</option>)}
                    </select>
                  )}
                  <span className="flex gap-1">
                    {s.is_active && (
                      <Button variant="ghost" className="h-8 px-2.5 text-sm" loading={busy === s.id}
                        title={s.joined ? "Signs them out and lets them choose a new password" : undefined}
                        onClick={() => act(s, async () => { const r = await api<{ token: string }>(`/platform/staff/${s.id}/link`, { method: "POST" }); setLink({ name: s.full_name, token: r.token }); })}>
                        {s.joined ? "Reset password" : "New link"}
                      </Button>
                    )}
                    {!me && (
                      <Button variant="ghost" className="h-8 px-2.5 text-sm" loading={busy === s.id}
                        onClick={() => act(s, () => api(`/platform/staff/${s.id}`, { method: "PATCH", body: { is_active: !s.is_active } }))}>
                        {s.is_active ? "Remove access" : "Give access"}
                      </Button>
                    )}
                  </span>
                </li>
              );
            })}
          </ul>
        )}
      </section>
    </div>
  );
}

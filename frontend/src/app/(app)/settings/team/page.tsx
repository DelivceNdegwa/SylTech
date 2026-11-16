"use client";

import Link from "next/link";
import { useState } from "react";

import { DownloadCsv } from "@/components/download-csv";
import { InviteForm, InviteLink, ISP_ROLES } from "@/components/team";
import { Alert, Button, cx, Led, SectionIntro, Spinner } from "@/components/ui";
import { api, ApiError, money } from "@/lib/api";
import { usePoll } from "@/lib/routers";
import { useSession } from "@/lib/session";
import { relative } from "@/lib/subscribers";

type Member = { user_id: string; email: string; full_name: string; role: string; role_label: string; is_active: boolean; joined: boolean; last_login: string | null; you: boolean };
type Team = { enabled: boolean; rate: string; currency: string; billed: number; members: Member[] };

export default function TeamPage() {
  const { isp } = useSession();
  const { data, refresh, setData } = usePoll(() => api<Team>("/isp/team"), 60_000, [], "team");
  const [link, setLink] = useState<{ name: string; token: string } | null>(null);
  const [err, setErr] = useState("");
  const [existing, setExisting] = useState("");
  if (!isp) return null;
  if (!data) return <Spinner label="Loading your team" />;
  const owner = isp.role === "owner";
  const rate = Number(data.rate);

  if (!data.enabled) {
    return (
      <div className="max-w-2xl">
        <SectionIntro title="Team" body="Give your staff their own sign-in, each with a role that shows them only their part of Syltech." />
        <section data-tour="team-invite" className="panel px-6 py-6">
          <h2 className="font-medium text-ink">Team is off</h2>
          <p className="mt-1 text-sm text-ink-2">
            Switch it on in General. It&rsquo;s billed at <strong className="font-medium text-ink">{data.currency} {data.rate}</strong> per staff member per month on your Syltech invoice. You, the owner, are free.
          </p>
          <Link href="/settings" className="mt-4 inline-flex h-10 items-center rounded-lg bg-teal px-4 text-sm font-semibold text-teal-ink hover:bg-teal-hover">Go to General</Link>
        </section>
        {data.members.length > 1 && <Members data={data} owner={owner} onChange={refresh} onError={setErr} onLink={setLink} />}
      </div>
    );
  }

  return (
    <div className="flex max-w-3xl flex-col gap-4">
      <SectionIntro title="Team" body="Your staff, each with a role that shows them only their part of Syltech. Changes apply the next time they open a page." />
      <p className="text-sm text-ink-2">
        <span className="font-mono text-ink">{data.billed}</span> staff × {data.currency} {data.rate} a month
        {rate > 0 && <> = <span className="font-mono text-ink">{money(rate * data.billed, data.currency)}</span></>} on your invoice. You aren&rsquo;t counted.
      </p>
      {err && <Alert>{err}</Alert>}
      {link && <InviteLink name={link.name} workspace={isp.name} path="/join" token={link.token} onClose={() => setLink(null)} />}
      <InviteForm roles={ISP_ROLES} defaultRole="support" disabled={(r) => r === "admin" && !owner}
        note={rate > 0 ? `Adds ${data.currency} ${data.rate} a month to your invoice.` : undefined}
        onInvite={async (body) => {
          const r = await api<{ member: Member; token: string | null }>("/isp/team", { method: "POST", body });
          setErr("");
          setLink(r.token ? { name: r.member.full_name, token: r.token } : null);
          setExisting(r.token ? "" : r.member.full_name);
          setData({ ...data, billed: data.billed + 1, members: [...data.members.filter((m) => m.user_id !== r.member.user_id), r.member] });
        }} />
      {existing && <Alert tone="teal">{existing} already has a Syltech sign-in for your business, so they can use it straight away.</Alert>}
      <Members data={data} owner={owner} onChange={refresh} onError={setErr} onLink={setLink} />
    </div>
  );
}

function Members({ data, owner, onChange, onError, onLink }: { data: Team; owner: boolean; onChange: () => void; onError: (m: string) => void; onLink: (l: { name: string; token: string }) => void }) {
  const [busy, setBusy] = useState<string | null>(null);
  async function act(m: Member, fn: () => Promise<unknown>) {
    setBusy(m.user_id); onError("");
    try { await fn(); onChange(); } catch (e) { onError(e instanceof ApiError ? e.message : "Couldn't reach Syltech."); } finally { setBusy(null); }
  }
  return (
    <section className="panel" aria-label="Team members">
      <div className="flex justify-end border-b border-line px-5 py-2.5"><DownloadCsv table="team" /></div>
      <ul className="divide-y divide-line">
        {data.members.map((m) => {
          const locked = m.role === "owner" || m.you || (m.role === "admin" && !owner);
          return (
            <li key={m.user_id} className={cx("flex flex-wrap items-center gap-x-4 gap-y-2 px-5 py-3.5", !m.is_active && "opacity-60")}>
              <div className="min-w-0 flex-1">
                <p className="truncate font-medium text-ink">{m.full_name || m.email}{m.you && <span className="ml-1.5 text-xs font-normal text-muted">(you)</span>}</p>
                <p className="truncate text-xs text-muted">{m.email}</p>
              </div>
              <span className="text-xs text-ink-2">
                {!m.is_active ? <Led color="off">No access</Led> : m.joined ? <Led color="green">{m.last_login ? `Last in ${relative(m.last_login)}` : "Joined"}</Led> : <Led color="amber">Invited</Led>}
              </span>
              {locked ? (
                <span className="w-40 text-sm text-ink-2">{m.role_label}</span>
              ) : (
                <select aria-label={`Role for ${m.full_name}`} value={m.role} disabled={busy === m.user_id || !m.is_active}
                  onChange={(e) => act(m, () => api(`/isp/team/${m.user_id}`, { method: "PATCH", body: { role: e.target.value } }))}
                  className="h-9 w-40 rounded-md border border-line-strong bg-page px-2 text-sm text-ink">
                  {ISP_ROLES.map((r) => <option key={r.value} value={r.value} disabled={r.value === "admin" && !owner}>{r.label}</option>)}
                </select>
              )}
              {!locked && (
                <span className="flex gap-1">
                  {m.is_active && !m.joined && (
                    <Button variant="ghost" className="h-8 px-2.5 text-sm" loading={busy === m.user_id}
                      onClick={() => act(m, async () => { const r = await api<{ token: string }>(`/isp/team/${m.user_id}/link`, { method: "POST" }); onLink({ name: m.full_name, token: r.token }); })}>
                      New link
                    </Button>
                  )}
                  <Button variant="ghost" className="h-8 px-2.5 text-sm" loading={busy === m.user_id} disabled={!data.enabled && !m.is_active}
                    onClick={() => act(m, () => api(`/isp/team/${m.user_id}`, { method: "PATCH", body: { is_active: !m.is_active } }))}>
                    {m.is_active ? "Remove access" : "Give access"}
                  </Button>
                </span>
              )}
            </li>
          );
        })}
      </ul>
    </section>
  );
}

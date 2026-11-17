"use client";

import { useEffect, useState } from "react";
import { Search } from "lucide-react";

import { Pager } from "@/components/pager";
import { STATUS_LED, type SupportTicket, Thread } from "@/components/support-thread";
import { Alert, Button, cx, PageHeader, Spinner } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { usePoll } from "@/lib/routers";
import { useSession } from "@/lib/session";
import { relative } from "@/lib/subscribers";

type Stats = { active: number; by_team: Record<string, number>; mine: number; unassigned: number; role: string; can_forward: boolean };
const TEAMS: [string, string][] = [["support", "Customer support"], ["network_admin", "Network"], ["tech", "Tech"], ["finance", "Finance"]];
const STATUSES: [string, string][] = [["open", "Open"], ["in_progress", "Being worked on"], ["waiting", "Waiting for the ISP"], ["resolved", "Resolved"]];

/** Platform → Inbox: requests from ISPs. Support sees everything and forwards; other teams see their queue. */
export default function InboxPage() {
  const { user } = useSession();
  const { data: stats, refresh: refreshStats } = usePoll(() => api<Stats>("/platform/inbox/stats"), 30_000, [], "inbox-stats");
  const [team, setTeam] = useState("all");
  const [status, setStatus] = useState("active");
  const [q, setQ] = useState("");
  const [term, setTerm] = useState("");
  const [open, setOpen] = useState<number | null>(null);
  useEffect(() => { const t = setTimeout(() => setTerm(q.trim()), 300); return () => clearTimeout(t); }, [q]);
  useEffect(() => { const t = new URLSearchParams(window.location.search).get("t"); if (t) setOpen(Number(t)); }, []);
  const [page, setPage] = useState(1);
  const filters = `/platform/inbox?team=${team}&status=${status}${term ? `&q=${encodeURIComponent(term)}` : ""}`;
  useEffect(() => setPage(1), [filters]);
  const url = `${filters}&page=${page}&limit=25`;
  const { data, refresh } = usePoll(() => api<{ items: SupportTicket[]; total: number }>(url), 20_000, [url], `inbox:${url}`);
  const seesAll = stats?.can_forward;
  const tabs: [string, string][] = [["all", seesAll ? "All" : "My team"], ["mine", "Assigned to me"], ...(seesAll ? TEAMS : [])];

  return (
    <div className="flex flex-col gap-4">
      <PageHeader title="Inbox" description={seesAll
        ? "Requests from ISPs. Answer what you can and forward the rest to network, tech or finance."
        : "Requests from ISPs for your team, and anything assigned to you. Hand a ticket back to support if it isn't yours."} />
      <div className="flex flex-wrap items-center gap-2">
        {tabs.map(([k, label]) => {
          const n = k === "mine" ? stats?.mine : k === "all" ? stats?.active : stats?.by_team[k];
          return (
            <button key={k} onClick={() => setTeam(k)} aria-pressed={team === k}
              className={cx("h-9 rounded-full border px-3.5 text-sm", team === k ? "border-ink bg-ink text-page" : "border-line-strong text-ink-2 hover:text-ink")}>
              {label}{n ? <span className="ml-1.5 font-mono text-xs opacity-70">{n}</span> : null}
            </button>
          );
        })}
        <select value={status} onChange={(e) => setStatus(e.target.value)} aria-label="Status" className="h-9 rounded-md border border-line-strong bg-page px-2 text-sm text-ink">
          <option value="active">Not resolved</option>
          {STATUSES.map(([k, l]) => <option key={k} value={k}>{l}</option>)}
          <option value="all">All</option>
        </select>
        <label className="relative ml-auto w-full sm:w-64">
          <span className="sr-only">Search</span>
          <Search size={15} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted" />
          <input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Title, ISP or #number"
            className="h-9 w-full rounded-lg border border-line-strong bg-page pl-9 pr-3 text-sm text-ink focus:border-teal focus:outline-none" />
        </label>
      </div>

      <div className="grid gap-1.5 lg:grid-cols-[minmax(0,0.9fr)_minmax(0,1.1fr)]">
        <section className="panel self-start" aria-label="Tickets">
          {!data ? <div className="p-5"><Spinner label="Loading" /></div> : data.items.length === 0 ? (
            <p className="px-5 py-10 text-center text-sm text-ink-2">Nothing waiting here.</p>
          ) : (
            <ul className="divide-y divide-line">
              {data.items.map((t) => (
                <li key={t.id}>
                  <button onClick={() => setOpen(t.id)} className={cx("flex w-full items-start gap-3 px-4 py-3 text-left hover:bg-surface-2", open === t.id && "bg-surface-2")}>
                    <span className={cx("mt-1.5 size-2 shrink-0 rounded-full", STATUS_LED[t.status])} aria-hidden />
                    <span className="min-w-0 flex-1">
                      <span className="flex items-baseline justify-between gap-2">
                        <span className="truncate font-medium text-ink">{t.title}</span>
                        <span className="shrink-0 text-xs text-muted">{relative(t.updated_at)}</span>
                      </span>
                      <span className="block truncate text-xs text-muted">#{t.id} · {t.isp} · {t.team_label}{t.assignee ? ` · ${t.assignee}` : " · unassigned"}{t.priority === "high" ? " · urgent" : ""}</span>
                    </span>
                  </button>
                </li>
              ))}
            </ul>
          )}
          <Pager page={page} pageSize={25} total={data?.total ?? 0} onPage={setPage} noun="tickets" className="border-t border-line" />
        </section>
        <section className="panel min-h-64 px-5 py-4">
          {open === null ? <p className="py-16 text-center text-sm text-muted">Pick a ticket to read and answer it.</p>
            : <TicketPane key={open} id={open} meId={user.id} canForward={Boolean(seesAll)} onChange={() => { refresh(); refreshStats(); }} />}
        </section>
      </div>
    </div>
  );
}

function TicketPane({ id, meId, canForward, onChange }: { id: number; meId: string; canForward: boolean; onChange: () => void }) {
  const { data: t, setData, error } = usePoll(() => api<SupportTicket>(`/platform/inbox/${id}`), 20_000, [id], `inbox-t:${id}`);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  if (error instanceof ApiError) return <Alert>{error.message}</Alert>;
  if (!t) return <Spinner label="Loading" />;
  async function patch(body: Record<string, string>) {
    setBusy(true); setErr("");
    try { setData(await api<SupportTicket>(`/platform/inbox/${id}`, { method: "PATCH", body })); onChange(); }
    catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't save."); } finally { setBusy(false); }
  }
  const forwardTo = canForward ? TEAMS.filter(([k]) => k !== t.team) : t.team !== "support" ? [TEAMS[0]] : [];
  return (
    <div className="flex flex-col gap-4">
      <div>
        <h2 className="text-lg font-medium text-ink">{t.title}</h2>
        <p className="text-xs text-muted">#{t.id} · {t.isp}{t.isp_phone ? ` · ${t.isp_phone}` : ""}{t.isp_email ? ` · ${t.isp_email}` : ""} · {t.category_label} · with {t.team_label}{t.assignee ? ` (${t.assignee})` : ""}</p>
      </div>
      {err && <Alert>{err}</Alert>}
      <div className="flex flex-wrap items-center gap-2">
        {t.assignee_id !== meId ? <Button variant="secondary" className="h-9" loading={busy} onClick={() => patch({ assign: "me" })}>Take it</Button>
          : <Button variant="ghost" className="h-9" loading={busy} onClick={() => patch({ assign: "nobody" })}>Unassign me</Button>}
        <select value={t.status} disabled={busy} onChange={(e) => patch({ status: e.target.value })} aria-label="Status" className="h-9 rounded-md border border-line-strong bg-page px-2 text-sm text-ink">
          {STATUSES.map(([k, l]) => <option key={k} value={k}>{l}</option>)}
        </select>
        {forwardTo.length > 0 && (
          <select value="" disabled={busy} onChange={(e) => e.target.value && patch({ team: e.target.value })} aria-label="Forward" className="h-9 rounded-md border border-line-strong bg-page px-2 text-sm text-ink">
            <option value="">{canForward ? "Forward to…" : "Hand back to…"}</option>
            {forwardTo.map(([k, l]) => <option key={k} value={k}>{l}</option>)}
          </select>
        )}
        <select value={t.priority} disabled={busy} onChange={(e) => patch({ priority: e.target.value })} aria-label="Priority" className="h-9 rounded-md border border-line-strong bg-page px-2 text-sm text-ink">
          <option value="low">Low</option><option value="normal">Normal</option><option value="high">Urgent</option>
        </select>
      </div>
      <Thread t={t} side="platform" allowInternal onReply={async (body, internal) => {
        setData(await api<SupportTicket>(`/platform/inbox/${id}/reply`, { method: "POST", body: { body, internal } }));
        onChange();
      }} />
    </div>
  );
}

"use client";

import Link from "next/link";
import { useEffect, useState, type FormEvent } from "react";
import { Plus, Search, X } from "lucide-react";

import { DownloadCsv } from "@/components/download-csv";
import { Tile } from "@/components/bars";
import { Alert, Button, cx, Segmented, SelectField, Spinner, TextField } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { usePoll } from "@/lib/routers";

export type Status = "open" | "in_progress" | "resolved";
type Ticket = {
  id: number; title: string; category: string; priority: "low" | "normal" | "high"; status: Status; contact: string;
  subscriber_id: string | null; subscriber: string; router_id: string | null; router: string; assignee: string;
  created_at: string; updated_at: string; resolved_at: string | null;
};
type TicketDetail = Ticket & { description: string; notes: { id: number; body: string; kind: string; author: string; created_at: string }[] };
type TicketStats = { open: number; in_progress: number; high: number; opened: number; resolved: number; avg_resolve_s: number | null; categories: { category: string; n: number }[] };

const CATEGORY: Record<string, string> = { no_internet: "No internet", slow: "Slow internet", payment: "Payment or package", device: "Device or Wi-Fi", install: "Installation or move", other: "Other" };
const STATUS: Record<Status, string> = { open: "Open", in_progress: "Being worked on", resolved: "Resolved" };
const when = (iso: string) => new Date(iso).toLocaleString("en-KE", { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });
const hours = (s: number) => (s < 3600 ? `${Math.max(1, Math.round(s / 60))} min` : s < 172800 ? `${Math.round(s / 3600)} h` : `${Math.round(s / 86400)} days`);

/* ---- tickets --------------------------------------------------------------------------------------- */

export function CustomerTickets() {
  const [status, setStatus] = useState<"unresolved" | "resolved" | "all">("unresolved");
  const [term, setTerm] = useState("");
  const [query, setQuery] = useState("");
  const [items, setItems] = useState<Ticket[] | null>(null);
  const [next, setNext] = useState<number | null>(null);
  const [busy, setBusy] = useState(false);
  const [openId, setOpenId] = useState<number | null>(null);
  const [creating, setCreating] = useState(false);
  const [version, setVersion] = useState(0);
  const { data: stats } = usePoll(() => api<TicketStats>("/tickets/stats"), 60_000, [version], "ticket-stats");
  const base = `/tickets?limit=25&status=${status}${query ? `&q=${encodeURIComponent(query)}` : ""}`;

  useEffect(() => {
    const t = setTimeout(() => setQuery(term.trim()), 300);
    return () => clearTimeout(t);
  }, [term]);
  useEffect(() => {
    let alive = true;
    setItems(null);
    api<{ items: Ticket[]; next: number | null }>(base).then((p) => { if (alive) { setItems(p.items); setNext(p.next); } }).catch(() => alive && setItems([]));
    return () => { alive = false; };
  }, [base, version]);

  async function more() {
    if (!next) return;
    setBusy(true);
    try {
      const p = await api<{ items: Ticket[]; next: number | null }>(`${base}&before=${next}`);
      setItems((x) => [...(x ?? []), ...p.items]);
      setNext(p.next);
    } finally { setBusy(false); }
  }

  return (
    <>
      <section data-tour="ticket-summary" className="grid gap-1.5 sm:grid-cols-2 xl:grid-cols-4" aria-label="Ticket summary">
        <Tile label="Open" value={stats ? String(stats.open) : "…"} tone={stats?.high ? "red" : undefined} hint={stats?.high ? `${stats.high} high priority` : "Waiting for someone to pick up"} />
        <Tile label="Being worked on" value={stats ? String(stats.in_progress) : "…"} />
        <Tile label="Resolved in 30 days" value={stats ? String(stats.resolved) : "…"} hint={stats ? `${stats.opened} opened` : " "} />
        <Tile label="Typical time to resolve" value={stats?.avg_resolve_s ? hours(stats.avg_resolve_s) : "—"} hint="From reported to resolved" />
      </section>

      <section className="panel">
        <div className="flex flex-wrap items-center gap-3 border-b border-line px-4 py-3">
          <Segmented label="Show" value={status} onChange={setStatus} options={[{ value: "unresolved", label: "Not resolved" }, { value: "resolved", label: "Resolved" }, { value: "all", label: "All" }]} />
          <label className="relative min-w-[200px] flex-1">
            <span className="sr-only">Search tickets</span>
            <Search size={15} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted" aria-hidden />
            <input value={term} onChange={(e) => setTerm(e.target.value)} placeholder="Customer, phone, title or #number"
              className="h-9 w-full rounded-md border border-line-strong bg-page pl-9 pr-3 text-sm text-ink placeholder:text-muted focus:border-ink/40 focus:outline-none" />
          </label>
          <DownloadCsv table="tickets" params={{ status: status !== "all" && status }} />
          <Button data-tour="ticket-new" className="h-9" onClick={() => setCreating(true)}><Plus size={15} /> New ticket</Button>
        </div>
        <div className="overflow-x-auto">
          <table className="w-full min-w-[720px] text-sm">
            <thead>
              <tr className="border-b border-line text-left text-xs text-muted">
                <th className="px-4 py-2 font-normal">Ticket</th>
                <th className="px-4 py-2 font-normal">Customer</th>
                <th className="px-4 py-2 font-normal">Problem</th>
                <th className="px-4 py-2 font-normal">Status</th>
                <th className="px-4 py-2 font-normal">Opened</th>
              </tr>
            </thead>
            <tbody>
              {!items && <tr><td colSpan={5}><div className="m-4 h-20 animate-pulse rounded bg-surface-2" /></td></tr>}
              {items?.length === 0 && (
                <tr><td colSpan={5} className="px-4 py-10 text-center text-muted">
                  {status === "unresolved" && !query ? "No open tickets. When a customer reports a problem, log it here so nothing gets forgotten." : "No tickets match."}
                </td></tr>
              )}
              {items?.map((t) => (
                <tr key={t.id} onClick={() => setOpenId(t.id)} className="cursor-pointer border-b border-line last:border-0 hover:bg-surface-2">
                  <td className="px-4 py-3">
                    <button className="text-left font-medium text-ink hover:underline" onClick={(e) => { e.stopPropagation(); setOpenId(t.id); }}>{t.title}</button>
                    <span className="block font-mono text-xs text-muted">#{t.id}{t.priority === "high" && <span className="ml-2 font-sans text-danger-ink">High priority</span>}</span>
                  </td>
                  <td className="px-4 py-3 text-ink-2">{t.subscriber || t.contact || "—"}{t.router && <span className="block text-xs text-muted">{t.router}</span>}</td>
                  <td className="px-4 py-3 text-ink-2">{CATEGORY[t.category]}</td>
                  <td className="px-4 py-3"><StatusTag s={t.status} /></td>
                  <td className="px-4 py-3 text-ink-2">{when(t.created_at)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {next && <button onClick={more} disabled={busy} className="w-full border-t border-line py-2.5 text-sm text-ink-2 hover:text-ink">{busy ? "Loading…" : "Show more"}</button>}
      </section>

      {creating && <NewTicket onClose={() => setCreating(false)} onCreated={(t) => { setCreating(false); setVersion((v) => v + 1); setOpenId(t.id); }} />}
      {openId !== null && <TicketPanel id={openId} onClose={() => setOpenId(null)} onChanged={() => setVersion((v) => v + 1)} />}
    </>
  );
}

function StatusTag({ s }: { s: Status }) {
  return (
    <span className={cx("inline-flex items-center gap-1.5 rounded-full px-2 py-0.5 text-xs font-medium",
      s === "open" ? "bg-amber-soft text-warn-ink" : s === "in_progress" ? "bg-teal-soft text-ink" : "bg-surface-2 text-ink-2")}>
      <span className={cx("size-1.5 rounded-full", s === "open" ? "bg-led-amber" : s === "in_progress" ? "bg-ink-2" : "bg-led-green")} />{STATUS[s]}
    </span>
  );
}

export function Drawer({ title, onClose, children }: { title: string; onClose: () => void; children: React.ReactNode }) {
  useEffect(() => {
    const esc = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    document.addEventListener("keydown", esc);
    return () => document.removeEventListener("keydown", esc);
  }, [onClose]);
  return (
    <div className="fixed inset-0 z-50" role="dialog" aria-modal="true" aria-label={title}>
      <div className="absolute inset-0 bg-black/50" onClick={onClose} />
      <aside className="absolute inset-y-0 right-0 flex w-full max-w-lg flex-col border-l border-line bg-page shadow-2xl">
        <div className="flex items-center justify-between border-b border-line px-5 py-4">
          <h2 className="font-medium">{title}</h2>
          <button onClick={onClose} aria-label="Close" className="text-ink-2 hover:text-ink"><X size={18} /></button>
        </div>
        <div className="flex-1 overflow-y-auto px-5 py-5">{children}</div>
      </aside>
    </div>
  );
}

type Who = { id: string; full_name: string; username: string; phone: string; mac_address: string; kind: string };

function NewTicket({ onClose, onCreated }: { onClose: () => void; onCreated: (t: TicketDetail) => void }) {
  const [title, setTitle] = useState("");
  const [category, setCategory] = useState("no_internet");
  const [priority, setPriority] = useState<"low" | "normal" | "high">("normal");
  const [contact, setContact] = useState("");
  const [description, setDescription] = useState("");
  const [who, setWho] = useState<Who | null>(null);
  const [find, setFind] = useState("");
  const [found, setFound] = useState<Who[]>([]);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (find.trim().length < 2) { setFound([]); return; }
    const t = setTimeout(() => api<{ items: Who[] }>(`/subscribers?page_size=6&q=${encodeURIComponent(find.trim())}`).then((p) => setFound(p.items)).catch(() => setFound([])), 250);
    return () => clearTimeout(t);
  }, [find]);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setErr("");
    setBusy(true);
    try {
      onCreated(await api<TicketDetail>("/tickets", { method: "POST", body: { title, category, priority, contact, description, subscriber_id: who?.id ?? null } }));
    } catch (e2) { setErr(e2 instanceof ApiError ? e2.message : "Couldn't save the ticket. Try again."); } finally { setBusy(false); }
  }

  const name = (w: Who) => w.full_name || w.username || w.phone || w.mac_address;
  return (
    <Drawer title="New ticket" onClose={onClose}>
      <form onSubmit={submit} className="flex flex-col gap-4">
        <div>
          <p className="mb-1.5 text-sm font-medium">Customer</p>
          {who ? (
            <div className="flex items-center justify-between rounded-lg border border-line-strong px-3 py-2 text-sm">
              <span>{name(who)} <span className="text-muted">· {who.kind === "pppoe" ? "Home" : "Hotspot"}</span></span>
              <button type="button" onClick={() => setWho(null)} className="text-ink-2 hover:text-ink" aria-label="Change customer"><X size={15} /></button>
            </div>
          ) : (
            <>
              <input value={find} onChange={(e) => setFind(e.target.value)} placeholder="Search by name, phone, username or MAC"
                className="h-10 w-full rounded-lg border border-line-strong bg-page px-3 text-sm text-ink placeholder:text-muted focus:border-ink/40 focus:outline-none" />
              {found.length > 0 && (
                <ul className="mt-1 overflow-hidden rounded-lg border border-line">
                  {found.map((f) => <li key={f.id}><button type="button" onClick={() => { setWho(f); setFind(""); }} className="w-full px-3 py-2 text-left text-sm hover:bg-surface-2">{name(f)} <span className="text-muted">· {f.phone || f.username || f.mac_address}</span></button></li>)}
                </ul>
              )}
              <p className="mt-1 text-xs text-muted">Optional. Leave empty for someone who isn&rsquo;t a customer yet.</p>
            </>
          )}
        </div>
        <TextField label="What's wrong" value={title} onChange={(e) => setTitle(e.target.value)} placeholder="No internet since morning" required minLength={3} maxLength={140} />
        <div className="grid gap-4 sm:grid-cols-2">
          <SelectField label="Kind of problem" value={category} onChange={(e) => setCategory(e.target.value)}>
            {Object.entries(CATEGORY).map(([k, v]) => <option key={k} value={k}>{v}</option>)}
          </SelectField>
          <SelectField label="Priority" value={priority} onChange={(e) => setPriority(e.target.value as typeof priority)}>
            <option value="low">Low</option><option value="normal">Normal</option><option value="high">High</option>
          </SelectField>
        </div>
        {!who && <TextField label="Phone to call back" value={contact} onChange={(e) => setContact(e.target.value)} placeholder="0712 345 678" maxLength={40} />}
        <label className="flex flex-col gap-1.5 text-sm">
          <span className="font-medium">Details</span>
          <textarea value={description} onChange={(e) => setDescription(e.target.value)} rows={4} maxLength={4000} placeholder="What the customer said, what you've tried."
            className="rounded-lg border border-line-strong bg-page px-3 py-2 text-ink placeholder:text-muted focus:border-ink/40 focus:outline-none" />
        </label>
        {err && <Alert>{err}</Alert>}
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
          <Button type="submit" loading={busy} disabled={title.trim().length < 3}>Open ticket</Button>
        </div>
      </form>
    </Drawer>
  );
}

function TicketPanel({ id, onClose, onChanged }: { id: number; onClose: () => void; onChanged: () => void }) {
  const [t, setT] = useState<TicketDetail | null>(null);
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState("");
  const [err, setErr] = useState("");
  useEffect(() => { api<TicketDetail>(`/tickets/${id}`).then(setT).catch((e) => setErr(e.message)); }, [id]);

  async function change(kind: string, body: Record<string, unknown>, path = `/tickets/${id}`, method = "PATCH") {
    setBusy(kind);
    setErr("");
    try {
      setT(await api<TicketDetail>(path, { method, body }));
      setNote("");
      onChanged();
    } catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't save. Try again."); } finally { setBusy(""); }
  }

  return (
    <Drawer title={t ? `#${t.id} ${t.title}` : "Ticket"} onClose={onClose}>
      {!t ? (err ? <Alert>{err}</Alert> : <Spinner />) : (
        <div className="flex flex-col gap-5">
          <div className="flex flex-wrap items-center gap-2">
            <StatusTag s={t.status} />
            <span className="text-sm text-ink-2">{CATEGORY[t.category]}</span>
            {t.priority === "high" && <span className="text-sm text-danger-ink">High priority</span>}
          </div>
          <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5 text-sm">
            <dt className="text-muted">Customer</dt>
            <dd>{t.subscriber_id ? <Link href={`/subscribers/${t.subscriber_id}`} className="underline underline-offset-4">{t.subscriber}</Link> : (t.contact || "—")}</dd>
            {t.router && <><dt className="text-muted">Router</dt><dd><Link href={`/routers/${t.router_id}`} className="underline underline-offset-4">{t.router}</Link></dd></>}
            <dt className="text-muted">Opened</dt><dd>{when(t.created_at)}</dd>
            {t.resolved_at && <><dt className="text-muted">Resolved</dt><dd>{when(t.resolved_at)}</dd></>}
          </dl>
          {t.description && <p className="whitespace-pre-wrap rounded-lg bg-surface-2 px-3 py-2.5 text-sm text-ink-2">{t.description}</p>}

          <div className="flex flex-wrap gap-2">
            {t.status !== "in_progress" && t.status !== "resolved" && <Button variant="secondary" className="h-9" loading={busy === "progress"} onClick={() => change("progress", { status: "in_progress", note })}>I&rsquo;m on it</Button>}
            {t.status !== "resolved" ? (
              <Button className="h-9" loading={busy === "resolve"} onClick={() => change("resolve", { status: "resolved", note })}>Mark resolved</Button>
            ) : (
              <Button variant="secondary" className="h-9" loading={busy === "reopen"} onClick={() => change("reopen", { status: "open", note })}>Reopen</Button>
            )}
          </div>

          <div>
            <h3 className="text-sm font-medium">Updates</h3>
            <ol className="mt-2 flex flex-col gap-3 border-l border-line pl-4">
              {t.notes.length === 0 && <li className="text-sm text-muted">Nothing yet.</li>}
              {t.notes.map((n) => (
                <li key={n.id} className="text-sm">
                  <p className={n.kind === "status" ? "font-medium" : "whitespace-pre-wrap"}>{n.body}</p>
                  <p className="text-xs text-muted">{n.author} · {when(n.created_at)}</p>
                </li>
              ))}
            </ol>
          </div>
          <form onSubmit={(e) => { e.preventDefault(); if (note.trim()) change("note", { body: note }, `/tickets/${id}/notes`, "POST"); }} className="flex flex-col gap-2">
            <label className="sr-only" htmlFor="tnote">Add an update</label>
            <textarea id="tnote" value={note} onChange={(e) => setNote(e.target.value)} rows={3} maxLength={2000} placeholder="Add an update: what you tried, what the customer said."
              className="rounded-lg border border-line-strong bg-page px-3 py-2 text-sm text-ink placeholder:text-muted focus:border-ink/40 focus:outline-none" />
            {err && <Alert>{err}</Alert>}
            <div className="flex justify-end"><Button type="submit" variant="secondary" className="h-9" loading={busy === "note"} disabled={!note.trim()}>Add update</Button></div>
          </form>
        </div>
      )}
    </Drawer>
  );
}

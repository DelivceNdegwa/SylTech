"use client";

import { useEffect, useState } from "react";
import { Plus, X } from "lucide-react";

import { Pager } from "@/components/pager";
import { STATUS_LED, type SupportTicket, Thread } from "@/components/support-thread";
import { Alert, Button, cx, PageHeader, Segmented, SelectField, Spinner, TextField } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { usePoll } from "@/lib/routers";
import { REPORT_KEY } from "@/lib/support";
import { relative } from "@/lib/subscribers";

const CATEGORIES = [
  { value: "routers", label: "Routers and network" }, { value: "payments", label: "Payments and M-Pesa" },
  { value: "sms", label: "SMS" }, { value: "billing", label: "My Syltech bill" },
  { value: "account", label: "Account and access" }, { value: "other", label: "Something else" },
];

/** Tickets → Syltech support: ask Syltech for help and follow the conversation. */
export default function SyltechSupportPage() {
  const [status, setStatus] = useState<"open" | "resolved" | "all">("open");
  const [page, setPage] = useState(1);
  useEffect(() => setPage(1), [status]);
  const { data, refresh } = usePoll(() => api<{ items: SupportTicket[]; total: number }>(`/isp/support?status=${status}&page=${page}&limit=20`), 30_000, [status, page], `isp-support:${status}:${page}`);
  const [open, setOpen] = useState<number | null>(null);
  const [creating, setCreating] = useState<null | { title: string; category: string; description: string; context: Record<string, unknown> }>(null);

  useEffect(() => {
    const q = new URLSearchParams(window.location.search);
    if (q.get("t")) setOpen(Number(q.get("t")));
    // ?new=payments (from a guide or a settings page): open a request already filed under that topic
    const topic = q.get("new");
    const name = q.get("name") ?? "";
    const titles: Record<string, string> = { payments: "Help setting up M-Pesa payments", routers: name ? `Router “${name}” won't connect` : "A router won't connect" };
    if (topic) setCreating({ title: titles[topic] ?? "", category: topic, description: topic === "routers" ? "What the check printed:\n\n" : "",
      context: { from: q.get("from") ?? "", ...(q.get("router") ? { router: q.get("router") } : {}) } });
    try {
      const pre = sessionStorage.getItem(REPORT_KEY);
      if (pre) { sessionStorage.removeItem(REPORT_KEY); setCreating(JSON.parse(pre)); }
    } catch { /* ignore */ }
  }, []);

  return (
    <div className="flex flex-col gap-5">
      <PageHeader title="Syltech support" description="Ask Syltech for help with your routers, payments, SMS or your bill. You'll get a reply here, in the bell and by email."
        actions={<Button onClick={() => setCreating({ title: "", category: "other", description: "", context: {} })}><Plus size={16} /> New request</Button>} />
      {creating && <NewRequest initial={creating} onClose={() => setCreating(null)} onDone={(id) => { setCreating(null); refresh(); setOpen(id); }} />}
      <Segmented label="Show" value={status} onChange={setStatus} options={[{ value: "open", label: "Open" }, { value: "resolved", label: "Resolved" }, { value: "all", label: "All" }]} />
      <section className="panel">
        {!data ? <div className="p-5"><Spinner label="Loading" /></div> : data.items.length === 0 ? (
          <p className="px-5 py-10 text-center text-sm text-ink-2">{status === "open" ? "No open requests. Need help? Start a new request." : "Nothing here yet."}</p>
        ) : (
          <ul className="divide-y divide-line">
            {data.items.map((t) => (
              <li key={t.id}>
                <button onClick={() => setOpen(t.id)} className="flex w-full flex-wrap items-center gap-x-4 gap-y-1 px-5 py-3.5 text-left hover:bg-surface-2">
                  <span className={cx("size-2 shrink-0 rounded-full", STATUS_LED[t.status])} aria-hidden />
                  <span className="min-w-0 flex-1">
                    <span className="block truncate font-medium text-ink">{t.title}</span>
                    <span className="block text-xs text-muted">#{t.id} · {t.category_label} · {t.status_label}</span>
                  </span>
                  <span className="text-xs text-muted">Updated {relative(t.updated_at)}</span>
                </button>
              </li>
            ))}
          </ul>
        )}
        <Pager page={page} pageSize={20} total={data?.total ?? 0} onPage={setPage} noun="requests" className="border-t border-line" />
      </section>
      {open !== null && <TicketDrawer id={open} onClose={() => { setOpen(null); refresh(); }} />}
    </div>
  );
}

function NewRequest({ initial, onClose, onDone }: { initial: { title: string; category: string; description: string; context: Record<string, unknown> }; onClose: () => void; onDone: (id: number) => void }) {
  const [title, setTitle] = useState(initial.title);
  const [category, setCategory] = useState(initial.category);
  const [priority, setPriority] = useState<"low" | "normal" | "high">("normal");
  const [description, setDescription] = useState(initial.description);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true); setErr("");
    try {
      const t = await api<SupportTicket>("/isp/support", { method: "POST", body: { title, category, priority, description, context: initial.context } });
      onDone(t.id);
    } catch (e2) { setErr(e2 instanceof ApiError ? e2.message : "Couldn't send."); setBusy(false); }
  }
  return (
    <form onSubmit={submit} className="panel flex flex-col gap-4 px-5 py-5">
      <div className="flex items-start justify-between gap-3">
        <h2 className="font-medium text-ink">New request to Syltech</h2>
        <button type="button" onClick={onClose} aria-label="Close" className="text-ink-2 hover:text-ink"><X size={18} /></button>
      </div>
      {err && <Alert>{err}</Alert>}
      <div className="grid gap-4 sm:grid-cols-[minmax(0,1fr)_220px_160px]">
        <TextField label="What's the problem?" value={title} onChange={(e) => setTitle(e.target.value)} placeholder="e.g. Router stuck on 'connecting'" />
        <SelectField label="About" value={category} onChange={(e) => setCategory(e.target.value)}>
          {CATEGORIES.map((c) => <option key={c.value} value={c.value}>{c.label}</option>)}
        </SelectField>
        <SelectField label="How urgent" value={priority} onChange={(e) => setPriority(e.target.value as typeof priority)}>
          <option value="low">Can wait</option><option value="normal">Normal</option><option value="high">Customers affected now</option>
        </SelectField>
      </div>
      <label className="flex flex-col gap-1.5">
        <span className="text-sm font-medium text-ink">Details</span>
        <textarea value={description} onChange={(e) => setDescription(e.target.value)} rows={4} placeholder="What you tried, what you see, which router or customer."
          className="w-full rounded-md border border-line-strong bg-page px-3 py-2 text-sm text-ink focus:border-teal focus:outline-none" />
      </label>
      {Object.keys(initial.context).length > 0 && <p className="text-xs text-muted">The test details are attached so Syltech can see what happened.</p>}
      <div><Button type="submit" loading={busy} disabled={title.trim().length < 4}>Send to Syltech</Button></div>
    </form>
  );
}

function TicketDrawer({ id, onClose }: { id: number; onClose: () => void }) {
  const { data: t, setData } = usePoll(() => api<SupportTicket>(`/isp/support/${id}`), 20_000, [id], `isp-support-t:${id}`);
  return (
    <div className="fixed inset-0 z-40 flex justify-end bg-black/40" role="dialog" aria-modal="true" aria-label="Support request">
      <div className="flex h-full w-full max-w-xl flex-col overflow-y-auto border-l border-line bg-page px-5 py-5">
        <div className="mb-4 flex items-start justify-between gap-3">
          {t ? (
            <div>
              <h2 className="text-lg font-medium text-ink">{t.title}</h2>
              <p className="text-xs text-muted">#{t.id} · {t.category_label} · {t.status_label}{t.assignee ? ` · with ${t.assignee}` : ""}</p>
            </div>
          ) : <span />}
          <button onClick={onClose} aria-label="Close" className="text-ink-2 hover:text-ink"><X size={18} /></button>
        </div>
        {!t ? <Spinner label="Loading" /> : (
          <Thread t={t} side="isp" onReply={async (body) => { setData(await api<SupportTicket>(`/isp/support/${id}/reply`, { method: "POST", body: { body } })); }} />
        )}
      </div>
    </div>
  );
}

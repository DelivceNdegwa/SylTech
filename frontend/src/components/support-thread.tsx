"use client";

import { useState } from "react";

import { Alert, Button, cx } from "@/components/ui";
import { ApiError } from "@/lib/api";
import { fmtDate } from "@/lib/subscribers";

export type SupportNote = { id: number; kind: "reply" | "internal" | "event"; body: string; from_isp: boolean; author: string; created_at: string };
export type SupportTicket = {
  id: number; title: string; category: string; category_label: string; priority: string; status: string; status_label: string;
  team: string; team_label: string; isp: string; isp_id: string; opened_by: string; assignee: string; assignee_id: string | null;
  created_at: string; updated_at: string; resolved_at: string | null;
  description?: string; context?: Record<string, unknown>; notes?: SupportNote[]; isp_phone?: string; isp_email?: string;
};

export const STATUS_LED: Record<string, string> = { open: "bg-led-amber", in_progress: "bg-led-green", waiting: "bg-ink-2", resolved: "bg-led-off" };

/** The conversation on a support ticket, oldest first, with a reply box. `side` decides whose messages sit right. */
export function Thread({ t, side, onReply, allowInternal }: {
  t: SupportTicket; side: "isp" | "platform"; allowInternal?: boolean;
  onReply: (body: string, internal: boolean) => Promise<void>;
}) {
  const [body, setBody] = useState("");
  const [internal, setInternal] = useState(false);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  async function send(e: React.FormEvent) {
    e.preventDefault();
    if (!body.trim()) return;
    setBusy(true); setErr("");
    try { await onReply(body.trim(), internal); setBody(""); }
    catch (e2) { setErr(e2 instanceof ApiError ? e2.message : "Couldn't send."); } finally { setBusy(false); }
  }
  const mineIsp = side === "isp";
  return (
    <div className="flex flex-col gap-3">
      {t.description && (
        <div className="rounded-lg border border-line bg-surface-2 px-4 py-3 text-sm">
          <p className="text-xs text-muted">{t.opened_by || t.isp} · {fmtDate(t.created_at)}</p>
          <p className="mt-1 whitespace-pre-wrap text-ink">{t.description}</p>
        </div>
      )}
      {t.context && Object.keys(t.context).length > 0 && (
        <details className="rounded-lg border border-line px-4 py-2.5 text-xs text-ink-2">
          <summary className="cursor-pointer">Details attached</summary>
          <pre className="mt-2 overflow-x-auto whitespace-pre-wrap font-mono">{JSON.stringify(t.context, null, 2)}</pre>
        </details>
      )}
      <ol className="flex flex-col gap-2">
        {(t.notes ?? []).map((n) => n.kind === "event" ? (
          <li key={n.id} className="text-center text-xs text-muted">{n.body} · {n.author} · {fmtDate(n.created_at)}</li>
        ) : (
          <li key={n.id} className={cx("max-w-[85%] rounded-lg px-4 py-2.5 text-sm",
            n.kind === "internal" ? "self-stretch max-w-none border border-dashed border-led-amber/60 bg-amber-soft"
              : (n.from_isp === mineIsp) ? "self-end bg-teal-soft" : "self-start border border-line bg-surface-2")}>
            <p className="text-xs text-muted">{n.kind === "internal" ? "Internal note · " : ""}{n.from_isp ? n.author || t.isp : `${n.author || "Syltech"}${side === "isp" ? " · Syltech" : ""}`} · {fmtDate(n.created_at)}</p>
            <p className="mt-1 whitespace-pre-wrap text-ink">{n.body}</p>
          </li>
        ))}
      </ol>
      <form onSubmit={send} className="flex flex-col gap-2 border-t border-line pt-3">
        {err && <Alert>{err}</Alert>}
        <textarea value={body} onChange={(e) => setBody(e.target.value)} rows={3} placeholder={internal ? "Note for the Syltech team only" : side === "isp" ? "Write to Syltech" : `Reply to ${t.isp}`}
          className={cx("w-full rounded-md border bg-page px-3 py-2 text-sm text-ink focus:outline-none", internal ? "border-led-amber/60" : "border-line-strong focus:border-teal")} />
        <div className="flex items-center justify-between gap-2">
          {allowInternal ? (
            <label className="flex items-center gap-2 text-sm text-ink-2">
              <input type="checkbox" className="size-4 accent-[var(--teal)]" checked={internal} onChange={(e) => setInternal(e.target.checked)} /> Internal note (the ISP won&rsquo;t see it)
            </label>
          ) : <span />}
          <Button type="submit" loading={busy} disabled={!body.trim()}>{internal ? "Add note" : "Send"}</Button>
        </div>
      </form>
    </div>
  );
}

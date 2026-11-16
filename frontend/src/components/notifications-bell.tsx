"use client";

import Link from "next/link";
import { useEffect, useRef, useState } from "react";
import { Bell } from "lucide-react";

import { cx } from "@/components/ui";
import { api } from "@/lib/api";
import { usePoll } from "@/lib/routers";

type Note = { id: number; kind: string; severity: "info" | "low" | "high" | "critical"; title: string; body: string; link: string; created_at: string; read_at: string | null };
type Page = { items: Note[]; next: number | null; unread: number };

function ago(iso: string) {
  const s = (Date.now() - new Date(iso).getTime()) / 1000;
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.round(s / 60)} min ago`;
  if (s < 86400) return `${Math.round(s / 3600)} h ago`;
  return new Date(iso).toLocaleDateString("en-KE", { day: "numeric", month: "short" });
}

const DOT = { info: "bg-led-green", low: "bg-led-amber", high: "bg-led-red", critical: "bg-led-red" } as const;

/** Alerts for the team: unread count polled cheaply (cached server-side), the list loaded only when opened. */
export function NotificationsBell({ placement = "side" }: { placement?: "side" | "top" }) {
  const { data, setData } = usePoll(() => api<{ unread: number }>("/notifications/unread"), 30_000, [], "notif-unread");
  const [open, setOpen] = useState(false);
  const [page, setPage] = useState<Page | null>(null);
  const [busy, setBusy] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  const unread = data?.unread ?? 0;

  useEffect(() => {
    if (!open) return;
    api<Page>("/notifications?limit=15").then((p) => { setPage(p); setData({ unread: p.unread }); }).catch(() => setPage({ items: [], next: null, unread }));
    const away = (e: PointerEvent) => !box.current?.contains(e.target as Node) && setOpen(false);
    const esc = (e: KeyboardEvent) => e.key === "Escape" && setOpen(false);
    document.addEventListener("pointerdown", away);
    document.addEventListener("keydown", esc);
    return () => { document.removeEventListener("pointerdown", away); document.removeEventListener("keydown", esc); };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  async function more() {
    if (!page?.next) return;
    setBusy(true);
    try {
      const p = await api<Page>(`/notifications?limit=15&before=${page.next}`);
      setPage({ ...p, items: [...page.items, ...p.items] });
    } finally { setBusy(false); }
  }

  async function readAll() {
    const r = await api<{ unread: number }>("/notifications/read", { method: "POST", body: { all: true } });
    setData(r);
    setPage((p) => p && { ...p, items: p.items.map((n) => ({ ...n, read_at: n.read_at ?? new Date().toISOString() })) });
  }

  return (
    <div ref={box} data-tour="bell" className="relative">
      <button onClick={() => setOpen(!open)} aria-expanded={open} aria-label={unread ? `Alerts, ${unread} unread` : "Alerts"}
        className="relative grid size-9 place-items-center rounded-md text-sidebar-ink transition-colors hover:text-ink">
        <Bell size={17} />
        {unread > 0 && (
          <span className="absolute right-0.5 top-0.5 min-w-[1.05rem] rounded-full bg-led-red px-1 text-center font-mono text-[0.62rem] leading-[1.05rem] text-white">
            {unread > 99 ? "99+" : unread}
          </span>
        )}
      </button>
      {open && (
        <div role="dialog" aria-label="Alerts"
          className={cx("z-50 w-[min(22rem,calc(100vw-1.5rem))] overflow-hidden rounded-xl border border-line bg-surface shadow-[0_24px_48px_-20px_rgb(0_0_0/0.5)]",
            placement === "side" ? "absolute left-full top-0 ml-2" : "fixed right-3 top-14")}>
          <div className="flex items-center justify-between border-b border-line px-4 py-3">
            <p className="font-medium text-ink">Alerts</p>
            {unread > 0 && <button onClick={readAll} className="text-xs text-ink-2 underline underline-offset-4 hover:text-ink">Mark all read</button>}
          </div>
          <ul className="max-h-[60vh] overflow-y-auto">
            {!page && <li className="m-4 h-20 animate-pulse rounded bg-surface-2" />}
            {page && page.items.length === 0 && <li className="px-4 py-8 text-center text-sm text-muted">No alerts yet. You&rsquo;ll hear here when a router goes down.</li>}
            {page?.items.map((n) => (
              <li key={n.id} className="border-b border-line last:border-0">
                <Link href={n.link || "#"} onClick={() => setOpen(false)} className={cx("flex gap-3 px-4 py-3 hover:bg-surface-2", !n.read_at && "bg-teal-soft")}>
                  <span className={cx("mt-1.5 size-2 shrink-0 rounded-full", DOT[n.severity])} />
                  <span className="min-w-0">
                    <span className="block text-sm font-medium text-ink">{n.title}</span>
                    {n.body && <span className="block text-sm text-ink-2">{n.body}</span>}
                    <span className="mt-0.5 block text-xs text-muted">{ago(n.created_at)}</span>
                  </span>
                </Link>
              </li>
            ))}
          </ul>
          {page?.next && <button onClick={more} disabled={busy} className="w-full border-t border-line py-2.5 text-sm text-ink-2 hover:text-ink">{busy ? "Loading…" : "Older alerts"}</button>}
        </div>
      )}
    </div>
  );
}

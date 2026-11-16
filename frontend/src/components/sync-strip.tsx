"use client";

import Link from "next/link";
import { useState } from "react";
import { RefreshCw } from "lucide-react";

import { cx, Led } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import type { SyncRow } from "@/lib/packages";
import { timeAgo, usePoll } from "@/lib/routers";

/** One line per router: are its package profiles up to date? Polls faster while anything is updating. */
export function SyncStrip() {
  const [fast, setFast] = useState(false);
  const { data, refresh } = usePoll(async () => {
    const rows = await api<SyncRow[]>("/package-sync");
    setFast(rows.some((r) => r.state === "pending" && r.status === "online"));
    return rows;
  }, fast ? 2500 : 15000, [], "package-sync");
  const [busy, setBusy] = useState<string | null>(null);
  const [err, setErr] = useState("");

  if (!data || data.length === 0) return null;

  async function syncNow(id: string) {
    setBusy(id);
    setErr("");
    try {
      await api(`/package-sync/${id}`, { method: "POST" });
      refresh();
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : "Couldn't reach Syltech.");
    } finally {
      setBusy(null);
    }
  }

  return (
    <section data-tour="sync" className="panel mb-6 px-5 py-4" aria-label="Packages on your routers">
      <h2 className="label-mono mb-3">On your routers</h2>
      <ul className="flex flex-col gap-2.5">
        {data.map((r) => {
          const offline = r.status !== "online";
          const { led, text } =
            r.state === "synced"
              ? { led: "green" as const, text: `Up to date${r.synced_at ? `, checked ${timeAgo(r.synced_at)}` : ""}` }
              : r.state === "error"
                ? { led: "red" as const, text: r.error }
                : offline
                  ? { led: "off" as const, text: "Router offline. Packages go on as soon as it's back." }
                  : { led: "amber" as const, text: "Updating…" };
          return (
            <li key={r.router_id} className="flex flex-wrap items-center gap-x-4 gap-y-1 text-sm">
              <Link href={`/routers/${r.router_id}`} className="w-full font-medium text-ink hover:text-teal sm:w-auto sm:min-w-36">{r.name}</Link>
              <span className={cx("min-w-0 flex-1", r.state === "error" && "[&_span]:text-danger-ink")}>
                <Led color={led} blink={led === "amber"}>{text}</Led>
              </span>
              {!offline && r.state !== "pending" && (
                <button onClick={() => syncNow(r.router_id)} disabled={busy === r.router_id}
                  className="inline-flex items-center gap-1.5 text-ink-2 hover:text-ink disabled:opacity-50">
                  <RefreshCw size={13} className={busy === r.router_id ? "animate-spin" : undefined} /> Check again
                </button>
              )}
            </li>
          );
        })}
      </ul>
      {err && <p className="mt-2 text-sm text-led-red">{err}</p>}
    </section>
  );
}

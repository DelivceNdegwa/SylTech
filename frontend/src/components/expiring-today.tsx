"use client";

import Link from "next/link";

import { TileHead } from "@/components/telemetry";
import { cx } from "@/components/ui";
import { api } from "@/lib/api";
import { usePoll } from "@/lib/routers";
import { displayName, phoneLocal, type SubscriberPage } from "@/lib/subscribers";

const time = (iso: string | null) =>
  iso ? new Date(iso).toLocaleTimeString("en-KE", { hour: "2-digit", minute: "2-digit", hour12: false }) : "";

/** PPPoE customers whose package ends today (Kenyan time): earlier today and later today, soonest first. */
export function ExpiringToday() {
  const { data } = usePoll(() => api<SubscriberPage>("/subscribers?kind=pppoe&state=today&page_size=100"), 60_000, [], "pppoe-today");
  if (!data || data.counts.total === 0) return null; // no PPPoE customers at all: nothing to say
  const items = [...data.items].sort((a, b) => (a.expires_at ?? "").localeCompare(b.expires_at ?? ""));
  const now = Date.now();
  const ended = items.filter((s) => s.expires_at && new Date(s.expires_at).getTime() <= now).length;
  return (
    <section data-tour="expiring-today" className="panel px-5 py-5" aria-labelledby="today-h">
      <TileHead id="today-h" title="PPPoE expiring today" note={data.total ? `${data.total} · ${ended} already ended` : "none today"} />
      {items.length === 0 ? (
        <p className="mt-3 text-sm text-ink-2">No PPPoE package ends today.</p>
      ) : (
        <ul className="mt-2 divide-y divide-line">
          {items.slice(0, 6).map((s) => {
            const gone = s.expires_at !== null && new Date(s.expires_at).getTime() <= now;
            return (
              <li key={s.id}>
                <Link href={`/subscribers/${s.id}`} className="grid grid-cols-[1fr_auto] items-baseline gap-3 py-2.5 text-sm hover:text-ink">
                  <span className="min-w-0 truncate text-ink">{displayName(s)}
                    <span className="ml-2 font-mono text-xs text-muted">{s.phone ? phoneLocal(s.phone) : s.username}</span></span>
                  <span className={cx("font-mono text-xs", gone ? "text-danger-ink" : "text-led-amber")}>
                    {gone ? `ended ${time(s.expires_at)}` : `ends ${time(s.expires_at)}`}
                  </span>
                </Link>
              </li>
            );
          })}
        </ul>
      )}
      {data.total > 0 && (
        <Link href="/subscribers?kind=pppoe&state=today" className="mt-3 inline-block text-sm text-ink-2 underline underline-offset-4 hover:text-ink">
          {data.total > 6 ? `See all ${data.total}` : "Open the list"}
        </Link>
      )}
    </section>
  );
}

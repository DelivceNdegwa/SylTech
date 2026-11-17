"use client";

import Link from "next/link";
import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Check, Circle } from "lucide-react";

import { api } from "@/lib/api";
import { usePoll } from "@/lib/routers";

export type Visibility = {
  listed: boolean; portal: string; visible_routers: number;
  checks: { key: string; ok: boolean; label: string; href: string }[];
  routers: { id: string; name: string; visible: boolean; reason: string }[];
};

export const useVisibility = () => usePoll(() => api<Visibility>("/isp/listing"), 60_000, [], "isp-listing");

/** "Can customers find you?" on the overview: listed (and how many routers show on the public map) or exactly
 * what's missing (backend: subscribers/listing.py status). */
export function ListingStatus() {
  const { data } = useVisibility();
  if (!data) return null;
  if (data.listed) return (
    <p className="flex flex-wrap items-center gap-x-3 gap-y-1 px-1 pb-1 text-sm text-ink-2" data-tour="listing">
      <span className="inline-flex items-center gap-1.5"><Check size={15} className="text-led-green" aria-hidden />
        Customers can find you: {data.visible_routers} of {data.routers.length} router{data.routers.length === 1 ? "" : "s"} on Syltech&rsquo;s public map.</span>
      <Link href={data.portal} target="_blank" className="text-ink underline underline-offset-2">See your page</Link>
      {data.visible_routers < data.routers.length && <Link href="/routers" className="text-ink underline underline-offset-2">Why not all?</Link>}
    </p>
  );
  return (
    <section className="panel px-5 py-4" aria-labelledby="listing-h" data-tour="listing">
      <h2 id="listing-h" className="font-medium">Customers can&rsquo;t find you on Syltech yet</h2>
      <p className="mt-1 text-sm text-ink-2">People searching for internet near them see providers that are ready to take their money. Finish these and you appear by yourself:</p>
      <ul className="mt-3 grid gap-1.5 sm:grid-cols-2">
        {data.checks.map((c) => (
          <li key={c.key} className="flex items-start gap-2 text-sm">
            {c.ok ? <Check size={15} className="mt-0.5 shrink-0 text-led-green" aria-hidden /> : <Circle size={9} className="mx-[3px] mt-1.5 shrink-0 text-led-amber" aria-hidden />}
            {c.ok ? <span className="text-ink-2">{c.label}</span>
              : <Link href={c.href} className="text-ink underline underline-offset-2">{c.label}</Link>}
            <span className="sr-only">{c.ok ? "(done)" : "(to do)"}</span>
          </li>
        ))}
      </ul>
    </section>
  );
}

/** "See why" next to a hidden router: a small popup with the reason, the account checklist, and where to fix it.
 * Drawn on top of the page (a portal), not inside the table, so the table's sideways scrolling can't cut it off;
 * it opens upwards when there's no room below. */
export function WhyHidden({ reason, vis }: { reason: string; vis: Visibility }) {
  const [pos, setPos] = useState<{ top?: number; bottom?: number; right: number } | null>(null);
  const btn = useRef<HTMLButtonElement>(null);
  const pop = useRef<HTMLDivElement>(null);
  const open = pos !== null;

  function toggle() {
    if (open) { setPos(null); return; }
    const r = btn.current!.getBoundingClientRect();
    const right = Math.max(8, window.innerWidth - r.right);
    setPos(window.innerHeight - r.bottom > 300 ? { top: r.bottom + 8, right } : { bottom: window.innerHeight - r.top + 8, right });
  }

  useEffect(() => {
    if (!open) return;
    const away = (e: PointerEvent) => {
      if (!pop.current?.contains(e.target as Node) && !btn.current?.contains(e.target as Node)) setPos(null);
    };
    const close = () => setPos(null);
    const esc = (e: KeyboardEvent) => { if (e.key === "Escape") { setPos(null); btn.current?.focus(); } };
    document.addEventListener("pointerdown", away);
    document.addEventListener("keydown", esc);
    window.addEventListener("resize", close);
    window.addEventListener("scroll", close, true);  // it's pinned to where the link was
    return () => {
      document.removeEventListener("pointerdown", away); document.removeEventListener("keydown", esc);
      window.removeEventListener("resize", close); window.removeEventListener("scroll", close, true);
    };
  }, [open]);

  return (
    <>
      <button ref={btn} type="button" onClick={toggle} aria-expanded={open} aria-haspopup="dialog"
        className="text-xs text-ink underline underline-offset-2">See why</button>
      {open && createPortal(
        <div ref={pop} role="dialog" aria-label="Why this router is hidden" style={{ position: "fixed", ...pos }}
          className="z-[70] w-80 max-w-[calc(100vw-16px)] rounded-lg border border-line-strong bg-surface p-4 text-left shadow-[0_16px_40px_-16px_rgb(0_0_0/0.45)]">
          <p className="text-sm font-medium text-ink">Hidden from customers</p>
          <p className="mt-1 text-sm text-ink-2">{reason}.</p>
          <p className="mt-3 text-xs text-muted">To appear when customers search near them:</p>
          <ul className="mt-1.5 flex flex-col gap-1.5">
            {vis.checks.map((c) => (
              <li key={c.key} className="flex items-start gap-2 text-sm">
                {c.ok ? <Check size={14} className="mt-0.5 shrink-0 text-led-green" aria-hidden /> : <Circle size={8} className="mx-[3px] mt-1.5 shrink-0 text-led-amber" aria-hidden />}
                {c.ok ? <span className="text-ink-2">{c.label}</span>
                  : <Link href={c.href} className="text-ink underline underline-offset-2">{c.label}</Link>}
              </li>
            ))}
          </ul>
        </div>, document.body)}
    </>
  );
}

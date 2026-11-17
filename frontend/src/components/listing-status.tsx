"use client";

import Link from "next/link";
import { useEffect, useRef, useState } from "react";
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

/** "See why" next to a hidden router: a small popup with the reason, the account checklist, and where to fix it. */
export function WhyHidden({ reason, vis }: { reason: string; vis: Visibility }) {
  const [open, setOpen] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!open) return;
    const away = (e: PointerEvent) => { if (!box.current?.contains(e.target as Node)) setOpen(false); };
    const esc = (e: KeyboardEvent) => { if (e.key === "Escape") setOpen(false); };
    document.addEventListener("pointerdown", away);
    document.addEventListener("keydown", esc);
    return () => { document.removeEventListener("pointerdown", away); document.removeEventListener("keydown", esc); };
  }, [open]);
  const missing = vis.checks.filter((c) => !c.ok);
  return (
    <div ref={box} className="relative inline-block">
      <button type="button" onClick={() => setOpen(!open)} aria-expanded={open} aria-haspopup="dialog"
        className="text-xs text-ink underline underline-offset-2">See why</button>
      {open && (
        <div role="dialog" aria-label="Why this router is hidden"
          className="absolute right-0 top-full z-30 mt-2 w-80 rounded-lg border border-line-strong bg-surface p-4 text-left shadow-[0_16px_40px_-16px_rgb(0_0_0/0.45)]">
          <p className="text-sm font-medium text-ink">Hidden from customers</p>
          <p className="mt-1 text-sm text-ink-2">{reason}.</p>
          {missing.length > 0 && (
            <>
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
            </>
          )}
        </div>
      )}
    </div>
  );
}

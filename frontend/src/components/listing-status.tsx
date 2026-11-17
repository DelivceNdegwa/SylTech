"use client";

import Link from "next/link";
import { Check, Circle } from "lucide-react";

import { api } from "@/lib/api";
import { usePoll } from "@/lib/routers";

type Status = { listed: boolean; portal: string; checks: { key: string; ok: boolean; label: string; href: string }[] };

/** "Can customers find you?": shown on the overview until the ISP appears in Syltech's public search, saying
 * exactly what's missing (backend: subscribers/listing.py status). Hidden once everything is in place. */
export function ListingStatus() {
  const { data } = usePoll(() => api<Status>("/isp/listing"), 60_000, [], "isp-listing");
  if (!data || data.listed) return null;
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

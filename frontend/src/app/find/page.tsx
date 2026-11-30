"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import { ArrowRight, Search } from "lucide-react";

import { Near } from "@/components/near-you";
import { SiteFooter, SiteNav } from "@/components/site-chrome";
import { IfSignup } from "@/components/if-signup";

type Provider = { name: string; slug: string };

/** "Find your provider": by where you are (the clay map) or by name. Customers belong to their provider,
 * so this is the way in for buying or renewing a package without being on the Wi-Fi. */
export default function FindProviderPage() {
  return (
    <div className="site flex min-h-dvh flex-col">
      <SiteNav />
      <main className="flex-1">
        <Near headingLevel={1} title="Find internet near you." />
        <ByName />
      </main>
      <SiteFooter />
    </div>
  );
}

function ByName() {
  const [q, setQ] = useState("");
  const [results, setResults] = useState<Provider[] | null>(null);
  useEffect(() => {
    if (q.trim().length < 2) { setResults(null); return; }
    const t = setTimeout(() => {
      fetch(`/api/v1/portal?q=${encodeURIComponent(q.trim())}`).then((r) => r.json()).then(setResults).catch(() => setResults([]));
    }, 250);
    return () => clearTimeout(t);
  }, [q]);
  return (
    <section className="bg-surface">
      <div className="mx-auto grid max-w-6xl gap-10 px-4 py-16 lg:grid-cols-[1fr_1fr] lg:gap-16">
        <div>
          <h2 className="text-2xl font-semibold tracking-[-0.02em] text-ink sm:text-3xl">Know your provider&rsquo;s name?</h2>
          <p className="mt-2 max-w-md text-ink-2">Go straight to their page to buy or renew a package, or to use a voucher.</p>
          <label className="relative mt-6 block max-w-md">
            <span className="sr-only">Provider name</span>
            <Search size={18} className="pointer-events-none absolute left-4 top-1/2 -translate-y-1/2 text-muted" />
            <input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Type your provider's name"
              className="h-13 w-full rounded-xl border border-line-strong bg-page py-3.5 pl-11 pr-4 text-ink placeholder:text-muted/70 focus:border-violet focus:outline-none focus:ring-3 focus:ring-violet/20" />
          </label>
          <ul className="mt-2 flex max-w-md flex-col" aria-live="polite">
            {results?.map((p) => (
              <li key={p.slug} className="flex items-center gap-3 border-b border-line last:border-0">
                <Link href={`/portal/${p.slug}`} className="group flex flex-1 items-center justify-between py-3.5">
                  <span className="font-medium text-ink group-hover:underline group-hover:underline-offset-4">{p.name}</span>
                  <ArrowRight size={18} className="text-ink-2 transition-transform group-hover:translate-x-0.5 group-hover:text-ink" />
                </Link>
                <Link href={`/account/${p.slug}`} className="shrink-0 rounded-lg border border-line-strong px-3 py-1.5 text-sm text-ink-2 hover:border-ink/40 hover:text-ink">My account</Link>
              </li>
            ))}
            {results && results.length === 0 && <li className="py-3 text-sm text-ink-2">No provider by that name uses Syltech. Check the spelling, or ask your provider for their link.</li>}
          </ul>
        </div>
        <div className="flex flex-col justify-center gap-6 lg:border-l lg:border-line lg:pl-16">
          <div>
            <h3 className="font-semibold text-ink">Already on their Wi-Fi?</h3>
            <p className="mt-1 text-ink-2">Open any website. Your provider&rsquo;s sign-in page appears by itself and recognises your phone.</p>
          </div>
          <div>
            <h3 className="font-semibold text-ink">Home internet customer?</h3>
            <p className="mt-1 text-ink-2">Pay any time from the M-Pesa menu: Paybill, your provider&rsquo;s number, and your username as the account. Or find your provider above and open <span className="text-ink">My account</span> to see your package, renew and get help.</p>
          </div>
          <p className="text-sm text-muted">Run an internet business? <Link href="/login" className="text-ink underline underline-offset-4">ISP sign in</Link><IfSignup> or <Link href="/signup" className="text-ink underline underline-offset-4">start free</Link></IfSignup>.</p>
        </div>
      </div>
    </section>
  );
}

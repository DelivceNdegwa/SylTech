"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import { ArrowRight, Search, Wifi } from "lucide-react";

import { SiteFooter, SiteNav } from "@/components/site-chrome";

type Provider = { name: string; slug: string };

/** "Customer login": internet customers belong to their provider, so find the provider first. */
export default function FindProviderPage() {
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
    <div className="flex min-h-dvh flex-col bg-black text-ink">
      <SiteNav />
      <main className="mx-auto w-full max-w-xl flex-1 px-4 py-16">
        <span className="flex size-12 items-center justify-center rounded-2xl bg-white text-black"><Wifi size={22} /></span>
        <h1 className="mt-6 text-3xl font-semibold tracking-tight text-white">Find your internet provider</h1>
        <p className="mt-2 text-ink-2">Buy or renew a package, or use a voucher, on your provider&rsquo;s page.</p>
        <label className="relative mt-8 block">
          <span className="sr-only">Provider name</span>
          <Search size={18} className="pointer-events-none absolute left-4 top-1/2 -translate-y-1/2 text-muted" />
          <input autoFocus value={q} onChange={(e) => setQ(e.target.value)} placeholder="Type your provider's name"
            className="h-14 w-full rounded-xl border border-line-strong bg-surface pl-11 pr-4 text-lg text-white placeholder:text-muted/70 focus:border-white focus:outline-none" />
        </label>
        <ul className="mt-3 flex flex-col gap-1.5" aria-live="polite">
          {results?.map((p) => (
            <li key={p.slug}>
              <Link href={`/portal/${p.slug}`} className="group flex items-center justify-between rounded-xl border border-line bg-surface px-5 py-4 hover:border-white/40">
                <span className="font-medium text-white">{p.name}</span>
                <ArrowRight size={18} className="text-ink-2 transition-transform group-hover:translate-x-0.5 group-hover:text-white" />
              </Link>
            </li>
          ))}
          {results && results.length === 0 && <li className="px-1 py-3 text-sm text-ink-2">No provider by that name uses Syltech. Check the spelling, or ask your provider for their link.</li>}
        </ul>
        <div className="mt-12 rounded-xl border border-line px-5 py-4 text-sm text-ink-2">
          <p className="text-white">On the Wi-Fi already?</p>
          <p className="mt-1">Open any website: your provider&rsquo;s sign-in page appears by itself and recognises your device.</p>
        </div>
        <p className="mt-8 text-sm text-muted">Run an ISP? <Link href="/login" className="text-white underline underline-offset-4">ISP login</Link></p>
      </main>
      <SiteFooter />
    </div>
  );
}

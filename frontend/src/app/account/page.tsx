"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useEffect, useState } from "react";
import { ArrowRight, Search, Wifi } from "lucide-react";

import { lastProvider, type LastProvider } from "@/lib/portal";

/** Customer sign-in from the Syltech website: pick your provider, then sign in on their account page.
 * A phone that signed in before goes straight back to that provider. */
export default function CustomerSignInPage() {
  const router = useRouter();
  const [last, setLast] = useState<LastProvider | null>(null);
  const [q, setQ] = useState("");
  const [results, setResults] = useState<LastProvider[] | null>(null);

  useEffect(() => setLast(lastProvider()), []);
  useEffect(() => {
    if (q.trim().length < 2) { setResults(null); return; }
    const t = setTimeout(() => {
      fetch(`/api/v1/portal?q=${encodeURIComponent(q.trim())}`).then((r) => r.json()).then(setResults).catch(() => setResults([]));
    }, 250);
    return () => clearTimeout(t);
  }, [q]);

  return (
    <main className="portal min-h-dvh bg-page text-ink">
      <div className="mx-auto flex min-h-dvh max-w-md flex-col px-4 pb-8 pt-6">
        <header className="mb-6 flex items-center gap-3">
          <span className="flex size-10 shrink-0 items-center justify-center rounded-xl bg-teal text-teal-ink"><Wifi size={20} /></span>
          <div>
            <h1 className="text-lg font-semibold text-ink">My internet account</h1>
            <p className="text-sm text-muted">For customers of providers on Syltech</p>
          </div>
        </header>

        {last && (
          <button onClick={() => router.push(`/account/${last.slug}`)}
            className="portal-rise mb-4 flex items-center justify-between rounded-2xl border border-line-strong bg-surface px-5 py-4 text-left hover:border-ink/40">
            <span>
              <span className="block text-sm text-ink-2">Continue with</span>
              <span className="block font-semibold text-ink">{last.name}</span>
            </span>
            <ArrowRight size={18} className="text-ink-2" />
          </button>
        )}

        <section className="portal-rise rounded-2xl border border-line-strong bg-surface px-5 py-6">
          <h2 className="text-xl font-semibold text-ink">{last ? "Or choose another provider" : "Who is your internet provider?"}</h2>
          <p className="mt-1 text-sm text-ink-2">Next you sign in with your username and password, your Wi-Fi login code, or a code by SMS.</p>
          <label className="relative mt-5 block">
            <span className="sr-only">Provider name</span>
            <Search size={18} className="pointer-events-none absolute left-4 top-1/2 -translate-y-1/2 text-muted" />
            <input autoFocus value={q} onChange={(e) => setQ(e.target.value)} placeholder="Type your provider's name"
              className="h-12 w-full rounded-xl border border-line-strong bg-page pl-11 pr-4 text-lg text-ink placeholder:text-muted/60 focus:border-ink focus:outline-none" />
          </label>
          <ul className="mt-2 flex flex-col" aria-live="polite">
            {results?.map((p) => (
              <li key={p.slug} className="border-b border-line last:border-0">
                <Link href={`/account/${p.slug}`} className="group flex items-center justify-between py-3.5">
                  <span className="font-medium text-ink group-hover:underline group-hover:underline-offset-4">{p.name}</span>
                  <ArrowRight size={18} className="text-ink-2 transition-transform group-hover:translate-x-0.5" />
                </Link>
              </li>
            ))}
            {results && results.length === 0 && (
              <li className="py-3 text-sm text-ink-2">No provider by that name uses Syltech. Check the spelling: it&rsquo;s on your Wi-Fi page and your payment SMS.</li>
            )}
          </ul>
        </section>

        <p className="mt-4 text-center text-sm text-ink-2">
          Need a package instead? <Link href="/find" className="text-ink underline underline-offset-4">Find internet near you</Link>
        </p>
        <p className="mt-auto pt-10 text-center text-xs text-muted">
          Run an internet business? <Link href="/login" className="underline underline-offset-2 hover:text-ink">ISP sign in</Link>
        </p>
      </div>
    </main>
  );
}

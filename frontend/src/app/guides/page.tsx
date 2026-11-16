"use client";

import Link from "next/link";
import { useEffect, useMemo, useState } from "react";
import { ArrowRight, Search } from "lucide-react";

import { CATEGORY, SiteFooter, SiteNav, type SitePost } from "@/components/site-chrome";
import { cx } from "@/components/ui";

/** Guides index: an editorial list, with the setup guide first for people who are just starting. */
export default function GuidesPage() {
  const [posts, setPosts] = useState<SitePost[] | null>(null);
  const [cat, setCat] = useState("");
  const [q, setQ] = useState("");
  useEffect(() => { fetch("/api/v1/site/posts").then((r) => r.json()).then(setPosts).catch(() => setPosts([])); }, []);
  const cats = useMemo(() => [...new Set((posts ?? []).map((p) => p.category))], [posts]);
  const filtering = Boolean(cat || q.trim());
  const shown = (posts ?? []).filter((p) => (!cat || p.category === cat) &&
    (!q.trim() || `${p.title} ${p.summary} ${p.tags.join(" ")}`.toLowerCase().includes(q.trim().toLowerCase())));
  // "Start here": the first setup guide, unless someone is searching or filtering
  const start = !filtering ? (posts ?? []).find((p) => p.category === "setup") ?? null : null;
  const rest = shown.filter((p) => p !== start);

  return (
    <div className="site min-h-dvh">
      <SiteNav />
      <main className="mx-auto max-w-6xl px-4 py-14 sm:py-20">
        <h1 className="max-w-3xl text-4xl font-semibold leading-tight tracking-[-0.03em] text-ink sm:text-5xl">Guides from real MikroTik setups.</h1>
        <p className="mt-4 max-w-xl text-lg text-ink-2">How to set things up with Syltech, and the things that trip people up, written from networks we&rsquo;ve actually run.</p>

        {start && (
          <Link href={`/guides/${start.slug}`}
            className="group mt-12 grid gap-6 rounded-2xl bg-ink px-7 py-8 text-page shadow-[0_16px_40px_-20px_rgb(30_26_43/0.5)] sm:grid-cols-[1fr_auto] sm:items-end sm:px-10 sm:py-10">
            <div>
              <p className="text-sm text-page/70">Start here · {start.reading_minutes} min</p>
              <h2 className="mt-2 max-w-2xl text-2xl font-semibold leading-snug tracking-[-0.02em] sm:text-3xl">{start.title}</h2>
              <p className="mt-3 max-w-xl text-page/80">{start.summary}</p>
            </div>
            <span className="inline-flex h-11 items-center gap-2 self-start rounded-xl bg-page px-4 font-semibold text-ink sm:self-end">
              Read the guide <ArrowRight size={16} className="transition-transform group-hover:translate-x-0.5" />
            </span>
          </Link>
        )}

        <div className="mt-14 flex flex-wrap items-center gap-2">
          <Chip on={!cat} onClick={() => setCat("")}>All</Chip>
          {cats.map((c) => <Chip key={c} on={cat === c} onClick={() => setCat(c)}>{CATEGORY[c] ?? c}</Chip>)}
          <label className="relative w-full sm:ml-auto sm:w-72">
            <span className="sr-only">Search guides</span>
            <Search size={16} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted" />
            <input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Search, e.g. winbox"
              className="h-10 w-full rounded-lg border border-line-strong bg-surface pl-9 pr-3 text-sm placeholder:text-muted/80 focus:border-violet focus:outline-none" />
          </label>
        </div>

        <ul className="mt-6 divide-y divide-line border-y border-line" aria-live="polite">
          {posts === null ? [0, 1, 2].map((i) => <li key={i} className="py-6"><div className="h-14 animate-pulse rounded bg-surface" /></li>)
            : rest.length === 0 ? <li className="py-8 text-ink-2">{filtering ? "No guides match." : "More guides are on the way."}</li>
            : rest.map((p) => (
              <li key={p.slug}>
                <Link href={`/guides/${p.slug}`} className="group grid gap-2 py-6 sm:grid-cols-[150px_minmax(0,1fr)_auto] sm:items-baseline sm:gap-8">
                  <span className="text-sm text-ink-2">{CATEGORY[p.category] ?? p.category}</span>
                  <span>
                    <span className="block text-lg font-medium text-ink group-hover:underline group-hover:underline-offset-4">{p.title}</span>
                    <span className="mt-1 block text-ink-2">{p.summary}</span>
                    {p.tags.length > 0 && <span className="mt-2 block text-xs text-muted">{p.tags.join(" · ")}</span>}
                  </span>
                  <span className="text-sm tabular-nums text-muted">{p.reading_minutes} min</span>
                </Link>
              </li>
            ))}
        </ul>
      </main>
      <SiteFooter />
    </div>
  );
}

function Chip({ on, onClick, children }: { on: boolean; onClick: () => void; children: React.ReactNode }) {
  return <button onClick={onClick} aria-pressed={on} className={cx("h-9 rounded-full border px-3.5 text-sm", on ? "border-ink bg-ink text-page" : "border-line-strong text-ink-2 hover:text-ink")}>{children}</button>;
}

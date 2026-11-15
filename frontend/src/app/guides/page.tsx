"use client";

import Link from "next/link";
import { useEffect, useMemo, useState } from "react";
import { ArrowRight, Search } from "lucide-react";

import { CATEGORY, SiteFooter, SiteNav, type SitePost } from "@/components/site-chrome";
import { cx } from "@/components/ui";

export default function GuidesPage() {
  const [posts, setPosts] = useState<SitePost[] | null>(null);
  const [cat, setCat] = useState("");
  const [q, setQ] = useState("");
  useEffect(() => { fetch("/api/v1/site/posts").then((r) => r.json()).then(setPosts).catch(() => setPosts([])); }, []);
  const cats = useMemo(() => [...new Set((posts ?? []).map((p) => p.category))], [posts]);
  const shown = (posts ?? []).filter((p) => (!cat || p.category === cat) &&
    (!q.trim() || `${p.title} ${p.summary} ${p.tags.join(" ")}`.toLowerCase().includes(q.trim().toLowerCase())));
  return (
    <div className="site min-h-dvh">
      <SiteNav />
      <main className="mx-auto max-w-6xl px-4 py-14">
        <p className="text-sm font-medium text-coral">Guides</p>
        <h1 className="mt-2 text-4xl font-semibold tracking-tight text-ink">Setups, how-tos and gotchas</h1>
        <p className="mt-3 max-w-xl text-ink-2">Practical guides for running MikroTik networks with Syltech, written from real setups, including the things that trip people up.</p>
        <div className="mt-8 flex flex-wrap items-center gap-2">
          <Chip on={!cat} onClick={() => setCat("")}>All</Chip>
          {cats.map((c) => <Chip key={c} on={cat === c} onClick={() => setCat(c)}>{CATEGORY[c] ?? c}</Chip>)}
          <label className="relative ml-auto w-full sm:w-72">
            <span className="sr-only">Search guides</span>
            <Search size={16} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted" />
            <input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Search guides, e.g. winbox"
              className="h-10 w-full rounded-lg border border-line-strong bg-white pl-9 pr-3 text-sm placeholder:text-muted/80 focus:border-violet focus:outline-none" />
          </label>
        </div>
        <div className="mt-8 grid gap-1.5 md:grid-cols-2 lg:grid-cols-3">
          {posts === null ? [0, 1, 2].map((i) => <div key={i} className="h-52 animate-pulse rounded-xl bg-surface" />)
            : shown.length === 0 ? <p className="text-ink-2">No guides match.</p>
            : shown.map((p) => (
              <Link key={p.slug} href={`/guides/${p.slug}`} className="group flex flex-col rounded-xl border border-line bg-surface px-6 py-6 transition-colors hover:border-white/30">
                <span className="text-sm font-medium text-coral">{CATEGORY[p.category] ?? p.category} · {p.reading_minutes} min read</span>
                <h2 className="mt-3 text-lg font-medium text-ink">{p.title}</h2>
                <p className="mt-2 flex-1 text-sm text-ink-2">{p.summary}</p>
                {p.tags.length > 0 && <p className="mt-4 flex flex-wrap gap-1.5">{p.tags.map((t) => <span key={t} className="rounded border border-line-strong px-1.5 py-0.5 font-mono text-[11px] text-muted">{t}</span>)}</p>}
                <span className="mt-4 inline-flex items-center gap-1 text-sm text-ink">Read <ArrowRight size={14} className="transition-transform group-hover:translate-x-0.5" /></span>
              </Link>
            ))}
        </div>
      </main>
      <SiteFooter />
    </div>
  );
}

function Chip({ on, onClick, children }: { on: boolean; onClick: () => void; children: React.ReactNode }) {
  return <button onClick={onClick} aria-pressed={on} className={cx("h-9 rounded-full border px-3.5 text-sm", on ? "border-ink bg-ink text-page" : "border-line-strong text-ink-2 hover:text-ink")}>{children}</button>;
}

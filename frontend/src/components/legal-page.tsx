"use client";

import { useEffect, useState } from "react";

import { Markdown } from "@/components/markdown";
import { SiteFooter, SiteNav } from "@/components/site-chrome";

type Page = { kind: string; title: string; body: string; version: number; updated_at: string };

/** /privacy and /terms: the client's own text, shown once published (Platform → Site content → Legal pages). */
export function LegalPage({ kind }: { kind: "privacy" | "terms" }) {
  const [page, setPage] = useState<Page | null>(null);
  const [missing, setMissing] = useState(false);
  useEffect(() => {
    fetch(`/api/v1/site/legal/${kind}`).then((r) => (r.ok ? r.json() : Promise.reject())).then(setPage).catch(() => setMissing(true));
  }, [kind]);
  return (
    <div className="site min-h-dvh">
      <SiteNav />
      <main className="mx-auto max-w-3xl px-4 py-14 sm:py-20">
        {missing ? (
          <>
            <h1 className="text-3xl font-semibold tracking-[-0.02em] text-ink">{kind === "privacy" ? "Privacy notice" : "Terms of use"}</h1>
            <p className="mt-3 text-ink-2">This page is being prepared. For questions about your data, contact your internet provider or Syltech.</p>
          </>
        ) : !page ? <div className="h-96 animate-pulse rounded-xl bg-surface" /> : (
          <article>
            <h1 className="text-4xl font-semibold leading-tight tracking-[-0.03em] text-ink">{page.title}</h1>
            <p className="mt-3 text-sm text-muted">Last updated {new Date(page.updated_at).toLocaleDateString("en-KE", { day: "numeric", month: "long", year: "numeric" })} · version {page.version}</p>
            <div className="mt-8 border-t border-line pt-2"><Markdown source={page.body} /></div>
          </article>
        )}
      </main>
      <SiteFooter />
    </div>
  );
}

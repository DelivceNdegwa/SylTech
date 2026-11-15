"use client";

import Link from "next/link";
import { use, useEffect, useState } from "react";
import { ArrowLeft } from "lucide-react";

import { Markdown } from "@/components/markdown";
import { CATEGORY, SiteFooter, SiteNav, type SitePost } from "@/components/site-chrome";

type Post = SitePost & { body: string; author: string };

export default function GuidePage({ params }: { params: Promise<{ slug: string }> }) {
  const { slug } = use(params);
  const [post, setPost] = useState<Post | null>(null);
  const [missing, setMissing] = useState(false);
  const [progress, setProgress] = useState(0);
  useEffect(() => {
    fetch(`/api/v1/site/posts/${encodeURIComponent(slug)}`).then((r) => (r.ok ? r.json() : Promise.reject())).then(setPost).catch(() => setMissing(true));
  }, [slug]);
  useEffect(() => {
    const on = () => { const h = document.documentElement; setProgress(Math.min(1, h.scrollTop / Math.max(1, h.scrollHeight - h.clientHeight))); };
    window.addEventListener("scroll", on, { passive: true });
    return () => window.removeEventListener("scroll", on);
  }, []);
  const headings = post ? [...post.body.matchAll(/^#{2,3}\s+(.+)$/gm)].map((m) => ({ text: m[1], id: m[1].toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "") })) : [];
  return (
    <div className="site min-h-dvh">
      <div className="fixed inset-x-0 top-0 z-50 h-0.5 bg-violet transition-[width]" style={{ width: `${progress * 100}%` }} aria-hidden />
      <SiteNav />
      <main className="mx-auto max-w-6xl px-4 py-12">
        <Link href="/guides" className="inline-flex items-center gap-1.5 text-sm text-ink-2 hover:text-ink"><ArrowLeft size={15} /> All guides</Link>
        {missing ? <p className="mt-10 text-ink-2">This guide isn&rsquo;t available.</p> : !post ? <div className="mt-10 h-96 animate-pulse rounded-xl bg-surface" /> : (
          <div className="mt-8 grid gap-12 lg:grid-cols-[minmax(0,1fr)_240px]">
            <article className="max-w-3xl">
              <p className="text-sm font-medium text-coral">{CATEGORY[post.category] ?? post.category} · {post.reading_minutes} min read</p>
              <h1 className="mt-3 text-3xl font-semibold leading-tight tracking-tight text-ink sm:text-4xl">{post.title}</h1>
              <p className="mt-4 text-lg text-ink-2">{post.summary}</p>
              <p className="mt-4 text-sm text-muted">{post.author}{post.published_at ? ` · ${new Date(post.published_at).toLocaleDateString("en-KE", { day: "numeric", month: "long", year: "numeric" })}` : ""}</p>
              <div className="mt-8 border-t border-line pt-2"><Markdown source={post.body} /></div>
            </article>
            {headings.length > 1 && (
              <nav className="hidden lg:block" aria-label="On this page">
                <div className="sticky top-24">
                  <p className="text-sm font-medium text-coral">On this page</p>
                  <ul className="mt-3 flex flex-col gap-2 border-l border-line pl-4 text-sm">
                    {headings.map((h) => <li key={h.id}><a href={`#${h.id}`} className="text-ink-2 hover:text-ink">{h.text}</a></li>)}
                  </ul>
                </div>
              </nav>
            )}
          </div>
        )}
      </main>
      <SiteFooter />
    </div>
  );
}

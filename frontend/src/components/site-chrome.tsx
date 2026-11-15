"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import { ArrowRight, Menu, Search, UserRound, X } from "lucide-react";

import { cx } from "@/components/ui";

/** The site's mark on the gate: the signal bars painted on a plate, with the name in stencil. */
function Mark({ light = true }: { light?: boolean }) {
  return (
    <span className={cx("inline-flex items-center gap-2.5", light ? "text-stencil-white" : "text-rail")}>
      <svg width="22" height="22" viewBox="0 0 22 22" aria-hidden="true">
        <rect x="1" y="13" width="5" height="8" rx="1" fill="currentColor" opacity="0.55" />
        <rect x="8.5" y="7.5" width="5" height="13.5" rx="1" fill="currentColor" opacity="0.8" />
        <rect x="16" y="1" width="5" height="20" rx="1" fill="var(--sun)" />
      </svg>
      <span className="stencil text-[1.7rem] leading-none tracking-[0.03em]">Syltech</span>
    </span>
  );
}

const LINKS = [
  { href: "/#near", id: "near", label: "Find internet" },
  { href: "/#features", id: "features", label: "How it works" },
  { href: "/#pricing", id: "pricing", label: "Pricing" },
  { href: "/guides", id: "guides", label: "Guides" },
  { href: "/#faq", id: "faq", label: "FAQ" },
];

/** Which landing section is on screen, for the nav's active pill. */
function useSection(enabled: boolean) {
  const [id, setId] = useState<string | null>(null);
  useEffect(() => {
    if (!enabled) return;
    const els = LINKS.map((l) => document.getElementById(l.id)).filter(Boolean) as HTMLElement[];
    const io = new IntersectionObserver((es) => {
      const hit = es.filter((e) => e.isIntersecting).sort((x, y) => y.intersectionRatio - x.intersectionRatio)[0];
      if (hit) setId(hit.target.id);
    }, { rootMargin: "-35% 0px -55% 0px", threshold: [0, 0.25, 0.5] });
    els.forEach((e) => io.observe(e));
    const top = () => { if (window.scrollY < window.innerHeight * 0.5) setId(null); };
    window.addEventListener("scroll", top, { passive: true });
    return () => { io.disconnect(); window.removeEventListener("scroll", top); };
  }, [enabled]);
  return id;
}

/**
 * Floating nav: it sits on the page instead of boxing it in. A capsule of links (the section you're
 * in gets the solid pill), the name in the middle, and on the right a real search for your area plus
 * the ISP door. Over the landing's map it floats; on other pages it rides at the top.
 */
export function SiteNav({ overlay = false }: { overlay?: boolean }) {
  const [open, setOpen] = useState(false);
  const [q, setQ] = useState("");
  const active = useSection(overlay);
  useEffect(() => {
    if (!open) return;
    const esc = (e: KeyboardEvent) => e.key === "Escape" && setOpen(false);
    window.addEventListener("keydown", esc);
    return () => window.removeEventListener("keydown", esc);
  }, [open]);
  const find = (e: React.FormEvent) => {
    e.preventDefault();
    const query = q.trim();
    if (overlay) {
      window.dispatchEvent(new CustomEvent("syltech:find", { detail: query }));
      document.getElementById("near")?.scrollIntoView({ behavior: "smooth", block: "start" });
    } else {
      window.location.href = `/?area=${encodeURIComponent(query)}#near`;
    }
    setQ("");
  };
  const capsule = "rounded-full bg-stencil-white/88 shadow-[0_10px_30px_-14px_rgb(23_21_31/0.45)] ring-1 ring-rail/10 backdrop-blur-md";
  return (
    <header className={cx("z-40 px-3 pt-3 sm:px-5", overlay ? "fixed inset-x-0 top-0" : "sticky top-0 bg-limewash/80 pb-3 backdrop-blur-md")}>
      <div className="mx-auto grid max-w-[1400px] grid-cols-[1fr_auto_1fr] items-center gap-3">
        <nav aria-label="Site" className={cx("hidden items-center gap-0.5 justify-self-start p-1 lg:flex", capsule)}>
          {LINKS.map((l) => (
            <Link key={l.href} href={l.href} aria-current={active === l.id ? "true" : undefined}
              className={cx("rounded-full px-3.5 py-2 text-[0.92rem] font-medium transition-colors",
                active === l.id ? "bg-rail text-stencil-white" : "text-rail/75 hover:bg-rail/[0.06] hover:text-rail")}>
              {l.label}
            </Link>
          ))}
        </nav>
        <Link href="/" aria-label="Syltech home" className={cx("col-start-1 justify-self-start px-4 py-2 lg:col-start-2 lg:justify-self-center", capsule)}>
          <Mark light={false} />
        </Link>
        <div className="col-start-3 flex items-center justify-end gap-2">
          <form onSubmit={find} role="search" className={cx("hidden h-11 items-center gap-2 pl-4 pr-1 xl:flex", capsule)}>
            <Search size={16} className="text-rail/60" aria-hidden="true" />
            <input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Your estate or town" aria-label="Find internet in your estate or town"
              className="w-40 bg-transparent text-[0.92rem] text-rail placeholder:text-rail/50 focus:outline-none" />
            <button className="flex size-9 items-center justify-center rounded-full bg-sun text-rail transition-transform hover:scale-105" aria-label="Find internet here"><ArrowRight size={16} /></button>
          </form>
          <Link href="/login" aria-label="ISP login" title="ISP login" className={cx("hidden size-11 items-center justify-center text-rail transition-colors hover:bg-stencil-white lg:flex", capsule)}>
            <UserRound size={18} />
          </Link>
          <Link href="/signup" className="hidden h-11 items-center rounded-full bg-rail px-5 text-[0.92rem] font-semibold text-stencil-white shadow-[0_10px_30px_-14px_rgb(23_21_31/0.6)] transition-colors hover:bg-[#2b2838] lg:flex">
            Start as an ISP
          </Link>
          <button className={cx("flex size-11 items-center justify-center text-rail lg:hidden", capsule)} onClick={() => setOpen(!open)} aria-label={open ? "Close menu" : "Open menu"} aria-expanded={open}>
            {open ? <X size={20} /> : <Menu size={20} />}
          </button>
        </div>
      </div>
      {open && (
        <div className="mx-auto mt-2 max-w-[1400px] rounded-3xl bg-stencil-white p-3 shadow-[0_24px_48px_-20px_rgb(23_21_31/0.5)] lg:hidden" style={{ animation: "fade-up .3s cubic-bezier(.16,1,.3,1)" }}>
          <form onSubmit={(e) => { find(e); setOpen(false); }} role="search" className="flex h-12 items-center gap-2 rounded-full bg-limewash pl-4 pr-1">
            <Search size={16} className="text-rail/60" aria-hidden="true" />
            <input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Your estate or town" aria-label="Find internet in your estate or town"
              className="min-w-0 flex-1 bg-transparent text-rail placeholder:text-rail/50 focus:outline-none" />
            <button className="flex size-10 items-center justify-center rounded-full bg-sun text-rail" aria-label="Find internet here"><ArrowRight size={17} /></button>
          </form>
          <nav aria-label="Site" className="mt-2 flex flex-col">
            {LINKS.map((l) => <Link key={l.href} href={l.href} onClick={() => setOpen(false)} className="rounded-2xl px-4 py-3 text-lg font-medium text-rail hover:bg-limewash">{l.label}</Link>)}
          </nav>
          <div className="mt-2 grid grid-cols-2 gap-2">
            <Link href="/login" onClick={() => setOpen(false)} className="flex h-12 items-center justify-center gap-2 rounded-full bg-limewash font-semibold text-rail"><UserRound size={17} /> ISP login</Link>
            <Link href="/signup" onClick={() => setOpen(false)} className="flex h-12 items-center justify-center rounded-full bg-rail font-semibold text-stencil-white">Start as an ISP</Link>
          </div>
        </div>
      )}
    </header>
  );
}

export function SiteFooter() {
  return (
    <footer className="bg-rail text-stencil-white">
      <div className="mx-auto grid max-w-[1400px] gap-10 px-4 py-14 sm:grid-cols-[1.4fr_1fr_1fr]">
        <div>
          <Mark />
          <p className="mt-4 max-w-sm text-sm text-stencil-white/65">ISP management for MikroTik networks in Kenya: routers, packages, customers and M-Pesa in one place.</p>
        </div>
        <div className="flex flex-col gap-1.5 text-sm">
          <p className="stencil mb-1 text-lg text-stencil-white">Customers</p>
          <Link href="/#near" className="text-stencil-white/75 hover:text-stencil-white">Find internet near you</Link>
          <Link href="/find" className="text-stencil-white/75 hover:text-stencil-white">Log in to your Wi-Fi</Link>
          <Link href="/#faq" className="text-stencil-white/75 hover:text-stencil-white">Questions</Link>
        </div>
        <div className="flex flex-col gap-1.5 text-sm">
          <p className="stencil mb-1 text-lg text-stencil-white">Internet providers</p>
          <Link href="/#features" className="text-stencil-white/75 hover:text-stencil-white">How it works</Link>
          <Link href="/#pricing" className="text-stencil-white/75 hover:text-stencil-white">Pricing</Link>
          <Link href="/guides" className="text-stencil-white/75 hover:text-stencil-white">Guides</Link>
          <Link href="/login" className="text-stencil-white/75 hover:text-stencil-white">ISP login</Link>
          <Link href="/signup" className="text-stencil-white/75 hover:text-stencil-white">Create an ISP account</Link>
        </div>
      </div>
      <p className="mx-auto max-w-[1400px] border-t border-white/10 px-4 py-6 text-xs text-stencil-white/50">© {new Date().getFullYear()} Syltech Telecom</p>
    </footer>
  );
}

export type SitePost = { slug: string; title: string; summary: string; category: string; tags: string[]; reading_minutes: number; published_at: string | null };
export type SiteFaq = { id: number; question: string; answer: string; audience: "isp" | "customer" | "both" };
export const CATEGORY = { setup: "Setup guide", gotcha: "Gotcha", howto: "How-to", news: "News" } as Record<string, string>;

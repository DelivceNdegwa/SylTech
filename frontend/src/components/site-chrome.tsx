"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import { Menu, X } from "lucide-react";

import { cx, Logo } from "@/components/ui";

const LINKS = [
  { href: "/#features", label: "Features" },
  { href: "/#pricing", label: "Pricing" },
  { href: "/guides", label: "Guides" },
  { href: "/#faq", label: "FAQ" },
];

/** Top bar for the public site: always reachable logins for both kinds of user. */
export function SiteNav() {
  const [scrolled, setScrolled] = useState(false);
  const [open, setOpen] = useState(false);
  useEffect(() => {
    const on = () => setScrolled(window.scrollY > 8);
    on();
    window.addEventListener("scroll", on, { passive: true });
    return () => window.removeEventListener("scroll", on);
  }, []);
  return (
    <header className={cx("sticky top-0 z-40 transition-colors", scrolled ? "border-b border-line bg-page/85 backdrop-blur-xl" : "border-b border-transparent")}>
      <div className="mx-auto flex h-16 max-w-6xl items-center gap-6 px-4">
        <Link href="/" aria-label="Syltech home"><Logo /></Link>
        <nav className="hidden flex-1 items-center gap-1 md:flex" aria-label="Site">
          {LINKS.map((l) => <Link key={l.href} href={l.href} className="rounded-md px-3 py-2 text-sm text-ink-2 hover:text-ink">{l.label}</Link>)}
        </nav>
        <div className="ml-auto hidden items-center gap-2 md:flex">
          <Link href="/find" className="rounded-lg px-3 py-2 text-sm text-ink-2 hover:text-ink">Customer login</Link>
          <Link href="/login" className="rounded-lg border border-line-strong px-3.5 py-2 text-sm text-ink hover:border-ink/40">ISP login</Link>
          <Link href="/signup" className="rounded-lg bg-ink px-3.5 py-2 text-sm font-semibold text-page hover:bg-[#35304a]">Start free</Link>
        </div>
        <button className="ml-auto p-2 text-ink md:hidden" onClick={() => setOpen(!open)} aria-label={open ? "Close menu" : "Open menu"} aria-expanded={open}>
          {open ? <X size={22} /> : <Menu size={22} />}
        </button>
      </div>
      {open && (
        <div className="border-t border-line bg-page px-4 pb-5 pt-2 md:hidden">
          {LINKS.map((l) => <Link key={l.href} href={l.href} onClick={() => setOpen(false)} className="block py-3 text-ink-2">{l.label}</Link>)}
          <div className="mt-3 grid grid-cols-2 gap-2">
            <Link href="/find" className="rounded-lg border border-line-strong py-3 text-center text-sm text-ink">Customer login</Link>
            <Link href="/login" className="rounded-lg border border-line-strong py-3 text-center text-sm text-ink">ISP login</Link>
          </div>
          <Link href="/signup" className="mt-2 block rounded-lg bg-ink py-3 text-center text-sm font-semibold text-page">Start free</Link>
        </div>
      )}
    </header>
  );
}

export function SiteFooter() {
  return (
    <footer className="border-t border-line">
      <div className="mx-auto grid max-w-6xl gap-8 px-4 py-12 sm:grid-cols-4">
        <div className="sm:col-span-2">
          <Logo />
          <p className="mt-3 max-w-sm text-sm text-muted">ISP management for MikroTik networks in Kenya: routers, packages, customers and M-Pesa in one place.</p>
        </div>
        <div className="flex flex-col gap-2 text-sm">
          <p className="text-sm font-semibold text-ink">Product</p>
          <Link href="/#features" className="text-ink-2 hover:text-ink">Features</Link>
          <Link href="/#pricing" className="text-ink-2 hover:text-ink">Pricing</Link>
          <Link href="/guides" className="text-ink-2 hover:text-ink">Guides</Link>
        </div>
        <div className="flex flex-col gap-2 text-sm">
          <p className="text-sm font-semibold text-ink">Sign in</p>
          <Link href="/login" className="text-ink-2 hover:text-ink">ISP dashboard</Link>
          <Link href="/find" className="text-ink-2 hover:text-ink">Internet customers</Link>
          <Link href="/signup" className="text-ink-2 hover:text-ink">Create an ISP account</Link>
        </div>
      </div>
      <p className="mx-auto max-w-6xl px-4 pb-8 text-xs text-muted">© {new Date().getFullYear()} Syltech Telecom</p>
    </footer>
  );
}

export type SitePost = { slug: string; title: string; summary: string; category: string; tags: string[]; reading_minutes: number; published_at: string | null };
export type SiteFaq = { id: number; question: string; answer: string; audience: "isp" | "customer" | "both" };
export const CATEGORY = { setup: "Setup guide", gotcha: "Gotcha", howto: "How-to", news: "News" } as Record<string, string>;

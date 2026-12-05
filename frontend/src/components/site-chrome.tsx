"use client";

import Link from "next/link";
import { useEffect, useRef, useState } from "react";
import { ChevronDown } from "lucide-react";

import { ThemeToggle } from "@/components/theme-toggle";
import { cx, Logo } from "@/components/ui";
import { useSignupOpen } from "@/lib/signup";

const LINKS = [
  { href: "/#features", id: "features", label: "Features" },
  { href: "/#pricing", id: "pricing", label: "Pricing" },
  { href: "/guides", id: "", label: "Guides" },
  { href: "/#faq", id: "faq", label: "FAQ" },
];

const SIGN_IN = [
  { href: "/account", label: "Internet customer", hint: "Your package, time left, renewals and help" },
  { href: "/login", label: "Internet provider", hint: "Your Syltech dashboard" },
];
const START = [
  { href: "/find", label: "I want internet", hint: "Find a provider near you and buy a package" },
  { href: "/signup", label: "I run an ISP", hint: "Set up your workspace: free to start" },
];

/** Which landing section is on screen, so its link can carry a quiet underline. */
function useSection() {
  const [id, setId] = useState("");
  useEffect(() => {
    const els = LINKS.map((l) => l.id && document.getElementById(l.id)).filter(Boolean) as HTMLElement[];
    if (!els.length) return;
    // A thin band across the middle of the screen; the innermost listed section in it wins (pricing sits inside features).
    const inBand = new Set<string>();
    const io = new IntersectionObserver((es) => {
      es.forEach((e) => (e.isIntersecting ? inBand.add(e.target.id) : inBand.delete(e.target.id)));
      setId(["pricing", "faq", "features"].find((x) => inBand.has(x)) ?? "");
    }, { rootMargin: "-45% 0px -50% 0px" });
    els.forEach((e) => io.observe(e));
    return () => io.disconnect();
  }, []);
  return id;
}

/** Sign-in chooser: one quiet link that asks "which kind of account?" instead of two buttons. */
/** A small dropdown in the nav ("Sign in", "Start free"): one entry for customers, one for ISPs. */
function NavMenu({ label, items, solid = false }: { label: string; items: typeof SIGN_IN; solid?: boolean }) {
  const [open, setOpen] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!open) return;
    const away = (e: PointerEvent) => !box.current?.contains(e.target as Node) && setOpen(false);
    const esc = (e: KeyboardEvent) => e.key === "Escape" && setOpen(false);
    document.addEventListener("pointerdown", away);
    document.addEventListener("keydown", esc);
    return () => { document.removeEventListener("pointerdown", away); document.removeEventListener("keydown", esc); };
  }, [open]);
  return (
    <div ref={box} className="relative">
      <button onClick={() => setOpen(!open)} aria-expanded={open} aria-haspopup="true"
        className={cx("inline-flex items-center gap-1 rounded-full px-3 py-1.5 text-sm transition-colors",
          solid ? "ml-1 bg-ink pl-4 font-medium text-page hover:bg-teal-hover" : "text-ink-2 hover:text-ink")}>
        {label} <ChevronDown size={14} className={cx("transition-transform duration-200", open && "rotate-180")} />
      </button>
      <div className={cx("absolute right-0 top-full mt-3 w-64 origin-top-right rounded-xl border border-line bg-surface p-1.5 shadow-[0_18px_40px_-18px_rgb(30_26_43/0.35)] transition duration-150",
        open ? "visible scale-100 opacity-100" : "invisible scale-[0.98] opacity-0")}>
        {items.map((s) => (
          <Link key={s.href} href={s.href} onClick={() => setOpen(false)} tabIndex={open ? 0 : -1}
            className="block rounded-lg px-3 py-2.5 hover:bg-surface-2">
            <span className="block text-sm font-medium text-ink">{s.label}</span>
            <span className="block text-xs text-muted">{s.hint}</span>
          </Link>
        ))}
      </div>
    </div>
  );
}

/** The floating nav: three quiet capsules (links, name, account), after the user's reference shots.
 *  On the landing page it floats over the map (overlay); elsewhere it sits at the top of the page. */
export function SiteNav({ overlay = false }: { overlay?: boolean }) {
  const [scrolled, setScrolled] = useState(false);
  const [open, setOpen] = useState(false);
  const active = useSection();
  const signupOpen = useSignupOpen();
  useEffect(() => {
    const on = () => setScrolled(window.scrollY > 8);
    on();
    window.addEventListener("scroll", on, { passive: true });
    return () => window.removeEventListener("scroll", on);
  }, []);
  useEffect(() => { document.body.style.overflow = open ? "hidden" : ""; return () => { document.body.style.overflow = ""; }; }, [open]);
  const capsule = cx("rounded-full border transition-[background-color,border-color,box-shadow] duration-300",
    scrolled || !overlay ? "border-line bg-surface/85 shadow-[0_8px_24px_-16px_rgb(20_16_30/0.35)] backdrop-blur-xl" : "border-line/70 bg-surface/70 backdrop-blur-md");
  return (
    <header className={cx("inset-x-0 top-0 z-40", overlay ? "fixed" : "sticky bg-gradient-to-b from-page from-60% to-page/0")}>
      <div className="mx-auto grid h-[4.5rem] max-w-6xl grid-cols-[1fr_auto] items-center gap-3 px-4 lg:grid-cols-[1fr_auto_1fr]">
        <nav className={cx(capsule, "hidden h-11 items-center p-1 lg:flex justify-self-start")} aria-label="Site">
          {LINKS.map((l) => {
            const on = !!active && l.id === active;
            return (
              <Link key={l.href} href={l.href} aria-current={on ? "true" : undefined}
                className={cx("rounded-full px-4 py-1.5 text-sm transition-colors duration-200", on ? "bg-ink text-page" : "text-ink-2 hover:text-ink")}>{l.label}</Link>
            );
          })}
        </nav>
        <Link href="/" aria-label="Syltech home" className={cx(capsule, "flex h-11 items-center justify-self-start px-4 lg:justify-self-center")}><Logo /></Link>
        <div className={cx(capsule, "hidden h-11 items-center gap-1 justify-self-end p-1 pl-2 lg:flex")}>
          <ThemeToggle />
          <span className="mx-1 h-4 w-px bg-line-strong" aria-hidden="true" />
          <NavMenu label="Sign in" items={SIGN_IN} />
          {signupOpen ? <NavMenu label="Start free" items={START} solid /> : (
            <Link href="/account" className="rounded-full bg-ink px-4 py-1.5 text-sm font-medium text-page hover:bg-teal-hover">My internet</Link>
          )}
        </div>
        <div className={cx(capsule, "flex h-11 items-center gap-1 justify-self-end p-1 lg:hidden")}>
          <ThemeToggle />
          <button className="rounded-full bg-ink px-4 py-1.5 text-sm font-medium text-page" onClick={() => setOpen(!open)} aria-expanded={open} aria-controls="site-menu">
            {open ? "Close" : "Menu"}
          </button>
        </div>
      </div>
      {open && (
        <div id="site-menu" className="mx-3 overflow-y-auto rounded-3xl border border-line bg-surface px-5 pb-6 pt-2 shadow-[0_24px_48px_-24px_rgb(20_16_30/0.45)] lg:hidden" style={{ maxHeight: "calc(100dvh - 5.5rem)" }}>
          <nav aria-label="Site">
            {LINKS.map((l) => (
              <Link key={l.href} href={l.href} onClick={() => setOpen(false)}
                className="block border-b border-line py-4 text-2xl font-medium tracking-[-0.02em] text-ink">{l.label}</Link>
            ))}
          </nav>
          <p className="mt-6 text-xs font-medium text-muted">Sign in</p>
          {SIGN_IN.map((s) => (
            <Link key={s.href} href={s.href} onClick={() => setOpen(false)} className="mt-3 block">
              <span className="block text-base font-medium text-ink">{s.label}</span>
              <span className="block text-sm text-muted">{s.hint}</span>
            </Link>
          ))}
          <p className="mt-6 text-xs font-medium text-muted">{signupOpen ? "Start free" : "Get internet"}</p>
          <div className="mt-3 grid gap-2 sm:grid-cols-2">
            {START.filter((s) => signupOpen || s.href !== "/signup").map((s) => (
              <Link key={s.href} href={s.href} onClick={() => setOpen(false)} className="block rounded-2xl bg-ink px-4 py-3 text-page">
                <span className="block text-sm font-medium">{s.label}</span>
                <span className="block text-xs opacity-75">{s.hint}</span>
              </Link>
            ))}
          </div>
        </div>
      )}
    </header>
  );
}

export function SiteFooter() {
  const signupOpen = useSignupOpen();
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
          <Link href="/account" className="text-ink-2 hover:text-ink">Internet customers</Link>
          <Link href="/find" className="text-ink-2 hover:text-ink">Find a provider</Link>
          {signupOpen && <Link href="/signup" className="text-ink-2 hover:text-ink">Create an ISP account</Link>}
        </div>
      </div>
      <div className="mx-auto flex max-w-6xl flex-wrap items-center gap-x-5 gap-y-1 px-4 pb-8 text-xs text-muted">
        <span>© {new Date().getFullYear()} Syltech Telecom</span>
        <LegalLinks />
      </div>
    </footer>
  );
}

/** Links to the privacy notice and terms, once the client has published them. */
export function LegalLinks({ className }: { className?: string }) {
  const [pages, setPages] = useState<{ kind: string; title: string }[]>([]);
  useEffect(() => { fetch("/api/v1/site/legal").then((r) => r.json()).then(setPages).catch(() => {}); }, []);
  return <>{pages.map((p) => <Link key={p.kind} href={`/${p.kind}`} className={className ?? "hover:text-ink"}>{p.title}</Link>)}</>;
}

export type SitePost = { slug: string; title: string; summary: string; category: string; tags: string[]; reading_minutes: number; published_at: string | null };
export type SiteFaq = { id: number; question: string; answer: string; audience: "isp" | "customer" | "both" };
export const CATEGORY = { setup: "Setup guide", gotcha: "Gotcha", howto: "How-to", news: "News" } as Record<string, string>;

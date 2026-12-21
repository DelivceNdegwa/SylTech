"use client";

import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";
import { Suspense, useCallback, useEffect, useState } from "react";
import { Activity, Banknote, Building2, CreditCard, Gauge, Headset, HeartPulse, History, Inbox, Layers, LifeBuoy, LogOut, Menu, MessageSquareText, Network, Newspaper, Package, PanelLeftClose, RadioTower, Timer, PanelLeftOpen, Receipt, Router as RouterIcon, Settings, Ticket, TrendingUp, UserCheck, UserCog, Users, X } from "lucide-react";

import { Mascot } from "@/components/guide/mascot";
import { TourProvider, useTour } from "@/components/guide/tour";
import { DetourBanner } from "@/components/detour-banner";
import { NotificationsBell } from "@/components/notifications-bell";
import { SetupChip, SetupPopup } from "@/components/setup-journey";
import { ThemePicker } from "@/components/theme-toggle";
import { Alert, Button, cx, Led, Logo, Spinner } from "@/components/ui";
import { api } from "@/lib/api";
import { usePoll } from "@/lib/routers";
import { SessionProvider, useSession } from "@/lib/session";

// `section` is the part of the access table (apps/accounts/roles.py) a page belongs to: the menu shows it only
// when the signed-in person's role includes that section, and the page itself is guarded the same way.
type NavItem = { href: string; label: string; icon: React.ComponentType<{ size?: number; className?: string }>; section: string; addon?: "vouchers" };
const ISP_NAV: NavItem[] = [
  { href: "/overview", label: "Overview", icon: Gauge, section: "overview" },
  { href: "/routers", label: "Routers", icon: RouterIcon, section: "routers" },
  { href: "/monitor", label: "Live monitor", icon: RadioTower, section: "availability" },
  { href: "/speed-test", label: "Speed test", icon: Timer, section: "availability" },
  { href: "/packages", label: "Packages", icon: Package, section: "packages" },
  { href: "/subscribers", label: "Subscribers", icon: Users, section: "subscribers" },
  { href: "/payments", label: "Payments", icon: CreditCard, section: "payments" },
  { href: "/vouchers", label: "Vouchers", icon: Ticket, section: "vouchers", addon: "vouchers" },
];
const ISP_ANALYTICS: NavItem[] = [
  { href: "/analytics/availability", label: "Service availability", icon: Activity, section: "availability" },
  { href: "/analytics/customers", label: "Customers", icon: UserCheck, section: "customer_analytics" },
  { href: "/analytics/payments", label: "Payments", icon: TrendingUp, section: "payment_analytics" },
];
const ISP_TICKETS: NavItem[] = [
  { href: "/tickets/customers", label: "Customer tickets", icon: LifeBuoy, section: "tickets" },
  { href: "/tickets/syltech", label: "Syltech support", icon: Headset, section: "syltech_support" },
];
const ISP_BOTTOM: NavItem[] = [{ href: "/settings", label: "Settings", icon: Settings, section: "overview" }];
const PLATFORM_NAV: NavItem[] = [
  { href: "/platform/overview", label: "Platform overview", icon: Activity, section: "overview" },
  { href: "/platform/inbox", label: "Inbox", icon: Inbox, section: "inbox" },
  { href: "/platform/network", label: "Network", icon: Network, section: "network" },
  { href: "/platform/isps", label: "ISPs", icon: Building2, section: "isps" },
  { href: "/platform/billing", label: "Billing", icon: Receipt, section: "billing" },
  { href: "/platform/tariff", label: "Tariff", icon: Banknote, section: "tariff" },
  { href: "/platform/tiers", label: "Plans", icon: Layers, section: "tariff" },
  { href: "/platform/content", label: "Site content", icon: Newspaper, section: "content" },
  { href: "/platform/sms", label: "SMS", icon: MessageSquareText, section: "sms" },
  { href: "/platform/staff", label: "Staff", icon: UserCog, section: "staff" },
  { href: "/platform/activity", label: "Activity", icon: History, section: "activity" },
  { href: "/platform/health", label: "Health", icon: HeartPulse, section: "health" },
];
const PLATFORM_BOTTOM: NavItem[] = [{ href: "/platform/settings", label: "Settings", icon: Settings, section: "payments" }];

/** Which section a page belongs to (longest matching menu path, plus pages not in the menu). */
const EXTRA_PAGES: [string, string][] = [
  ["/routers/new", "routers"], ["/subscribers/new", "subscribers"], ["/packages/new", "packages"],
  ["/settings/payments", "payment_settings"], ["/settings/sms", "sms"], ["/settings/billing", "billing"],
  ["/settings/team", "team"], ["/settings/notifications", "notify_settings"], ["/platform/settings/security", "security"], ["/platform/settings/advanced", "security"],
];
function sectionOf(pathname: string, items: NavItem[]): string | null {
  let best: [string, string] | null = null;
  for (const [href, section] of [...items.map((i) => [i.href, i.section] as [string, string]), ...EXTRA_PAGES]) {
    if ((pathname === href || pathname.startsWith(href + "/")) && (!best || href.length > best[0].length)) best = [href, section];
  }
  return best ? best[1] : null;
}

export default function AppLayout({ children }: { children: React.ReactNode }) {
  const router = useRouter();
  // Platform console and ISP dashboard are separate sessions with separate sign-in pages.
  const scope = usePathname().startsWith("/platform") ? "platform" : "isp";
  const onSignedOut = useCallback(
    // Not signed in (or the session ended): sign in, then come straight back here (e.g. a guide's support link).
    () => router.replace(scope === "platform" ? "/platform/login"
      : `/login?next=${encodeURIComponent(window.location.pathname + window.location.search)}`),
    [router, scope],
  );
  return (
    <SessionProvider
      key={scope}
      scope={scope}
      onSignedOut={onSignedOut}
      fallback={(s) =>
        s.status === "loading" ? (
          <div className="grid min-h-dvh place-items-center">
            <Spinner label="Opening your workspace" />
          </div>
        ) : (
          <div className="mx-auto max-w-md px-5 py-24">
            <Alert>{s.message}</Alert>
          </div>
        )
      }
    >
      <TourProvider scope={scope}><Shell scope={scope}>{children}</Shell></TourProvider>
    </SessionProvider>
  );
}

function Shell({ children, scope }: { children: React.ReactNode; scope: "isp" | "platform" }) {
  const { user, isp } = useSession();
  const pathname = usePathname();
  const access = (scope === "platform" ? user.platform_access : isp?.access) ?? {};
  const can = (i: NavItem) => i.section in access || (scope === "isp" && i.href === "/settings");
  const allItems = scope === "platform" ? [...PLATFORM_NAV, ...PLATFORM_BOTTOM] : [...ISP_NAV, ...ISP_ANALYTICS, ...ISP_TICKETS, ...ISP_BOTTOM];
  const pageSection = sectionOf(pathname, allItems);
  const blocked = pageSection !== null && !(pageSection in access) && pathname !== "/settings";
  // Unpaid free trial over: only billing and Syltech support stay open (the API enforces the same).
  const locked = scope === "isp" && !!isp?.trial?.over;
  const openWhenLocked = pathname.startsWith("/settings/billing") || pathname.startsWith("/tickets/syltech");
  const router = useRouter();
  const [open, setOpen] = useState(false);

  async function signOut() {
    await api(scope === "platform" ? "/platform-auth/logout" : "/auth/logout", { method: "POST" }).catch(() => {});
    router.replace(scope === "platform" ? "/platform/login" : "/login");
  }

  const nav = (
    <nav data-tour="nav" className="flex flex-1 flex-col gap-6 overflow-y-auto px-3 lg:in-data-[sidebar=slim]:gap-3 lg:in-data-[sidebar=slim]:px-2.5" aria-label="Main">
      {scope === "isp" && isp && (
        <NavGroup items={ISP_NAV.filter((i) => (!i.addon || isp.addons[i.addon]) && can(i))} pathname={pathname} onNavigate={() => setOpen(false)} />
      )}
      {scope === "isp" && isp && ISP_ANALYTICS.some(can) && (
        <div>
          <p className="px-3 pb-2 text-xs font-medium text-sidebar-ink/60 lg:in-data-[sidebar=slim]:hidden">Analytics</p>
          <NavGroup items={ISP_ANALYTICS.filter(can)} pathname={pathname} onNavigate={() => setOpen(false)} />
        </div>
      )}
      {scope === "isp" && isp && ISP_TICKETS.some(can) && (
        <div>
          <p className="px-3 pb-2 text-xs font-medium text-sidebar-ink/60 lg:in-data-[sidebar=slim]:hidden">Tickets</p>
          <NavGroup items={ISP_TICKETS.filter(can)} pathname={pathname} onNavigate={() => setOpen(false)} />
        </div>
      )}
      {scope === "platform" && user.is_platform_admin && (
        <div>
          <p className="px-3 pb-2 text-xs font-medium text-sidebar-ink/60 lg:in-data-[sidebar=slim]:hidden">Syltech platform</p>
          <NavGroup items={PLATFORM_NAV.filter(can)} pathname={pathname} onNavigate={() => setOpen(false)} />
        </div>
      )}
      {/* Configuration lives at the bottom, apart from day-to-day work */}
      <div className="mt-auto border-t border-line pb-3 pt-3">
        {scope === "isp" && isp && <TakeTour onOpen={() => setOpen(false)} />}
        {scope === "isp" && isp && <NavGroup items={ISP_BOTTOM} pathname={pathname} onNavigate={() => setOpen(false)} />}
        {scope === "platform" && user.is_platform_admin && <TakeTour onOpen={() => setOpen(false)} />}
        {scope === "platform" && user.is_platform_admin && <NavGroup items={PLATFORM_BOTTOM.filter((i) => i.section in access || "security" in access)} pathname={pathname} onNavigate={() => setOpen(false)} />}
      </div>
    </nav>
  );

  const footer = (
    <div className="border-t border-line px-5 py-4 lg:in-data-[sidebar=slim]:px-2.5">
      <Link href={(scope === "isp" ? "/settings#you" : "/platform/overview") as never} onClick={() => setOpen(false)} title="Your details"
        className="block rounded-md lg:in-data-[sidebar=slim]:hidden [&:hover_p:first-child]:underline">
        <p className="truncate text-sm font-medium text-ink underline-offset-4">{user.full_name}</p>
        <p className="truncate text-xs text-sidebar-ink/70">{user.email}</p>
      </Link>
      <div className="mt-3 flex flex-col items-start gap-3 lg:in-data-[sidebar=slim]:mt-0 lg:in-data-[sidebar=slim]:items-center">
        <button
          onClick={signOut}
          title="Sign out"
          className="inline-flex items-center gap-2 rounded-md text-sm text-sidebar-ink hover:text-ink lg:in-data-[sidebar=slim]:size-9 lg:in-data-[sidebar=slim]:justify-center"
        >
          <LogOut size={15} aria-hidden /> <span className="lg:in-data-[sidebar=slim]:sr-only">Sign out</span>
        </button>
        <ThemePicker className="lg:in-data-[sidebar=slim]:flex-col" />
      </div>
    </div>
  );

  return (
    <div className="min-h-dvh transition-[grid-template-columns] duration-200 lg:grid lg:grid-cols-[232px_minmax(0,1fr)] lg:in-data-[sidebar=slim]:grid-cols-[68px_minmax(0,1fr)]">
      {/* Desktop sidebar */}
      <aside className="sticky top-0 z-30 hidden h-dvh flex-col border-r border-line bg-sidebar text-sidebar-ink backdrop-blur-xl lg:flex">
        <div className="flex items-center justify-between gap-2 pb-6 pl-5 pr-2 pt-6 lg:in-data-[sidebar=slim]:flex-col lg:in-data-[sidebar=slim]:gap-3 lg:in-data-[sidebar=slim]:px-0 lg:in-data-[sidebar=slim]:pb-4">
          <Logo tone="light" />
          <div className="flex items-center gap-0.5 lg:in-data-[sidebar=slim]:flex-col">
            {scope === "isp" && isp && <NotificationsBell />}
            <SidebarToggle />
          </div>
        </div>
        {isp && <div className="lg:in-data-[sidebar=slim]:hidden"><WorkspaceBadge /></div>}
        {nav}
        {footer}
      </aside>

      {/* Mobile top bar + drawer */}
      <div className="relative z-30 flex items-center justify-between border-b border-line bg-sidebar px-4 py-3 backdrop-blur-xl lg:hidden">
        <Logo />
        <div className="flex items-center gap-1">
          {scope === "isp" && isp && <NotificationsBell placement="top" />}
          <ThemePicker />
          <Button data-tour="menu" variant="ghost" className="h-9 px-2.5" onClick={() => setOpen(true)} aria-label="Open menu">
            <Menu size={20} />
          </Button>
        </div>
      </div>
      {open && (
        <div className="fixed inset-0 z-40 lg:hidden" role="dialog" aria-modal="true" aria-label="Menu">
          <div className="absolute inset-0 bg-black/60" onClick={() => setOpen(false)} />
          <aside className="absolute inset-y-0 left-0 flex w-72 flex-col border-r border-line bg-sidebar text-sidebar-ink">
            <div className="flex items-center justify-between px-5 py-5">
              <Logo tone="light" />
              <button onClick={() => setOpen(false)} aria-label="Close menu" className="text-sidebar-ink hover:text-ink">
                <X size={20} />
              </button>
            </div>
            {isp && <WorkspaceBadge />}
            {nav}
            {footer}
          </aside>
        </div>
      )}

      <main className="min-w-0 px-3 py-5 sm:px-5 lg:px-6 lg:py-6">
        {scope === "isp" && isp && !locked && <><SetupChip /><SetupPopup /></>}
        {scope === "isp" && isp?.trial && !isp.trial.paid && isp.trial.ends_at && !isp.trial.over && <TrialNote endsAt={isp.trial.ends_at} />}
        {isp && isp.status !== "active" && !locked && (
          <div className="mb-6">
            <Alert tone="amber">
              {isp.status === "expired"
                ? "Your plan has expired. Your network keeps running, but changes are paused until you renew."
                : "This workspace is suspended. Contact Syltech support to restore access."}
            </Alert>
          </div>
        )}
        <TestModeBanner scope={scope} />
        <Suspense fallback={null}><DetourBanner /></Suspense>
        <div className="mx-auto max-w-[1520px]">{locked && !openWhenLocked ? <TrialEnded /> : blocked ? <NoAccess scope={scope} role={scope === "platform" ? user.platform_role : isp?.role} /> : children}</div>
      </main>
    </div>
  );
}

/** Collapse the sidebar to icons (desktop). The choice is kept per browser and applied before first paint. */
function SidebarToggle() {
  const [slim, setSlim] = useState(false);
  useEffect(() => setSlim(document.documentElement.dataset.sidebar === "slim"), []);
  function flip() {
    const next = !slim;
    document.documentElement.dataset.sidebar = next ? "slim" : "full";
    try { localStorage.setItem("syltech-sidebar", next ? "slim" : "full"); } catch { /* storage blocked */ }
    setSlim(next);
  }
  return (
    <button data-tour="slim" onClick={flip} aria-label={slim ? "Expand the sidebar" : "Collapse the sidebar to icons"} title={slim ? "Expand" : "Collapse"}
      className="grid size-9 place-items-center rounded-md text-sidebar-ink transition-colors hover:text-ink">
      {slim ? <PanelLeftOpen size={17} /> : <PanelLeftClose size={17} />}
    </button>
  );
}

const GATEWAY_NAME = { mpesa: "M-Pesa", kopokopo: "Kopo Kopo" } as const;

/** Always visible while any gateway is in DEV mode: payments charge a token amount. */
function TestModeBanner({ scope }: { scope: "isp" | "platform" }) {
  const { isp, user } = useSession();
  const { data } = usePoll(
    () => (scope === "platform"
      ? api<Record<"mpesa" | "kopokopo", { mode: string; test_charge: number }>>("/platform/security/payment-mode")
      : Promise.resolve(null)),
    60000, [scope], `banner:${scope}`,
  );
  const list = scope === "isp"
    ? (isp?.test_payments ?? [])
    : data ? (Object.entries(data) as ["mpesa" | "kopokopo", { mode: string; test_charge: number }][])
        .filter(([, m]) => m.mode === "dev").map(([gateway, m]) => ({ gateway, charge: m.test_charge })) : [];
  if (!list.length) return null;
  return (
    <div role="status" className="mx-auto mb-4 flex max-w-[1520px] items-center gap-2.5 rounded-md border border-led-amber/40 bg-amber-soft px-4 py-2.5 text-sm text-warn-ink">
      <span className="font-mono text-xs text-warn-ink">TEST MODE</span>
      <span>{list.map((t) => `${GATEWAY_NAME[t.gateway]} prompts charge KES ${t.charge}`).join(" · ")}. Bills show the real amounts.</span>
      {scope === "platform" && user.platform_access?.security === "write" && <Link href="/platform/settings/advanced" className="ml-auto underline underline-offset-4 hover:text-ink">Change</Link>}
    </div>
  );
}

function WorkspaceBadge() {
  const { isp } = useSession();
  if (!isp) return null;
  const led = isp.status === "active" ? "green" : isp.status === "expired" ? "amber" : "red";
  return (
    <div className="mx-3 mb-6 rounded-xl border border-line bg-surface px-3.5 py-3">
      <p className="truncate font-medium text-ink">{isp.name}</p>
      <div className="mt-1 flex items-center justify-between text-sm">
        <span className="[&_span]:text-sidebar-ink">
          <Led color={led}>{isp.status === "active" ? "Active" : isp.status === "expired" ? "Renewal needed" : "Suspended"}</Led>
        </span>
      </div>
    </div>
  );
}

const ROLE_NAME: Record<string, string> = {
  super_admin: "Super admin", network_admin: "Network admin", tech: "Tech", support: "Customer support", finance: "Finance",
  owner: "Owner", admin: "Admin", technician: "Technician",
};

/** A page outside your role (e.g. an old link): say so plainly instead of showing errors. The top role on each side
 * (super admin, owner) has every page, so for them it can only be a page that isn't switched on. */
function NoAccess({ role, scope }: { role?: string; scope: "isp" | "platform" }) {
  if (role === "super_admin" || role === "owner") return (
    <section className="panel mx-auto mt-10 max-w-md px-6 py-8 text-center">
      <h1 className="text-lg font-medium text-ink">This page isn&rsquo;t available</h1>
      <p className="mt-1 text-sm text-ink-2">{scope === "isp" ? "It may belong to an add-on that's switched off. Turn it on under Settings, then come back." : "It may have moved. Pick where you want to go from the menu."}</p>
    </section>
  );
  return (
    <section className="panel mx-auto mt-10 max-w-md px-6 py-8 text-center">
      <h1 className="text-lg font-medium text-ink">Not part of your role</h1>
      <p className="mt-1 text-sm text-ink-2">
        Your role{role ? ` (${ROLE_NAME[role] ?? role})` : ""} doesn&rsquo;t include this page. If you need it, ask {scope === "platform" ? "a Syltech super admin" : "your workspace owner or an admin"} to change your role.
      </p>
    </section>
  );
}

function NavGroup({
  items,
  pathname,
  onNavigate,
}: {
  items: NavItem[];
  pathname: string;
  onNavigate: () => void;
}) {
  return (
    <ul className="flex flex-col gap-0.5">
      {items.map(({ href, label, icon: Icon }) => {
        const active = pathname === href || pathname.startsWith(href + "/");
        return (
          <li key={href}>
            <Link
              href={href}
              data-tour={`nav:${href}`}
              onClick={onNavigate}
              aria-current={active ? "page" : undefined}
              title={label}
              className={cx(
                "relative flex items-center gap-3 rounded-[5px] px-3 py-2 text-[0.92rem] transition-colors lg:in-data-[sidebar=slim]:justify-center lg:in-data-[sidebar=slim]:px-0 lg:in-data-[sidebar=slim]:py-2.5",
                active ? "bg-sidebar-active font-medium text-page" : "text-sidebar-ink hover:bg-ink/[0.04] hover:text-ink",
              )}
            >
              
              <Icon size={17} className={cx("shrink-0", active && "text-page")} />
              <span className="lg:in-data-[sidebar=slim]:sr-only">{label}</span>
            </Link>
          </li>
        );
      })}
    </ul>
  );
}

/** Opens the system guide: the first time from "Hi", afterwards with a choice of sections. */
function TakeTour({ onOpen }: { onOpen: () => void }) {
  const { open } = useTour();
  return (
    <button data-tour="tour" onClick={() => { onOpen(); open(); }} title="Take a tour"
      className="group mb-0.5 flex w-full items-center gap-3 rounded-[5px] px-3 py-1.5 text-[0.92rem] text-sidebar-ink transition-colors hover:bg-ink/[0.04] hover:text-ink lg:in-data-[sidebar=slim]:justify-center lg:in-data-[sidebar=slim]:px-0">
      <span className="-my-1 -ml-1 shrink-0 transition-transform group-hover:-rotate-6 lg:in-data-[sidebar=slim]:m-0"><Mascot mood="wave" size={26} still /></span>
      <span className="lg:in-data-[sidebar=slim]:sr-only">Take a tour</span>
    </button>
  );
}

/** A quiet line while the free trial runs; the page reloads itself when the trial ends (to show the lock). */
function TrialNote({ endsAt }: { endsAt: string }) {
  const ms = new Date(endsAt).getTime() - Date.now();
  useEffect(() => {
    if (ms > 2 ** 31 - 1) return;
    const t = setTimeout(() => window.location.reload(), Math.max(ms, 0) + 1500);
    return () => clearTimeout(t);
  }, [ms]);
  const m = Math.max(0, Math.round(ms / 60000));
  const left = m < 60 ? `${m} minute${m === 1 ? "" : "s"}` : m < 2880 ? `${Math.round(m / 60)} hours` : `${Math.round(m / 1440)} days`;
  const end = new Date(endsAt).toLocaleString("en-KE", { timeZone: "Africa/Nairobi", weekday: "short", day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });
  return (
    <p data-tour="trial" className="mb-4 text-sm text-ink-2">
      Free trial: <span className="text-ink">{left} left</span> (ends {end}).{" "}
      <Link href="/settings/billing" className="underline underline-offset-4 hover:text-ink">Pay Syltech</Link> to keep going after that.
    </p>
  );
}

function TrialEnded() {
  return (
    <section className="mx-auto mt-10 max-w-lg px-2 text-center">
      <h1 className="text-2xl font-semibold text-ink">Your free trial has ended</h1>
      <p className="mt-3 text-ink-2">
        Pay Syltech to open your dashboard again. Your routers and your customers&rsquo; connections keep running, but your hotspot page isn&rsquo;t selling packages until then.
      </p>
      <div className="mt-6 flex flex-col items-center gap-3 sm:flex-row sm:justify-center">
        <Link href="/settings/billing" className="inline-flex h-11 items-center rounded-lg bg-teal px-5 font-medium text-teal-ink">Go to billing</Link>
        <Link href="/tickets/syltech" className="inline-flex h-11 items-center rounded-lg border border-line-strong px-5 text-ink hover:border-ink/50">Ask Syltech for help</Link>
      </div>
    </section>
  );
}

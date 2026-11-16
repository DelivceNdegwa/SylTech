"use client";

import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";
import { Suspense, useCallback, useEffect, useState } from "react";
import {
  Activity,
  Banknote,
  Building2,
  CreditCard,
  Gauge,
  Layers,
  LifeBuoy,
  LogOut,
  Menu,
  MessageSquareText,
  Newspaper,
  Package,
  PanelLeftClose,
  PanelLeftOpen,
  Receipt,
  Router as RouterIcon,
  Settings,
  Ticket,
  TrendingUp,
  UserCheck,
  Users,
  X,
} from "lucide-react";

import { Mascot } from "@/components/guide/mascot";
import { TourProvider, useTour } from "@/components/guide/tour";
import { DetourBanner } from "@/components/detour-banner";
import { NotificationsBell } from "@/components/notifications-bell";
import { ThemePicker } from "@/components/theme-toggle";
import { Alert, Button, cx, Led, Logo, Spinner } from "@/components/ui";
import { api } from "@/lib/api";
import { usePoll } from "@/lib/routers";
import { SessionProvider, useSession } from "@/lib/session";

const ISP_NAV = [
  { href: "/overview", label: "Overview", icon: Gauge },
  { href: "/routers", label: "Routers", icon: RouterIcon },
  { href: "/packages", label: "Packages", icon: Package },
  { href: "/subscribers", label: "Subscribers", icon: Users },
  { href: "/payments", label: "Payments", icon: CreditCard },
  { href: "/vouchers", label: "Vouchers", icon: Ticket, addon: "vouchers" as const },
];
const ISP_ANALYTICS = [
  { href: "/analytics/availability", label: "Service availability", icon: Activity },
  { href: "/analytics/customers", label: "Customers", icon: UserCheck },
  { href: "/analytics/payments", label: "Payments", icon: TrendingUp },
];
const ISP_TICKETS = [
  { href: "/tickets/customers", label: "Customer tickets", icon: LifeBuoy },
];
const ISP_BOTTOM = [{ href: "/settings", label: "Settings", icon: Settings }];
const PLATFORM_NAV = [
  { href: "/platform/overview", label: "Platform overview", icon: Activity },
  { href: "/platform/isps", label: "ISPs", icon: Building2 },
  { href: "/platform/billing", label: "Billing", icon: Receipt },
  { href: "/platform/tariff", label: "Tariff", icon: Banknote },
  { href: "/platform/tiers", label: "Plans", icon: Layers },
  { href: "/platform/content", label: "Site content", icon: Newspaper },
  { href: "/platform/sms", label: "SMS", icon: MessageSquareText },
];
const PLATFORM_BOTTOM = [{ href: "/platform/settings", label: "Settings", icon: Settings }];

export default function AppLayout({ children }: { children: React.ReactNode }) {
  const router = useRouter();
  // Platform console and ISP dashboard are separate sessions with separate sign-in pages.
  const scope = usePathname().startsWith("/platform") ? "platform" : "isp";
  const onSignedOut = useCallback(
    () => router.replace(scope === "platform" ? "/platform/login" : "/login"),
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
      {scope === "isp" ? <TourProvider><Shell scope={scope}>{children}</Shell></TourProvider> : <Shell scope={scope}>{children}</Shell>}
    </SessionProvider>
  );
}

function Shell({ children, scope }: { children: React.ReactNode; scope: "isp" | "platform" }) {
  const { user, isp } = useSession();
  const pathname = usePathname();
  const router = useRouter();
  const [open, setOpen] = useState(false);

  async function signOut() {
    await api(scope === "platform" ? "/platform-auth/logout" : "/auth/logout", { method: "POST" }).catch(() => {});
    router.replace(scope === "platform" ? "/platform/login" : "/login");
  }

  const nav = (
    <nav data-tour="nav" className="flex flex-1 flex-col gap-6 overflow-y-auto px-3 lg:in-data-[sidebar=slim]:gap-3 lg:in-data-[sidebar=slim]:px-2.5" aria-label="Main">
      {scope === "isp" && isp && (
        <NavGroup items={ISP_NAV.filter((i) => !("addon" in i && i.addon) || isp.addons[i.addon])} pathname={pathname} onNavigate={() => setOpen(false)} />
      )}
      {scope === "isp" && isp && (
        <div>
          <p className="px-3 pb-2 text-xs font-medium text-sidebar-ink/60 lg:in-data-[sidebar=slim]:hidden">Analytics</p>
          <NavGroup items={ISP_ANALYTICS} pathname={pathname} onNavigate={() => setOpen(false)} />
        </div>
      )}
      {scope === "isp" && isp && (
        <div>
          <p className="px-3 pb-2 text-xs font-medium text-sidebar-ink/60 lg:in-data-[sidebar=slim]:hidden">Tickets</p>
          <NavGroup items={ISP_TICKETS} pathname={pathname} onNavigate={() => setOpen(false)} />
        </div>
      )}
      {scope === "platform" && user.is_platform_admin && (
        <div>
          <p className="px-3 pb-2 text-xs font-medium text-sidebar-ink/60 lg:in-data-[sidebar=slim]:hidden">Syltech platform</p>
          <NavGroup items={PLATFORM_NAV} pathname={pathname} onNavigate={() => setOpen(false)} />
        </div>
      )}
      {/* Configuration lives at the bottom, apart from day-to-day work */}
      <div className="mt-auto border-t border-line pb-3 pt-3">
        {scope === "isp" && isp && <TakeTour onOpen={() => setOpen(false)} />}
        {scope === "isp" && isp && <NavGroup items={ISP_BOTTOM} pathname={pathname} onNavigate={() => setOpen(false)} />}
        {scope === "platform" && user.is_platform_admin && <NavGroup items={PLATFORM_BOTTOM} pathname={pathname} onNavigate={() => setOpen(false)} />}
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
        {isp && isp.status !== "active" && (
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
        <div className="mx-auto max-w-[1520px]">{children}</div>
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
  const { isp } = useSession();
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
      {scope === "platform" && <Link href="/platform/settings/advanced" className="ml-auto underline underline-offset-4 hover:text-ink">Change</Link>}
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

function NavGroup({
  items,
  pathname,
  onNavigate,
}: {
  items: { href: string; label: string; icon: React.ComponentType<{ size?: number; className?: string }> }[];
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

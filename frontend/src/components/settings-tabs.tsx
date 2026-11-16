"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";

import { cx } from "@/components/ui";

/** Tabs across the top of a settings area. The first tab is the index route. */
export function SettingsTabs({ title, tabs }: { title: string; tabs: { href: string; label: string }[] }) {
  const pathname = usePathname();
  return (
    <div className="mb-6">
      <h1 className="text-2xl font-semibold text-ink">{title}</h1>
      <nav data-tour="settings-tabs" aria-label={`${title} sections`} className="mt-4 flex gap-1 overflow-x-auto border-b border-line">
        {tabs.map((t, i) => {
          const active = i === 0 ? pathname === t.href : pathname === t.href || pathname.startsWith(t.href + "/");
          return (
            <Link key={t.href} href={t.href} aria-current={active ? "page" : undefined}
              className={cx("-mb-px whitespace-nowrap border-b-2 px-4 py-2.5 text-sm transition-colors",
                active ? "border-ink font-medium text-ink" : "border-transparent text-ink-2 hover:text-ink")}>
              {t.label}
            </Link>
          );
        })}
      </nav>
    </div>
  );
}

"use client";

import Link from "next/link";
import { usePathname, useRouter, useSearchParams } from "next/navigation";
import { CornerUpLeft } from "lucide-react";

import { cx } from "@/components/ui";
import { detour, here, returnTo, safePath } from "@/lib/detour";

/** "Create a package, then come back": keeps what's typed so far and returns with the new thing chosen. */
export function DetourLink({ to, label, draft, children, className }: {
  to: string; label: string; draft?: () => unknown; children: React.ReactNode; className?: string;
}) {
  const router = useRouter();
  return (
    <button type="button" onClick={() => router.push(detour(to, { back: here(), label, draft: draft?.() }) as never)}
      className={cx("w-fit text-left text-sm text-ink underline underline-offset-4 hover:text-ink-2", className)}>
      {children}
    </button>
  );
}

/**
 * Shown on any page opened as a detour ("…?then=/subscribers/new&for=Add a subscriber"): says why
 * they're here and how to get back. A page that already made the thing passes `with` so the button
 * carries it back ("Continue").
 */
export function DetourBanner() {
  const q = useSearchParams();
  const pathname = usePathname();
  const autoReturn = pathname === "/packages/new" || pathname === "/routers/new";
  const then = safePath(q.get("then"));
  if (!then) return null;
  const label = (q.get("for") ?? "where you were").slice(0, 60);
  const made = q.get("with");
  return (
    <div role="status" className="mx-auto mb-4 flex max-w-[1520px] flex-wrap items-center gap-x-4 gap-y-2 rounded-md border border-line-strong bg-surface px-4 py-2.5 text-sm">
      <CornerUpLeft size={16} className="shrink-0 text-ink-2" aria-hidden />
      <span className="min-w-0 flex-1 text-ink-2">
        {made?.startsWith("router:")
          ? <>Router added. Paste its script below whenever you&rsquo;re ready; you can carry on with <strong className="font-medium text-ink">{label}</strong> now, with this router chosen.</>
          : made ? <>Done. Carry on with <strong className="font-medium text-ink">{label}</strong>; it&rsquo;s already chosen there.</>
          : autoReturn ? <>You&rsquo;re making this for <strong className="font-medium text-ink">{label}</strong>. Save it and you&rsquo;ll go straight back.</>
          : <>You came here from <strong className="font-medium text-ink">{label}</strong>. What you typed there is kept.</>}
      </span>
      {made ? (
        <Link href={returnTo(then, made) as never} className="inline-flex h-8 items-center rounded-md bg-teal px-3 font-semibold text-teal-ink hover:bg-teal-hover">
          Continue: {label}
        </Link>
      ) : (
        <Link href={returnTo(then, "back") as never} className={autoReturn ? "text-ink-2 underline underline-offset-4 hover:text-ink" : "inline-flex h-8 items-center rounded-md bg-teal px-3 font-semibold text-teal-ink hover:bg-teal-hover"}>
          {autoReturn ? "Go back without it" : `Back to ${label}`}
        </Link>
      )}
    </div>
  );
}

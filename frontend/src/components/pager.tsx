"use client";

import { ChevronLeft, ChevronRight } from "lucide-react";

import { cx } from "@/components/ui";

/** Page numbers to show: always the first and last, the current one and its neighbours, gaps as "…". */
function pages(page: number, last: number): (number | "…")[] {
  const keep = new Set([1, last, page - 1, page, page + 1].filter((n) => n >= 1 && n <= last));
  const out: (number | "…")[] = [];
  let prev = 0;
  for (const n of [...keep].sort((a, b) => a - b)) {
    if (n - prev > 1) out.push("…");
    out.push(n);
    prev = n;
  }
  return out;
}

/** Numbered pages under a table: "1–25 of 143" and 1 … 4 5 6 … 12. Hidden when everything fits on one page. */
export function Pager({ page, pageSize, total, onPage, className, noun = "items" }: {
  page: number; pageSize: number; total: number; onPage: (p: number) => void; className?: string; noun?: string;
}) {
  const last = Math.max(1, Math.ceil(total / pageSize));
  if (total <= pageSize && page === 1) return null;
  const from = total === 0 ? 0 : (page - 1) * pageSize + 1;
  const to = Math.min(total, page * pageSize);
  const btn = "grid h-8 min-w-8 place-items-center rounded-md border px-2 text-sm tabular-nums transition-colors";
  return (
    <nav aria-label="Pages" className={cx("flex flex-wrap items-center justify-between gap-3 px-5 py-3 text-sm text-ink-2", className)}>
      <span className="tabular-nums">{from.toLocaleString()}–{to.toLocaleString()} of {total.toLocaleString()} {noun}</span>
      <span className="flex items-center gap-1">
        <button className={cx(btn, "border-line-strong disabled:opacity-40")} disabled={page <= 1} onClick={() => onPage(page - 1)} aria-label="Previous page">
          <ChevronLeft size={15} />
        </button>
        {pages(page, last).map((n, i) => n === "…"
          ? <span key={`gap${i}`} className="px-1 text-muted" aria-hidden>…</span>
          : (
            <button key={n} onClick={() => onPage(n)} aria-current={n === page ? "page" : undefined} aria-label={`Page ${n}`}
              className={cx(btn, n === page ? "border-ink bg-ink font-medium text-page" : "border-line-strong hover:text-ink")}>
              {n}
            </button>
          ))}
        <button className={cx(btn, "border-line-strong disabled:opacity-40")} disabled={page >= last} onClick={() => onPage(page + 1)} aria-label="Next page">
          <ChevronRight size={15} />
        </button>
      </span>
    </nav>
  );
}

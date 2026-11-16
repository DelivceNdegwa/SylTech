import { Download } from "lucide-react";

import { cx } from "@/components/ui";

/** Downloads one table as CSV, with the filters currently on screen (see backend apps/core/exports.py). */
export function DownloadCsv({ table, params, label = "Download CSV", className }: {
  table: string; params?: Record<string, string | undefined | null | false>; label?: string; className?: string;
}) {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(params ?? {})) if (v) q.set(k, String(v));
  const qs = q.toString();
  return (
    <a data-tour="download" href={`/api/v1/exports/${table}${qs ? `?${qs}` : ""}`} download title="Download this table as a spreadsheet (CSV)"
      className={cx("inline-flex h-9 shrink-0 items-center gap-1.5 rounded-md border border-line-strong px-3 text-sm text-ink-2 transition-colors hover:border-ink-2 hover:text-ink", className)}>
      <Download size={15} aria-hidden /> {label}
    </a>
  );
}

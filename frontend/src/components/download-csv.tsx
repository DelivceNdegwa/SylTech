"use client";

import { useEffect, useRef, useState } from "react";
import { ChevronDown, Download, FileSpreadsheet, FileText, Table } from "lucide-react";

import { cx } from "@/components/ui";

const FORMATS = [
  { fmt: "xlsx", label: "Excel", note: "Every row, ready to sort and sum", icon: FileSpreadsheet },
  { fmt: "pdf", label: "PDF report", note: "To print or share (first 2,000 rows)", icon: FileText },
  { fmt: "csv", label: "CSV", note: "For other software", icon: Table },
] as const;

/** "Download" menu for a table: Excel, PDF or CSV, with the filters currently on screen (backend
 * apps/core/exports.py). The name is kept for the many places that use it. */
export function DownloadCsv({ table, params, label = "Download", className }: {
  table: string; params?: Record<string, string | undefined | null | false>; label?: string; className?: string;
}) {
  const [open, setOpen] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!open) return;
    const away = (e: PointerEvent) => { if (!box.current?.contains(e.target as Node)) setOpen(false); };
    const esc = (e: KeyboardEvent) => { if (e.key === "Escape") setOpen(false); };
    document.addEventListener("pointerdown", away);
    document.addEventListener("keydown", esc);
    return () => { document.removeEventListener("pointerdown", away); document.removeEventListener("keydown", esc); };
  }, [open]);
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(params ?? {})) if (v) q.set(k, String(v));
  const href = (fmt: string) => { const p = new URLSearchParams(q); p.set("format", fmt); return `/api/v1/exports/${table}?${p}`; };
  return (
    <div ref={box} data-tour="download" className={cx("relative shrink-0", className)}>
      <button type="button" onClick={() => setOpen(!open)} aria-expanded={open} aria-haspopup="menu"
        className="inline-flex h-9 items-center gap-1.5 rounded-md border border-line-strong px-3 text-sm text-ink-2 transition-colors hover:border-ink-2 hover:text-ink">
        <Download size={15} aria-hidden /> {label} <ChevronDown size={14} aria-hidden className={cx("transition-transform", open && "rotate-180")} />
      </button>
      {open && (
        <div role="menu" className="absolute right-0 top-full z-30 mt-1 w-64 overflow-hidden rounded-lg border border-line-strong bg-surface shadow-[0_16px_40px_-16px_rgb(0_0_0/0.45)]">
          {FORMATS.map(({ fmt, label: l, note, icon: Icon }) => (
            <a key={fmt} role="menuitem" href={href(fmt)} download onClick={() => setOpen(false)}
              className="flex items-start gap-3 px-3.5 py-2.5 text-sm hover:bg-surface-2">
              <Icon size={16} className="mt-0.5 shrink-0 text-ink-2" aria-hidden />
              <span><span className="block text-ink">{l}</span><span className="block text-xs text-muted">{note}</span></span>
            </a>
          ))}
        </div>
      )}
    </div>
  );
}

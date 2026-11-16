"use client";

import { cx } from "@/components/ui";

export type Bar = { key: string; value: number; label: string; tone?: "ink" | "green" | "red" | "amber" };

/** Simple column chart: one value per bar, tooltip text per bar, an accessible summary for screen readers. */
export function Bars({ bars, height = 72, summary }: { bars: Bar[]; height?: number; summary: string }) {
  const max = Math.max(1, ...bars.map((b) => b.value));
  return (
    <div className="flex items-end gap-[2px]" style={{ height }} role="img" aria-label={summary}>
      {bars.map((b) => (
        <div key={b.key} className="flex h-full min-w-[3px] flex-1 items-end" title={b.label}>
          <div className={cx("w-full rounded-t-[2px]", b.value ? { ink: "bg-ink-2", green: "bg-led-green", red: "bg-led-red", amber: "bg-led-amber" }[b.tone ?? "ink"] : "bg-line")}
            style={{ height: `${b.value ? Math.max(4, (b.value / max) * 100) : 3}%` }} />
        </div>
      ))}
    </div>
  );
}

/** Horizontal share bars for a short ranked list (packages, areas, failure reasons). */
export function Ranked({ rows, empty }: { rows: { name: string; value: number; text: string; tone?: Bar["tone"] }[]; empty: string }) {
  const max = Math.max(1, ...rows.map((r) => r.value));
  if (!rows.length) return <p className="py-4 text-sm text-muted">{empty}</p>;
  return (
    <ul className="flex flex-col gap-2.5">
      {rows.map((r) => (
        <li key={r.name} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 text-sm">
          <span className="truncate">{r.name}</span>
          <span className="font-mono tabular-nums text-ink-2">{r.text}</span>
          <span className="col-span-2 mt-1 h-1.5 overflow-hidden rounded-full bg-line">
            <span className={cx("block h-full rounded-full", { ink: "bg-ink-2", green: "bg-led-green", red: "bg-led-red", amber: "bg-led-amber" }[r.tone ?? "ink"])}
              style={{ width: `${Math.max(2, (r.value / max) * 100)}%` }} />
          </span>
        </li>
      ))}
    </ul>
  );
}

export function Tile({ label, value, hint, tone }: { label: string; value: string; hint?: React.ReactNode; tone?: "red" | "amber" | "green" }) {
  return (
    <div className="panel px-5 py-4">
      <p className="text-sm text-ink-2">{label}</p>
      <p className={cx("readout mt-2 text-[2rem]", tone === "red" ? "text-danger-ink" : tone === "amber" ? "text-warn-ink" : "text-ink")}>{value}</p>
      {hint && <p className="mt-1 text-xs text-muted">{hint}</p>}
    </div>
  );
}

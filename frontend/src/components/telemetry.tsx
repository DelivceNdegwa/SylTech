"use client";

import type { ReactNode } from "react";

import { cx } from "./ui";

/** Segmented tick bar: `count` ticks, the first `round(value/max*count)` lit. */
export function Ticks({ value, max, count = 50, className }: { value: number; max: number | null; count?: number; className?: string }) {
  const lit = max === null || max === 0 ? (value > 0 ? count : 0) : Math.min(count, Math.round((value / max) * count));
  const ratio = max ? value / max : 0;
  // Amber = nearly or fully used. Red is reserved for faults, never for "limit reached".
  const tone = max !== null && ratio >= 0.8 ? "bg-led-amber" : "bg-white";
  return (
    <div className={cx("flex h-6 gap-[3px]", className)} aria-hidden>
      {Array.from({ length: count }, (_, i) => (
        <i key={i} className={cx("flex-1 rounded-[1px]", i < lit ? tone : "bg-[#262626]")} />
      ))}
    </div>
  );
}

/** Tile heading row: title left, mono annotation right. */
export function TileHead({ title, note, id }: { title: ReactNode; note?: ReactNode; id?: string }) {
  return (
    <div className="flex items-baseline justify-between gap-3">
      <h2 id={id} className="text-[0.95rem] font-medium text-white">{title}</h2>
      {note && <span className="label-mono">{note}</span>}
    </div>
  );
}

/** Big mono reading with a small unit. */
export function Readout({ value, unit, size = "lg" }: { value: ReactNode; unit?: ReactNode; size?: "md" | "lg" | "xl" }) {
  const cls = { md: "text-[1.4rem]", lg: "text-[2.6rem]", xl: "text-[3.4rem]" }[size];
  return (
    <div className="flex items-baseline gap-1.5">
      <span className={cx("readout text-white", cls)}>{value}</span>
      {unit && <span className="font-mono text-sm text-muted">{unit}</span>}
    </div>
  );
}

export function Crops() {
  return (
    <>
      <span className="crop left-4 top-4 border-b-0 border-r-0" />
      <span className="crop right-4 top-4 border-b-0 border-l-0" />
      <span className="crop bottom-4 left-4 border-r-0 border-t-0" />
      <span className="crop bottom-4 right-4 border-l-0 border-t-0" />
    </>
  );
}

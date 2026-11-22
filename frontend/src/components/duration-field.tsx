"use client";

import { useState } from "react";

import { cx } from "@/components/ui";

const UNITS = { minutes: 1, hours: 60, days: 1440 } as const;
type Unit = keyof typeof UNITS;

/** Splits minutes into the largest whole unit: 7200 -> 5 days, 90 -> 90 minutes. */
export function splitMinutes(m: number): { value: number; unit: Unit } {
  if (m > 0 && m % 1440 === 0) return { value: m / 1440, unit: "days" };
  if (m > 0 && m % 60 === 0) return { value: m / 60, unit: "hours" };
  return { value: m, unit: "minutes" };
}

export function minutesText(m: number): string {
  const { value, unit } = splitMinutes(m);
  return `${value} ${value === 1 ? unit.slice(0, -1) : unit}`;
}

/** A length of time typed as a number and a unit (minutes are there for testing), reported in minutes. */
export function DurationField({ label, minutes, onChange, disabled, hint, className }: {
  label: string; minutes: number; onChange: (m: number) => void; disabled?: boolean; hint?: string; className?: string;
}) {
  const [unit, setUnit] = useState<Unit>(splitMinutes(minutes).unit);
  const value = minutes / UNITS[unit];
  const id = `dur-${label.replace(/\W+/g, "-").toLowerCase()}`;
  return (
    <div className={cx("flex flex-col gap-1.5", className)}>
      <label htmlFor={id} className="text-sm font-medium text-ink">{label}</label>
      <div className="flex gap-2">
        <input id={id} type="number" min={0} step={1} inputMode="numeric" disabled={disabled}
          value={Number.isInteger(value) ? value : +value.toFixed(2)}
          onChange={(e) => onChange(Math.max(0, Math.round(Number(e.target.value || 0) * UNITS[unit])))}
          className="h-10 w-24 rounded-lg border border-line-strong bg-surface px-3 text-ink focus:border-teal focus:outline-none focus:ring-3 focus:ring-teal/15" />
        <select aria-label={`${label} unit`} value={unit} disabled={disabled}
          onChange={(e) => { const u = e.target.value as Unit; setUnit(u); onChange(Math.round(value) * UNITS[u]); }}
          className="h-10 rounded-lg border border-line-strong bg-surface px-3 text-ink focus:border-teal focus:outline-none">
          {(Object.keys(UNITS) as Unit[]).map((u) => <option key={u} value={u}>{u}</option>)}
        </select>
      </div>
      {hint && <p className="text-sm text-muted">{hint}</p>}
    </div>
  );
}

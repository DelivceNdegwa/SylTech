"use client";

import { Check } from "lucide-react";

import { cx } from "@/components/ui";
import { ADDONS, type Addon } from "@/lib/api";

/** Three on/off cards for the optional extras. */
export function AddonPicker({
  value,
  onChange,
  disabled,
}: {
  value: Record<Addon, boolean>;
  onChange: (next: Record<Addon, boolean>) => void;
  disabled?: boolean;
}) {
  return (
    <div className="grid gap-2.5">
      {ADDONS.map((a) => {
        const on = value[a.key];
        return (
          <label key={a.key}
            className={cx(
              "flex items-start gap-3 rounded-lg border px-3.5 py-3 transition-colors",
              disabled ? "cursor-not-allowed opacity-60" : "cursor-pointer",
              on ? "border-teal bg-teal-soft" : "border-line-strong hover:border-teal/50",
            )}>
            <input type="checkbox" className="sr-only" checked={on} disabled={disabled}
              onChange={() => onChange({ ...value, [a.key]: !on })} />
            <span aria-hidden
              className={cx("mt-0.5 grid size-5 shrink-0 place-items-center rounded border",
                on ? "border-teal bg-teal text-teal-ink" : "border-line-strong")}>
              {on && <Check size={14} strokeWidth={3} />}
            </span>
            <span>
              <span className="block font-medium text-white">{a.title}</span>
              <span className="mt-0.5 block text-sm text-ink-2">{a.body}</span>
            </span>
          </label>
        );
      })}
    </div>
  );
}

export const NO_ADDONS: Record<Addon, boolean> = { sms: false, vouchers: false, reports: false };

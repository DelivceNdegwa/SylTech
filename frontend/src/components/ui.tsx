"use client";

import { Eye, EyeOff } from "lucide-react";
import { forwardRef, useId, useState, type ButtonHTMLAttributes, type InputHTMLAttributes, type ReactNode, type SelectHTMLAttributes } from "react";

export function cx(...parts: (string | false | null | undefined)[]) {
  return parts.filter(Boolean).join(" ");
}

/* ---- Brand ---------------------------------------------------------------------------------- */

/** Wordmark: three rising bars (a signal) + name. */
export function Logo({ tone = "ink" }: { tone?: "ink" | "light" }) {
  const color = tone === "light" ? "text-ink" : "text-ink";
  return (
    <span className={cx("inline-flex items-center gap-2.5 font-semibold tracking-tight", color)}>
      <svg width="22" height="22" viewBox="0 0 22 22" aria-hidden="true">
        <rect x="1" y="13" width="5" height="8" rx="1.2" fill="currentColor" opacity="0.55" />
        <rect x="8.5" y="7.5" width="5" height="13.5" rx="1.2" fill="currentColor" opacity="0.8" />
        <rect x="16" y="1" width="5" height="20" rx="1.2" fill="currentColor" />
      </svg>
      <span className="whitespace-nowrap font-display text-[1.02rem] lg:in-data-[sidebar=slim]:hidden">Syltech Telecom</span>
    </span>
  );
}

/* ---- Status --------------------------------------------------------------------------------- */

const LED = {
  green: "bg-led-green",
  amber: "bg-led-amber shadow-[0_0_8px_1px_var(--led-amber)]",
  red: "bg-led-red shadow-[0_0_8px_1px_var(--led-red)]",
  off: "bg-led-off",
};

/** A router-style status light with a text label (colour is never the only signal). */
export function Led({ color, children, blink }: { color: keyof typeof LED; children: ReactNode; blink?: boolean }) {
  return (
    <span className="inline-flex items-center gap-2 text-sm text-ink-2">
      <span className={cx("size-2 rounded-full", LED[color], blink && "led-blink")} aria-hidden="true" />
      {children}
    </span>
  );
}

/**
 * Plan usage drawn as phone-signal bars. Bars fill left to right with usage; the meter turns amber
 * at 80% and red when the limit is reached. `limit === null` means unlimited.
 */
export function SignalMeter({ used, limit, label }: { used: number; limit: number | null; label: string }) {
  const bars = 5;
  const ratio = limit === null ? 0 : limit === 0 ? 1 : Math.min(used / limit, 1);
  const lit = limit === null ? 0 : Math.max(used > 0 ? 1 : 0, Math.round(ratio * bars));
  const tone = limit === null ? "teal" : ratio >= 1 ? "red" : ratio >= 0.8 ? "amber" : "teal";
  const fill = { teal: "bg-teal text-teal", amber: "bg-led-amber text-led-amber", red: "bg-led-red text-led-red" }[tone];
  const summary = limit === null ? `${used} used, unlimited` : `${used} of ${limit} used`;

  return (
    <div className="flex items-end gap-4" role="img" aria-label={`${label}: ${summary}`}>
      <div className="flex h-9 items-end gap-[3px]" aria-hidden="true">
        {Array.from({ length: bars }, (_, i) => (
          <span
            key={i}
            className={cx("signal-bar w-[7px] rounded-[2px]", i < lit ? cx(fill, "shadow-[0_0_10px_-1px_currentColor]") : "bg-line-strong")}
            style={{ height: `${28 + i * 18}%`, animationDelay: `${i * 70}ms` }}
          />
        ))}
      </div>
      <div className="leading-tight">
        <div className="font-display text-xl font-semibold tabular-nums text-ink">
          {used}
          <span className="text-base font-normal text-muted"> / {limit === null ? "∞" : limit}</span>
        </div>
        <div className="text-sm text-muted">{label}</div>
      </div>
    </div>
  );
}

/* ---- Controls ------------------------------------------------------------------------------- */

type ButtonProps = ButtonHTMLAttributes<HTMLButtonElement> & {
  variant?: "primary" | "secondary" | "ghost" | "danger";
  loading?: boolean;
};

export const Button = forwardRef<HTMLButtonElement, ButtonProps>(function Button(
  { variant = "primary", loading, className, children, disabled, ...rest },
  ref,
) {
  const styles = {
    primary:
      "bg-teal text-teal-ink font-semibold hover:bg-teal-hover disabled:bg-teal/40 disabled:shadow-none",
    secondary: "bg-surface-2 text-ink border border-line-strong hover:border-teal/50 hover:text-ink disabled:text-muted",
    ghost: "text-ink-2 hover:bg-surface-2 hover:text-ink",
    danger: "bg-transparent text-led-red border border-led-red/40 hover:bg-red-soft",
  }[variant];
  return (
    <button
      ref={ref}
      disabled={disabled || loading}
      className={cx(
        "inline-flex h-10 items-center justify-center gap-2 rounded-lg px-4 text-[0.9rem] font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-50",
        styles,
        className,
      )}
      {...rest}
    >
      {loading && (
        <span className="size-3.5 animate-spin rounded-full border-2 border-current border-r-transparent" aria-hidden="true" />
      )}
      {children}
    </button>
  );
});

type FieldProps = InputHTMLAttributes<HTMLInputElement> & { label: string; hint?: string; error?: string };

export const TextField = forwardRef<HTMLInputElement, FieldProps>(function TextField(
  { label, hint, error, className, id, ...rest },
  ref,
) {
  const auto = useId();
  const inputId = id ?? auto;
  const describedBy = error ? `${inputId}-error` : hint ? `${inputId}-hint` : undefined;
  const isPassword = rest.type === "password";
  const [reveal, setReveal] = useState(false);
  return (
    <div className={cx("flex flex-col gap-1.5", className)}>
      <label htmlFor={inputId} className="text-sm font-medium text-ink">
        {label}
      </label>
      <div className="relative">
        <input
          ref={ref}
          id={inputId}
          aria-invalid={!!error}
          aria-describedby={describedBy}
          {...rest}
          type={isPassword && reveal ? "text" : rest.type}
          className={cx(
            "h-11 w-full rounded-lg border bg-page px-3.5 text-base text-ink placeholder:text-muted/80 transition-colors",
            "focus:border-teal focus:outline-none focus:ring-3 focus:ring-teal/20",
            isPassword && "pr-12",
            error ? "border-led-red" : "border-line-strong",
          )}
        />
        {isPassword && (
          <button
            type="button"
            onClick={() => setReveal((v) => !v)}
            aria-label={reveal ? "Hide password" : "Show password"}
            aria-pressed={reveal}
            aria-controls={inputId}
            className="absolute inset-y-0 right-0 flex w-11 items-center justify-center rounded-r-lg text-muted transition-colors hover:text-ink"
          >
            {reveal ? <EyeOff size={17} aria-hidden /> : <Eye size={17} aria-hidden />}
          </button>
        )}
      </div>
      {error ? (
        <p id={`${inputId}-error`} className="text-sm text-led-red">
          {error}
        </p>
      ) : hint ? (
        <p id={`${inputId}-hint`} className="text-sm text-muted">
          {hint}
        </p>
      ) : null}
    </div>
  );
});

export function Alert({ tone = "red", children }: { tone?: "red" | "amber" | "teal"; children: ReactNode }) {
  const styles = {
    red: "bg-red-soft text-danger-ink border-led-red/35",
    amber: "bg-amber-soft text-warn-ink border-led-amber/35",
    teal: "bg-teal-soft text-teal-hover border-teal/30",
  }[tone];
  return (
    <div role={tone === "red" ? "alert" : "status"} className={cx("rounded-lg border px-4 py-3 text-sm", styles)}>
      {children}
    </div>
  );
}

/* ---- Layout --------------------------------------------------------------------------------- */

export function PageHeader({ title, description, actions }: { title: string; description?: string; actions?: ReactNode }) {
  return (
    <header data-tour="header" className="mb-8 flex flex-wrap items-end justify-between gap-4">
      <div className="max-w-2xl">
        <h1 className="text-2xl font-semibold text-ink">{title}</h1>
        {description && <p className="mt-1.5 text-ink-2">{description}</p>}
      </div>
      {actions && <div data-tour="actions" className="flex gap-2">{actions}</div>}
    </header>
  );
}

export function EmptyState({
  icon,
  title,
  body,
  action,
}: {
  icon: ReactNode;
  title: string;
  body: string;
  action?: ReactNode;
}) {
  return (
    <section className="panel border-dashed! px-6 py-14 text-center">
      <div className="mx-auto mb-4 flex size-12 items-center justify-center rounded-full bg-teal-soft text-teal">{icon}</div>
      <h2 className="text-lg font-semibold text-ink">{title}</h2>
      <p className="mx-auto mt-1.5 max-w-md text-ink-2">{body}</p>
      {action && <div className="mt-6 flex justify-center">{action}</div>}
    </section>
  );
}

export function Spinner({ label = "Loading" }: { label?: string }) {
  return (
    <div className="flex items-center gap-3 py-16 text-muted" role="status">
      <span className="size-4 animate-spin rounded-full border-2 border-teal border-r-transparent" aria-hidden="true" />
      {label}…
    </div>
  );
}

type SelectProps = SelectHTMLAttributes<HTMLSelectElement> & { label: string; hint?: string; error?: string };

export function SelectField({ label, hint, error, className, id, children, ...rest }: SelectProps) {
  const auto = useId();
  const selectId = id ?? auto;
  return (
    <div className={cx("flex flex-col gap-1.5", className)}>
      <label htmlFor={selectId} className="text-sm font-medium text-ink">
        {label}
      </label>
      <select
        id={selectId}
        aria-invalid={!!error}
        aria-describedby={error ? `${selectId}-error` : hint ? `${selectId}-hint` : undefined}
        className={cx(
          "h-11 rounded-lg border bg-page px-3 text-base text-ink transition-colors",
          "focus:border-teal focus:outline-none focus:ring-3 focus:ring-teal/20",
          error ? "border-led-red" : "border-line-strong",
        )}
        {...rest}
      >
        {children}
      </select>
      {error ? (
        <p id={`${selectId}-error`} className="text-sm text-led-red">{error}</p>
      ) : hint ? (
        <p id={`${selectId}-hint`} className="text-sm text-muted">{hint}</p>
      ) : null}
    </div>
  );
}

/** Segmented control (radio group) for two to four short choices. */
export function Segmented<T extends string>({
  label,
  value,
  options,
  onChange,
  disabled,
}: {
  label: string;
  value: T;
  options: { value: T; label: string }[];
  onChange: (v: T) => void;
  disabled?: boolean;
}) {
  return (
    <div role="radiogroup" aria-label={label} className="inline-flex rounded-lg border border-line-strong bg-page p-1">
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          role="radio"
          aria-checked={value === o.value}
          disabled={disabled}
          onClick={() => onChange(o.value)}
          className={cx(
            "h-8 rounded-md px-3.5 text-sm transition-colors disabled:cursor-not-allowed",
            value === o.value ? "bg-ink font-medium text-page" : "text-ink-2 hover:text-ink",
          )}
        >
          {o.label}
        </button>
      ))}
    </div>
  );
}

/** Heading for one section inside a tabbed settings page. */
export function SectionIntro({ title, body }: { title: string; body?: string }) {
  return (
    <div className="mb-5 max-w-2xl">
      <h2 className="text-lg font-medium text-ink">{title}</h2>
      {body && <p className="mt-1 text-sm text-ink-2">{body}</p>}
    </div>
  );
}

/** On/off switch with a label and an optional line of explanation. */
export function Toggle({ checked, onChange, label, hint, disabled }: { checked: boolean; onChange: (v: boolean) => void; label: string; hint?: string; disabled?: boolean }) {
  return (
    <label className={cx("flex cursor-pointer items-start justify-between gap-4", disabled && "cursor-not-allowed opacity-60")}>
      <span>
        <span className="block text-sm font-medium text-ink">{label}</span>
        {hint && <span className="mt-0.5 block text-sm text-ink-2">{hint}</span>}
      </span>
      <button type="button" role="switch" aria-checked={checked} aria-label={label} disabled={disabled} onClick={() => onChange(!checked)}
        className={cx("relative mt-0.5 h-6 w-11 shrink-0 rounded-full transition-colors", checked ? "bg-teal" : "bg-line-strong")}>
        <span className={cx("absolute left-0 top-0.5 size-5 rounded-full bg-page shadow transition-transform", checked ? "translate-x-[1.375rem]" : "translate-x-0.5")} />
      </button>
    </label>
  );
}

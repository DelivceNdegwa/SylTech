"use client";

import { CloudSun, Moon, Sun, Sunset } from "lucide-react";

import { cx } from "@/components/ui";
import { useTheme } from "@/components/site-theme";

/** Sun/moon switch. The icon shows the mode you'd switch to. */
export function ThemeToggle({ className = "" }: { className?: string }) {
  const [theme, set] = useTheme();
  const next = theme === "dark" ? "light" : "dark"; // the site has two looks; linen and dusk show as light
  return (
    <button type="button" onClick={() => set(next)} aria-label={`Switch to ${next} mode`} title={`Switch to ${next} mode`}
      className={cx("relative grid size-9 place-items-center overflow-hidden rounded-full text-ink-2 transition-colors hover:text-ink", className)}>
      <Sun size={16} className={cx("absolute transition duration-300", theme === "dark" ? "rotate-0 scale-100 opacity-100" : "-rotate-90 scale-50 opacity-0")} />
      <Moon size={16} className={cx("absolute transition duration-300", theme === "dark" ? "rotate-90 scale-50 opacity-0" : "rotate-0 scale-100 opacity-100")} />
    </button>
  );
}

const MODES = [
  { value: "light", label: "Light", icon: Sun },
  { value: "linen", label: "Linen: a softer light", icon: CloudSun },
  { value: "dusk", label: "Dusk: a softer dark", icon: Sunset },
  { value: "dark", label: "Dark", icon: Moon },
] as const;

/** The dashboard's three looks, side by side. */
export function ThemePicker({ className = "" }: { className?: string }) {
  const [theme, set] = useTheme();
  return (
    <div role="radiogroup" aria-label="Theme" data-tour="theme" className={cx("inline-flex gap-0.5 rounded-full border border-line p-0.5", className)}>
      {MODES.map(({ value, label, icon: Icon }) => (
        <button key={value} type="button" role="radio" aria-checked={theme === value} aria-label={label} title={label} onClick={() => set(value)}
          className={cx("grid size-7 place-items-center rounded-full transition-colors", theme === value ? "bg-ink text-page" : "text-sidebar-ink hover:text-ink")}>
          <Icon size={14} />
        </button>
      ))}
    </div>
  );
}

/** Customer pages (Wi-Fi page, customer account) have two looks: a soft light and a soft dark. */
export function CustomerThemePicker({ className = "" }: { className?: string }) {
  const [theme, set, chosen] = useTheme();
  const dark = chosen && (theme === "dark" || theme === "dusk"); // unchosen, customer pages show their light look
  const options = [
    { value: "linen", on: !dark, label: "Light", icon: Sun },
    { value: "dusk", on: dark, label: "Dark", icon: Moon },
  ] as const;
  return (
    <div role="radiogroup" aria-label="Theme" className={cx("inline-flex shrink-0 gap-0.5 rounded-full border border-line-strong bg-surface p-0.5", className)}>
      {options.map(({ value, on, label, icon: Icon }) => (
        <button key={value} type="button" role="radio" aria-checked={on} onClick={() => set(value)}
          className={cx("inline-flex h-7 items-center gap-1.5 rounded-full px-2.5 text-xs font-medium transition-colors",
            on ? "bg-ink text-page" : "text-ink-2 hover:text-ink")}>
          <Icon size={13} aria-hidden />{label}
        </button>
      ))}
    </div>
  );
}

"use client";

import { Moon, Sun } from "lucide-react";

import { cx } from "@/components/ui";
import { useTheme } from "@/components/site-theme";

/** Sun/moon switch. The icon shows the mode you'd switch to. */
export function ThemeToggle({ className = "" }: { className?: string }) {
  const [theme, set] = useTheme();
  const next = theme === "dark" ? "light" : "dark";
  return (
    <button type="button" onClick={() => set(next)} aria-label={`Switch to ${next} mode`} title={`Switch to ${next} mode`}
      className={cx("relative grid size-9 place-items-center overflow-hidden rounded-full text-ink-2 transition-colors hover:text-ink", className)}>
      <Sun size={16} className={cx("absolute transition duration-300", theme === "dark" ? "rotate-0 scale-100 opacity-100" : "-rotate-90 scale-50 opacity-0")} />
      <Moon size={16} className={cx("absolute transition duration-300", theme === "dark" ? "rotate-90 scale-50 opacity-0" : "rotate-0 scale-100 opacity-100")} />
    </button>
  );
}

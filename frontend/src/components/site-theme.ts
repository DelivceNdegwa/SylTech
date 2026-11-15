"use client";

import { useEffect, useState } from "react";

/**
 * Light and dark for the public site. The choice lives on <html data-theme> (set before first paint
 * by the script in app/layout.tsx, so there is no flash), and in localStorage once the visitor picks.
 * Until they pick, it follows their device.
 */
export type Theme = "light" | "dark";
export const THEME_KEY = "syltech-theme";

export const THEME_SCRIPT = `try{var t=localStorage.getItem("${THEME_KEY}");if(t!=="light"&&t!=="dark")t=matchMedia("(prefers-color-scheme: dark)").matches?"dark":"light";document.documentElement.dataset.theme=t}catch(e){}`;

export function currentTheme(): Theme {
  return typeof document !== "undefined" && document.documentElement.dataset.theme === "dark" ? "dark" : "light";
}

export function useTheme(): [Theme, (t: Theme) => void] {
  const [theme, setState] = useState<Theme>("light");
  useEffect(() => {
    setState(currentTheme());
    const mo = new MutationObserver(() => setState(currentTheme()));
    mo.observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });
    // follow the device until the visitor chooses
    const mq = matchMedia("(prefers-color-scheme: dark)");
    const sys = () => { try { if (!localStorage.getItem(THEME_KEY)) document.documentElement.dataset.theme = mq.matches ? "dark" : "light"; } catch { /* storage blocked */ } };
    mq.addEventListener("change", sys);
    return () => { mo.disconnect(); mq.removeEventListener("change", sys); };
  }, []);
  const set = (t: Theme) => {
    document.documentElement.dataset.theme = t;
    try { localStorage.setItem(THEME_KEY, t); } catch { /* storage blocked: still switches for this visit */ }
  };
  return [theme, set];
}

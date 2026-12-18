"use client";

import { useEffect, useState } from "react";

/**
 * Light, linen, dusk and dark. The choice lives on <html data-theme> (set before first paint by the script in
 * app/layout.tsx, so there is no flash), and in localStorage once the visitor picks. Until they pick it is
 * Dusk. Linen and Dusk are the softer, friendlier light and dark for the dashboard; the public site shows its
 * light look for both.
 */
export type Theme = "light" | "linen" | "dusk" | "dark";
export const THEME_KEY = "syltech-theme";

export const THEME_SCRIPT = `try{var t=localStorage.getItem("${THEME_KEY}");if(t)document.documentElement.dataset.themeSet="1";if(["light","linen","dusk","dark"].indexOf(t)<0)t="dusk";document.documentElement.dataset.theme=t;document.documentElement.dataset.sidebar=localStorage.getItem("syltech-sidebar")==="slim"?"slim":"full"}catch(e){}`;

export function currentTheme(): Theme {
  const t = typeof document !== "undefined" ? document.documentElement.dataset.theme : "";
  return t === "dark" || t === "dusk" || t === "linen" ? t : "light";
}

/** [theme, set, chosen]: chosen is false until this visitor picks a theme (customer pages stay light until then). */
export function useTheme(): [Theme, (t: Theme) => void, boolean] {
  const [theme, setState] = useState<Theme>("light");
  const [chosen, setChosen] = useState(false);
  useEffect(() => {
    const read = () => { setState(currentTheme()); setChosen(document.documentElement.dataset.themeSet === "1"); };
    read();
    const mo = new MutationObserver(read);
    mo.observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme", "data-theme-set"] });
    return () => mo.disconnect();
  }, []);
  const set = (t: Theme) => {
    document.documentElement.dataset.theme = t;
    document.documentElement.dataset.themeSet = "1";
    try { localStorage.setItem(THEME_KEY, t); } catch { /* storage blocked: still switches for this visit */ }
  };
  return [theme, set, chosen];
}

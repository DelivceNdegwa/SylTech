"use client";

import { usePathname } from "next/navigation";

/** The page is exported once, as `<prefix>_`, and the web server serves that file for every id. So the
 * id comes from the address bar, not from the route params (which are always "_"). */
export function usePathParam(prefix: string): string {
  const rest = usePathname().slice(prefix.length);
  return decodeURIComponent(rest.split("/")[0] || "");
}

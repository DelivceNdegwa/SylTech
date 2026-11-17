/** A "come back here afterwards" link that can only point inside the ISP dashboard (no other sites, no platform). */
export function safeNext(v: string | null | undefined): string | null {
  return v && v.startsWith("/") && !v.startsWith("//") && !v.startsWith("/platform") ? v : null;
}

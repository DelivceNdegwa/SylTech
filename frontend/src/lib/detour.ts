/**
 * Create-on-the-way: leave a form to make something it needs (a router, a package), then come back
 * with it already chosen and everything typed so far still there.
 *
 *   origin:  <DetourLink to="/packages/new?kind=pppoe" label="the new subscriber" draft={() => state}>
 *   target:  on success → router.push(returnTo(then, `package:${id}`))
 *   origin:  const back = takeReturn<Draft>() (once, on load); back.draft, back.made("package")
 *
 * The draft lives in sessionStorage (this tab only) and is removed once read. `then` must be a path
 * on this site, so a crafted link can't bounce someone elsewhere.
 */

const KEY = (path: string) => `detour:${path.split("?")[0]}`;

export function safePath(v: string | null | undefined): string | null {
  if (!v || !v.startsWith("/") || v.startsWith("//") || v.includes("\\") || v.length > 600) return null;
  return v;
}

/** Save what's been typed so far, then build the link to the page that makes the missing thing. */
export function detour(to: string, { back, label, draft }: { back: string; label: string; draft?: unknown }): string {
  if (draft !== undefined) {
    try { sessionStorage.setItem(KEY(back), JSON.stringify(draft)); } catch { /* storage blocked: they retype */ }
  }
  const sep = to.includes("?") ? "&" : "?";
  return `${to}${sep}then=${encodeURIComponent(back)}&for=${encodeURIComponent(label)}`;
}

/** Where to go after creating something during a detour, carrying what was made ("package:<id>"). */
export function returnTo(then: string, made?: string): string {
  const url = new URL(then, "http://x");
  if (made) url.searchParams.set("made", made);
  return url.pathname + url.search;
}

/** Read on the target page: are we on a detour, and back to where? */
export function detourParams(): { then: string | null; label: string } {
  if (typeof window === "undefined") return { then: null, label: "" };
  const q = new URLSearchParams(window.location.search);
  return { then: safePath(q.get("then")), label: (q.get("for") ?? "").slice(0, 60) };
}

/** Read once on the origin page when it loads: the saved draft and what was created for it. */
export function takeReturn<T>(): { draft: T | null; made: (kind: string) => string | null } {
  if (typeof window === "undefined") return { draft: null, made: () => null };
  const path = window.location.pathname;
  const made = new URLSearchParams(window.location.search).get("made") ?? "";
  let draft: T | null = null;
  try {
    const raw = sessionStorage.getItem(KEY(path));
    if (raw && made) draft = JSON.parse(raw) as T;
    if (made) sessionStorage.removeItem(KEY(path));
  } catch { /* ignore */ }
  return {
    draft,
    made: (kind) => (made.startsWith(`${kind}:`) ? made.slice(kind.length + 1) : null),
  };
}

/** The page's own address, to come back to. */
export const here = () => (typeof window === "undefined" ? "/" : window.location.pathname + window.location.search.replace(/([?&])made=[^&]*&?/, "$1").replace(/[?&]$/, ""));

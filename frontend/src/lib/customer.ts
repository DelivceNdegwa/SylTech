/* The customer's own account (/account): talking to Syltech, and the sessions kept on this phone.
   One session per provider (the API names one provider per session), and a list of the providers this phone has
   signed in to, kept after signing out so the customer can come back to them. */

export class SignedOut extends Error {}

export async function call<T>(path: string, opts: { body?: unknown; token?: string } = {}): Promise<T> {
  const headers: Record<string, string> = {};
  if (opts.body !== undefined) headers["Content-Type"] = "application/json";
  if (opts.token) headers.Authorization = `Bearer ${opts.token}`;
  const res = await fetch(`/api/v1/customer${path}`, { method: opts.body !== undefined ? "POST" : "GET", headers, body: opts.body !== undefined ? JSON.stringify(opts.body) : undefined });
  if (res.status === 401) throw new SignedOut("Please sign in again.");
  const json = await res.json().catch(() => ({}));
  if (!res.ok) throw Object.assign(new Error(json?.error?.message ?? "Something went wrong. Try again."), { code: json?.error?.code as string | undefined });
  return json as T;
}

export type ProviderRef = { name: string; slug: string };
export type Signed = { isp: ProviderRef & { support: string }; token: string };

const tokenKey = (slug: string) => `syltech:account:${slug}`;
const listKey = "syltech:providers";

export const readToken = (slug: string) => { try { return localStorage.getItem(tokenKey(slug)) ?? ""; } catch { return ""; } };
export const saveToken = (slug: string, t: string) => {
  try { if (t) localStorage.setItem(tokenKey(slug), t); else localStorage.removeItem(tokenKey(slug)); } catch { /* private mode */ }
};

/** Providers this phone has signed in to, most recent first. */
export const providers = (): ProviderRef[] => {
  try { const v = JSON.parse(localStorage.getItem(listKey) ?? "[]"); return Array.isArray(v) ? v : []; } catch { return []; }
};
const writeList = (list: ProviderRef[]) => { try { localStorage.setItem(listKey, JSON.stringify(list.slice(0, 20))); } catch { /* private mode */ } };
export const rememberProvider = (p: ProviderRef) => writeList([{ name: p.name, slug: p.slug }, ...providers().filter((x) => x.slug !== p.slug)]);
export const forgetProvider = (slug: string) => { saveToken(slug, ""); writeList(providers().filter((x) => x.slug !== slug)); };

/** Keep the sessions a sign-in handed back (one per provider). */
export const keep = (accounts: Signed[]) => { [...accounts].reverse().forEach((a) => { saveToken(a.isp.slug, a.token); rememberProvider(a.isp); }); };

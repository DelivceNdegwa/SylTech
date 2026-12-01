/** Small helpers shared by the customer-facing pages: the hotspot sign-in page and the customer's account. */

export type Validity = { validity_value: number; validity_unit: "minutes" | "hours" | "days" | "months" };

const UNIT = { minutes: ["minute", "minutes"], hours: ["hour", "hours"], days: ["day", "days"], months: ["month", "months"] } as const;
export const duration = (p: Validity) => `${p.validity_value} ${UNIT[p.validity_unit][p.validity_value === 1 ? 0 : 1]}`;
export const mbps = (k: number) => (k >= 1000 ? `${+(k / 1000).toFixed(1)} Mbps` : `${k} kbps`);
export const kes = (v: string | number) => `KES ${Number(v).toLocaleString("en-KE", { maximumFractionDigits: 2 })}`;
export const until = (iso: string) => new Date(iso).toLocaleString("en-KE", { timeZone: "Africa/Nairobi", weekday: "short", hour: "2-digit", minute: "2-digit" });
export const localPhone = (raw: string) => {
  const p = raw.replace(/^\+/, "");
  return p.startsWith("254") && p.length === 12 ? `0${p.slice(3, 6)} ${p.slice(6, 9)} ${p.slice(9)}` : raw;
};
export const dataSize = (mb: number) => (mb >= 1024 ? `${+(mb / 1024).toFixed(1)} GB` : `${mb} MB`);
export const bytes = (b: number) => (b >= 1e9 ? `${(b / 1e9).toFixed(2)} GB` : b >= 1e6 ? `${(b / 1e6).toFixed(1)} MB` : `${Math.round(b / 1e3)} KB`);

/** "2 h 14 min", "3 days 4 h", "12 min": what's left (or how long ago, for the past). */
export function span(ms: number): string {
  const m = Math.max(0, Math.round(Math.abs(ms) / 60000));
  if (m < 60) return `${m} min`;
  const h = Math.floor(m / 60);
  if (h < 48) return `${h} h ${m % 60} min`;
  const d = Math.floor(h / 24);
  return `${d} days ${h % 24} h`;
}

// The hotspot login code is kept on this phone so Login (and the account sign-in) is filled in next time.
const codeKey = (slug: string) => `syltech:login:${slug}`;
export const remember = (slug: string, code?: string) => { if (code) try { localStorage.setItem(codeKey(slug), code); } catch { /* private mode */ } };
export const remembered = (slug: string) => { try { return localStorage.getItem(codeKey(slug)) ?? ""; } catch { return ""; } };

/** The provider whose account page this phone last opened, so "My internet account" can go straight back. */
export type LastProvider = { name: string; slug: string };
const lastKey = "syltech:account:last";
export const lastProvider = (): LastProvider | null => { try { return JSON.parse(localStorage.getItem(lastKey) ?? "null"); } catch { return null; } };
export const rememberProvider = (p: LastProvider) => { try { localStorage.setItem(lastKey, JSON.stringify({ name: p.name, slug: p.slug })); } catch { /* private mode */ } };

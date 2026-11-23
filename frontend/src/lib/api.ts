/**
 * Browser API client. The dashboard and API share an origin (Caddy), so we call relative URLs and the
 * httpOnly session cookies travel automatically. Writes carry Django's CSRF token header.
 * A 401 triggers one silent refresh-and-retry before giving up.
 */

export type ApiErrorBody = {
  error: { code: string; message: string; details: Record<string, unknown> };
};

export class ApiError extends Error {
  constructor(
    public status: number,
    public code: string,
    message: string,
    public details: Record<string, unknown> = {},
  ) {
    super(message);
  }
  fieldErrors(): Record<string, string> {
    const fields = (this.details.fields ?? {}) as Record<string, string>;
    if (typeof this.details.field === "string") return { ...fields, [this.details.field]: this.message };
    return fields;
  }
}

const BASE = "/api/v1";

function csrfToken(): string {
  const match = document.cookie.match(/(?:^|;\s*)csrftoken=([^;]+)/);
  return match ? decodeURIComponent(match[1]) : "";
}

// Two separate sessions: the ISP dashboard and Syltech's platform console. Platform API paths
// refresh the platform session; everything else refreshes the ISP session.
type Scope = "isp" | "platform";
const scopeOf = (path: string): Scope => (path.startsWith("/platform") || assistIsp ? "platform" : "isp");

// Syltech staff setting an ISP up: while set (the platform's onboarding page), the ISP's own dashboard routes
// are called on that ISP's behalf with the staff member's platform session (X-Assist-ISP).
let assistIsp: string | null = null;
export function setAssist(ispId: string | null) { assistIsp = ispId; }
const OWN_ROUTES = ["/platform", "/auth", "/geo", "/site", "/public"];
const REFRESH_URL: Record<Scope, string> = { isp: "/auth/refresh", platform: "/platform-auth/refresh" };
const refreshing: Record<Scope, Promise<boolean> | null> = { isp: null, platform: null };
// Endpoints where a 401 means "wrong credentials", not "access token expired".
const NO_REFRESH = ["/auth/login", "/auth/refresh", "/auth/register-isp", "/auth/logout",
  "/platform-auth/login", "/platform-auth/refresh", "/platform-auth/logout"];

async function refreshSession(scope: Scope): Promise<boolean> {
  refreshing[scope] ??= fetch(`${BASE}${REFRESH_URL[scope]}`, { method: "POST", credentials: "same-origin" })
    .then((r) => r.ok)
    .catch(() => false)
    .finally(() => setTimeout(() => (refreshing[scope] = null), 0));
  return refreshing[scope];
}

async function ensureCsrf() {
  if (!csrfToken()) await fetch(`${BASE}/auth/csrf`, { credentials: "same-origin" });
}

export async function api<T>(
  path: string,
  init: { method?: string; body?: unknown; ispId?: string; retry?: boolean } = {},
): Promise<T> {
  const method = init.method ?? "GET";
  const headers: Record<string, string> = { Accept: "application/json" };
  if (init.body !== undefined) headers["Content-Type"] = "application/json";
  if (method !== "GET") {
    await ensureCsrf();
    headers["X-CSRFToken"] = csrfToken();
  }
  if (init.ispId) headers["X-ISP-ID"] = init.ispId;
  if (assistIsp && !OWN_ROUTES.some((p) => path.startsWith(p))) headers["X-Assist-ISP"] = assistIsp;

  const res = await fetch(`${BASE}${path}`, {
    method,
    headers,
    credentials: "same-origin",
    body: init.body !== undefined ? JSON.stringify(init.body) : undefined,
  });

  if (res.status === 401 && init.retry !== false && !NO_REFRESH.some((p) => path.startsWith(p))) {
    if (await refreshSession(scopeOf(path))) return api<T>(path, { ...init, retry: false });
  }
  if (!res.ok) {
    let body: ApiErrorBody | null = null;
    try {
      body = await res.json();
    } catch {
      /* non-JSON error page */
    }
    throw new ApiError(
      res.status,
      body?.error.code ?? "http_error",
      body?.error.message ?? `The server returned ${res.status}. Try again in a moment.`,
      body?.error.details ?? {},
    );
  }
  return (res.status === 204 ? undefined : await res.json()) as T;
}

// ---- types mirrored from the API ---------------------------------------------------------------

export type Membership = { isp_id: string; isp_name: string; isp_slug: string; role: string };
export type User = {
  id: string;
  email: string;
  full_name: string;
  phone: string;
  is_platform_admin: boolean;
  memberships: Membership[];
  tour?: { seen?: string; done?: string[]; dismissed?: boolean };
  platform_role?: string;
  platform_access?: Record<string, "read" | "write">;
};
export type Tier = {
  id: number;
  code: string;
  name: string;
  description: string;
  price_monthly: string;
  currency: string;
  trial_days: number | null;
  max_routers: number | null;
  max_subscribers: number | null;
  max_staff: number | null;
  features: Record<string, boolean>;
  is_default_signup: boolean;
  is_public: boolean;
  is_active: boolean;
  sort_order: number;
};
export type Usage = { used: number; limit: number | null };
/** One tariff band: monthly fee for `start`..`up_to` subscribers (`up_to` null = and above). */
export type Band = { start: number; up_to: number | null; monthly_fee: string; per_subscriber: string; currency: string };
export type Tariff = { pppoe: Band[]; hotspot: Band[] };
export type BillPart = { subscribers: number; band: Band | null; fee: string };
/** An ISP pays the PPPoE tariff (for its PPPoE customers) plus the hotspot tariff (for its hotspot users). */
export type Billing = { subscribers: number; pppoe: BillPart; hotspot: BillPart; monthly_fee: string; currency: string };
export type PlatformStats = {
  isps_total: number;
  isps_active: number;
  isps_suspended: number;
  isps_expired: number;
  routers_total: number;
  routers_online: number;
  routers_down: number;
  routers_waiting: number;
  subscribers_total: number;
  monthly_revenue: string;
  currency: string;
  by_band: Record<"pppoe" | "hotspot", { start: number; up_to: number | null; monthly_fee: string; per_subscriber: string; isps: number }[]>;
  signups_30d: number[];
  top_isps: { id: string; name: string; subscribers: number; pppoe: number; hotspot: number; routers: number; monthly_fee: string }[];
  counties?: { name: string; isps: number; isps_active: number }[];
};
export const money = (amount: string | number, currency = "KES") =>
  `${currency} ${Number(amount).toLocaleString("en-KE", { maximumFractionDigits: 2 })}`;
export const bandLabel = (b: { start: number; up_to: number | null }) =>
  b.up_to === null ? `${b.start.toLocaleString()}+` : `${Math.max(1, b.start).toLocaleString()}–${b.up_to.toLocaleString()}`; // band 1 also covers 0
/** "KES 250", "KES 5 per subscriber" or "KES 200 + KES 3 per subscriber". */
export const feeText = (b: { monthly_fee: string; per_subscriber: string }, currency = "KES") => {
  const base = Number(b.monthly_fee);
  const rate = Number(b.per_subscriber);
  if (!rate) return money(base, currency);
  const per = `${money(rate, currency)} per subscriber`;
  return base ? `${money(base, currency)} + ${per}` : per;
};
/** Optional extras an ISP switches on for itself (sign-up and Settings). */
export const ADDONS = [
  { key: "sms", title: "SMS notifications", body: "Text customers payment receipts and expiry reminders." },
  { key: "vouchers", title: "Voucher codes", body: "Print or sell prepaid codes for hotspot access." },
  { key: "reports", title: "Business reports", body: "Revenue, growth and usage summaries for your business." },
  { key: "team", title: "Team", body: "Add staff with their own sign-in and role: admin, support, finance or technician." },
] as const;
/** Add-ons that appear on the Syltech invoice; switching one on asks the ISP to accept the rate first. */
export const PAID_ADDONS = ["sms", "team"] as const;
export type AddonPrice = { rate: string; currency: string; unit: string; note: string };
export type Addon = (typeof ADDONS)[number]["key"];

export type CurrentISP = {
  id: string;
  name: string;
  slug: string;
  email: string;
  phone: string;
  wifi_name: string;
  status: "active" | "suspended" | "expired";
  role: string;
  tier: Tier;
  tier_started_at: string;
  tier_expires_at: string | null;
  trial?: { ends_at: string | null; paid: boolean; over: boolean };
  addons: Record<Addon, boolean>;
  usage: Record<"routers" | "subscribers" | "staff", Usage>;
  access: Record<string, "read" | "write">;
  addon_prices: Partial<Record<Addon, AddonPrice>>;
  billing: Billing;
  created_at: string;
  test_payments: { gateway: "mpesa" | "kopokopo"; charge: number }[];
};
export type ISPRow = {
  id: string;
  name: string;
  slug: string;
  email: string;
  phone: string;
  status: "active" | "suspended" | "expired";
  tier_code: string;
  tier_name: string;
  owner_email: string;
  tier_expires_at: string | null;
  created_at: string;
  owner_joined?: boolean;
  trial_ends_at?: string | null;
  paid_at?: string | null;
  trial_over?: boolean;
};
export type Page<T> = { items: T[]; total: number; page: number; page_size: number };

export type SubState = "active" | "expiring" | "expired" | "never" | "disabled";
export type Ref = { id: string; name: string };
export type Subscriber = {
  id: string;
  kind: "pppoe" | "hotspot";
  full_name: string;
  phone: string;
  email: string;
  location: string;
  latitude?: number | null;
  longitude?: number | null;
  county?: string;
  subcounty?: string;
  ward?: string;
  located_at?: string | null;
  router: Ref | null;
  username: string;
  mac_address: string;
  notes: string;
  package: (Ref & { price: string; kind: string }) | null;
  expires_at: string | null;
  state: SubState;
  is_disabled: boolean;
  created_at: string;
  services?: number;
};
export type Sibling = { id: string; kind: "pppoe" | "hotspot"; login: string; package: string; state: SubState; expires_at: string | null };
export type Period = { package_name: string; price: string; starts_at: string; expires_at: string; source: string; created_by: string };
export type SubscriberDetail = Subscriber & {
  history: Period[]; sync_state: string; sync_error: string; credit: string;
  paybill: { number: string; kind: "paybill" | "till"; account: string } | null;
  account: { id: string; name: string } | null;
  siblings: Sibling[];
};
export type SubscriberPage = {
  items: Subscriber[];
  total: number;
  page: number;
  page_size: number;
  counts: Record<SubState | "total" | "today", number>;
};

export const STATE_LABEL: Record<SubState, string> = {
  active: "Active",
  expiring: "Expiring soon",
  expired: "Expired",
  never: "No package yet",
  disabled: "Switched off",
};
export const STATE_LED = { active: "green", expiring: "amber", expired: "red", never: "off", disabled: "off" } as const;
export const SOURCE_LABEL: Record<string, string> = { manual: "Added by staff", payment: "Paid by M-Pesa", voucher: "Voucher" };

export const displayName = (s: Pick<Subscriber, "full_name" | "username" | "mac_address">) =>
  s.full_name || s.username || s.mac_address;
/** How they sign in: the PPPoE username; for hotspot, their login code first (the friendly part), then the device. */
export const login = (s: Pick<Subscriber, "kind" | "username" | "mac_address">) =>
  s.kind === "pppoe" ? s.username : [s.username, s.mac_address].filter(Boolean).join(" · ");
export const phoneLocal = (p: string) => (p.startsWith("254") ? `0${p.slice(3, 6)} ${p.slice(6, 9)} ${p.slice(9)}` : p);

/** "in 3 days", "in 5 h", "2 days ago". */
export function relative(iso: string | null): string {
  if (!iso) return "–";
  const ms = new Date(iso).getTime() - Date.now();
  const abs = Math.abs(ms);
  const m = Math.round(abs / 60000);
  if (m < 1) return "just now";
  const unit = m < 60 ? `${m} min` : m < 60 * 48 ? `${Math.round(m / 60)} h` : `${Math.round(m / 1440)} days`;
  return ms >= 0 ? `in ${unit}` : `${unit} ago`;
}

export const fmtDate = (iso: string | null) =>
  iso ? new Date(iso).toLocaleString("en-KE", { timeZone: "Africa/Nairobi", day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" }) : "–";

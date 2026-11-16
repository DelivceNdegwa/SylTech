export type Kind = "hotspot" | "pppoe";
export type Unit = "minutes" | "hours" | "days" | "months";

export type Bandwidth = {
  id: string;
  name: string;
  download_kbps: number;
  upload_kbps: number;
  burst_download_kbps: number | null;
  burst_upload_kbps: number | null;
  burst_seconds: number | null;
  rate_limit: string;
  packages: number;
};

export type Package = {
  id: string;
  kind: Kind;
  name: string;
  description: string;
  bandwidth: Bandwidth;
  price: string;
  currency: string;
  validity_value: number;
  validity_unit: Unit;
  shared_users: number;
  data_limit_mb: number | null;
  address_pool: string;
  is_active: boolean;
  allow_broadcasts: boolean;
  all_routers: boolean;
  router_ids: string[];
  created_at: string;
};

export type PackageList = { items: Package[]; counts: { total: number; hotspot: number; pppoe: number; inactive: number } };

export type SyncRow = {
  router_id: string;
  name: string;
  status: string;
  mode: "hotspot" | "pppoe" | "both";
  state: "pending" | "synced" | "error";
  error: string;
  synced_at: string | null;
};

export const KIND_LABEL: Record<Kind, string> = { hotspot: "Hotspot", pppoe: "PPPoE" };
export const UNITS: { value: Unit; one: string; many: string }[] = [
  { value: "minutes", one: "minute", many: "minutes" },
  { value: "hours", one: "hour", many: "hours" },
  { value: "days", one: "day", many: "days" },
  { value: "months", one: "month", many: "months" },
];

/** 5000 -> "5 Mbps", 512 -> "512 kbps", 1500 -> "1.5 Mbps". */
export function speed(kbps: number): string {
  if (kbps >= 1000) return `${+(kbps / 1000).toFixed(2)} Mbps`;
  return `${kbps} kbps`;
}

export function validity(p: { validity_value: number; validity_unit: Unit }): string {
  const u = UNITS.find((x) => x.value === p.validity_unit)!;
  return `${p.validity_value} ${p.validity_value === 1 ? u.one : u.many}`;
}

export function dataLimit(mb: number | null): string {
  if (mb === null) return "Unlimited";
  return mb >= 1024 && mb % 1024 === 0 ? `${mb / 1024} GB` : `${mb.toLocaleString()} MB`;
}

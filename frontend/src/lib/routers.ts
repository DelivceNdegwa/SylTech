"use client";

import { useEffect, useRef, useState } from "react";

export type RouterStatus = "pending" | "connecting" | "online" | "offline" | "error";

export type RouterRow = {
  id: string;
  name: string;
  site: string;
  latitude?: number | null;
  longitude?: number | null;
  county?: string;
  subcounty?: string;
  ward?: string;
  tunnel?: "wireguard" | "openvpn";
  wifi_name?: string;
  wifi_default?: string;
  radios?: Radio[];
  wifi_error?: string;
  hotspot_state?: "" | "pending" | "ready" | "skipped" | "failed";
  hotspot_note?: string;
  pppoe_state?: "" | "pending" | "ready" | "existing" | "skipped" | "failed";
  pppoe_note?: string;
  reach_km?: number;
  mode: "hotspot" | "pppoe" | "both";
  status: RouterStatus;
  connection: "vpn" | "direct" | "demo";
  enabled: boolean;
  down_since: string | null;
  vpn_ip: string | null;
  host: string;
  identity: string;
  board_name: string;
  model: string;
  serial: string;
  ros_version: string;
  architecture: string;
  uptime: string;
  cpu_load: number | null;
  memory_total: number | null;
  memory_free: number | null;
  ports: { name: string; running: boolean }[];
  stats: Partial<RouterStats>;
  last_handshake_at: string | null;
  last_seen_at: string | null;
  first_online_at: string | null;
  last_error: string;
  created_at: string;
};

export type InterfaceStat = {
  name: string;
  type: string;
  running: boolean;
  rx_bps: number;
  tx_bps: number;
  errors: number;
  drops: number;
  errors_delta: number;
};

export type PortStat = { name: string; running: boolean; rx_bps?: number; tx_bps?: number; errors_delta?: number; errors?: number };

export type RouterStats = {
  sampled_at: number;
  clients: { pppoe: number; hotspot: number; dhcp: number; wireless: number; total: number };
  connections: number;
  rx_bps: number;
  tx_bps: number;
  errors_total: number;
  errors_delta: number;
  interfaces: InterfaceStat[];
};

export type RouterSample = {
  at: string;
  clients: number;
  pppoe: number;
  hotspot: number;
  dhcp: number;
  wireless: number;
  connections: number;
  rx_bps: number;
  tx_bps: number;
  errors_delta: number;
  cpu_load: number | null;
};

export type RouterEvent = { kind: string; message: string; created_at: string };
export type Radio = { name: string; menu: "wireless" | "wifi"; ssid: string; mode: string; disabled: boolean; running: boolean; band: string };
/** Radios Syltech may rename and switch on (access points; never a station-mode uplink). Mirrors routeros.AP_MODES. */
export const isAccessPoint = (r: Radio) => ["ap-bridge", "bridge", "ap", "wds-slave", ""].includes(r.mode);
/** Off and not running: can't be the router's own internet, so it may become customer Wi-Fi (routeros.is_spare). */
export const isSpare = (r: Radio) => r.disabled && !r.running;

export type RouterDetail = RouterRow & { events: RouterEvent[] };
export type RouterPage = {
  items: RouterRow[];
  total: number;
  page: number;
  page_size: number;
  counts: Record<RouterStatus | "total" | "disabled", number>;
};

export const STATUS_LABEL: Record<RouterStatus, string> = {
  pending: "Waiting for router",
  connecting: "Tunnel up, verifying",
  online: "Online",
  offline: "Offline",
  error: "Needs attention",
};

export const STATUS_LED = {
  pending: "off",
  connecting: "amber",
  online: "green",
  offline: "red",
  error: "red",
} as const;

export const MODE_LABEL = { hotspot: "Hotspot", pppoe: "PPPoE", both: "Hotspot + PPPoE" } as const;

export function timeAgo(iso: string | null): string {
  if (!iso) return "never";
  const s = Math.max(0, Math.round((Date.now() - new Date(iso).getTime()) / 1000));
  if (s < 10) return "just now";
  if (s < 60) return `${s}s ago`;
  const m = Math.round(s / 60);
  if (m < 60) return `${m} min ago`;
  const h = Math.round(m / 60);
  if (h < 24) return `${h} h ago`;
  return new Date(iso).toLocaleDateString("en-KE", { timeZone: "Africa/Nairobi", day: "numeric", month: "short" });
}

export function bytes(n: number | null): string {
  if (n === null) return "–";
  const units = ["B", "KB", "MB", "GB"];
  let i = 0;
  let v = n;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v.toFixed(v >= 100 || i === 0 ? 0 : 1)} ${units[i]}`;
}

// Last good response per key, kept for the life of the tab: revisiting a page paints instantly from
// memory while a fresh copy loads in the background (stale-while-revalidate).
const memo = new Map<string, unknown>();
export const forget = (prefix: string) => [...memo.keys()].forEach((k) => k.startsWith(prefix) && memo.delete(k));

/**
 * Poll `fn` every `ms` while the tab is visible. Returns latest value, error and a manual refresh.
 * With `key`, the last response is cached in memory and shown immediately on the next visit.
 */
export function usePoll<T>(fn: () => Promise<T>, ms: number, deps: unknown[] = [], key?: string) {
  const [data, setDataRaw] = useState<T | null>(() => (key ? ((memo.get(key) as T) ?? null) : null));
  const keyRef = useRef(key);
  keyRef.current = key;
  const setData = (v: T | null | ((prev: T | null) => T | null)) =>
    setDataRaw((prev) => {
      const next = typeof v === "function" ? (v as (p: T | null) => T | null)(prev) : v;
      if (keyRef.current && next !== null) memo.set(keyRef.current, next);
      return next;
    });
  const [error, setError] = useState<unknown>(null);
  const fnRef = useRef(fn);
  fnRef.current = fn;
  const [tick, setTick] = useState(0);

  useEffect(() => {
    let alive = true;
    let timer: ReturnType<typeof setTimeout>;
    const run = async () => {
      try {
        const v = await fnRef.current();
        if (alive) {
          setData(v);
          setError(null);
        }
      } catch (e) {
        if (alive) setError(e);
      }
      if (alive) timer = setTimeout(run, document.hidden ? ms * 4 : ms);
    };
    run();
    return () => {
      alive = false;
      clearTimeout(timer);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ms, tick, ...deps]);

  return { data, error, refresh: () => setTick((t) => t + 1), setData };
}

/** Short model name for readouts ("CHR QEMU Standard PC (i440FX…)" -> "CHR (virtual)"). */
export function shortModel(r: { model: string; board_name: string }): string {
  const m = r.model || r.board_name;
  if (!m) return "";
  if (/^CHR\b/.test(m)) return "CHR (virtual)";
  return m.length > 26 ? m.slice(0, 25) + "…" : m;
}

export function fmtBps(bps: number | null | undefined): { value: string; unit: string } {
  const v = bps ?? 0;
  if (v >= 1e9) return { value: (v / 1e9).toFixed(2), unit: "Gb/s" };
  if (v >= 1e6) return { value: (v / 1e6).toFixed(1), unit: "Mb/s" };
  if (v >= 1e3) return { value: (v / 1e3).toFixed(1), unit: "kb/s" };
  return { value: String(Math.round(v)), unit: "b/s" };
}

const EMPTY_CLIENTS = { pppoe: 0, hotspot: 0, dhcp: 0, wireless: 0, total: 0 };

/** Live stats with safe defaults (a router that was never checked has none). */
export function statsOf(r: { stats?: Partial<RouterStats>; ports: { name: string; running: boolean }[] }) {
  const s = r.stats ?? {};
  const ifaces = s.interfaces ?? [];
  // Physical ports for the 3D model: ethernet interfaces from the stats, else the port list.
  const ethernet = ifaces.filter((i) => i.type === "ether" || i.name.startsWith("ether"));
  const ports: PortStat[] = ethernet.length
    ? ethernet.map((i) => ({ name: i.name, running: i.running, rx_bps: i.rx_bps, tx_bps: i.tx_bps, errors_delta: i.errors_delta, errors: i.errors + i.drops }))
    : r.ports;
  return {
    clients: s.clients ?? EMPTY_CLIENTS,
    connections: s.connections ?? 0,
    rxBps: s.rx_bps ?? 0,
    txBps: s.tx_bps ?? 0,
    errorsDelta: s.errors_delta ?? 0,
    errorsTotal: s.errors_total ?? 0,
    interfaces: ifaces,
    ports,
    sampled: !!s.sampled_at,
  };
}

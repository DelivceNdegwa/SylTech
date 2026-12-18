// Types and helpers the pages need without pulling in three.js (which loads only with a scene).
import type { RouterStatus } from "@/lib/routers";

export type ClientCounts = { pppoe: number; hotspot: number; dhcp: number; wireless: number };
export type TunnelStage = "waiting" | "up" | "online";

export const CLIENT_KINDS: { key: keyof ClientCounts; label: string; hex: number; css: string }[] = [
  { key: "pppoe", label: "PPPoE", hex: 0xffffff, css: "#ffffff" },
  { key: "hotspot", label: "Hotspot", hex: 0xbdbdbd, css: "#bdbdbd" },
  { key: "dhcp", label: "DHCP", hex: 0x8a8a8a, css: "#8a8a8a" },
  { key: "wireless", label: "Wi-Fi", hex: 0x5c5c5c, css: "#5c5c5c" },
];

export type FleetUnit = {
  id: string;
  name: string;
  status: RouterStatus;
  clients: number;
  errorsDelta: number;
};

/** Health in one word, used for colour and ordering. Problems first so they're never off-screen. */
export function unitHealth(u: FleetUnit): "problem" | "warning" | "ok" | "idle" {
  if (u.status === "offline" || u.status === "error") return "problem";
  if (u.status === "connecting" || (u.status === "online" && u.errorsDelta > 0)) return "warning";
  if (u.status === "online") return "ok";
  return "idle";
}

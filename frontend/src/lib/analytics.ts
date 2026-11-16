"use client";

export type Severity = "low" | "high" | "critical";

export type Incident = {
  id: number; router_id: string; router: string; site: string; started_at: string; ended_at: string | null;
  duration_s: number; cause: "offline" | "error"; customers: number; severity: Severity;
};
export type IncidentPage = { items: Incident[]; next: string | null };

export type DayDown = { date: string; down_s: number };
export type AvailRow = {
  id: string; name: string; site: string; model: string; status: string; outages: number; down_s: number;
  longest_s: number; watched_s: number; availability: number | null;
};
export type AvailGroup = { name: string; routers: number; outages: number; down_s: number; availability: number | null; mttr_s: number };
export type Availability = {
  days: number; summary: AvailGroup; routers: AvailRow[]; by_site: AvailGroup[]; by_model: AvailGroup[];
  daily: DayDown[]; hours: number[];
};
export type Reliability = {
  days: number; availability: number | null; outages: number; down_s: number; longest_s: number; mttr_s: number;
  daily: DayDown[]; hours: number[];
};

/** "2 h 05 min", "3 d 4 h", "45 s". */
export function dur(s: number): string {
  if (s < 60) return `${Math.max(0, Math.round(s))} s`;
  if (s < 3600) return `${Math.round(s / 60)} min`;
  if (s < 86400) return `${Math.floor(s / 3600)} h ${String(Math.floor((s % 3600) / 60)).padStart(2, "0")} min`;
  return `${Math.floor(s / 86400)} d ${Math.floor((s % 86400) / 3600)} h`;
}

/** 99.95% reads very differently from 99.5%: keep two decimals near the top, fewer below. */
export function pctText(p: number | null): string {
  if (p === null) return "—";
  if (p >= 99) return `${p.toFixed(2)}%`;
  return `${p.toFixed(1)}%`;
}

/** Green when it meets a typical ISP target (99.5%), amber below, red under 98%. */
export function pctTone(p: number | null): "green" | "amber" | "red" | "off" {
  if (p === null) return "off";
  return p >= 99.5 ? "green" : p >= 98 ? "amber" : "red";
}

export const SEVERITY_LABEL: Record<Severity, string> = { low: "Watching", high: "Urgent", critical: "Critical" };
/** Once an outage is over, say how bad it got rather than how urgent it is. */
export const SEVERITY_PAST: Record<Severity, string> = { low: "Minor", high: "Serious", critical: "Critical" };

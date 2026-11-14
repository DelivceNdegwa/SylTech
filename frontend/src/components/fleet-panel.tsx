"use client";

import { useRouter } from "next/navigation";
import { useMemo, useState } from "react";

import { FleetScene, type FleetUnit, unitHealth } from "@/components/three/fleet-scene";
import { Crops } from "@/components/telemetry";
import { cx } from "@/components/ui";
import { fmtBps, type RouterRow, shortModel, STATUS_LABEL, statsOf, timeAgo } from "@/lib/routers";

const HEALTH = {
  problem: { label: "Problem", dot: "bg-led-red" },
  warning: { label: "Warning", dot: "bg-led-amber" },
  ok: { label: "Healthy", dot: "bg-led-green" },
  idle: { label: "Waiting", dot: "bg-led-off" },
} as const;

/** Every router at a glance, with counts by health and a hover read-out. */
export function FleetPanel({ routers, height = "h-[420px]" }: { routers: RouterRow[]; height?: string }) {
  const nav = useRouter();
  const [hover, setHover] = useState<string | null>(null);
  const units: FleetUnit[] = useMemo(
    () => routers.map((r) => {
      const s = statsOf(r);
      return { id: r.id, name: r.name, status: r.status, clients: s.clients.total, errorsDelta: s.errorsDelta };
    }),
    [routers],
  );
  const tally = units.reduce((a, u) => ({ ...a, [unitHealth(u)]: a[unitHealth(u)] + 1 }), { problem: 0, warning: 0, ok: 0, idle: 0 });
  const focus = routers.find((r) => r.id === hover) ?? null;
  const fs = focus ? statsOf(focus) : null;

  return (
    <div className={cx("relative overflow-hidden rounded-[6px] bg-[radial-gradient(ellipse_at_50%_60%,#1f1f1f_0%,#080808_65%)]", height)}>
      <FleetScene className="absolute inset-0" units={units} hoveredId={hover} onHover={setHover}
        onSelect={(id) => nav.push(`/routers/${id}`)}
        label={`${routers.length} routers: ${tally.ok} healthy, ${tally.warning} warning, ${tally.problem} with problems, ${tally.idle} waiting`} />
      <Crops />

      {/* health tally */}
      <dl className="pointer-events-none absolute left-11 top-6 grid grid-cols-2 gap-x-6 gap-y-1 font-mono text-[0.7rem] sm:grid-cols-4">
        {(Object.keys(HEALTH) as (keyof typeof HEALTH)[]).map((k) => (
          <div key={k} className="flex items-center gap-2">
            <span className={cx("size-1.5 rounded-full", HEALTH[k].dot, k === "problem" && tally.problem > 0 && "led-blink")} />
            <dt className="text-[#9a9a9a]">{HEALTH[k].label}</dt>
            <dd className={cx("text-white", k === "problem" && tally.problem > 0 && "text-led-red")}>{tally[k]}</dd>
          </div>
        ))}
      </dl>
      <p className="pointer-events-none absolute bottom-6 left-11 font-mono text-[0.68rem] text-[#7a7a7a]">
        Column height = clients · ring = needs attention · click a unit to open it
      </p>

      {/* hover read-out */}
      {focus && fs && (
        <div className="pointer-events-none absolute right-6 top-6 w-64 rounded-[6px] border border-line-strong bg-black/85 px-4 py-3 font-mono text-[0.72rem] backdrop-blur">
          <div className="flex items-center justify-between gap-2">
            <span className="truncate text-[0.8rem] text-white">{focus.name}</span>
            <span className={cx(focus.status === "online" ? "text-led-green" : focus.status === "connecting" ? "text-led-amber" : focus.status === "pending" ? "text-muted" : "text-led-red")}>
              {STATUS_LABEL[focus.status]}
            </span>
          </div>
          <dl className="mt-2.5 grid grid-cols-2 gap-x-3 gap-y-1.5 text-[#9a9a9a]">
            <dt>Clients</dt><dd className="text-right text-white">{fs.clients.total}</dd>
            <dt>Connections</dt><dd className="text-right text-white">{fs.connections.toLocaleString()}</dd>
            <dt>Traffic</dt><dd className="text-right text-white">{(() => { const b = fmtBps(fs.rxBps + fs.txBps); return `${b.value} ${b.unit}`; })()}</dd>
            <dt>New errors</dt><dd className={cx("text-right", fs.errorsDelta ? "text-led-red" : "text-white")}>{fs.errorsDelta}</dd>
            <dt>CPU</dt><dd className="text-right text-white">{focus.cpu_load ?? "—"}{focus.cpu_load !== null && "%"}</dd>
            <dt>Device</dt><dd className="truncate text-right text-white">{shortModel(focus) || "—"}</dd>
            <dt>Last seen</dt><dd className="text-right text-white">{timeAgo(focus.last_seen_at)}</dd>
          </dl>
          {focus.last_error && focus.status !== "online" && <p className="mt-2 text-led-red">{focus.last_error}</p>}
        </div>
      )}
    </div>
  );
}

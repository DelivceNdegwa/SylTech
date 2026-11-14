"use client";

import Link from "next/link";

import { type RouterRow, type RouterStatus, STATUS_LABEL } from "@/lib/routers";

/**
 * The Syltech core with every router on an orbit around it, connected by its WireGuard tunnel.
 * Live tunnels carry moving packets; pending ones are faint dashes; offline ones glow red.
 */
const W = 760;
const H = 360;
const CX = W / 2;
const CY = H / 2;

const COLOR: Record<RouterStatus, string> = {
  online: "var(--led-green)",
  connecting: "var(--led-amber)",
  pending: "var(--muted)",
  offline: "var(--led-red)",
  error: "var(--led-red)",
};

function place(i: number, n: number) {
  // Two orbits once there are many routers; start at the top-left and go clockwise.
  const ring = n > 8 && i % 2 === 1 ? 1 : 0;
  const perRing = n > 8 ? Math.ceil(n / 2) : n;
  const idx = n > 8 ? Math.floor(i / 2) : i;
  const angle = -Math.PI * 0.82 + (idx / Math.max(perRing, 1)) * Math.PI * 2 + ring * 0.35;
  const rx = ring ? 330 : 255;
  const ry = ring ? 158 : 118;
  return { x: CX + Math.cos(angle) * rx, y: CY + Math.sin(angle) * ry };
}

export function NetworkMap({ routers, compact = false }: { routers: RouterRow[]; compact?: boolean }) {
  const online = routers.filter((r) => r.status === "online").length;
  return (
    <figure className="relative mx-auto max-w-[860px] overflow-hidden" aria-label="Network map">
      <svg viewBox={`0 0 ${W} ${H}`} className="block h-auto w-full" role="img"
        aria-label={`${routers.length} router${routers.length === 1 ? "" : "s"}, ${online} online, connected to the Syltech core`}>
        <defs>
          <radialGradient id="core-glow" cx="50%" cy="50%" r="50%">
            <stop offset="0%" stopColor="var(--teal)" stopOpacity="0.16" />
            <stop offset="100%" stopColor="var(--teal)" stopOpacity="0" />
          </radialGradient>
          <filter id="soft-glow" x="-50%" y="-50%" width="200%" height="200%">
            <feGaussianBlur stdDeviation="3" result="b" />
            <feMerge>
              <feMergeNode in="b" />
              <feMergeNode in="SourceGraphic" />
            </feMerge>
          </filter>
        </defs>

        {/* orbit guides */}
        <ellipse cx={CX} cy={CY} rx={255} ry={118} fill="none" stroke="var(--line-strong)" strokeDasharray="2 6" />
        <ellipse cx={CX} cy={CY} rx={330} ry={158} fill="none" stroke="var(--line)" strokeDasharray="2 8" />
        <ellipse cx={CX} cy={CY} rx={150} ry={70} fill="none" stroke="var(--line)" />

        {/* tunnels */}
        {routers.map((r, i) => {
          const p = place(i, routers.length);
          const mx = (CX + p.x) / 2;
          const my = (CY + p.y) / 2 - 26;
          const d = `M ${CX} ${CY} Q ${mx} ${my} ${p.x} ${p.y}`;
          const live = r.status === "online";
          return (
            <g key={`l-${r.id}`}>
              <path d={d} fill="none" stroke={live ? "var(--line-strong)" : COLOR[r.status]} strokeOpacity={live ? 1 : 0.35}
                strokeWidth={live ? 2 : 1.2} strokeDasharray={live ? undefined : r.status === "pending" ? "4 6" : undefined} />
              {live && (
                <path d={d} fill="none" stroke="var(--teal)" strokeWidth={2.4} strokeLinecap="round"
                  className="link-live" filter="url(#soft-glow)" />
              )}
            </g>
          );
        })}

        {/* core */}
        <circle cx={CX} cy={CY} r={78} fill="url(#core-glow)" />
        <circle cx={CX} cy={CY} r={30} fill="none" stroke="var(--teal)" strokeOpacity="0.6" className="core-pulse" />
        <circle cx={CX} cy={CY} r={30} fill="var(--surface-solid)" stroke="var(--teal)" strokeWidth={1.5} />
        <g transform={`translate(${CX - 10} ${CY - 10})`} aria-hidden>
          <rect x="0" y="12" width="5" height="8" rx="1" fill="var(--teal)" opacity="0.55" />
          <rect x="7.5" y="6" width="5" height="14" rx="1" fill="var(--teal)" opacity="0.8" />
          <rect x="15" y="0" width="5" height="20" rx="1" fill="var(--teal)" />
        </g>
        <text x={CX} y={CY + 50} textAnchor="middle" fill="var(--ink-2)" fontSize="11" fontFamily="var(--font-jetbrains)">
          Syltech core
        </text>

        {/* routers */}
        {routers.map((r, i) => {
          const p = place(i, routers.length);
          const c = COLOR[r.status];
          return (
            <Link key={r.id} href={`/routers/${r.id}`} aria-label={`${r.name}: ${STATUS_LABEL[r.status]}`}>
              <g className="cursor-pointer [&:hover_.node]:stroke-[var(--teal)]">
                <circle cx={p.x} cy={p.y} r={16} fill={c} opacity={0.12} />
                <rect className="node" x={p.x - 13} y={p.y - 9} width={26} height={18} rx={4}
                  fill="var(--surface-solid)" stroke={c} strokeWidth={1.4} />
                {[0, 1, 2].map((k) => (
                  <circle key={k} cx={p.x - 6 + k * 6} cy={p.y + 3} r={1.6} fill={k === 0 ? c : "var(--led-off)"}
                    className={r.status === "connecting" && k === 0 ? "led-blink" : undefined} />
                ))}
                {!compact && (
                  <>
                    <text x={p.x} y={p.y + 30} textAnchor="middle" fill="var(--ink)" fontSize="11.5" fontFamily="var(--font-jetbrains)">
                      {r.name.length > 22 ? r.name.slice(0, 21) + "…" : r.name}
                    </text>
                    <text x={p.x} y={p.y + 45} textAnchor="middle" fill={c} fontSize="10.5" fontFamily="var(--font-jetbrains)">
                      {STATUS_LABEL[r.status]}
                    </text>
                  </>
                )}
              </g>
            </Link>
          );
        })}

        {routers.length === 0 && (
          <text x={CX} y={CY - 60} textAnchor="middle" fill="var(--muted)" fontSize="13">
            Your routers will appear here once they connect
          </text>
        )}
      </svg>
    </figure>
  );
}

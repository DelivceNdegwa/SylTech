"use client";

import { useEffect, useRef, useState } from "react";

/** The dial's marks (Mbps), evenly spaced: low speeds get room, like a speedtest dial. */
const MARKS = [0, 1, 5, 10, 25, 50, 100, 250, 500];
const SWEEP = 270; // degrees, open at the bottom
const START = 135; // degrees from 3 o'clock, clockwise (SVG)
const R = 120;
const C = 150;

/** 0..1 along the dial for a speed in Mbps (linear between marks). */
function pos(mbps: number): number {
  if (mbps <= 0) return 0;
  for (let i = 1; i < MARKS.length; i++) {
    if (mbps <= MARKS[i]) return (i - 1 + (mbps - MARKS[i - 1]) / (MARKS[i] - MARKS[i - 1])) / (MARKS.length - 1);
  }
  return 1;
}

function point(f: number, r: number) {
  const a = ((START + f * SWEEP) * Math.PI) / 180;
  return [C + r * Math.cos(a), C + r * Math.sin(a)] as const;
}

function arc(from: number, to: number, r: number) {
  const [x1, y1] = point(from, r);
  const [x2, y2] = point(to, r);
  return `M ${x1} ${y1} A ${r} ${r} 0 ${(to - from) * SWEEP > 180 ? 1 : 0} 1 ${x2} ${y2}`;
}

/** Eases the shown number towards the measured one each frame, so it counts up like fast.com. */
function useEased(target: number) {
  const [shown, setShown] = useState(target);
  const cur = useRef(target);
  useEffect(() => {
    if (window.matchMedia?.("(prefers-reduced-motion: reduce)").matches) { cur.current = target; setShown(target); return; }
    let raf = 0;
    const step = () => {
      cur.current += (target - cur.current) * 0.12;
      if (Math.abs(target - cur.current) < 0.01) cur.current = target;
      setShown(cur.current);
      if (cur.current !== target) raf = requestAnimationFrame(step);
    };
    raf = requestAnimationFrame(step);
    return () => cancelAnimationFrame(raf);
  }, [target]);
  return shown;
}

/** A live speed dial: big number in the middle, the arc filling to the speed, and the plan as an amber mark. */
export function Speedometer({ mbps, label, planMbps, tone = "teal" }: {
  mbps: number; label: string; planMbps?: number | null; tone?: "teal" | "ink";
}) {
  const v = useEased(mbps);
  const f = pos(v);
  const [tx0, ty0] = point(f, R);
  const color = tone === "teal" ? "var(--teal)" : "var(--ink)";
  return (
    <div className="relative mx-auto w-full max-w-[340px]" role="img" aria-label={`${label}: ${mbps.toFixed(1)} Mbps`}>
      <svg viewBox="0 0 300 270" className="w-full overflow-visible">
        <path d={arc(0, 1, R)} fill="none" stroke="var(--line)" strokeWidth={14} strokeLinecap="round" />
        {f > 0.002 && <path d={arc(0, f, R)} fill="none" stroke={color} strokeWidth={14} strokeLinecap="round" />}
        {MARKS.map((m, i) => {
          const at = i / (MARKS.length - 1);
          const [x1, y1] = point(at, R - 14);
          const [x2, y2] = point(at, R - 20);
          const [tx, ty] = point(at, R - 36);
          return (
            <g key={m}>
              <line x1={x1} y1={y1} x2={x2} y2={y2} stroke="var(--muted)" strokeWidth={1.5} />
              <text x={tx} y={ty} textAnchor="middle" dominantBaseline="middle" fontSize={11} fill="var(--muted)"
                className="tabular-nums">{m}</text>
            </g>
          );
        })}
        {planMbps ? (() => {
          const at = pos(planMbps);
          const [x1, y1] = point(at, R + 11);
          const [x2, y2] = point(at, R - 11);
          return <line x1={x1} y1={y1} x2={x2} y2={y2} stroke="var(--led-amber)" strokeWidth={3} strokeLinecap="round" />;
        })() : null}
        <circle cx={tx0} cy={ty0} r={10} fill="var(--page)" stroke={color} strokeWidth={4} />
      </svg>
      <div className="pointer-events-none absolute inset-x-0 top-[56%] -translate-y-1/2 text-center">
        <p className="readout text-6xl leading-none text-ink tabular-nums">{v >= 100 ? v.toFixed(0) : v.toFixed(1)}</p>
        <p className="mt-1 text-sm text-muted">Mbps · {label}</p>
      </div>
    </div>
  );
}

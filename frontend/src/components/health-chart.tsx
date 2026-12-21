"use client";

/**
 * A percentage over time (0–100 %), for Platform → Health: one line, a soft band under it, gridlines at 0/50/100 %,
 * and the alert line dashed, so "how close did we get" reads at a glance. `points` oldest → newest.
 */
export function PercentChart({ points, label, alertAt, height = 120, from, to }: {
  points: { at: string; value: number }[];
  label: string;
  alertAt?: number;
  height?: number;
  from: string;
  to: string;
}) {
  const w = 600;
  const pad = 4;
  if (points.length < 2) {
    return (
      <div style={{ height }} className="flex items-center" aria-label={`${label}: not enough data yet`}>
        <p className="label-mono">collecting… the first points appear a minute after syld starts</p>
      </div>
    );
  }
  const t0 = new Date(points[0].at).getTime();
  const t1 = new Date(points[points.length - 1].at).getTime();
  const x = (iso: string) => ((new Date(iso).getTime() - t0) / Math.max(1, t1 - t0)) * w;
  const y = (v: number) => pad + (1 - Math.min(100, Math.max(0, v)) / 100) * (height - pad * 2);
  const line = points.map((p, i) => `${i ? "L" : "M"}${x(p.at).toFixed(1)} ${y(p.value).toFixed(1)}`).join(" ");
  const peak = points.reduce((m, p) => Math.max(m, p.value), 0);
  const last = points[points.length - 1].value;

  return (
    <figure className="m-0">
      <div className="relative">
        <svg viewBox={`0 0 ${w} ${height}`} preserveAspectRatio="none" style={{ height, width: "100%" }} className="text-ink"
          role="img" aria-label={`${label}: now ${last.toFixed(0)}%, highest ${peak.toFixed(0)}%`}>
          {[0, 50, 100].map((g) => (
            <line key={g} x1="0" x2={w} y1={y(g)} y2={y(g)} stroke="currentColor" strokeOpacity="0.12" vectorEffect="non-scaling-stroke" />
          ))}
          {alertAt !== undefined && (
            <line x1="0" x2={w} y1={y(alertAt)} y2={y(alertAt)} stroke="var(--led-red)" strokeOpacity="0.7" strokeDasharray="4 4"
              vectorEffect="non-scaling-stroke" />
          )}
          <path d={`${line} L${w} ${height} L0 ${height} Z`} fill="currentColor" fillOpacity="0.07" />
          <path d={line} fill="none" stroke="currentColor" strokeWidth="1.4" vectorEffect="non-scaling-stroke" />
        </svg>
        <div className="pointer-events-none absolute inset-y-0 right-0 flex flex-col justify-between py-0.5 text-right label-mono">
          <span>100%</span><span>50%</span><span>0%</span>
        </div>
      </div>
      <figcaption className="mt-1 flex justify-between label-mono">
        <span>{from}</span>
        <span>highest {peak.toFixed(0)}%{alertAt !== undefined ? ` · alert at ${alertAt}%` : ""}</span>
        <span>{to}</span>
      </figcaption>
    </figure>
  );
}

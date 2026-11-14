"use client";

/** Thin monochrome trend line with a soft fill. `values` oldest → newest. */
export function Sparkline({ values, height = 44, className, label }: { values: number[]; height?: number; className?: string; label: string }) {
  const w = 300;
  if (values.length < 2) {
    return <div className={className} style={{ height }} aria-label={`${label}: not enough data yet`}><div className="label-mono pt-3">collecting…</div></div>;
  }
  const max = Math.max(...values, 1);
  const pts = values.map((v, i) => [(i / (values.length - 1)) * w, height - 3 - (v / max) * (height - 8)]);
  const d = pts.map(([x, y], i) => `${i ? "L" : "M"}${x.toFixed(1)} ${y.toFixed(1)}`).join(" ");
  const id = `sf-${label.replace(/\W/g, "")}`;
  return (
    <svg viewBox={`0 0 ${w} ${height}`} preserveAspectRatio="none" className={className} style={{ height, width: "100%" }} role="img" aria-label={label}>
      <defs>
        <linearGradient id={id} x1="0" x2="0" y1="0" y2="1">
          <stop offset="0" stopColor="#fff" stopOpacity="0.22" />
          <stop offset="1" stopColor="#fff" stopOpacity="0" />
        </linearGradient>
      </defs>
      <path d={`${d} L${w} ${height} L0 ${height} Z`} fill={`url(#${id})`} />
      <path d={d} fill="none" stroke="#fff" strokeWidth="1.3" vectorEffect="non-scaling-stroke" />
    </svg>
  );
}

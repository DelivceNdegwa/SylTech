/**
 * What people see while the real map loads: the same tilted clay ground drawing its streets, a
 * provider's tower sending out its reach, and homes lighting up along the signal. It sits at the
 * same pitch, bearing and focus point as the map, so when the map is ready the loader fades out
 * and the real streets take its place. Pure SVG and CSS (no JavaScript animation, no map library),
 * so it shows on the very first paint, even before the map code has downloaded.
 */

type Inset = { bottom?: number; left?: number; narrowBottom?: number };

// Deterministic "neighbourhood": the same streets every visit.
function rng(seed: number) {
  return () => ((seed = (seed * 1664525 + 1013904223) % 4294967296) / 4294967296);
}
const R = rng(20261115);
const MINOR = [
  ...Array.from({ length: 13 }, (_, i) => {
    const y = 60 + i * 72 + (R() - 0.5) * 18, a = 40 + R() * 260, b = 700 + R() * 260;
    return `M${a.toFixed(0)} ${y.toFixed(0)} L${b.toFixed(0)} ${(y + (R() - 0.5) * 30).toFixed(0)}`;
  }),
  ...Array.from({ length: 13 }, (_, i) => {
    const x = 50 + i * 74 + (R() - 0.5) * 18, a = 30 + R() * 280, b = 680 + R() * 280;
    return `M${x.toFixed(0)} ${a.toFixed(0)} L${(x + (R() - 0.5) * 40).toFixed(0)} ${b.toFixed(0)}`;
  }),
];
const MAIN = ["M0 600 C 300 540, 620 470, 1000 330", "M380 0 C 430 300, 520 640, 600 1000", "M120 140 C 360 330, 640 650, 940 900"];
const HOMES = Array.from({ length: 16 }, () => {
  const r = 70 + Math.sqrt(R()) * 300, a = R() * Math.PI * 2;
  return { x: 500 + r * Math.cos(a), y: 500 + r * Math.sin(a), d: R() };
});

export function MapLoader({ inset, className = "", onFaded }: { inset?: Inset; className?: string; onFaded?: () => void }) {
  // Matches RegionMap's padding so the loader's tower sits where the real one will.
  const style = {
    "--fx": `calc(var(--wide, 0) * ${(inset?.left ?? 0) / 2} * 100% + 50%)`,
    "--fy": `calc((1 - var(--wide, 0) * ${inset?.bottom ?? 0} - (1 - var(--wide, 0)) * ${Math.min(0.75, inset?.narrowBottom ?? (inset?.bottom ? inset.bottom + 0.25 : 0))}) * 50%)`,
  } as React.CSSProperties;
  return (
    <div className={`map-loader absolute inset-0 overflow-hidden bg-[#f1e8da] ${className}`} style={style} aria-hidden="true"
      onTransitionEnd={(e) => e.target === e.currentTarget && onFaded?.()}>
      <div className="map-loader-plane">
        <svg viewBox="0 0 1000 1000" width="100%" height="100%">
          <g fill="none" stroke="#fbf4ea" strokeLinecap="round">
            {MINOR.map((d, i) => <path key={d} d={d} pathLength={1} strokeWidth={6} className="ml-draw" style={{ animationDelay: `${(i % 13) * 45 + 250}ms` }} />)}
          </g>
          <g fill="none" strokeLinecap="round">
            {MAIN.map((d, i) => <path key={d} d={d} pathLength={1} stroke="#d8c9b2" strokeWidth={20} className="ml-draw" style={{ animationDelay: `${i * 140}ms` }} />)}
            {MAIN.map((d, i) => <path key={`${d}w`} d={d} pathLength={1} stroke="#ffffff" strokeWidth={13} className="ml-draw" style={{ animationDelay: `${i * 140}ms` }} />)}
          </g>
          <circle cx={500} cy={500} r={330} fill="rgb(14 159 154 / 0.06)" stroke="#0e9f9a" strokeOpacity={0.45} strokeWidth={2.5} strokeDasharray="10 10" className="ml-reach" />
          {[0, 1, 2].map((i) => <circle key={i} cx={500} cy={500} r={330} fill="none" stroke="#0e9f9a" strokeWidth={3} className="ml-ring" style={{ animationDelay: `${1200 + i * 800}ms` }} />)}
          <g stroke="#0e9f9a" strokeWidth={3} strokeLinecap="round" strokeDasharray="2 14" className="ml-signal">
            {HOMES.map((h) => <line key={`${h.x}`} x1={500} y1={500} x2={h.x} y2={h.y} />)}
          </g>
          {HOMES.map((h) => (
            <circle key={`${h.x}h`} cx={h.x} cy={h.y} r={11} fill="#f5b83d" stroke="#fff" strokeWidth={4} className="ml-home" style={{ animationDelay: `${1400 + h.d * 1600}ms` }} />
          ))}
          <circle cx={500} cy={500} r={26} fill="#ef5b3a" stroke="#fff" strokeWidth={6} className="ml-tower" />
        </svg>
      </div>
    </div>
  );
}

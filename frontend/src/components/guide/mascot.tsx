/**
 * The system guide: a little router with antennas, a face and blinking status lights.
 * Fixed colours (a character keeps its colours in every theme); animation is CSS and stops under
 * prefers-reduced-motion.
 */
export type Mood = "wave" | "point" | "cheer" | "think";

const OUTLINE = "#1d2633";

export function Mascot({ mood = "wave", size = 96, className, still }: { mood?: Mood; size?: number; className?: string; still?: boolean }) {
  const happy = mood === "cheer";
  return (
    <svg viewBox="0 0 120 120" width={size} height={size} className={[className, still && "guide-still"].filter(Boolean).join(" ")} data-mood={mood} aria-hidden
      style={{ overflow: "visible" }}>
      <g className="guide-bob">
        {/* signal arcs from the antennas */}
        {(mood === "wave" || mood === "cheer") && (
          <g fill="none" stroke="#7fd6b4" strokeWidth="3.5" strokeLinecap="round" className="guide-signal">
            <path d="M15 22 a18 18 0 0 1 12 -14" />
            <path d="M8 24 a26 26 0 0 1 17 -21" />
            <path d="M105 22 a18 18 0 0 0 -12 -14" />
            <path d="M112 24 a26 26 0 0 0 -17 -21" />
          </g>
        )}
        {/* antennas */}
        <g stroke={OUTLINE} strokeWidth="3.5" strokeLinecap="round">
          <line x1="34" y1="44" x2="26" y2="20" className="guide-ant-l" />
          <line x1="86" y1="44" x2="94" y2="20" className="guide-ant-r" />
        </g>
        <circle cx="26" cy="19" r="5.5" fill="#ffcf5c" stroke={OUTLINE} strokeWidth="3" className="guide-ant-l" />
        <circle cx="94" cy="19" r="5.5" fill="#ffcf5c" stroke={OUTLINE} strokeWidth="3" className="guide-ant-r" />

        {/* waving arm */}
        {mood === "wave" && (
          <g className="guide-wave">
            <path d="M101 76 q14 -6 15 -22" fill="none" stroke={OUTLINE} strokeWidth="9" strokeLinecap="round" />
            <path d="M101 76 q14 -6 15 -22" fill="none" stroke="#7fd6b4" strokeWidth="4" strokeLinecap="round" />
          </g>
        )}
        {mood === "point" && (
          <g>
            <path d="M101 80 l15 -4" fill="none" stroke={OUTLINE} strokeWidth="9" strokeLinecap="round" />
            <path d="M101 80 l15 -4" fill="none" stroke="#7fd6b4" strokeWidth="4" strokeLinecap="round" />
          </g>
        )}

        {/* body */}
        <rect x="14" y="42" width="92" height="62" rx="20" fill="#7fd6b4" stroke={OUTLINE} strokeWidth="3.5" />
        <rect x="20" y="47" width="80" height="20" rx="10" fill="#a6e6cd" opacity="0.7" />

        {/* face */}
        {happy ? (
          <g fill="none" stroke={OUTLINE} strokeWidth="3.5" strokeLinecap="round">
            <path d="M38 70 q6 -8 12 0" />
            <path d="M70 70 q6 -8 12 0" />
          </g>
        ) : (
          <g className="guide-blink">
            <ellipse cx="44" cy="68" rx="7" ry="8" fill="#fff" stroke={OUTLINE} strokeWidth="3" />
            <ellipse cx="76" cy="68" rx="7" ry="8" fill="#fff" stroke={OUTLINE} strokeWidth="3" />
            <circle cx={mood === "point" ? 47 : mood === "think" ? 45 : 44} cy={mood === "think" ? 65 : 69} r="3.4" fill={OUTLINE} />
            <circle cx={mood === "point" ? 79 : mood === "think" ? 77 : 76} cy={mood === "think" ? 65 : 69} r="3.4" fill={OUTLINE} />
          </g>
        )}
        <circle cx="33" cy="80" r="4.5" fill="#ff9d8a" opacity="0.75" />
        <circle cx="87" cy="80" r="4.5" fill="#ff9d8a" opacity="0.75" />
        {mood === "think" ? (
          <path d="M55 84 h10" stroke={OUTLINE} strokeWidth="3.5" strokeLinecap="round" />
        ) : (
          <path d={happy ? "M50 80 q10 12 20 0 z" : "M52 81 q8 7 16 0"} fill={happy ? OUTLINE : "none"} stroke={OUTLINE}
            strokeWidth="3.5" strokeLinecap="round" strokeLinejoin="round" />
        )}

        {/* status lights */}
        <g stroke={OUTLINE} strokeWidth="2">
          <circle cx="44" cy="95" r="3" fill="#3fbf7f" className="guide-led" />
          <circle cx="56" cy="95" r="3" fill="#3fbf7f" className="guide-led guide-led-2" />
          <circle cx="68" cy="95" r="3" fill="#ffcf5c" className="guide-led guide-led-3" />
          <circle cx="80" cy="95" r="3" fill="#3fbf7f" className="guide-led" />
        </g>

        {mood === "think" && (
          <g fill={OUTLINE} className="guide-dots">
            <circle cx="104" cy="36" r="2.5" /><circle cx="111" cy="28" r="3.2" /><circle cx="119" cy="18" r="4" />
          </g>
        )}
      </g>
    </svg>
  );
}

import { axisTicks, tickEvery } from "./scale";
import { AXIS_FONT_SIZE } from "./theme";

interface YGridProps {
  width: number;
  left: number;
  right: number;
  yMax: number;
  y: (v: number) => number;
  fmt: (v: number) => string;
}

/** Horizontal gridlines + value labels. The baseline is the bright line. */
export function YGrid({ width, left, right, yMax, y, fmt }: YGridProps) {
  const x2 = Math.max(left, width - right);
  return (
    <>
      {axisTicks(yMax).map((v) => {
        const yy = y(v);
        const baseline = v <= 0;
        return (
          <g key={v}>
            <line
              x1={left}
              x2={x2}
              y1={yy}
              y2={yy}
              stroke={baseline ? "var(--color-line2)" : "var(--color-line)"}
              strokeWidth={1}
            />
            <text
              x={left - 8}
              y={yy + 3}
              textAnchor="end"
              fontSize={AXIS_FONT_SIZE}
              fill="var(--color-low)"
              fontFamily="var(--font-mono)"
            >
              {baseline ? "0" : fmt(v)}
            </text>
          </g>
        );
      })}
    </>
  );
}

interface XLabelsProps {
  groups: { key: string; label: string }[];
  band: number;
  left: number;
  y: number;
}

/** Minimum gap between two x labels, in px. */
const MIN_LABEL_GAP = 30;

/** X labels at a pixel-aware density; the last bucket is always labelled. */
export function XLabels({ groups, band, left, y }: XLabelsProps) {
  const n = groups.length;
  if (n === 0) return null;
  const every = tickEvery(band);
  const last = n - 1;
  const show = (i: number) =>
    i === last || (i % every === 0 && (last - i) * band >= MIN_LABEL_GAP);
  return (
    <>
      {groups.map((g, i) =>
        show(i) ? (
          <text
            key={g.key}
            x={left + band * (i + 0.5)}
            y={y}
            textAnchor="middle"
            fontSize={AXIS_FONT_SIZE}
            fill="var(--color-low)"
            fontFamily="var(--font-mono)"
          >
            {g.label}
          </text>
        ) : null,
      )}
    </>
  );
}

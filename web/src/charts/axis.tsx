import { axisTicks, tickEvery } from "./scale";
import { AXIS_FONT_SIZE } from "./theme";
import type { ReactNode } from "react";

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
  /** Plot width, so the last label can clamp inside the edge. */
  width?: number;
}

/** Minimum gap between two x labels, in px. */
const CHAR_W = 7.2; // 12px Geist Mono average advance
const PAD = 8;

/** X labels at a pixel-aware density: the spacing adapts to the widest label,
 *  the last bucket is always labelled and its stamp never clips the edge. */
export function XLabels({ groups, band, left, y, width }: XLabelsProps) {
  const n = groups.length;
  if (n === 0) return null;
  const widest = Math.max(...groups.map((g) => g.label.length)) * CHAR_W;
  const every = tickEvery(band, widest);
  const last = n - 1;
  const xOf = (i: number) => left + band * (i + 0.5);
  // the always-on last label clamps inside the plot; the tick that would sit
  // too close to it steps aside instead of colliding
  const lastX = Math.min(xOf(last), Math.max(left, (width ?? left + band * n) - widest / 2 - 2));
  const show = (i: number) => i % every === 0 && i !== last;
  const out: ReactNode[] = [];
  for (let i = 0; i < n; i++) {
    if (show(i)) {
      if (Math.abs(xOf(i) - lastX) < widest + PAD) continue;
      out.push(
        <text key={groups[i].key} x={xOf(i)} y={y} textAnchor="middle" fontSize={AXIS_FONT_SIZE}
          fill="var(--color-low)" fontFamily="var(--font-mono)">
          {groups[i].label}
        </text>,
      );
    }
  }
  out.push(
    <text key={groups[last].key} x={lastX} y={y} textAnchor="middle" fontSize={AXIS_FONT_SIZE}
      fill="var(--color-low)" fontFamily="var(--font-mono)">
      {groups[last].label}
    </text>,
  );
  return <>{out}</>;
}

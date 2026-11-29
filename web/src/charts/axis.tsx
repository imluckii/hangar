import { axisTicks, tickEvery } from "./scale";
import { AXIS_FONT, AXIS_FONT_SIZE, AXIS_CHAR_W, GRID_LINES, GRID_STROKE, BASELINE_STROKE, axisLabel } from "./theme";
import { useDip } from "./useDip";
import type { ReactNode } from "react";

interface YGridProps {
  width: number;
  left: number;
  right: number;
  yMax: number;
  y: (v: number) => number;
}

/** The grid: a few faint horizontal hairlines, no verticals. The baseline is
 *  the one brighter line. Labels are mono, muted, and always compact — never
 *  a raw float off the tick division. A scale change moves the labels
 *  through a dip (useDip): the lines keep their places, the words do not. */
export function YGrid({ width, left, right, yMax, y }: YGridProps) {
  const x2 = Math.max(left, width - right);
  const ticks = axisTicks(yMax, GRID_LINES);
  const { shown, ref } = useDip(yMax, String(yMax));
  const labels = axisTicks(shown, GRID_LINES);
  return (
    <>
      {ticks.map((v, i) => {
        const yy = y(v);
        const baseline = v <= 0;
        return <line key={i} x1={left} x2={x2} y1={yy} y2={yy} stroke={baseline ? BASELINE_STROKE : GRID_STROKE} strokeWidth={1} />;
      })}
      <g ref={ref}>
        {ticks.map((v, i) => (
          <text key={i} x={left - 8} y={y(v) + 4} textAnchor="end" fontSize={AXIS_FONT_SIZE} fontFamily={AXIS_FONT} fill="var(--color-ink-3)">
            {labels[i] <= 0 ? "0" : axisLabel(labels[i])}
          </text>
        ))}
      </g>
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

const PAD = 8;

/** X labels at a pixel-aware density: the spacing adapts to the widest label,
 *  the last bucket is always labelled and its stamp never clips the edge. */
export function XLabels({ groups, band, left, y, width }: XLabelsProps) {
  const n = groups.length;
  if (n === 0) return null;
  const widest = Math.max(...groups.map((g) => g.label.length)) * AXIS_CHAR_W;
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
        <text key={groups[i].key} x={xOf(i)} y={y} textAnchor="middle" fontSize={AXIS_FONT_SIZE} fontFamily={AXIS_FONT}
          fill="var(--color-ink-3)">
          {groups[i].label}
        </text>,
      );
    }
  }
  out.push(
    <text key={groups[last].key} x={lastX} y={y} textAnchor="middle" fontSize={AXIS_FONT_SIZE} fontFamily={AXIS_FONT}
      fill="var(--color-ink-3)">
      {groups[last].label}
    </text>,
  );
  return <>{out}</>;
}

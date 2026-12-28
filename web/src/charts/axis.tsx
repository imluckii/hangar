import { axisTicks, tickEvery } from "./scale";
import { AXIS_FONT, AXIS_FONT_SIZE, AXIS_CHAR_W, GRID_LINES, GRID_STROKE, RULE_STROKE, BASELINE_STROKE, TICK_STROKE, axisLabel } from "./theme";
import type { ReactNode } from "react";

interface YGridProps {
  width: number;
  left: number;
  right: number;
  yMax: number;
  y: (v: number) => number;
  /** How a tick reads: a compact count, or a duration in one unit. */
  fmt?: (v: number) => number | string;
}

/**
 * The ruler. A vertical rule down the left of the plot with a tick and a
 * right-aligned label at each level; a whisper of a line across the plot at
 * each of them; the baseline the one solid horizontal line. No verticals,
 * no dashes: the plot is left to the data.
 */
export function YGrid({ width, left, right, yMax, y, fmt = axisLabel }: YGridProps) {
  const x2 = Math.max(left, width - right);
  const ticks = axisTicks(yMax, GRID_LINES);
  const labels = ticks.map((v) => (v <= 0 ? "0" : fmt(v)));
  const top = y(yMax);
  const base = y(0);
  return (
    <>
      <g>
        {ticks.map((v, i) => {
          const yy = y(v);
          const baseline = v <= 0;
          return (
            <line key={i} x1={left} x2={x2} y1={yy} y2={yy} stroke={baseline ? BASELINE_STROKE : GRID_STROKE} strokeWidth={1} />
          );
        })}
        {/* the rule */}
        <line x1={left} x2={left} y1={top} y2={base} stroke={RULE_STROKE} strokeWidth={1} />
      </g>
      <g className="plot-ticks">
        <g style={{ fontVariantNumeric: "tabular-nums" }}>
          {ticks.map((v, i) => (
            <g key={i}>
              <line x1={left - 6} x2={left} y1={y(v)} y2={y(v)} stroke={TICK_STROKE} strokeWidth={1} />
              <text x={left - 10} y={y(v) + 4} textAnchor="end" fontSize={AXIS_FONT_SIZE} fontFamily={AXIS_FONT} fill="var(--color-ink-3)">
                {labels[i]}
              </text>
            </g>
          ))}
        </g>
      </g>
    </>
  );
}

interface XLabelsProps {
  groups: { key: string; label: string }[];
  band: number;
  left: number;
  /** The baseline of the labels' text. */
  y: number;
  /** The plot's baseline: the ticks hang from it. */
  axisY?: number;
  /** Plot width, so the last label can clamp inside the edge. */
  width?: number;
}

const PAD = 8;

/** X labels under the plot, at a pixel-aware density: the spacing adapts to
 * the widest label, every labelled bucket wears a tick under the baseline,
 * the last bucket is always labelled and its stamp never clips the edge. */
export function XLabels({ groups, band, left, y, axisY, width }: XLabelsProps) {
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
  const marks: ReactNode[] = [];
  const texts: ReactNode[] = [];
  const tickY = axisY ?? y - 16;
  const text = (key: string, x: number, label: string) => (
    <text key={key} x={x} y={y} textAnchor="middle" fontSize={AXIS_FONT_SIZE} fontFamily={AXIS_FONT}
      fill="var(--color-ink-3)" style={{ fontVariantNumeric: "tabular-nums" }}>
      {label}
    </text>
  );
  for (let i = 0; i < n; i++) {
    if (!show(i)) continue;
    if (Math.abs(xOf(i) - lastX) < widest + PAD) continue;
    marks.push(<line key={groups[i].key} x1={xOf(i)} x2={xOf(i)} y1={tickY} y2={tickY + 4} stroke={TICK_STROKE} strokeWidth={1} />);
    texts.push(text(groups[i].key, xOf(i), groups[i].label));
  }
  marks.push(<line key={`${groups[last].key}-tick`} x1={xOf(last)} x2={xOf(last)} y1={tickY} y2={tickY + 4} stroke={TICK_STROKE} strokeWidth={1} />);
  texts.push(text(groups[last].key, lastX, groups[last].label));
  return (
    <g className="plot-ticks">
      {marks}
      {texts}
    </g>
  );
}

import { axisTicks, tickEvery } from "./scale";
import { AXIS_FONT, AXIS_FONT_SIZE, AXIS_CHAR_W, GRID_LINES, GRID_STROKE, GRID_DASH, BASELINE_STROKE, TICK_STROKE, axisLabel } from "./theme";
import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { DATA_MORPH_MS, reducedMotion } from "../lib/motion";

/** Retain one set of readable ticks through the geometry transition. Once
 * the paths land, replace it in one commit; neither set is composited. */
function AxisLabels({ signature, children }: { signature: string; children: ReactNode }) {
  const [shown, setShown] = useState(signature);
  const settled = useRef(children);
  const reduce = reducedMotion();
  useLayoutEffect(() => {
    if (shown === signature || reduce) settled.current = children;
  }, [children, signature, shown, reduce]);
  useEffect(() => {
    if (shown === signature || reduce) return;
    const timer = window.setTimeout(() => setShown(signature), DATA_MORPH_MS);
    return () => window.clearTimeout(timer);
  }, [signature, shown, reduce]);
  const changing = shown !== signature;
  return <g className="plot-ticks">{changing && !reduce ? settled.current : children}</g>;
}

interface YGridProps {
  draw?: boolean;
  width: number;
  left: number;
  right: number;
  yMax: number;
  y: (v: number) => number;
  /** How a tick reads: a compact count, or a duration in one unit. */
  fmt?: (v: number) => string;
}

/** The grid: three dashed hairlines in the card's own line color, no
 *  verticals; the baseline is the one solid, brighter line. Each label is
 *  right-aligned against a small tick dash, in the interface face, muted and
 *  always compact. The lines stay in place through a scale change. */
export function YGrid({ width, left, right, yMax, y, fmt = axisLabel, draw }: YGridProps) {
  const x2 = Math.max(left, width - right);
  const ticks = axisTicks(yMax, GRID_LINES);
  const labels = ticks.map((v) => v <= 0 ? "0" : fmt(v));
  return (
    <>
      <g className={draw ? "plot-grid--draw" : undefined}>
        {ticks.map((v, i) => {
          const yy = y(v);
          const baseline = v <= 0;
          return (
            <line
              key={i}
              x1={baseline ? left : left + 4}
              x2={x2}
              y1={yy}
              y2={yy}
              stroke={baseline ? BASELINE_STROKE : GRID_STROKE}
              strokeWidth={1}
              strokeDasharray={baseline ? undefined : GRID_DASH}
            />
          );
        })}
      </g>
      <AxisLabels signature={labels.join("|")}>
        <g style={{ fontVariantNumeric: "tabular-nums" }}>
          {ticks.map((v, i) => (
            <g key={i}>
              {/* the tick dash beside its label */}
              <line x1={left - 7} x2={left - 3} y1={y(v)} y2={y(v)} stroke={TICK_STROKE} strokeWidth={1} />
              <text x={left - 11} y={y(v) + 4} textAnchor="end" fontSize={AXIS_FONT_SIZE} fontFamily={AXIS_FONT} fill="var(--color-ink-3)">
                {labels[i]}
              </text>
            </g>
          ))}
        </g>
      </AxisLabels>
    </>
  );
}

interface XLabelsProps {
  draw?: boolean;
  groups: { key: string; label: string }[];
  band: number;
  left: number;
  y: number;
  /** Plot width, so the last label can clamp inside the edge. */
  width?: number;
}

const PAD = 8;

/** X labels under the plot, at a pixel-aware density: the spacing adapts to
 *  the widest label, the last bucket is always labelled and its stamp never
 *  clips the edge. */
export function XLabels({ groups, band, left, y, width, draw }: XLabelsProps) {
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
          fill="var(--color-ink-3)" style={{ fontVariantNumeric: "tabular-nums" }}>
          {groups[i].label}
        </text>,
      );
    }
  }
  out.push(
    <text key={groups[last].key} x={lastX} y={y} textAnchor="middle" fontSize={AXIS_FONT_SIZE} fontFamily={AXIS_FONT}
      fill="var(--color-ink-3)" style={{ fontVariantNumeric: "tabular-nums" }}>
      {groups[last].label}
    </text>,
  );
  return (
    <g className={draw ? "plot-labels--draw" : undefined}>
      <AxisLabels signature={`${groups[0].key}|${groups[last].key}|${n}`}>{out}</AxisLabels>
    </g>
  );
}

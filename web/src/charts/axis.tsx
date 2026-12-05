import { axisTicks, tickEvery } from "./scale";
import { AXIS_FONT, AXIS_FONT_SIZE, AXIS_CHAR_W, GRID_LINES, GRID_STROKE, GRID_DASH, BASELINE_STROKE, TICK_STROKE, axisLabel } from "./theme";
import { useLayoutEffect, useRef, type ReactNode } from "react";
import { DATA_MORPH_MS, EASE_OUT, reducedMotion } from "../lib/motion";

/** Immutable copies of the old labels, so new text never fades in the same
 * element that held the previous words. */
function AxisLabels({ signature, layout, roll = 0, children }: { signature: string; layout: string; roll?: number; children: ReactNode }) {
  const ref = useRef<SVGGElement>(null);
  const old = useRef<SVGGElement>(null);
  const previous = useRef<{ signature: string; snapshot: SVGGElement } | null>(null);
  useLayoutEffect(() => {
    const node = ref.current;
    const track = old.current;
    if (!node || !track) return;
    const before = previous.current;
    previous.current = { signature, snapshot: node.cloneNode(true) as SVGGElement };
    if (!before || before.signature === signature || reducedMotion()) return;
    const ghost = before.snapshot;
    track.replaceChildren(ghost);
    const duration = Math.round(DATA_MORPH_MS * .52);
    const exit = ghost.animate([{ opacity: 1 }, { opacity: 0, transform: `translateY(${-roll}px)` }], {
      duration, easing: EASE_OUT, fill: "forwards",
    });
    exit.onfinish = () => ghost.remove();
    node.getAnimations().forEach((a) => a.cancel());
    node.animate([{ opacity: 0, transform: `translateY(${roll}px)` }, { opacity: 1, transform: "none" }], {
      duration, easing: EASE_OUT,
    });
  }, [signature, layout, roll]);
  return <><g ref={old} /><g key={signature} ref={ref}>{children}</g></>;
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
 *  always compact. The lines stay in place while the scale labels roll. */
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
      <AxisLabels signature={labels.join("|")} layout={`${left}|${y(0)}`} roll={8}>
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
      <AxisLabels signature={`${groups[0].key}|${groups[last].key}|${n}`} layout={`${band}|${left}|${y}|${width}`}>{out}</AxisLabels>
    </g>
  );
}

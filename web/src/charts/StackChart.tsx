import { useId, useLayoutEffect, useMemo, useRef, useState, type CSSProperties } from "react";
import { XLabels, YGrid } from "./axis";
import { axisTop } from "./scale";
import { CHART_MARGIN, seriesColor, SCRUB_COLOR, axisLeft } from "./theme";
import { GRID_LINES, MORPH_MS } from "./theme";
import { useMeasure } from "./useMeasure";
import { useChartScrub, useOwnedTouch } from "./scrub";

export interface Stack {
  key: string;
  label: string;
  color: string;
  /** Provider id — the tooltip row names the series with its mark. */
  icon?: string;
  values: (number | null)[];
}

interface Props {
  /** x-axis entries, in order — ISO keys or labels */
  groups: { key: string; label: string }[];
  stacks: Stack[];
  height?: number;
  measuredWidth?: number;
  valueFmt: (n: number) => string;
  ariaLabel?: string;
  /** How many of the trailing buckets are still filling in (0 or 1): the
   *  last bar is drawn as an outline, the bucket it has not finished. */
  partial?: number;
  /** True while this is the page's one reveal: every bar rises out of the
   *  baseline, a step apart from its neighbour, once. */
  draw?: boolean;
}

/** A finite, non-negative bucket value; anything else counts as empty. */
const pos = (v: number | null | undefined): number =>
  typeof v === "number" && Number.isFinite(v) && v > 0 ? v : 0;

/** The draw is the page's one reveal: only the first chart mounted in a
 * page session draws itself in. A chart that mounts later (a range change
 * re-mounts it behind its skeleton) starts settled and morphs. The chart
 * that owns it is remembered once it has committed. */
let drawOwner: string | null = null;

/** A bar with a softly rounded top. */
function barPath(x: number, y: number, w: number, h: number, r: number): string {
  const rr = Math.max(0, Math.min(r, w / 2, h));
  const x2 = x + w;
  const yb = y + h;
  return `M${x},${yb} L${x},${y + rr} Q${x},${y} ${x + rr},${y} L${x2 - rr},${y} Q${x2},${y} ${x2},${y + rr} L${x2},${yb} Z`;
}

/** The bars: no wider than this however few the buckets (seven days read as
   seven bars with air between them, not as pillars), and the share of a
   band a bar takes once there are many. */
const MAX_BAR = 60;
const BAR_SHARE = 0.62;
/** The card shows through between a bar's segments: each series is a plate. */
const SEG_GAP = 1;
const TOP_RADIUS = 2;
const BAR_INK = 0.96;

/** The paths' shape change, where the browser can interpolate it. */
const MORPH_FADE = { transition: `d ${MORPH_MS}ms var(--ease-out), opacity var(--motion-fast) var(--ease-out)` };

/**
 * The stacked bars: one bar per bucket, one segment per series, each
 * segment a plate in its series' own color with a lit top edge and a
 * hairline of the card between it and the next. Honest for counts that come in buckets (a day's tokens are
 * a day's tokens, not a point on a curve), and legible at a glance: the
 * tallest bar, the color that dominates it, the gap that says nothing ran.
 *
 * The bucket still filling in (the running hour, today) is an outline: what
 * it will be is not yet what it is.
 */
export function StackChart({
  groups,
  stacks,
  height = 300,
  measuredWidth,
  valueFmt,
  ariaLabel,
  partial = 0,
  draw: initialDraw = false,
}: Props) {
  const uid = useId();
  const [draw, setDraw] = useState(initialDraw && drawOwner === null);
  // The draw is claimed when this chart commits, never while it renders: a
  // reply that lands mid-render makes React render the mount again, and a
  // claim made while rendering spent the draw on a chart that never mounted.
  useLayoutEffect(() => {
    if (!draw) return;
    if (drawOwner !== null && drawOwner !== uid) setDraw(false);
    else drawOwner = uid;
  }, [draw, uid]);
  const [wrapRef, observedWidth] = useMeasure<HTMLDivElement>(measuredWidth === undefined);
  const width = measuredWidth ?? observedWidth;
  const hitRef = useRef<SVGRectElement>(null);
  const hintId = useId();
  useOwnedTouch(hitRef, width > 0);

  const totals = useMemo(
    () => groups.map((_, gi) => stacks.reduce((s, st) => s + pos(st.values[gi]), 0)),
    [groups, stacks],
  );

  const yMax = useMemo(() => axisTop(Math.max(...totals, 0) * 1.05, GRID_LINES), [totals]);

  // the gutter grows to fit the widest compact tick — labels never clip left
  const m = { ...CHART_MARGIN, left: axisLeft(yMax, GRID_LINES) };
  const plotW = Math.max(0, width - m.left - m.right);
  const plotH = Math.max(1, height - m.top - m.bottom);
  const band = groups.length ? plotW / groups.length : plotW;

  const y = (v: number | null) => m.top + plotH - (pos(v) / yMax) * plotH;
  const xAt = (i: number) => m.left + band * (i + 0.5);
  const barW = Math.max(1, Math.min(band * BAR_SHARE, MAX_BAR));
  const base = m.top + plotH;

  const signature = `${groups.length}|${groups[0]?.key}|${groups.at(-1)?.key}|${stacks.map((stack) => stack.key).join('|')}`;
  const { cursor, dots, tip, pick, cancel, onKeyDown } = useChartScrub(wrapRef, hitRef, width, m.left, band, groups.length, signature, (index) => {
    const rows = stacks
      .filter((series) => pos(series.values[index]) > 0)
      .sort((a, b) => pos(b.values[index]) - pos(a.values[index]));
    return {
      label: groups[index].label,
      total: valueFmt(totals[index] ?? 0),
      rows: rows.map((series) => ({
        label: series.label,
        color: seriesColor(series.color),
        value: series.values[index] == null ? "Unavailable" : valueFmt(pos(series.values[index])),
      })),
      // the bar under the pointer is its own marker; no dots on it
      dots: [],
    };
  }, "var(--color-card)", 3.5);

  const onBarsEnd = (e: React.AnimationEvent<SVGGElement>) => {
    if ((e.target as Element).classList?.contains("chart-draw")) setDraw(false);
  };

  const accessibleData = useMemo(() => (
    <table className="sr-only">
      <caption>{ariaLabel ?? "Chart data"}</caption>
      <thead>
        <tr>
          <th scope="col">Bucket</th>
          {stacks.map((st) => (
            <th key={st.key} scope="col">
              {st.label}
            </th>
          ))}
          <th scope="col">Total</th>
        </tr>
      </thead>
      <tbody>
        {groups.map((g, gi) => (
          <tr key={g.key}>
            <th scope="row">{g.label}</th>
            {stacks.map((st) => (
              <td key={st.key}>{st.values[gi] == null ? "Unavailable" : valueFmt(pos(st.values[gi]))}</td>
            ))}
            <td>{valueFmt(totals[gi] ?? 0)}</td>
          </tr>
        ))}
      </tbody>
    </table>
  ), [ariaLabel, stacks, groups, totals, valueFmt]);

  return (
    <div
      ref={wrapRef}
      className="chart relative select-none"
      // the page scrolls from the labels, the gutter and the band above the
      // plot; only the plot itself (touch-action: none) keeps its touch
      style={{ height, touchAction: "pan-y pinch-zoom" }}
      tabIndex={0}
      role="group"
      aria-label={ariaLabel}
      aria-describedby={hintId}
      onKeyDown={onKeyDown}
      onBlur={cancel}
    >
      {width > 0 && (
        <svg width={width} height={height} aria-hidden="true" focusable="false" style={{ contain: "paint", overflow: "visible" }}>
          <YGrid width={width} left={m.left} right={m.right} yMax={yMax} y={y} />

          <g onAnimationEnd={draw ? onBarsEnd : undefined}>
            {groups.map((g, gi) => {
              // a bucket still filling in is an outline, not a fill
              const open = partial > 0 && gi === groups.length - 1;
              const x = xAt(gi) - barW / 2;
              let acc = 0;
              const segs = stacks.map((st) => ({ st, v: pos(st.values[gi]) })).filter((s) => s.v > 0);
              return (
                <g
                  key={g.key}
                  className={draw ? "chart-layer chart-draw" : "chart-layer"}
                  data-scrub-bucket={gi}
                  style={draw ? ({ "--i": Math.min(gi, 40) } as CSSProperties) : undefined}
                >
                  {segs.map(({ st, v }, si) => {
                    const y0 = y(acc);
                    acc += v;
                    const y1 = y(acc);
                    const hgt = y0 - y1;
                    const isTop = si === segs.length - 1;
                    // a hairline of the card between plates, where there is the height for it
                    const gap = si > 0 && hgt > 2 ? SEG_GAP : 0;
                    const rr = isTop ? Math.min(TOP_RADIUS, barW / 2) : 0;
                    const top = y1 + gap;
                    const d = barPath(x, top, barW, Math.max(0, hgt - gap), rr);
                    const color = seriesColor(st.color);
                    if (open) {
                      return (
                        <path
                          key={st.key}
                          data-projection=""
                          d={d}
                          fill="none"
                          stroke={color}
                          strokeWidth={1}
                          strokeDasharray="2 2.5"
                          strokeLinecap="round"
                          vectorEffect="non-scaling-stroke"
                          opacity={0.9}
                          style={MORPH_FADE}
                        />
                      );
                    }
                    return (
                      <g key={st.key}>
                        <path d={d} fill={color} opacity={BAR_INK} style={MORPH_FADE} />
                        {/* the plate's lit top edge, the way every surface on the page carries one */}
                        {hgt - gap >= 3 && (
                          <line
                            x1={x + rr + 0.5}
                            x2={x + barW - rr - 0.5}
                            y1={top + 0.5}
                            y2={top + 0.5}
                            stroke={`color-mix(in srgb, ${color} 62%, white)`}
                            strokeWidth={1}
                            style={{ transition: `y1 ${MORPH_MS}ms var(--ease-out), y2 ${MORPH_MS}ms var(--ease-out), x1 ${MORPH_MS}ms var(--ease-out), x2 ${MORPH_MS}ms var(--ease-out)` }}
                          />
                        )}
                      </g>
                    );
                  })}
                </g>
              );
            })}
          </g>

          <XLabels draw={draw} groups={groups} band={band} left={m.left} y={height - 8} axisY={base} width={width - m.right} />

          {/* the scrub's mark: a tick under the baseline at the bucket it reads */}
          <g ref={cursor} className="chart-cursor" display="none">
            <line x1={0} x2={0} y1={base} y2={base + 5} stroke={SCRUB_COLOR} strokeWidth={2} />
            <g ref={dots} />
          </g>

          {/* hit surface */}
          <rect
            ref={hitRef}
            x={m.left}
            y={m.top}
            width={plotW}
            height={plotH}
            fill="transparent"
            style={{ touchAction: "none", cursor: "crosshair" }}
            onPointerDown={(e) => {
              try {
                e.currentTarget.setPointerCapture(e.pointerId);
              } catch {
                /* pointer already gone — scrubbing still works */
              }
              pick(e, true);
            }}
            onPointerMove={(e) => pick(e)}
            // touch: the lift must not kill the tooltip — the pinned value
            // stays until the finger taps elsewhere or the gesture is cancelled
            onPointerUp={(e) => {
              if (e.pointerType !== "touch") cancel();
            }}
            onPointerCancel={cancel}
            onPointerLeave={(e) => {
              if (e.pointerType !== "touch") cancel();
            }}
          />
        </svg>
      )}

      <div ref={tip} className="chart-tip tip absolute top-0" role="status" hidden />

      <span id={hintId} className="sr-only">
        Use the left and right arrow keys to inspect each bucket.
      </span>
      {accessibleData}
    </div>
  );
}

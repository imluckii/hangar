import { memo, useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type RefObject } from "react";
import { XLabels, YGrid } from "./axis";
import { axisMax, axisTop } from "./scale";
import { areaPath, sampledPath, smoothPath } from "./smooth";
import { reducedMotion } from "../lib/motion";
import { CHART_MARGIN, seriesColor, SCRUB_COLOR, axisLeft, gidSlug } from "./theme";
import { GRID_LINES, MORPH_MS } from "./theme";
import { movePath, shape } from "./pathMotion";
import { useMeasure } from "./useMeasure";
import { useChartScrub, useOwnedTouch } from "./scrub";

export interface Stack {
  key: string;
  label: string;
  color: string;
  /** Provider id — the tooltip row names the series with its dot. */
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
  /** "stack" = stacked area; "bars" = stacked bars; "compare" = two series side by side */
  mode?: "stack" | "bars" | "compare";
  ariaLabel?: string;
  /** How many of the trailing buckets are still filling in (0 or 1): they
   *  continue as a dashed line at half wash, the reference's projection
   *  segment. */
  partial?: number;
  /** True while this is the page's one reveal: every layer's line draws
   *  itself in, left to right, once. */
  draw?: boolean;
}

/** A finite, non-negative bucket value; anything else counts as empty. */
const pos = (v: number | null | undefined): number =>
  typeof v === "number" && Number.isFinite(v) && v > 0 ? v : 0;

/** The stroke draw-in is the page's one reveal: only the first chart mounted
 *  in a page session draws itself in. A chart that mounts later (a range
 *  change re-mounts it behind its skeleton) starts settled and morphs. The
 *  chart that owns it is remembered once it has committed. */
let drawOwner: string | null = null;

/** A bar with a softly rounded top. */
function barPath(x: number, y: number, w: number, h: number, r: number): string {
  const rr = Math.max(0, Math.min(r, w / 2, h));
  const x2 = x + w;
  const yb = y + h;
  return `M${x},${yb} L${x},${y + rr} Q${x},${y} ${x + rr},${y} L${x2 - rr},${y} Q${x2},${y} ${x2},${y + rr} L${x2},${yb} Z`;
}

/** Stacked bars: a 2px gap between neighbours and between the segments of
 *  one bar, a 2px radius on the top segment alone. */
const BAR_GAP = 2;
const BAR_RADIUS = 2;

/** The paths' shape change, where the browser can interpolate it. */
const MORPH_FADE = { transition: `d ${MORPH_MS}ms var(--ease-out), opacity var(--motion-fast) var(--ease-out)` };

interface AreaLayer {
  key: string;
  color: string;
  grad: string;
  d: string;
  topD: string;
  flatD: string;
  flatTopD: string;
  restD: string;
  restTopD: string;
  restFlatD: string;
  restFlatTopD: string;
  partial: boolean;
}

const SEGMENTS = 32;
function layerPaths(layer: AreaLayer) {
  return [layer.d, layer.restD, layer.topD, layer.restTopD];
}

function flatPaths(layer: AreaLayer) {
  return [layer.flatD, layer.restFlatD, layer.flatTopD, layer.restFlatTopD];
}

const StackedLayer = memo(function StackedLayer({ layer, draw, exits }: {
  layer: AreaLayer;
  draw: boolean;
  exits: RefObject<SVGGElement | null>;
}) {
  const node = useRef<SVGGElement>(null);
  const latest = useRef(layer);
  const setLayer = useCallback((group: SVGGElement | null) => {
    node.current = group;
    if (!group) return;
    return () => {
      const stage = exits.current;
      if (!stage?.isConnected || !group.isConnected || reducedMotion()) return;
      const previous = latest.current;
      const ghost = group.cloneNode(true) as SVGGElement;
      stage.append(ghost);
      const flat = flatPaths(previous);
      ghost.querySelectorAll('path').forEach((path, i) => {
        path.removeAttribute('class');
        const area = i < 2;
        if (area) path.setAttribute('fill', previous.color);
        const opacity = Number(path.getAttribute('opacity') ?? 1) * (area ? 0.09 : 1);
        movePath(path, shape(path.getAttribute('d') ?? ''), shape(flat[i]), [opacity, 0]);
      });
      window.setTimeout(() => ghost.remove(), MORPH_MS + 100);
    };
  }, [exits]);

  const mounted = useRef(false);
  const initialDraw = useRef(draw);
  /** The morphs in flight, and the shapes they are flying to. */
  const flights = useRef<(() => void)[]>([]);
  const flyingTo = useRef<string[] | null>(null);
  useLayoutEffect(() => {
    const group = node.current;
    if (!group) return;
    latest.current = layer;
    const first = !mounted.current;
    mounted.current = true;
    const targets = layerPaths(layer);
    // The layer is a new object on every render of the page. A render that
    // lands while the paths are still moving toward these same shapes (the
    // period's delta arrives as they settle) must not start the morph over
    // from its current pose: that stretched its last few percent across
    // another whole morph, after everything else had landed.
    const toward = flyingTo.current;
    if (!first && toward && targets.every((d, i) => d === toward[i])) return;
    flyingTo.current = targets;
    for (const cancel of flights.current) cancel();
    const flat = flatPaths(layer);
    flights.current = [...group.querySelectorAll('path')].map((path, i) => {
      const from = path.getAttribute('d') ?? flat[i];
      const target = targets[i];
      if (from === target) return () => {};
      if (first && initialDraw.current || reducedMotion() || group.closest('.hidden')) {
        path.setAttribute('d', target);
        return () => {};
      }
      return movePath(path, shape(from), shape(target));
    });
  }, [layer]);
  useEffect(() => () => {
    flyingTo.current = null;
    for (const cancel of flights.current) cancel();
    flights.current = [];
  }, []);

  return (
    <g ref={setLayer} data-stack-series="">
      <path fill={`url(#${layer.grad})`} className={draw ? 'chart-draw-fill' : 'chart-morph'} />
      <path data-projection="" fill={`url(#${layer.grad})`} opacity={layer.partial ? 0.5 : 0} className={draw ? 'chart-draw-fill' : 'chart-morph'} />
      <path fill="none" stroke={layer.color} strokeWidth={1.5} strokeLinecap="round" strokeLinejoin="round"
        opacity={0.95} data-dim="" pathLength={draw ? 1 : undefined} className={draw ? 'chart-draw' : 'chart-morph'} />
      <path data-projection="" fill="none" stroke={layer.color} strokeWidth={1.5}
        strokeDasharray="4 4" className={draw ? 'chart-draw-fill' : 'chart-morph'} strokeLinecap="round"
        opacity={layer.partial ? 0.8 : 0} data-dim={layer.partial ? "" : undefined} />
    </g>
  );
});

export function StackChart({
  groups,
  stacks,
  height = 300,
  measuredWidth,
  valueFmt,
  mode = "stack",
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
  const exiting = useRef<SVGGElement>(null);
  const hitRef = useRef<SVGRectElement>(null);
  const hintId = useId();
  useOwnedTouch(hitRef, width > 0);

  // a single bucket, or bar modes, always draw bars — a lone area has no width
  const asBars = mode !== "stack" || groups.length <= 1;

  const totals = useMemo(
    () => groups.map((_, gi) => stacks.reduce((s, st) => s + pos(st.values[gi]), 0)),
    [groups, stacks],
  );

  // compare: the tallest single bar sets the scale; stack: the tallest total
  const yMax = useMemo(
    () =>
      mode === "compare"
        ? axisMax(stacks.flatMap((st) => st.values).filter((v): v is number => v != null), GRID_LINES)
        : axisTop(Math.max(...totals, 0) * 1.05, GRID_LINES),
    [mode, stacks, totals],
  );

  // the gutter grows to fit the widest compact tick — labels never clip left
  const m = { ...CHART_MARGIN, left: axisLeft(yMax, GRID_LINES) };
  const plotW = Math.max(0, width - m.left - m.right);
  const plotH = Math.max(1, height - m.top - m.bottom);
  const band = groups.length ? plotW / groups.length : plotW;

  const y = (v: number | null) => m.top + plotH - (pos(v) / yMax) * plotH;
  const xAt = (i: number) => m.left + band * (i + 0.5);
  const pairWidth = mode === "compare" ? Math.min(band * 0.36, 16) : Math.min(band * 0.66, 34);

  // in stack mode the lead series carries the chart; the rest step back
  const leadKey = useMemo(() => {
    if (mode === "compare") return null;
    let best = "";
    let bestSum = -1;
    for (const st of stacks) {
      const s = st.values.reduce<number>((a, b) => a + pos(b), 0);
      if (s > bestSum) {
        bestSum = s;
        best = st.key;
      }
    }
    return best;
  }, [stacks, mode]);

  // area geometry depends on data, not on the crosshair — rebuild only then
  const layers = useMemo(() => {
    if (asBars || groups.length === 0) return [];
    const ordered = [...stacks].sort((a, b) =>
      a.key === leadKey ? -1 : b.key === leadKey ? 1 : 0,
    );
    const cum = new Array<number>(groups.length).fill(0);
    const yy = (v: number) => m.top + plotH - (v / yMax) * plotH;
    const xa = (i: number) => m.left + band * (i + 0.5);
    // the solid part stops at the last complete bucket; a trailing bucket
    // that is still filling in is drawn on its own, dashed
    const n = groups.length;
    const cut = partial > 0 && n >= 2 ? n - 1 : n;
    const out: AreaLayer[] = [];
    const segments = Math.max(SEGMENTS, n - 1);
    for (const st of ordered) {
      // base is read before adding this layer, so it is bit-for-bit the
      // previous layer's top curve — the shared boundary cannot drift
      const base = groups.map((_, gi) => ({ x: xa(gi), y: yy(cum[gi]) }));
      const top = groups.map((_, gi) => {
        cum[gi] += pos(st.values[gi]);
        return { x: xa(gi), y: yy(cum[gi]) };
      });
      const line = top.slice(0, cut);
      const floor = line.map(({ x }) => ({ x, y: m.top + plotH }));
      const flatTopD = sampledPath(floor, segments);
      const topD = sampledPath(line, segments);
      const back = sampledPath(base.slice(0, cut).reverse(), segments).replace(/^M/, "L");
      const restTop = cut < n ? top.slice(cut - 1) : [top[n - 1], top[n - 1]];
      const restBase = cut < n ? base.slice(cut - 1) : [base[n - 1], base[n - 1]];
      const restFloor = restTop.map(({ x }) => ({ x, y: m.top + plotH }));
      out.push({
        key: st.key,
        color: seriesColor(st.color),
        grad: gidSlug("area", uid, st.key),
        d: `${topD} ${back} Z`,
        topD,
        flatD: `${flatTopD} ${sampledPath([...floor].reverse(), segments).replace(/^M/, "L")} Z`,
        flatTopD,
        // the open bucket shares its first point with the solid part's last
        restD: areaPath(restTop, restBase),
        restTopD: smoothPath(restTop),
        restFlatD: areaPath(restFloor, restFloor),
        restFlatTopD: smoothPath(restFloor),
        partial: cut < n,
      });
    }
    return out;
    // uid is stable for the life of this chart
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [asBars, stacks, groups, leadKey, yMax, plotH, band, m.left, m.top, partial]);

  const s0 = stacks[0];
  const s1 = stacks[1];
  const signature = `${groups.length}|${groups[0]?.key}|${groups.at(-1)?.key}|${stacks.map((stack) => stack.key).join('|')}`;
  const { cursor, dots, tip, pick, cancel, onKeyDown } = useChartScrub(wrapRef, hitRef, width, m.left, band, groups.length, signature, (index) => {
    const rows = mode === 'compare' ? tableCols(mode, s0, s1, stacks) : stacks.filter((series) => pos(series.values[index]) > 0);
    if (mode !== 'compare') rows.sort((a, b) => pos(b.values[index]) - pos(a.values[index]));
    let total = 0;
    return {
      label: groups[index].label,
      total: mode === 'compare' ? undefined : valueFmt(totals[index] ?? 0),
      rows: rows.map((series) => ({
        label: series.label,
        color: seriesColor(series.color),
        value: series.values[index] == null ? 'Unavailable' : valueFmt(pos(series.values[index])),
      })),
      dots: layers.flatMap((layer) => {
        const value = pos(stacks.find((series) => series.key === layer.key)?.values[index]);
        total += value;
        return value > 0 ? [{ y: y(total), color: layer.color }] : [];
      }),
    };
  }, 'var(--color-card)', 3.5);

  const singleSeries = Boolean(s0) !== Boolean(s1);
  const barHeight = (v: number | null) => Math.max(0, y(0) - y(v));

  const onLayerEnd = (e: React.AnimationEvent<SVGGElement>) => {
    if ((e.target as Element).classList?.contains("chart-draw-fill")) setDraw(false);
  };
  const accessibleData = useMemo(() => (
      <table className="sr-only">
        <caption>{ariaLabel ?? "Chart data"}</caption>
        <thead>
          <tr>
            <th scope="col">Bucket</th>
            {tableCols(mode, s0, s1, stacks).map((st) => (
              <th key={st.key} scope="col">
                {st.label}
              </th>
            ))}
            {mode !== "compare" && <th scope="col">Total</th>}
          </tr>
        </thead>
        <tbody>
          {groups.map((g, gi) => (
            <tr key={g.key}>
              <th scope="row">{g.label}</th>
              {tableCols(mode, s0, s1, stacks).map((st) => (
                <td key={st.key}>{st.values[gi] == null ? "Unavailable" : valueFmt(pos(st.values[gi]))}</td>
              ))}
              {mode !== "compare" && <td>{valueFmt(totals[gi] ?? 0)}</td>}
            </tr>
          ))}
        </tbody>
      </table>
  ), [ariaLabel, mode, s0, s1, stacks, groups, totals, valueFmt]);

  return (
    <div
      ref={wrapRef}
      className="relative select-none"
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
        <svg width={width} height={height} aria-hidden="true" focusable="false" style={{ contain: "paint" }}>
          <defs>
            {layers.map((l) => (
              <linearGradient key={l.grad} id={l.grad} x1="0" y1="0" x2="0" y2="1">
                <stop offset="0" stopColor={l.color} stopOpacity="0.12" />
                <stop offset="1" stopColor={l.color} stopOpacity="0" />
              </linearGradient>
            ))}
          </defs>
          <YGrid draw={draw && !asBars} width={width} left={m.left} right={m.right} yMax={yMax} y={y} />

          {/* bars (compare / single bucket) or stacked area (stack) */}
          {asBars ? (
            groups.map((g, gi) => {
              const cx = xAt(gi);
              // a bucket still filling in is drawn at half strength
              const open = partial > 0 && gi === groups.length - 1 ? 0.5 : 1;
              return (
                <g key={g.key} className="chart-layer" data-scrub-bucket={gi}>
                  {mode === "compare" ? (
                    <>
                      {s0 && (
                        <path
                          d={barPath(
                            singleSeries ? cx - pairWidth / 2 : cx - BAR_GAP / 2 - pairWidth,
                            y(s0.values[gi]),
                            pairWidth,
                            barHeight(s0.values[gi]),
                            BAR_RADIUS,
                          )}
                          fill={seriesColor(s0.color)}
                          opacity={0.92 * open}
                          style={MORPH_FADE}
                        />
                      )}
                      {s1 && (
                        <path
                          d={barPath(
                            singleSeries ? cx - pairWidth / 2 : cx + BAR_GAP / 2,
                            y(s1.values[gi]),
                            pairWidth,
                            barHeight(s1.values[gi]),
                            BAR_RADIUS,
                          )}
                          fill={seriesColor(s1.color)}
                          opacity={0.92 * open}
                          style={MORPH_FADE}
                        />
                      )}
                    </>
                  ) : (
                    (() => {
                      let acc = 0;
                      const segs = stacks
                        .map((st) => ({ st, v: pos(st.values[gi]) }))
                        .filter((s) => s.v > 0)
                        .sort((a, b) =>
                          a.st.key === leadKey ? -1 : b.st.key === leadKey ? 1 : b.v - a.v,
                        );
                      return segs.map((s, si) => {
                        const y0 = y(acc);
                        acc += s.v;
                        const y1 = y(acc);
                        const hgt = y0 - y1;
                        const isTop = si === segs.length - 1;
                        const gap = si > 0 ? BAR_GAP : 0;
                        return (
                          <path
                            key={s.st.key}
                            d={barPath(cx - pairWidth / 2, y1 + gap, pairWidth, Math.max(0, hgt - gap), isTop ? BAR_RADIUS : 0)}
                            fill={seriesColor(s.st.color)}
                            opacity={open}
                            style={MORPH_FADE}
                          />
                        );
                      });
                    })()
                  )}
                </g>
              );
            })
          ) : (
            <g onAnimationEnd={draw ? onLayerEnd : undefined}>
              {layers.map((layer) => <StackedLayer key={layer.key} layer={layer} draw={draw} exits={exiting} />)}
            </g>
          )}
          <g ref={exiting} pointerEvents="none" />

          <XLabels draw={draw && !asBars} groups={groups} band={band} left={m.left} y={height - 8} width={width - m.right} />

          <g ref={cursor} className="chart-cursor" display="none">
            <line x1={0} x2={0} y1={m.top} y2={m.top + plotH} stroke={SCRUB_COLOR} strokeWidth={1.5} />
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

      <div ref={tip} className="chart-tip absolute top-0" role="status" hidden />

      <span id={hintId} className="sr-only">
        Use the left and right arrow keys to inspect each bucket.
      </span>
      {accessibleData}
    </div>
  );
}

/** Columns in the AT table: the compared pair, or every stacked series. */
function tableCols(mode: string, s0: Stack | undefined, s1: Stack | undefined, stacks: Stack[]): Stack[] {
  if (mode !== "compare") return stacks;
  return [s0, s1].filter((s): s is Stack => Boolean(s));
}

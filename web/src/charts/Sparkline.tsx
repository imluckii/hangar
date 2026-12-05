import { useId, useLayoutEffect, useRef } from "react";
import { useBox } from "./useMeasure";
import { DATA_TWEEN_MS, EASE_OUT, batchLayout, reducedMotion } from "../lib/motion";
import { gidSlug } from "./theme";

/** A measured bucket value; anything else is "no data". */
const has = (v: number | null | undefined): v is number => typeof v === "number" && Number.isFinite(v);

/** The area under a run of points, closed on the baseline. */
function area(points: { x: number; y: number }[], floor: number): string {
  if (points.length === 0) return "";
  const top = points.map((p, i) => `${i ? "L" : "M"}${p.x},${p.y}`).join(" ");
  return `${top} L${points[points.length - 1].x},${floor} L${points[0].x},${floor} Z`;
}

/** The line through a run of points. A lone point becomes a dot-wide segment
 *  so a round cap still paints it. */
function line(points: { x: number; y: number }[]): string {
  if (points.length === 0) return "";
  if (points.length === 1) {
    const p = points[0];
    return `M${p.x - 0.6},${p.y} L${p.x + 0.6},${p.y}`;
  }
  return points.map((p, i) => `${i ? "L" : "M"}${p.x},${p.y}`).join(" ");
}

/**
 * A KPI's own series as one line: the accent stroke, a vertical wash of the
 * accent under it, no axes and no dots. The trailing bucket that is still
 * filling in (`partial`) continues as a dash, like the main chart's.
 *
 * The scale is the series' own, lowest to highest bucket, so a line that
 * hovers shows its shape instead of running flat along a zero baseline; the
 * range is never narrower than 8% of the top, so one that is nearly flat
 * stays nearly flat rather than turning into a mountain range.
 *
 * Drawn in real pixels off a measured box, never scaled through a viewBox:
 * a stretched viewBox would stretch the 1.5px stroke with it. The box is
 * whatever CSS gives `.kpi-spark` (36px under a card, 24px on a phone, the
 * whole height of a hero card's right half).
 */
export function Sparkline({
  values,
  partial = 0,
  color = "var(--color-accent)",
}: {
  values: (number | null)[];
  /** How many of the trailing buckets are still filling in (0 or 1). */
  partial?: number;
  color?: string;
}) {
  const { ref, width, height } = useBox<HTMLDivElement>();
  const uid = useId();
  const n = values.length;
  const h = Math.max(12, height);

  const svg = useRef<SVGSVGElement>(null);
  const signature = values.join("|");
  const prior = useRef(signature);
  const wipe = useRef<Animation | null>(null);
  useLayoutEffect(() => {
    const before = prior.current;
    prior.current = signature;
    const node = svg.current;
    if (!node || before === signature || reducedMotion() || node.closest(".hidden")) return;
    return batchLayout(() => {
      const from = wipe.current?.playState === "running" ? getComputedStyle(node).clipPath : "inset(0 100% 0 0)";
      return () => {
        wipe.current?.cancel();
        wipe.current = node.animate([{ clipPath: from }, { clipPath: "inset(0)" }], {
          duration: DATA_TWEEN_MS, easing: EASE_OUT,
        });
      };
    });
  }, [signature]);

  if (width <= 0 || n < 2) return <div ref={ref} className="kpi-spark" />;

  const step = width / (n - 1);
  const x = (i: number) => i * step;
  let lo = Infinity;
  let hi = -Infinity;
  for (const v of values) {
    if (!has(v)) continue;
    if (v < lo) lo = v;
    if (v > hi) hi = v;
  }
  if (!Number.isFinite(hi)) {
    lo = 0;
    hi = 0;
  }
  const span = Math.max(hi - lo, Math.abs(hi) * 0.08, 1e-9);
  const bottom = hi - span;
  // 2px of air under the line and above its tallest point
  const y = (v: number) => h - 2 - ((v - bottom) / span) * (h - 5);
  // the solid part ends at the last complete bucket; the dash runs on from there
  const cut = partial > 0 ? n - 1 : n;

  /** Contiguous measured runs inside [from, to). */
  const runs = (from: number, to: number) => {
    const out: { x: number; y: number }[][] = [];
    let run: { x: number; y: number }[] = [];
    for (let i = from; i < to; i++) {
      const v = values[i];
      if (!has(v)) {
        if (run.length) {
          out.push(run);
          run = [];
        }
        continue;
      }
      run.push({ x: x(i), y: y(v) });
    }
    if (run.length) out.push(run);
    return out;
  };
  const solid = runs(0, cut);
  const rest = cut < n ? runs(cut - 1, n) : [];
  const grad = gidSlug("spark", uid);

  return (
    <div ref={ref} className="kpi-spark">
      <svg ref={svg} width={width} height={h} aria-hidden="true" focusable="false">
        <defs>
          <linearGradient id={grad} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0" stopColor={color} stopOpacity="0.12" />
            <stop offset="1" stopColor={color} stopOpacity="0" />
          </linearGradient>
        </defs>
        {solid.map((run, i) => (
          <path key={`sa${i}`} d={area(run, h)} fill={`url(#${grad})`} />
        ))}
        {solid.map((run, i) => (
          <path key={`sl${i}`} d={line(run)} fill="none" stroke={color} strokeWidth={1.5} strokeLinejoin="round" strokeLinecap="round" />
        ))}
        {rest.map((run, i) => (
          <path key={`da${i}`} d={area(run, h)} fill={`url(#${grad})`} opacity={0.5} />
        ))}
        {rest.map((run, i) => (
          <path
            key={`dl${i}`}
            d={line(run)}
            fill="none"
            stroke={color}
            strokeWidth={1.5}
            strokeLinejoin="round"
            strokeLinecap="round"
            strokeDasharray="3 3"
          />
        ))}
      </svg>
    </div>
  );
}

import { useId } from "react";
import { useMeasure } from "./useMeasure";
import { axisTop } from "./scale";
import { gidSlug } from "./theme";

/** The strip's height: 36px along the bottom edge of a KPI card. */
export const SPARK_H = 36;

/** A measured bucket value; anything else is "no data". */
const has = (v: number | null | undefined): v is number => typeof v === "number" && Number.isFinite(v);

/** The area under a run of points, closed on the baseline. */
function area(points: { x: number; y: number }[]): string {
  if (points.length === 0) return "";
  const top = points.map((p, i) => `${i ? "L" : "M"}${p.x},${p.y}`).join(" ");
  return `${top} L${points[points.length - 1].x},${SPARK_H} L${points[0].x},${SPARK_H} Z`;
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
 * A KPI's own series as one line along the bottom of its card: the accent
 * stroke, a vertical wash of the accent under it, no axes and no dots. The
 * scale runs from zero to the tallest bucket. The trailing bucket that is
 * still filling in (`partial`) continues as a dash, like the main chart's.
 *
 * Drawn in real pixels off a measured width, never scaled through a viewBox:
 * a stretched viewBox would stretch the 1.5px stroke with it.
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
  const [ref, width] = useMeasure<HTMLDivElement>();
  const uid = useId();
  const n = values.length;
  const top = axisTop(Math.max(0, ...values.map((v) => (has(v) ? v : 0))) * 1.05) || 1;

  if (width <= 0 || n < 2) return <div ref={ref} className="kpi-spark" />;

  const step = width / (n - 1);
  const x = (i: number) => i * step;
  // 2px of air under the line and above its tallest point
  const y = (v: number) => SPARK_H - 2 - (v / top) * (SPARK_H - 6);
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
      <svg width={width} height={SPARK_H} aria-hidden="true" focusable="false">
        <defs>
          <linearGradient id={grad} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0" stopColor={color} stopOpacity="0.12" />
            <stop offset="1" stopColor={color} stopOpacity="0" />
          </linearGradient>
        </defs>
        {solid.map((run, i) => (
          <path key={`sa${i}`} d={area(run)} fill={`url(#${grad})`} />
        ))}
        {solid.map((run, i) => (
          <path key={`sl${i}`} d={line(run)} fill="none" stroke={color} strokeWidth={1.5} strokeLinejoin="round" strokeLinecap="round" />
        ))}
        {rest.map((run, i) => (
          <path key={`da${i}`} d={area(run)} fill={`url(#${grad})`} opacity={0.5} />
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

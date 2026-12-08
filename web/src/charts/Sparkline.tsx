import { useLayoutEffect, useRef, type ReactNode } from "react";
import { useBox } from "./useMeasure";
import { DATA_TWEEN_MS, EASE_OUT, batchLayout, reducedMotion } from "../lib/motion";

/** A measured bucket value; anything else is "no data". */
const has = (v: number | null | undefined): v is number => typeof v === "number" && Number.isFinite(v);

/** The widest a micro-bar gets however few the buckets. */
const MAX_BAR = 10;
/** The share of a step a bar takes once there are many. */
const BAR_SHARE = 0.64;
/** A measured zero still stands as a tick on the baseline. */
const ZERO_STUB = 2;

/**
 * A figure's own series as micro-bars: one bar per bucket, in the quiet
 * ink, no axes and no dots. The trailing bucket that is still filling in
 * (`partial`) is an outline, like the main chart's.
 *
 * The scale is the series' own, lowest to highest bucket, so a series that
 * hovers shows its shape instead of running flat along a zero baseline; the
 * range is never narrower than 8% of the top, so one that is nearly flat
 * stays nearly flat rather than turning into a mountain range.
 *
 * Drawn in real pixels off a measured box, never scaled through a viewBox.
 * The box is whatever CSS gives `.kpi-spark`.
 */
export function Sparkline({
  values,
  partial = 0,
  color = "rgb(255 255 255 / 0.6)",
}: {
  values: (number | null)[];
  /** How many of the trailing buckets are still filling in (0 or 1). */
  partial?: number;
  color?: string;
}) {
  const { ref, width, height } = useBox<HTMLDivElement>();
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

  const step = width / n;
  const barW = Math.max(1, Math.min(step * BAR_SHARE, MAX_BAR));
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
  // 2px of air above the tallest bar; the bars stand on the box's floor
  const y = (v: number) => h - 1 - ((v - bottom) / span) * (h - 3);
  // the solid bars end at the last complete bucket; the open one is outlined
  const open = partial > 0 ? n - 1 : -1;
  const bars: ReactNode[] = [];
  // a series that never moved is not a picket fence: nothing at all is one
  // flat rule on the baseline, a constant is a row of half-height bars
  const flat = hi - lo < 1e-12;
  if (flat && hi <= 0) {
    bars.push(<rect key="zero" x={0} y={h - 2} width={width} height={2} rx={1} fill={color} opacity={0.55} />);
  }
  for (let i = 0; i < n; i++) {
    const v = values[i];
    if (!has(v) || (flat && hi <= 0)) continue;
    const top = flat ? Math.round((h - 3) * 0.45) : y(v);
    const barH = Math.max(ZERO_STUB, h - 1 - top);
    const x = Math.round(i * step + (step - barW) / 2);
    if (i === open) {
      bars.push(
        <rect key={i} x={x + 0.5} y={Math.round(top) + 0.5} width={Math.max(1, barW - 1)} height={Math.max(1, barH - 1)}
          fill="none" stroke={color} strokeWidth={1} strokeDasharray="2 2" />,
      );
      continue;
    }
    bars.push(<rect key={i} x={x} y={top} width={barW} height={barH} rx={Math.min(1, barW / 2)} fill={color} />);
  }

  return (
    <div ref={ref} className="kpi-spark">
      <svg ref={svg} width={width} height={h} aria-hidden="true" focusable="false">
        {bars}
      </svg>
    </div>
  );
}

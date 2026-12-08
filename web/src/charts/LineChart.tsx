import { useId, useMemo, useRef } from "react";
import { XLabels, YGrid } from "./axis";
import { axisMax } from "./scale";
import { areaPath, runPath, type Point } from "./smooth";
import { axisLabel, CHART_MARGIN, durationTicks, seriesColor, DOT_RING, axisLeft, MORPH_MS, gidSlug } from "./theme";
import { GRID_LINES } from "./theme";
import { useMeasure } from "./useMeasure";
import { useChartScrub, useOwnedTouch } from "./scrub";

export interface Line {
  key: string;
  label: string;
  color: string;
  /** Provider id — the tooltip row names the series with its mark. */
  icon?: string;
  /** null = no data at that x (gap in the line) */
  values: (number | null)[];
}

interface Props {
  groups: { key: string; label: string }[];
  lines: Line[];
  height?: number;
  measuredWidth?: number;
  valueFmt: (n: number) => string;
  ariaLabel?: string;
  /** How many of the trailing buckets are still filling in (0 or 1): the
   *  line continues into them as a dash. */
  partial?: number;
  /** The values are milliseconds: the y-axis reads as a duration, in one
   *  unit for the whole scale (45s, 30s, 15s; ms under a second), never as
   *  a raw count of milliseconds. */
  duration?: boolean;
}

/** A measured bucket value. Anything else (null, NaN) is "no data": the
 *  line breaks there and the tooltip carries no row for it. */
const hasValue = (v: number | null | undefined): v is number =>
  typeof v === "number" && Number.isFinite(v);

/**
 * Multi-line chart: one 1.5px line per series, in its provider's color, a
 * dot on every bucket. One series alone gets the soft wash under it;
 * several are lines only, so they stay legible where they cross. The plot
 * takes the whole width — names live in the legend row the caller renders
 * above it (same key as the bar chart), never in a column that eats the
 * plot.
 */
export function LineChart({ groups, lines, height = 200, measuredWidth, valueFmt, ariaLabel, partial = 0, duration = false }: Props) {
  const [wrapRef, observedWidth] = useMeasure<HTMLDivElement>(measuredWidth === undefined);
  const width = measuredWidth ?? observedWidth;
  const hitRef = useRef<SVGRectElement>(null);
  const hintId = useId();
  const grad = gidSlug("line", useId());
  useOwnedTouch(hitRef, width > 0);
  const single = lines.length === 1;

  const yMax = useMemo(
    () => axisMax(lines.flatMap((l) => l.values.filter((v): v is number => v != null)), GRID_LINES),
    [lines],
  );

  // the y-axis gutter sizes to its labels; the plot runs to the card's right
  // edge (names live in the legend row, not in a column beside the plot)
  const ticks = duration ? durationTicks(yMax) : axisLabel;
  const m = { ...CHART_MARGIN, left: axisLeft(yMax, GRID_LINES, ticks) };
  const plotW = Math.max(0, width - m.left - m.right);
  const plotH = Math.max(1, height - m.top - m.bottom);
  const band = groups.length ? plotW / groups.length : plotW;

  const y = (v: number) => m.top + plotH - (v / yMax) * plotH;

  // one path per contiguous run: a null is a real gap, never a bridge
  const series = useMemo(() => {
    const yy = (v: number) => m.top + plotH - (v / yMax) * plotH;
    const xa = (i: number) => m.left + band * (i + 0.5);
    return lines.map((l) => {
      const runs: Point[][] = [];
      let run: Point[] = [];
      for (let i = 0; i < groups.length; i++) {
        const v = l.values[i];
        if (!hasValue(v)) {
          if (run.length) {
            runs.push(run);
            run = [];
          }
          continue;
        }
        run.push({ x: xa(i), y: yy(v) });
      }
      if (run.length) runs.push(run);
      // a trailing bucket that is still filling in leaves its run as a dash
      // (only the last run can reach the last bucket)
      let rest: Point[][] = [];
      const lastRun = runs[runs.length - 1];
      if (partial > 0 && groups.length >= 2 && lastRun && Math.abs(lastRun[lastRun.length - 1].x - xa(groups.length - 1)) < 0.01) {
        if (lastRun.length >= 2) {
          rest = [lastRun.slice(-2)];
          runs[runs.length - 1] = lastRun.slice(0, -1);
        } else {
          rest = [lastRun];
          runs.pop();
        }
      }
      return { key: l.key, color: seriesColor(l.color), runs, rest };
    });
  }, [lines, groups.length, band, yMax, plotH, m.left, m.top, partial]);
  // the wash under a lone line: its runs closed on the baseline
  const floor = (run: Point[]) => run.map((p) => ({ x: p.x, y: m.top + plotH }));

  const signature = `${groups.length}|${groups[0]?.key}|${groups.at(-1)?.key}|${lines.map((line) => line.key).join('|')}`;
  const { cursor, dots, tip, pick, cancel, onKeyDown } = useChartScrub(wrapRef, hitRef, width, m.left, band, groups.length, signature, (index) => {
    const rows: { label: string; color: string; value: string }[] = [];
    const dots: { color: string; y: number }[] = [];
    for (const line of lines) {
      const value = line.values[index];
      if (!hasValue(value)) continue;
      const color = seriesColor(line.color);
      rows.push({ label: line.label, color, value: valueFmt(value) });
      dots.push({ color, y: y(value) });
    }
    return { label: groups[index].label, rows, dots, empty: !rows.length };
  }, DOT_RING, 4);

  const accessibleData = useMemo(() => (
      <table className="sr-only">
        <caption>{ariaLabel ?? "Chart data"}</caption>
        <thead>
          <tr>
            <th scope="col">Bucket</th>
            {lines.map((l) => (
              <th key={l.key} scope="col">
                {l.label}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {groups.map((g, gi) => (
            <tr key={g.key}>
              <th scope="row">{g.label}</th>
              {lines.map((l) => {
                const v = l.values[gi];
                return <td key={l.key}>{hasValue(v) ? valueFmt(v) : "no data"}</td>;
              })}
            </tr>
          ))}
        </tbody>
      </table>
  ), [ariaLabel, groups, lines, valueFmt]);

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
        <svg width={width} height={height} aria-hidden="true" focusable="false" style={{ overflow: "visible" }}>
          {single && (
            <defs>
              <linearGradient id={grad} x1="0" y1="0" x2="0" y2="1">
                <stop offset="0" stopColor={series[0].color} stopOpacity="0.16" />
                <stop offset="1" stopColor={series[0].color} stopOpacity="0" />
              </linearGradient>
            </defs>
          )}
          <YGrid width={width} left={m.left} right={m.right} yMax={yMax} y={y} fmt={ticks} />

          {series.map((l) => (
            <g key={l.key} className="chart-layer">
              {single &&
                l.runs.map((run, ri) => (
                  <path key={`a${ri}`} d={areaPath(run, floor(run))} fill={`url(#${grad})`} style={{ transition: `d ${MORPH_MS}ms var(--ease-out)` }} className="chart-area" />
                ))}
              {l.runs.map((run, ri) => (
                <path
                  key={ri}
                  d={runPath(run)}
                  fill="none"
                  stroke={l.color}
                  strokeWidth={1.5}
                  strokeLinecap="round"
                  strokeLinejoin="round"
                  opacity={1} data-dim="line"
                  style={{ transition: `d ${MORPH_MS}ms var(--ease-out), opacity var(--motion-fast) var(--ease-out)` }}
                />
              ))}
              {/* a dot on every bucket while there is the band for one: a day's
                  reading is a value, and the line between two of them is an
                  inference */}
              {band >= 18 &&
                l.runs.map((run, ri) =>
                  run.map((p, pi) => {
                    const last = ri === l.runs.length - 1 && pi === run.length - 1 && l.rest.length === 0;
                    return (
                      <circle
                        key={`p${ri}-${pi}`}
                        cx={p.x}
                        cy={p.y}
                        r={last ? 3.5 : 2.5}
                        fill={l.color}
                        stroke={DOT_RING}
                        strokeWidth={1.5}
                        data-dim="line"
                        className={last ? "chart-last" : undefined}
                      />
                    );
                  }),
                )}
              {l.rest.map((run, ri) => (
                <path
                  key={`r${ri}`}
                  d={runPath(run)}
                  fill="none"
                  stroke={l.color}
                  strokeWidth={1.5}
                  strokeDasharray="4 4"
                  strokeLinecap="round"
                  strokeLinejoin="round"
                  opacity={0.8} data-dim="line"
                  style={{ transition: `d ${MORPH_MS}ms var(--ease-out), opacity var(--motion-fast) var(--ease-out)` }}
                />
              ))}
            </g>
          ))}

          <g ref={cursor} className="chart-cursor" display="none">
            <line x1={0} x2={0} y1={m.top} y2={m.top + plotH} stroke="rgb(255 255 255 / 0.32)" strokeWidth={1} />
            <g ref={dots} />
          </g>

          <XLabels groups={groups} band={band} left={m.left} y={height - 8} axisY={m.top + plotH} width={width - m.right} />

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

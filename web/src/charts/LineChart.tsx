import { useCallback, useId, useMemo, useRef, useState } from "react";
import { XLabels, YGrid } from "./axis";
import { axisMax, clampHover } from "./scale";
import { areaPath, runPath, type Point } from "./smooth";
import { axisLabel, CHART_MARGIN, durationTicks, seriesColor, tipPlacement, SCRUB_COLOR, DOT_RING, axisLeft, MORPH_MS, gidSlug } from "./theme";
import { GRID_LINES } from "./theme";
import { useMeasure } from "./useMeasure";
import { useOwnedTouch, useScrubDismiss } from "./scrub";
import { Dot } from "../components/ui";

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
 * Multi-line chart: one 1.5px line per series, in its provider's color. One
 * series alone gets the soft wash under it; several are lines only, so they
 * stay legible where they cross. The plot takes the whole width — names live
 * in the legend row the caller renders above it (same key as the stacked
 * chart), never in a column that eats the plot.
 */
export function LineChart({ groups, lines, height = 200, valueFmt, ariaLabel, partial = 0, duration = false }: Props) {
  const [wrapRef, width] = useMeasure<HTMLDivElement>();
  const hitRef = useRef<SVGRectElement>(null);
  const hintId = useId();
  const grad = gidSlug("line", useId());
  useOwnedTouch(hitRef, width > 0);
  const single = lines.length === 1;

  const yMax = useMemo(
    () => axisMax(lines.flatMap((l) => l.values.filter((v): v is number => v != null))),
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
  const xAt = (i: number) => m.left + band * (i + 0.5);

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

  // stale hover after a data change (31 → 30 buckets) would point off-canvas,
  // so the index is tagged with the bucket signature and discarded on change
  const groupSig = `${groups.length}|${groups[0]?.key ?? ""}|${groups[groups.length - 1]?.key ?? ""}`;
  const [hoverState, setHoverState] = useState<{ sig: string; index: number | null }>({
    sig: groupSig,
    index: null,
  });
  const hover = hoverState.sig === groupSig ? hoverState.index : null;
  const setHover = (index: number | null) =>
    setHoverState((current) => current.sig === groupSig && current.index === index ? current : { sig: groupSig, index });
  const active = clampHover(hover, groups.length);
  // the tip leaves with the next press off the plot, or with the plot itself
  const clearHover = useCallback(() => setHoverState((s) => (s.index == null ? s : { sig: s.sig, index: null })), []);
  useScrubDismiss(wrapRef, hitRef, active != null, clearHover);

  const tip = tipPlacement(active != null ? xAt(active) : null, width);

  const pick = (e: React.PointerEvent<SVGRectElement>) => {
    const rect = e.currentTarget.getBoundingClientRect();
    if (!rect.width || !band) return;
    // clamp to the NEAREST bucket — no dead zone at the plot edges
    const idx = Math.round((e.clientX - rect.left) / band - 0.5);
    setHover(clampHover(idx, groups.length));
  };

  const onKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    const n = groups.length;
    if (n === 0) return;
    const cur = active ?? -1;
    let next: number;
    switch (e.key) {
      case "ArrowRight":
      case "ArrowDown":
        next = Math.min(n - 1, cur + 1);
        break;
      case "ArrowLeft":
      case "ArrowUp":
        next = cur < 0 ? n - 1 : Math.max(0, cur - 1);
        break;
      case "Home":
        next = 0;
        break;
      case "End":
        next = n - 1;
        break;
      case "Escape":
        setHover(null);
        return;
      default:
        return;
    }
    e.preventDefault();
    setHover(next);
  };

  // The tooltip's rows: the lines that measured something in the hovered
  // bucket, in their standing order. A model unused that day has no row —
  // never a placeholder — and a bucket nothing measured says so once.
  const scrubbed: { line: Line; value: number }[] = [];
  if (active != null) {
    for (const line of lines) {
      const v = line.values[active];
      if (hasValue(v)) scrubbed.push({ line, value: v });
    }
  }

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
      onBlur={() => setHover(null)}
    >
      {width > 0 && (
        <svg width={width} height={height} aria-hidden="true" focusable="false">
          {single && (
            <defs>
              <linearGradient id={grad} x1="0" y1="0" x2="0" y2="1">
                <stop offset="0" stopColor={series[0].color} stopOpacity="0.12" />
                <stop offset="1" stopColor={series[0].color} stopOpacity="0" />
              </linearGradient>
            </defs>
          )}
          <YGrid width={width} left={m.left} right={m.right} yMax={yMax} y={y} fmt={ticks} />

          {series.map((l) => (
            <g key={l.key} className="chart-layer">
              {single &&
                l.runs.map((run, ri) => (
                  <path key={`a${ri}`} d={areaPath(run, floor(run))} fill={`url(#${grad})`} style={{ transition: `d ${MORPH_MS}ms var(--ease-out)` }} />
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
                  opacity={active != null ? 0.35 : 1}
                  style={{ transition: `d ${MORPH_MS}ms var(--ease-out), opacity var(--motion-fast) var(--ease-out)` }}
                />
              ))}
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
                  opacity={active != null ? 0.35 : 0.8}
                  style={{ transition: `d ${MORPH_MS}ms var(--ease-out), opacity var(--motion-fast) var(--ease-out)` }}
                />
              ))}
            </g>
          ))}

          {active != null && (
            <g className="chart-cursor" style={{ transform: `translateX(${xAt(active)}px)` }}>
              <line x1={0} x2={0} y1={m.top} y2={m.top + plotH} stroke={SCRUB_COLOR} strokeWidth={1.5} />
              {lines.map((l) => {
                const v = l.values[active];
                if (!hasValue(v)) return null;
                return (
                  <circle key={l.key} className="chart-cursor-dot" cy={y(v)} r={4} fill={seriesColor(l.color)} stroke={DOT_RING} strokeWidth={2} />
                );
              })}
            </g>
          )}

          <XLabels groups={groups} band={band} left={m.left} y={height - 8} width={width - m.right} />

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
              pick(e);
            }}
            onPointerMove={pick}
            onPointerUp={(e) => {
              if (e.pointerType !== "touch") setHover(null);
            }}
            onPointerCancel={() => setHover(null)}
            onPointerLeave={(e) => {
              if (e.pointerType !== "touch") setHover(null);
            }}
          />
        </svg>
      )}

      {active != null && groups[active] && (
        <div
          className="tip chart-tip absolute top-0"
          role="status"
          aria-label={`Scrubbing ${groups[active].label}: ${
            scrubbed.length > 0
              ? scrubbed.map(({ line, value }) => `${line.label} ${valueFmt(value)}`).join(", ")
              : "no data"
          }`}
          style={{ transform: `translateX(${tip.x}px)`, width: tip.width, maxWidth: tip.width }}
        >
          <div className="text-caption text-ink-3 mb-1">{groups[active].label}</div>
          {scrubbed.length === 0 && <div className="text-footnote text-ink-2 leading-5">No data</div>}
          {scrubbed.map(({ line, value }) => (
            <div key={line.key} className="flex items-center justify-between gap-5 leading-5">
              <span className="flex items-center gap-2 text-footnote text-ink-2 min-w-0">
                <Dot color={seriesColor(line.color)} />
                <span className="min-w-0">{line.label}</span>
              </span>
              <span className="tnum font-medium text-ink text-footnote shrink-0">{valueFmt(value)}</span>
            </div>
          ))}
        </div>
      )}

      <span id={hintId} className="sr-only">
        Use the left and right arrow keys to inspect each bucket.
      </span>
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
    </div>
  );
}

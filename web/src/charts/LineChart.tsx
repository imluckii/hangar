import { useCallback, useId, useMemo, useRef, useState } from "react";
import { XLabels, YGrid } from "./axis";
import { axisMax, clampHover } from "./scale";
import { runPath, type Point } from "./smooth";
import { CHART_MARGIN, AXIS_FONT, AXIS_FONT_SIZE, seriesColor, tipPlacement, SCRUB_COLOR, DOT_RING, axisLeft, monoWidth } from "./theme";
import { GRID_LINES, MORPH_MS } from "./theme";
import { useMeasure } from "./useMeasure";
import { useOwnedTouch, useScrubDismiss } from "./scrub";
import { useDip } from "./useDip";
import { ProviderIcon } from "../components/ui";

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
}

/** A measured bucket value. Anything else (null, NaN) is "no data": the
 *  line breaks there and the tooltip carries no row for it. */
const hasValue = (v: number | null | undefined): v is number =>
  typeof v === "number" && Number.isFinite(v);

/** 16px between two names in the label column, at 12px mono. */
const LABEL_STEP = 16;

/**
 * Multi-line chart: one 2px line per series, and no legend to match by eye —
 *  each line names itself in a column just past the plot's right edge, at
 *  the height where it ends. A series with nothing in the range still names
 *  itself there, dimmed, so a pinned model never silently vanishes.
 */
export function LineChart({ groups, lines, height = 200, valueFmt, ariaLabel }: Props) {
  const [wrapRef, width] = useMeasure<HTMLDivElement>();
  const hitRef = useRef<SVGRectElement>(null);
  const hintId = useId();
  useOwnedTouch(hitRef, width > 0);

  const yMax = useMemo(
    () => axisMax(lines.flatMap((l) => l.values.filter((v): v is number => v != null))),
    [lines],
  );

  // A series with nothing in the range names itself "… · no data" where the
  // column has room for those words; on a narrow chart the dimmed name alone
  // says it (its tooltip spells it out).
  const empty = new Set(lines.filter((l) => !l.values.some(hasValue)).map((l) => l.key));
  const saysNoData = empty.size > 0 && width >= 600;
  const labelW = Math.max(48, ...lines.map((l) => monoWidth(l.label + (saysNoData && empty.has(l.key) ? " · no data" : ""))));
  const m = { ...CHART_MARGIN, left: axisLeft(yMax, GRID_LINES), right: Math.min(176, Math.round(labelW) + 20) };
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
      return { key: l.key, color: seriesColor(l.color), runs };
    });
  }, [lines, groups.length, band, yMax, plotH, m.left, m.top]);

  // the name column: each line's name sits at the height where the line ends,
  // nudged apart where two end together and clamped inside the plot
  const endLabels = useMemo(() => {
    const pts = series
      .filter((s) => s.runs.length > 0)
      .map((s) => {
        const run = s.runs[s.runs.length - 1];
        const label = lines.find((l) => l.key === s.key)?.label ?? s.key;
        return { key: s.key, color: s.color, label, y: run[run.length - 1].y, dim: false };
      })
      .sort((a, b) => a.y - b.y);
    const noData = series
      .filter((s) => s.runs.length === 0)
      .map((s, i) => ({
        key: s.key,
        color: s.color,
        label: lines.find((l) => l.key === s.key)?.label ?? s.key,
        y: m.top + i * LABEL_STEP,
        dim: true,
      }));
    const min = m.top + noData.length * LABEL_STEP;
    const max = m.top + plotH - 2;
    let prev = -Infinity;
    for (const p of pts) {
      const yy = Math.max(min, Math.min(max, p.y));
      p.y = Math.max(yy, prev + LABEL_STEP);
      prev = p.y;
    }
    return [...noData, ...pts];
  }, [series, lines, m.top, plotH]);

  // stale hover after a data change (31 → 30 buckets) would point off-canvas,
  // so the index is tagged with the bucket signature and discarded on change
  const groupSig = `${groups.length}|${groups[0]?.key ?? ""}|${groups[groups.length - 1]?.key ?? ""}`;
  // the names sit where the lines end, so a scale change moves them: they
  // dip through the morph like the ticks (useDip), never jump ahead of the lines
  const { shown: namesShown, ref: namesRef } = useDip(endLabels, `${yMax}|${groupSig}|${lines.map((l) => l.key).join(",")}`);
  const [hoverState, setHoverState] = useState<{ sig: string; index: number | null }>({
    sig: groupSig,
    index: null,
  });
  const hover = hoverState.sig === groupSig ? hoverState.index : null;
  const setHover = (index: number | null) => setHoverState({ sig: groupSig, index });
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

  const labelX = width - m.right + 12;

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
        <svg width={width} height={height} aria-hidden="true" focusable="false" className="chart-in">
          <YGrid width={width} left={m.left} right={m.right} yMax={yMax} y={y} />

          {series.map((l) => (
            <g key={l.key} className="chart-layer">
              {l.runs.map((run, ri) => (
                <path
                  key={ri}
                  d={runPath(run)}
                  fill="none"
                  stroke={l.color}
                  strokeWidth={2}
                  strokeLinecap="round"
                  strokeLinejoin="round"
                  opacity={active != null ? 0.35 : 1}
                  style={{ transition: `d ${MORPH_MS}ms var(--ease-out), opacity var(--motion-fast) var(--ease-out)` }}
                />
              ))}
            </g>
          ))}

          {/* each line names itself in the column past the plot */}
          <g ref={namesRef}>
            {namesShown.map((p) => (
              <text
                key={p.key}
                x={labelX}
                y={p.y + 4}
                textAnchor="start"
                fontSize={AXIS_FONT_SIZE}
                fontFamily={AXIS_FONT}
                fontWeight={500}
                fill={p.color}
                opacity={active == null ? (p.dim ? 0.5 : 1) : p.dim ? 0.35 : 0.7}
                style={{ transition: "opacity var(--motion-fast) var(--ease-out)" }}
              >
                {p.dim && saysNoData ? `${p.label} · no data` : p.label}
                {p.dim && !saysNoData && <title>{`${p.label}: no data in this range`}</title>}
              </text>
            ))}
          </g>

          {active != null && (
            <>
              <line x1={xAt(active)} x2={xAt(active)} y1={m.top} y2={m.top + plotH} stroke={SCRUB_COLOR} strokeWidth={1.5} />
              {lines.map((l) => {
                const v = l.values[active];
                if (!hasValue(v)) return null;
                return (
                  <circle key={l.key} cx={xAt(active)} cy={y(v)} r={4} fill={seriesColor(l.color)} stroke={DOT_RING} strokeWidth={2} />
                );
              })}
            </>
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
          className="tip absolute top-0"
          role="status"
          aria-label={`Scrubbing ${groups[active].label}: ${
            scrubbed.length > 0
              ? scrubbed.map(({ line, value }) => `${line.label} ${valueFmt(value)}`).join(", ")
              : "no data"
          }`}
          style={{ left: tip.left, transform: tip.transform, width: tip.width, maxWidth: tip.width }}
        >
          <div className="text-caption text-ink-3 mb-1">{groups[active].label}</div>
          {scrubbed.length === 0 && <div className="text-footnote text-ink-2 leading-5">No data</div>}
          {scrubbed.map(({ line, value }) => (
            <div key={line.key} className="flex items-center justify-between gap-5 leading-5">
              <span className="flex items-center gap-2 text-footnote text-ink-2 min-w-0">
                {line.icon ? (
                  <ProviderIcon provider={line.icon} size={12} color={seriesColor(line.color)} />
                ) : (
                  <i className="dot" style={{ width: 8, height: 8, background: seriesColor(line.color) }} />
                )}
                <span className="truncate">{line.label}</span>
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

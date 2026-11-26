import { useId, useEffect, useMemo, useState } from "react";
import { XLabels, YGrid } from "./axis";
import { axisMax, clampHover } from "./scale";
import { runPath, type Point } from "./smooth";
import { CHART_MARGIN, AXIS_FONT_SIZE, seriesColor, tipPlacement, SCRUB_COLOR, DOT_RING, FROST24, gidSlug, axisLeft } from "./theme";
import { GRID_LINES } from "./theme";
import { useMeasure } from "./useMeasure";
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

/** Multi-line speed chart — Apple Health vocabulary: 2px rounded strokes,
 *  a soft gradient under each line, a frosted scrub tooltip. */
export function LineChart({ groups, lines, height = 150, valueFmt, ariaLabel }: Props) {
  const [wrapRef, width] = useMeasure<HTMLDivElement>();
  const hintId = useId();

  // Touch scrubbing: the chart owns the gesture — see StackChart.
  useEffect(() => {
    const el = wrapRef.current;
    if (!el) return;
    const stop = (e: TouchEvent) => {
      if (e.touches.length === 1) e.preventDefault();
    };
    el.addEventListener("touchstart", stop, { passive: false });
    return () => el.removeEventListener("touchstart", stop);
  }, [wrapRef]);

  const yMax = useMemo(
    () => axisMax(lines.flatMap((l) => l.values.filter((v): v is number => v != null))),
    [lines],
  );

  // the gutter grows to fit the widest compact tick — labels never clip left
  const m = { ...CHART_MARGIN, left: axisLeft(yMax, GRID_LINES) };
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

  // gradient fills under each line (entrance renders once, no per-frame churn)
  const grads = useMemo(() => {
    const base = m.top + plotH;
    return series.map((s) => ({
      key: s.key,
      color: s.color,
      d: s.runs
        .filter((r) => r.length > 1)
        .map((r) => {
          const down = `${r[r.length - 1].x},${base}`;
          const back = r[0].x;
          return `${runPath(r)} L${down} L${back},${base} Z`;
        })
        .join(" "),
    }));
  }, [series, plotH, m.top]);

  // direct labels: each line names itself just inside the plot's right edge
  // (anchored end so long names grow leftward). Collision-resolved top to
  // bottom and clamped vertically inside the svg. The plot box stays
  // pixel-identical to the Usage chart above. A series with no data in the
  // range still names itself, dimmed, at the top — pinned models never
  // silently vanish.
  const endLabels = useMemo(() => {
    const pts = series
      .filter((s) => s.runs.length > 0)
      .map((s) => {
        const run = s.runs[s.runs.length - 1];
        const label = lines.find((l) => l.key === s.key)?.label ?? s.key;
        return { key: s.key, color: s.color, label, x: run[run.length - 1].x, y: run[run.length - 1].y, dim: false };
      })
      .sort((a, b) => a.y - b.y);
    const noData = series
      .filter((s) => s.runs.length === 0)
      .map((s, i) => ({
        key: s.key,
        color: s.color,
        label: `${lines.find((l) => l.key === s.key)?.label ?? s.key} · no data`,
        x: 0,
        y: m.top + 6 + i * 14,
        dim: true,
      }));
    const min = m.top + 6 + noData.length * 14;
    const max = m.top + plotH - 4;
    const right = width - m.right - 2;
    for (const p of noData) p.x = right;
    let prev = -Infinity;
    for (const p of pts) {
      const yy = Math.max(min, Math.min(max, p.y));
      p.y = Math.max(yy, prev + 14);
      prev = p.y;
      p.x = Math.min(p.x, right);
    }
    return [...pts, ...noData];
  }, [series, lines, m.top, plotH, width, m.right]);

  // stale hover after a data change (31 → 30 buckets) would point off-canvas,
  // so the index is tagged with the bucket signature and discarded on change
  const groupSig = `${groups.length}|${groups[0]?.key ?? ""}|${groups[groups.length - 1]?.key ?? ""}`;
  const [hoverState, setHoverState] = useState<{ sig: string; index: number | null }>({
    sig: groupSig,
    index: null,
  });
  const hover = hoverState.sig === groupSig ? hoverState.index : null;
  const setHover = (index: number | null) => setHoverState({ sig: groupSig, index });
  const active = clampHover(hover, groups.length);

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

  const solo = lines.length === 1;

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
      style={{ height }}
      tabIndex={0}
      role="group"
      aria-label={ariaLabel}
      aria-describedby={hintId}
      onKeyDown={onKeyDown}
      onBlur={() => setHover(null)}
    >
      {width > 0 && (
        <svg width={width} height={height} aria-hidden="true" focusable="false">
          <defs>
            {grads.map((g) => (
              <linearGradient key={g.key} id={gidSlug("lg", ariaLabel, g.key)} x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stopColor={g.color} stopOpacity="0.22" />
                <stop offset="100%" stopColor={g.color} stopOpacity="0" />
              </linearGradient>
            ))}
          </defs>
          <YGrid width={width} left={m.left} right={m.right} yMax={yMax} y={y} />

          {grads.map((g) => (
            <path
              key={`fill-${g.key}`}
              d={g.d}
              fill={`url(#${gidSlug("lg", ariaLabel, g.key)})`}
              className="chart-line"
            />
          ))}

          {series.map((l) => (
            <g key={`${ariaLabel}-${l.key}`} className="chart-line">
              {l.runs.map((run, ri) => (
                <path
                  key={ri}
                  d={runPath(run)}
                  fill="none"
                  stroke={l.color}
                  strokeWidth={2.25}
                  strokeLinecap="round"
                  strokeLinejoin="round"
                  opacity={active != null ? 0.4 : 1}
                  style={{ transition: "opacity .15s" }}
                />
              ))}
            </g>
          ))}

          {/* the lines name themselves at their ends, inside the plot */}
          {endLabels.map((p) => (
            <text
              key={p.key}
              x={p.x}
              y={p.y + 3.5}
              textAnchor="end"
              fontSize={AXIS_FONT_SIZE}
              fontWeight={600}
              fill={p.color}
              opacity={active == null ? (p.dim ? 0.45 : 0.95) : p.dim ? 0.3 : 0.55}
              style={{ transition: "opacity .15s" }}
            >
              {p.label}
            </text>
          ))}

          {active != null && (
            <>
              <line
                x1={xAt(active)}
                x2={xAt(active)}
                y1={m.top}
                y2={m.top + plotH}
                stroke={SCRUB_COLOR}
                strokeWidth={1.5}
              />
              {lines.map((l) => {
                const v = l.values[active];
                if (!hasValue(v)) return null;
                return (
                  <circle
                    key={l.key}
                    cx={xAt(active)}
                    cy={y(v)}
                    r={4.5}
                    fill={seriesColor(l.color)}
                    stroke={DOT_RING}
                    strokeWidth={2}
                  />
                );
              })}
            </>
          )}

          <XLabels groups={groups} band={band} left={m.left} y={height - 7} width={width} />

          <rect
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
          style={{
            left: tip.left,
            transform: tip.transform,
            maxWidth: tip.width,
            ...FROST24,
          }}
        >
          <div className="text-caption text-label2 mb-1">{groups[active].label}</div>
          {scrubbed.length === 0 && (
            <div className="text-footnote text-label2 leading-5">No data</div>
          )}
          {scrubbed.map(({ line, value }) => (
            <div key={line.key} className="flex items-baseline justify-between gap-5 leading-5">
              <span className="flex items-center gap-1.5 text-footnote text-label2 min-w-0">
                {line.icon ? (
                  <span className="flex items-center">
                    <ProviderIcon provider={line.icon} size={12} color={seriesColor(line.color)} />
                  </span>
                ) : (
                  <i className="dot !w-2 !h-2" style={{ background: seriesColor(line.color) }} />
                )}
                <span className="truncate">{line.label}</span>
              </span>
              <span
                className={`tnum font-semibold text-label shrink-0 ${solo ? "text-[17px]" : "text-[15px]"}`}
              >
                {valueFmt(value)}
              </span>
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
                return (
                  <td key={l.key}>{hasValue(v) ? valueFmt(v) : "no data"}</td>
                );
              })}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

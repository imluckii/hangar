import { useId, useEffect, useMemo, useState } from "react";
import { XLabels, YGrid } from "./axis";
import { axisMax, clampHover } from "./scale";
import { runPath, type Point } from "./smooth";
import { CHART_MARGIN, AXIS_FONT_SIZE, seriesColor, tipPlacement } from "./theme";
import { useMeasure } from "./useMeasure";

export interface Line {
  key: string;
  label: string;
  color: string;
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

/** Multi-line latency chart — model speed across the timeline. */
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

  const m = { ...CHART_MARGIN, right: 64 }; // room for the direct line labels
  const plotW = Math.max(0, width - m.left - m.right);
  const plotH = Math.max(1, height - m.top - m.bottom);
  const band = groups.length ? plotW / groups.length : plotW;

  const yMax = useMemo(
    () => axisMax(lines.flatMap((l) => l.values.filter((v): v is number => v != null))),
    [lines],
  );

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
        if (v == null || !Number.isFinite(v)) {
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

  // direct labels: each line names itself at the end of its last run — no
  // remote legend to match by eye. Collision-resolved top to bottom and
  // clamped inside the svg so long tails never overflow the edge.
  const endLabels = useMemo(() => {
    const pts = series
      .filter((s) => s.runs.length > 0)
      .map((s) => {
        const run = s.runs[s.runs.length - 1];
        const label = lines.find((l) => l.key === s.key)?.label ?? s.key;
        return { key: s.key, color: s.color, label, x: run[run.length - 1].x, y: run[run.length - 1].y };
      })
      .sort((a, b) => a.y - b.y);
    const min = m.top + 6;
    const max = m.top + plotH - 4;
    const xMax = width - 58; // ≈ widest tail stamp; keeps text inside the svg
    let prev = -Infinity;
    for (const p of pts) {
      const yy = Math.max(min, Math.min(max, p.y));
      p.y = Math.max(yy, prev + 14);
      prev = p.y;
      p.x = Math.min(p.x, xMax);
    }
    return pts;
  }, [series, lines, m.top, plotH, width]);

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
    const idx = Math.floor((e.clientX - rect.left) / band);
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
          <YGrid width={width} left={m.left} right={m.right} yMax={yMax} y={y} fmt={valueFmt} />

          {series.map((l) => (
            <g key={`${ariaLabel}-${l.key}`} className="chart-line">
              {l.runs.map((run, ri) => (
                <path
                  key={ri}
                  d={runPath(run)}
                  fill="none"
                  stroke={l.color}
                  strokeWidth={1.75}
                  strokeLinecap="round"
                  opacity={active != null ? 0.45 : 0.95}
                  style={{ transition: "opacity .15s" }}
                />
              ))}
            </g>
          ))}

          {/* the lines name themselves at their ends */}
          {endLabels.map((p) => (
            <text
              key={p.key}
              x={p.x}
              y={p.y + 3.5}
              fontSize={AXIS_FONT_SIZE}
              fontFamily="var(--font-mono)"
              fill={p.color}
              opacity={active == null ? 0.95 : 0.6}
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
                stroke="var(--color-line2)"
                strokeWidth={1}
              />
              {lines.map((l) => {
                const v = l.values[active];
                if (v == null || !Number.isFinite(v)) return null;
                return <circle key={l.key} cx={xAt(active)} cy={y(v)} r={3} fill={seriesColor(l.color)} />;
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
          style={{
            left: tip.left,
            transform: tip.transform,
            maxWidth: tip.width,
          }}
        >
          <div className="font-mono text-[11px] text-mid mb-1.5">{groups[active].label}</div>
          {lines.map((l) => {
            const v = l.values[active];
            return (
              <div key={l.key} className="flex items-center justify-between gap-6 leading-5">
                <span className="flex items-center gap-1.5 text-tiny font-mono text-mid">
                  <i
                    className="inline-block w-[7px] h-[7px] rounded-full"
                    style={{ background: seriesColor(l.color) }}
                  />
                  {l.label}
                </span>
                <span className="font-mono text-[11px] text-hi tabular">
                  {v == null || !Number.isFinite(v) ? "N/A" : valueFmt(v)}
                </span>
              </div>
            );
          })}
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
                  <td key={l.key}>{v == null || !Number.isFinite(v) ? "N/A" : valueFmt(v)}</td>
                );
              })}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

import { useId, useEffect, useMemo, useState } from "react";
import { XLabels, YGrid } from "./axis";
import { axisMax, clampHover, niceCeil } from "./scale";
import { areaPath, smoothPath } from "./smooth";
import { CHART_MARGIN, seriesColor, tipPlacement } from "./theme";
import { useMeasure } from "./useMeasure";

export interface Stack {
  key: string;
  label: string;
  color: string;
  values: (number | null)[];
}

interface Props {
  /** x-axis entries, in order — ISO keys or labels */
  groups: { key: string; label: string }[];
  stacks: Stack[];
  height?: number;
  valueFmt: (n: number) => string;
  /** "stack" = smooth stacked area; "bars" = stacked bars; "compare" = two series side by side */
  mode?: "stack" | "bars" | "compare";
  /** change to replay the grow-in */
  animKey?: string | number;
  ariaLabel?: string;
}

/** A finite, non-negative bucket value; anything else counts as empty. */
const pos = (v: number | null | undefined): number =>
  typeof v === "number" && Number.isFinite(v) && v > 0 ? v : 0;

/** Rounded-top bar path. */
function barPath(x: number, y: number, w: number, h: number, r: number): string {
  const rr = Math.max(0, Math.min(r, w / 2, h));
  const x2 = x + w;
  const yb = y + h;
  return `M${x},${yb} L${x},${y + rr} Q${x},${y} ${x + rr},${y} L${x2 - rr},${y} Q${x2},${y} ${x2},${y + rr} L${x2},${yb} Z`;
}

export function StackChart({
  groups,
  stacks,
  height = 250,
  valueFmt,
  mode = "stack",
  animKey,
  ariaLabel,
}: Props) {
  const [wrapRef, width] = useMeasure<HTMLDivElement>();
  const hintId = useId();
  // phones: the tooltip becomes a fixed strip above the plot
  const [narrow, setNarrow] = useState(false);
  useEffect(() => {
    const on = () => setNarrow(window.innerWidth <= 639);
    on();
    window.addEventListener("resize", on);
    return () => window.removeEventListener("resize", on);
  }, []);

  // Touch scrubbing: Chrome's gesture detector starts tap/scroll disambiguation
  // on touchstart and cancels the active pointer once the tooltip renders. The
  // chart owns the gesture (touch-action: none + a non-passive preventDefault),
  // which is how Chart.js and Plotly keep Android drags alive.
  useEffect(() => {
    const el = wrapRef.current;
    if (!el) return;
    const stop = (e: TouchEvent) => {
      if (e.touches.length === 1) e.preventDefault();
    };
    el.addEventListener("touchstart", stop, { passive: false });
    return () => el.removeEventListener("touchstart", stop);
  }, [wrapRef]);

  const m = CHART_MARGIN;
  const plotW = Math.max(0, width - m.left - m.right);
  const plotH = Math.max(1, height - m.top - m.bottom);
  const band = groups.length ? plotW / groups.length : plotW;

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
        ? axisMax(stacks.flatMap((st) => st.values).filter((v): v is number => v != null))
        : niceCeil(Math.max(...totals, 0) * 1.05),
    [mode, stacks, totals],
  );

  const y = (v: number | null) => m.top + plotH - (pos(v) / yMax) * plotH;
  const xAt = (i: number) => m.left + band * (i + 0.5);
  const pairWidth = mode === "compare" ? Math.min(band * 0.36, 16) : Math.min(band * 0.66, 34);
  const barGap = Math.min(2, pairWidth * 0.15);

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

  // area geometry depends on data, not on the crosshair — rebuild only then
  const layers = useMemo(() => {
    if (asBars || groups.length === 0) return [];
    const ordered = [...stacks].sort((a, b) =>
      a.key === leadKey ? -1 : b.key === leadKey ? 1 : 0,
    );
    const cum = new Array<number>(groups.length).fill(0);
    const yy = (v: number) => m.top + plotH - (v / yMax) * plotH;
    const xa = (i: number) => m.left + band * (i + 0.5);
    const out: { key: string; color: string; d: string; topD: string }[] = [];
    for (const st of ordered) {
      // base is read before adding this layer, so it is bit-for-bit the
      // previous layer's top curve — the shared boundary cannot drift
      const base = groups.map((_, gi) => ({ x: xa(gi), y: yy(cum[gi]) }));
      const top = groups.map((_, gi) => {
        cum[gi] += pos(st.values[gi]);
        return { x: xa(gi), y: yy(cum[gi]) };
      });
      out.push({
        key: st.key,
        color: seriesColor(st.color),
        d: areaPath(top, base),
        topD: smoothPath(top),
      });
    }
    return out;
  }, [asBars, stacks, groups, leadKey, yMax, plotH, band, m.left, m.top]);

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

  const s0 = stacks[0];
  const s1 = stacks[1];
  const singleSeries = Boolean(s0) !== Boolean(s1);
  const barHeight = (v: number | null) => Math.max(0, y(0) - y(v));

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

          {/* bars (compare / single bucket) or smooth stacked area (stack) */}
          {asBars ? (
            groups.map((g, gi) => {
              const cx = xAt(gi);
              const delay = Math.min(gi * 10, 400);
              const dimmed = active != null && active !== gi;
              return (
                <g
                  key={`${animKey}-${g.key}`}
                  className="chart-grow"
                  style={{ animationDelay: `${delay}ms` }}
                >
                  {mode === "compare" ? (
                    <>
                      {s0 && (
                        <path
                          d={barPath(
                            singleSeries ? cx - pairWidth / 2 : cx - barGap / 2 - pairWidth,
                            y(s0.values[gi]),
                            pairWidth,
                            barHeight(s0.values[gi]),
                            2.5,
                          )}
                          fill={seriesColor(s0.color)}
                          opacity={dimmed ? 0.35 : 1}
                        />
                      )}
                      {s1 && (
                        <path
                          d={barPath(
                            singleSeries ? cx - pairWidth / 2 : cx + barGap / 2,
                            y(s1.values[gi]),
                            pairWidth,
                            barHeight(s1.values[gi]),
                            2.5,
                          )}
                          fill={seriesColor(s1.color)}
                          opacity={dimmed ? 0.35 : 1}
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
                        const gap = si > 0 ? 1.5 : 0;
                        const dim = leadKey != null && s.st.key !== leadKey && active == null;
                        return (
                          <path
                            key={s.st.key}
                            d={
                              isTop
                                ? barPath(cx - pairWidth / 2, y1 + gap, pairWidth, Math.max(0, hgt - gap), 3)
                                : barPath(cx - pairWidth / 2, y1 + gap, pairWidth, Math.max(0, hgt - gap), 0)
                            }
                            fill={seriesColor(s.st.color)}
                            opacity={active != null && active !== gi ? 0.35 : dim ? 0.62 : 0.95}
                          />
                        );
                      });
                    })()
                  )}
                </g>
              );
            })
          ) : (
            /* smooth stacked areas, lead series at the base */
            <g key={`area-${animKey}`}>
              {layers.map((l, li) => (
                <g
                  key={l.key}
                  className="chart-grow"
                  style={{ animationDelay: `${Math.min(li * 40, 240)}ms` }}
                >
                  <path
                    d={l.d}
                    fill={l.color}
                    // ≥3:1 on the panel ink at 0.8 for every provider hue —
                    // bands read even when a series is a one-day blip
                    fillOpacity={0.8}
                    style={{ transition: "opacity var(--motion-fast) var(--motion-standard)" }}
                  />
                  <path
                    d={l.topD}
                    fill="none"
                    stroke={l.color}
                    strokeWidth={2}
                    strokeLinecap="round"
                    opacity={active == null ? 1 : 0.45}
                    style={{ transition: "opacity var(--motion-fast) var(--motion-standard)" }}
                  />
                </g>
              ))}
            </g>
          )}

          <XLabels groups={groups} band={band} left={m.left} y={height - 7} width={width} />

          {/* crosshair */}
          {active != null && (
            <line
              x1={xAt(active)}
              x2={xAt(active)}
              y1={m.top}
              y2={m.top + plotH}
              stroke="var(--color-line2)"
              strokeWidth={1}
            />
          )}

          {/* hit surface */}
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
            // touch: the lift must not kill the tooltip — the pinned value
            // stays until the finger taps elsewhere or the gesture is cancelled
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

      {/* tooltip — floating card on desktop; on phones a fixed strip above
          the plot so inspection never covers the chart */}
      {narrow && (
        <div className="tip-strip" aria-live="polite">
          {active != null && groups[active] ? (
            <>
              <span className="font-mono text-[13px] text-hi">{groups[active].label}</span>
              <span className="font-mono text-tiny text-mid truncate">
                {[...stacks]
                  .map((st) => ({ st, v: pos(st.values[active]) }))
                  .filter((s) => s.v > 0)
                  .sort((a, b) => b.v - a.v)
                  .slice(0, 3)
                  .map((s) => `${s.st.label} ${valueFmt(s.v)}`)
                  .join(" · ")}
              </span>
              <span className="font-mono text-tiny text-hi tabular ml-auto">
                total {valueFmt(totals[active] ?? 0)}
              </span>
            </>
          ) : (
            <span className="font-mono text-tiny text-low">touch the chart to inspect a bucket</span>
          )}
        </div>
      )}
      {!narrow && active != null && groups[active] && (
        <div
          className="tip absolute top-0"
          style={{
            left: tip.left,
            transform: tip.transform,
            maxWidth: tip.width,
          }}
        >
          <div className="font-mono text-[11px] text-mid mb-1.5">{groups[active].label}</div>
          {mode === "compare" ? (
            <>
              {s0 && (
                <TipRow color={seriesColor(s0.color)} label={s0.label} value={s0.values[active] ?? null} fmt={valueFmt} />
              )}
              {s1 && (
                <TipRow color={seriesColor(s1.color)} label={s1.label} value={s1.values[active] ?? null} fmt={valueFmt} />
              )}
            </>
          ) : (
            <>
              {[...stacks]
                .map((st) => ({ st, v: pos(st.values[active]) }))
                .filter((s) => s.v > 0)
                .sort((a, b) => b.v - a.v)
                .map(({ st, v }) => (
                  <TipRow key={st.key} color={seriesColor(st.color)} label={st.label} value={v} fmt={valueFmt} />
                ))}
              <div className="mt-1.5 pt-1.5 border-t border-line flex items-center justify-between gap-6">
                <span className="text-tiny font-mono text-low">Total</span>
                <span className="font-mono text-[11px] text-hi tabular">{valueFmt(totals[active] ?? 0)}</span>
              </div>
            </>
          )}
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
    </div>
  );
}

/** Columns in the AT table: the compared pair, or every stacked series. */
function tableCols(mode: string, s0: Stack | undefined, s1: Stack | undefined, stacks: Stack[]): Stack[] {
  if (mode !== "compare") return stacks;
  return [s0, s1].filter((s): s is Stack => Boolean(s));
}

function TipRow({
  color,
  label,
  value,
  fmt,
}: {
  color: string;
  label: string;
  value: number | null;
  fmt: (n: number) => string;
}) {
  return (
    <div className="flex items-center justify-between gap-6 leading-5">
      <span className="flex items-center gap-1.5 text-tiny font-mono text-mid">
        <i className="inline-block w-[7px] h-[7px] rounded-full" style={{ background: color }} />
        {label}
      </span>
      <span className="font-mono text-[11px] text-hi tabular">{value == null ? "Unavailable" : fmt(value)}</span>
    </div>
  );
}

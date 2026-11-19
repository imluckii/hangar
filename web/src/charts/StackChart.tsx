import { useMemo, useState } from "react";
import { useMeasure } from "./useMeasure";

export interface Stack {
  key: string;
  label: string;
  color: string;
  values: number[];
}

interface Props {
  /** x-axis entries, in order — ISO keys or labels */
  groups: { key: string; label: string }[];
  stacks: Stack[];
  height?: number;
  valueFmt: (n: number) => string;
  /** "stack" = smooth stacked area; "bars" = stacked bars; "compare" = two series side by side */
  mode?: "stack" | "bars" | "compare";
  /** force bar rendering even in stack mode */
  barMode?: boolean;
  /** change to replay the grow-in */
  animKey?: string | number;
  ariaLabel?: string;
}

/** Highest "nice" ceiling: 1/2/2.5/5 × 10^k. */
function niceCeil(v: number): number {
  if (v <= 0) return 1;
  const exp = Math.floor(Math.log10(v));
  const base = Math.pow(10, exp);
  for (const m of [1, 2, 2.5, 5, 10]) {
    if (m * base >= v) return m * base;
  }
  return 10 * base;
}

/** Rounded-top bar path. */
function barPath(x: number, y: number, w: number, h: number, r: number): string {
  const rr = Math.max(0, Math.min(r, w / 2, h));
  const x2 = x + w;
  const yb = y + h;
  return `M${x},${yb} L${x},${y + rr} Q${x},${y} ${x + rr},${y} L${x2 - rr},${y} Q${x2},${y} ${x2},${y + rr} L${x2},${yb} Z`;
}

/** Gentle S-curve through the points (vertical control points — no overshoot). */
function smoothPath(pts: { x: number; y: number }[]): string {
  if (pts.length === 0) return "";
  if (pts.length === 1) return `M${pts[0].x},${pts[0].y}`;
  let d = `M${pts[0].x},${pts[0].y}`;
  for (let i = 1; i < pts.length; i++) {
    const p0 = pts[i - 1];
    const p1 = pts[i];
    const mx = (p0.x + p1.x) / 2;
    d += ` C${mx},${p0.y} ${mx},${p1.y} ${p1.x},${p1.y}`;
  }
  return d;
}

export function StackChart({
  groups,
  stacks,
  height = 250,
  valueFmt,
  mode = "stack",
  barMode = false,
  animKey,
  ariaLabel,
}: Props) {
  const [wrapRef, width] = useMeasure<HTMLDivElement>();
  const [hover, setHover] = useState<number | null>(null);

  const m = { left: 46, right: 6, top: 12, bottom: 24 };
  const plotW = Math.max(0, width - m.left - m.right);
  const plotH = height - m.top - m.bottom;

  const totals = useMemo(
    () => groups.map((_, gi) => stacks.reduce((s, st) => s + (st.values[gi] ?? 0), 0)),
    [groups, stacks],
  );
  const maxTotal = Math.max(...totals, 0);
  const yMax = niceCeil(maxTotal * 1.05);
  const gridYs = useMemo(() => {
    const lines = 4;
    return Array.from({ length: lines + 1 }, (_, i) => (yMax * i) / lines);
  }, [yMax]);

  const band = groups.length ? plotW / groups.length : plotW;
  const y = (v: number) => m.top + plotH - (v / yMax) * plotH;

  const pairWidth = mode === "compare" ? Math.min(band * 0.36, 16) : Math.min(band * 0.66, 34);

  // in stack mode the lead series carries the chart; the rest step back
  const leadKey = useMemo(() => {
    if (mode === "compare") return null;
    let best = "";
    let bestSum = -1;
    for (const st of stacks) {
      const s = st.values.reduce((a, b) => a + b, 0);
      if (s > bestSum) {
        bestSum = s;
        best = st.key;
      }
    }
    return best;
  }, [stacks, mode]);

  const labelEvery = useMemo(() => {
    const n = groups.length;
    if (n <= 10) return 1;
    if (n <= 16) return 2;
    if (n <= 32) return 5;
    return Math.ceil(n / 7);
  }, [groups.length]);

  const active = hover != null ? hover : null;
  const tipLeft =
    active != null && plotW > 0
      ? Math.min(Math.max(m.left + band * (active + 0.5), 70), width - 70)
      : 0;
  const flip = tipLeft > width * 0.62;

  const onMove = (e: React.PointerEvent<SVGRectElement>) => {
    const rect = e.currentTarget.getBoundingClientRect();
    const px = e.clientX - rect.left;
    const idx = Math.floor(px / band);
    setHover(Math.max(0, Math.min(groups.length - 1, idx)));
  };

  return (
    <div ref={wrapRef} className="relative select-none" style={{ height }}>
      {width > 0 && (
        <svg width={width} height={height} role="img" aria-label={ariaLabel}>
          {/* grid */}
          {gridYs.map((v, i) => (
            <g key={i}>
              <line
                x1={m.left}
                x2={width - m.right}
                y1={y(v)}
                y2={y(v)}
                stroke={i === 0 ? "var(--color-line2)" : "var(--color-line)"}
                strokeWidth={1}
              />
              <text
                x={m.left - 8}
                y={y(v) + 3}
                textAnchor="end"
                fontSize="10.5"
                fill="var(--color-low)"
                fontFamily="var(--font-mono)"
              >
                {valueFmt(v)}
              </text>
            </g>
          ))}

          {/* bars (compare) or smooth stacked area (stack) */}
          {mode === "compare" || barMode ? (
            groups.map((g, gi) => {
              const cx = m.left + band * (gi + 0.5);
              const delay = Math.min(gi * 10, 400);
              return (
                <g key={`${animKey}-${g.key}`} className="grow" style={{ animationDelay: `${delay}ms` }}>
                  {(() => {
                    if (mode === "compare") {
                      const a = stacks[0]?.values[gi] ?? 0;
                      const b = stacks[1]?.values[gi] ?? 0;
                      const gap = 2;
                      const w = pairWidth;
                      return (
                        <>
                          <path d={barPath(cx - gap / 2 - w, y(a), w, Math.max(0, y(0) - y(a)), 2.5)} fill={stacks[0].color} opacity={active != null && active !== gi ? 0.35 : 1} />
                          <path d={barPath(cx + gap / 2, y(b), w, Math.max(0, y(0) - y(b)), 2.5)} fill={stacks[1].color} opacity={active != null && active !== gi ? 0.35 : 1} />
                        </>
                      );
                    }
                    let acc = 0;
                    const segs = stacks
                      .map((st) => ({ st, v: st.values[gi] ?? 0 }))
                      .filter((s) => s.v > 0)
                      .sort((a, b) => (a.st.key === stacks[0].key ? -1 : b.st.key === stacks[0].key ? 1 : b.v - a.v));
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
                          fill={s.st.color}
                          opacity={active != null && active !== gi ? 0.35 : dim ? 0.62 : 0.95}
                        />
                      );
                    });
                  })()}
                </g>
              );
            })
          ) : (
            /* smooth stacked areas, lead series at the base */
            <g key={`area-${animKey}`}>
              {(() => {
                const ordered = [...stacks].sort((a, b) =>
                  a.key === leadKey ? -1 : b.key === leadKey ? 1 : 0);
                const cum = new Array(groups.length).fill(0);
                const layers: { key: string; color: string; top: { x: number; y: number }[]; base: { x: number; y: number }[] }[] = [];
                for (const st of ordered) {
                  const top = groups.map((_, gi) => {
                    cum[gi] += st.values[gi] ?? 0;
                    return { x: m.left + band * (gi + 0.5), y: y(cum[gi]) };
                  });
                  const base = groups.map((_, gi) => ({ x: m.left + band * (gi + 0.5), y: y(cum[gi] - (st.values[gi] ?? 0)) }));
                  layers.push({ key: st.key, color: st.color, top, base });
                }
                return layers.map((l) => {
                  const topD = smoothPath(l.top);
                  const baseBack = [...l.base].reverse();
                  const d = `${topD} L${baseBack[0]?.x ?? 0},${baseBack[0]?.y ?? y(0)} ${baseBack.slice(1).map((p) => `L${p.x},${p.y}`).join(" ")} Z`;
                  const isLead = l.key === leadKey;
                  return (
                    <g key={l.key}>
                      <path d={d} fill={l.color} opacity={isLead ? 0.22 : 0.13} style={{ transition: "opacity .15s" }} />
                      <path d={topD} fill="none" stroke={l.color} strokeWidth={isLead ? 1.75 : 1.25}
                        opacity={active == null ? 0.95 : 0.5} style={{ transition: "opacity .15s" }} />
                    </g>
                  );
                });
              })()}
            </g>
          )}

          {/* x labels */}
          {groups.map((g, gi) =>
            gi % labelEvery === 0 ? (
              <text
                key={`x-${g.key}`}
                x={m.left + band * (gi + 0.5)}
                y={height - 7}
                textAnchor="middle"
                fontSize="10.5"
                fill="var(--color-low)"
                fontFamily="var(--font-mono)"
              >
                {g.label}
              </text>
            ) : null,
          )}

          {/* crosshair */}
          {active != null && (
            <line
              x1={m.left + band * (active + 0.5)}
              x2={m.left + band * (active + 0.5)}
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
            onPointerMove={onMove}
            onPointerLeave={() => setHover(null)}
          />
        </svg>
      )}

      {/* tooltip */}
      {active != null && groups[active] && (
        <div
          className="tip absolute top-0"
          style={{
            left: tipLeft,
            transform: flip ? "translateX(calc(-100% - 12px))" : "translateX(12px)",
          }}
        >
          <div className="font-mono text-[11px] text-mid mb-1.5">{groups[active].label}</div>
          {mode === "compare" ? (
            <>
              {stacks[0] && (
                <TipRow color={stacks[0].color} label={stacks[0].label} value={stacks[0].values[active] ?? 0} fmt={valueFmt} />
              )}
              {stacks[1] && (
                <TipRow color={stacks[1].color} label={stacks[1].label} value={stacks[1].values[active] ?? 0} fmt={valueFmt} />
              )}
            </>
          ) : (
            <>
              {[...stacks]
                .map((st) => ({ st, v: st.values[active] ?? 0 }))
                .filter((s) => s.v > 0)
                .sort((a, b) => b.v - a.v)
                .map(({ st, v }) => (
                  <TipRow key={st.key} color={st.color} label={st.label} value={v} fmt={valueFmt} />
                ))}
              <div className="mt-1.5 pt-1.5 border-t border-line flex items-center justify-between gap-6">
                <span className="text-tiny font-mono text-low">Total</span>
                <span className="font-mono text-[11px] text-hi tabular">{valueFmt(totals[active] ?? 0)}</span>
              </div>
            </>
          )}
        </div>
      )}
    </div>
  );
}

function TipRow({
  color,
  label,
  value,
  fmt,
}: {
  color: string;
  label: string;
  value: number;
  fmt: (n: number) => string;
}) {
  return (
    <div className="flex items-center justify-between gap-6 leading-5">
      <span className="flex items-center gap-1.5 text-tiny font-mono text-mid">
        <i className="inline-block w-[7px] h-[7px] rounded-full" style={{ background: color }} />
        {label}
      </span>
      <span className="font-mono text-[11px] text-hi tabular">{fmt(value)}</span>
    </div>
  );
}

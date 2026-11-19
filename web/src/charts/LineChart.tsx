import { useMemo, useState } from "react";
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

/** Multi-line latency chart — model speed across the timeline. */
export function LineChart({ groups, lines, height = 150, valueFmt, ariaLabel }: Props) {
  const [wrapRef, width] = useMeasure<HTMLDivElement>();
  const [hover, setHover] = useState<number | null>(null);

  const m = { left: 46, right: 6, top: 10, bottom: 22 };
  const plotW = Math.max(0, width - m.left - m.right);
  const plotH = height - m.top - m.bottom;

  const flat = useMemo(
    () => lines.flatMap((l) => l.values.filter((v): v is number => v != null)),
    [lines],
  );
  const maxV = Math.max(...flat, 0);
  const yMax = maxV <= 0 ? 1 : Math.ceil(maxV * 1.15);

  const band = groups.length ? plotW / groups.length : plotW;
  const x = (i: number) => m.left + band * (i + 0.5);
  const y = (v: number) => m.top + plotH - (v / yMax) * plotH;

  const labelEvery = useMemo(() => {
    const n = groups.length;
    if (n <= 8) return 1;
    if (n <= 32) return 5;
    return Math.ceil(n / 7);
  }, [groups.length]);

  const tipLeft = hover != null && width > 0
    ? Math.min(Math.max(x(hover), 76), width - 76)
    : 0;
  const flip = tipLeft > width * 0.62;

  return (
    <div ref={wrapRef} className="relative select-none" style={{ height }}>
      {width > 0 && (
        <svg width={width} height={height} role="img" aria-label={ariaLabel}>
          {[0, 0.5, 1].map((f, i) => {
            const v = yMax * (1 - f);
            const yy = y(v);
            return (
              <g key={i}>
                <line x1={m.left} x2={width - m.right} y1={yy} y2={yy}
                  stroke={i === 0 ? "var(--color-line2)" : "var(--color-line)"} strokeWidth={1} />
                <text x={m.left - 8} y={yy + 3} textAnchor="end" fontSize="10.5" fill="var(--color-low)"
                  fontFamily="var(--font-mono)">{valueFmt(v)}</text>
              </g>
            );
          })}

          {lines.map((l) => {
            const pts = l.values
              .map((v, i) => (v == null ? null : { x: x(i), y: y(v) }))
              .filter((p): p is { x: number; y: number } => p != null);
            return (
              <g key={l.key}>
                <path d={smoothPath(pts)} fill="none" stroke={l.color} strokeWidth={1.75}
                  strokeLinecap="round" opacity={hover != null ? 0.45 : 0.95}
                  style={{ transition: "opacity .15s" }} />
              </g>
            );
          })}

          {hover != null && (
            <>
              <line x1={x(hover)} x2={x(hover)} y1={m.top} y2={m.top + plotH}
                stroke="var(--color-line2)" strokeWidth={1} />
              {lines.map((l) => {
                const v = l.values[hover];
                if (v == null) return null;
                return <circle key={l.key} cx={x(hover)} cy={y(v)} r={3} fill={l.color} />;
              })}
            </>
          )}

          {groups.map((g, i) =>
            i % labelEvery === 0 ? (
              <text key={g.key} x={x(i)} y={height - 6} textAnchor="middle" fontSize="10.5"
                fill="var(--color-low)" fontFamily="var(--font-mono)">{g.label}</text>
            ) : null,
          )}

          <rect x={m.left} y={m.top} width={plotW} height={plotH} fill="transparent"
            onPointerMove={(e) => {
              const rect = e.currentTarget.getBoundingClientRect();
              const idx = Math.floor((e.clientX - rect.left) / band);
              setHover(Math.max(0, Math.min(groups.length - 1, idx)));
            }}
            onPointerLeave={() => setHover(null)} />
        </svg>
      )}

      {hover != null && groups[hover] && (
        <div className="tip absolute top-0"
          style={{ left: tipLeft, transform: flip ? "translateX(calc(-100% - 12px))" : "translateX(12px)" }}>
          <div className="font-mono text-[11px] text-mid mb-1.5">{groups[hover].label}</div>
          {lines.map((l) => {
            const v = l.values[hover];
            return (
              <div key={l.key} className="flex items-center justify-between gap-6 leading-5">
                <span className="flex items-center gap-1.5 text-tiny font-mono text-mid">
                  <i className="inline-block w-[7px] h-[7px] rounded-full" style={{ background: l.color }} />
                  {l.label}
                </span>
                <span className="font-mono text-[11px] text-hi tabular">{v == null ? "N/A" : valueFmt(v)}</span>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

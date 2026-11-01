import { useId, useState, type ReactNode } from "react";
import type { PointerEvent } from "react";
import { useMeasure } from "../../lib/hooks";
import { fmtAxis } from "../../lib/format";

export interface SeriesPoint {
  t: string;
  v: number;
}

/** Local calendar day of an ISO stamp ("Sat Nov 1 2026"). */
const localDay = (iso: string) => new Date(iso).toDateString();

/**
 * Hand-rolled SVG area chart with hover crosshair and tooltip.
 * One primary series (filled) plus an optional secondary line (errors).
 * The x-axis marks local midnights when the window crosses days, so a
 * multi-day span reads instantly. Pass renderTip to replace the tooltip
 * card's contents (positioning, crosshair and hover tracking stay built in).
 */
export function AreaChart({
  points,
  secondary,
  height = 216,
  label,
  formatValue,
  primaryLabel = "requests",
  secondaryLabel,
  renderTip,
}: {
  points: SeriesPoint[];
  secondary?: SeriesPoint[];
  height?: number;
  /** What the chart shows, for screen readers (the number is the alt). */
  label: string;
  formatValue: (n: number) => string;
  primaryLabel?: string;
  secondaryLabel?: string;
  renderTip?: (p: SeriesPoint) => ReactNode;
}) {
  const { ref, width } = useMeasure<HTMLDivElement>();
  const [hover, setHover] = useState<number | null>(null);
  const gradId = useId();

  const padL = 38;
  const padR = 10;
  const padT = 12;
  const padB = 22;
  const innerW = Math.max(width - padL - padR, 0);
  const innerH = height - padT - padB;
  const n = points.length;

  const maxV =
    Math.max(...points.map((p) => p.v), ...(secondary?.map((p) => p.v) ?? [0]), 1) * 1.15;
  const spanMs = n > 1 ? +new Date(points[n - 1].t) - +new Date(points[0].t) : 0;
  const longSpan = spanMs > 36 * 3600_000;

  const x = (i: number) => padL + (n > 1 ? (innerW * i) / (n - 1) : 0);
  const y = (v: number) => padT + innerH * (1 - v / maxV);

  const line = (data: SeriesPoint[]) =>
    data.map((p, i) => `${i === 0 ? "M" : "L"}${x(i).toFixed(1)},${y(p.v).toFixed(1)}`).join(" ");
  const area = `${line(points)} L${x(n - 1).toFixed(1)},${(padT + innerH).toFixed(1)} L${x(0).toFixed(1)},${(padT + innerH).toFixed(1)} Z`;

  const onMove = (e: PointerEvent<SVGRectElement>) => {
    const rect = e.currentTarget.getBoundingClientRect();
    const px = e.clientX - rect.left;
    const i = Math.round(((px - padL) / (rect.width - padL - padR)) * (n - 1));
    setHover(Math.max(0, Math.min(n - 1, i)));
  };

  // Day boundaries: an index per local midnight the window crosses. Up to
  // eight get a faint line + weekday label; beyond that (30d views) the
  // fractional weekday+time labels carry the days instead.
  const midnightIdx: number[] = [];
  for (let i = 1; i < n; i++) {
    if (localDay(points[i - 1].t) !== localDay(points[i].t)) midnightIdx.push(i);
  }
  const showMidnights = midnightIdx.length > 0 && midnightIdx.length <= 8;

  const tickIdx = [0, Math.round((n - 1) / 3), Math.round((2 * (n - 1)) / 3), n - 1].filter(
    (v, i, a) => a.indexOf(v) === i,
  );
  // Fractional ticks step aside for midnight marks (>=44px apart).
  const ticks = showMidnights
    ? tickIdx.filter((i) => !midnightIdx.some((m) => Math.abs(x(m) - x(i)) < 44))
    : tickIdx;

  const tip = hover != null && points[hover] ? points[hover] : null;
  const tipX = hover != null ? x(hover) : 0;
  const tipLeft = Math.min(Math.max(tipX - 70, 0), Math.max(width - 156, 0));

  // Empty series: no axes, no division by zero — the caller adds context.
  if (n === 0) return <div ref={ref} className="w-full" style={{ height }} />;

  return (
    <div
      ref={ref}
      role="img"
      aria-label={label}
      className="relative w-full"
      style={{ height }}
    >
      {width > 0 && (
        <svg width={width} height={height} className="block" aria-hidden>
          <defs>
            <linearGradient id={gradId} x1="0" y1="0" x2="0" y2="1">
              <stop offset="0%" stopColor="var(--color-accent)" stopOpacity="0.16" />
              <stop offset="100%" stopColor="var(--color-accent)" stopOpacity="0" />
            </linearGradient>
          </defs>

          {[0, 0.5, 1].map((f) => {
            const gy = padT + innerH * (1 - f);
            return (
              <g key={f}>
                <line
                  x1={padL}
                  x2={width - padR}
                  y1={gy}
                  y2={gy}
                  stroke="var(--color-line)"
                  strokeWidth="1"
                />
                <text
                  x={padL - 8}
                  y={gy + 3}
                  textAnchor="end"
                  fontSize="10"
                  fill="var(--color-low)"
                  className="tnum font-mono"
                >
                  {f === 0 ? "0" : axisLabel(maxV * f)}
                </text>
              </g>
            );
          })}

          {/* Day boundaries: faint full-height line + weekday. */}
          {showMidnights &&
            midnightIdx.map((i) => (
              <g key={`mid${i}`}>
                <line
                  x1={x(i)}
                  x2={x(i)}
                  y1={padT}
                  y2={padT + innerH}
                  stroke="var(--color-line2)"
                  strokeWidth="1"
                  strokeDasharray="2 4"
                />
                <text
                  x={x(i)}
                  y={height - 6}
                  textAnchor="middle"
                  fontSize="10"
                  fill="var(--color-mid)"
                  className="font-mono"
                >
                  {new Date(points[i].t).toLocaleDateString("en-US", { weekday: "short" })}
                </text>
              </g>
            ))}

          {ticks.map((i) => (
            <text
              key={i}
              x={x(i)}
              y={height - 6}
              textAnchor={i === 0 ? "start" : i === n - 1 ? "end" : "middle"}
              fontSize="10"
              fill="var(--color-low)"
              className="font-mono"
            >
              {fmtAxis(points[i].t, longSpan)}
            </text>
          ))}

          <path d={area} fill={`url(#${gradId})`} />
          {secondary && (
            <path
              d={line(secondary)}
              fill="none"
              stroke="var(--color-err)"
              strokeWidth="1"
              opacity="0.75"
            />
          )}
          <path
            d={line(points)}
            fill="none"
            stroke="var(--color-accent)"
            strokeWidth="1.5"
            strokeLinejoin="round"
          />

          {hover != null && (
            <g>
              <line
                x1={x(hover)}
                x2={x(hover)}
                y1={padT}
                y2={padT + innerH}
                stroke="var(--color-line2)"
                strokeWidth="1"
              />
              {secondary?.[hover] && secondary[hover].v > 0 && (
                <circle cx={x(hover)} cy={y(secondary[hover].v)} r="3" fill="var(--color-err)" />
              )}
              <circle
                cx={x(hover)}
                cy={y(points[hover].v)}
                r="3.5"
                fill="var(--color-bg0)"
                stroke="var(--color-accent)"
                strokeWidth="2"
              />
            </g>
          )}

          <rect
            x={padL}
            y={padT}
            width={innerW}
            height={innerH}
            fill="transparent"
            onPointerMove={onMove}
            onPointerLeave={() => setHover(null)}
          />
        </svg>
      )}

      {tip &&
        (renderTip ? (
          <div
            className="pointer-events-none absolute top-1 whitespace-nowrap rounded-md border border-line2 bg-bg2 px-2.5 py-1.5"
            style={{ left: tipLeft }}
          >
            {renderTip(tip)}
          </div>
        ) : (
          <div
            className="pointer-events-none absolute top-1 w-[148px] rounded-md border border-line2 bg-bg2 px-2.5 py-2"
            style={{ left: tipLeft }}
          >
            <div className="font-mono text-[10.5px] text-low">{fmtAxis(tip.t, longSpan)}</div>
            <div className="mt-1 flex items-baseline justify-between gap-3">
              <span className="flex items-center gap-1.5 text-[11.5px] text-mid">
                <span className="size-1.5 rounded-full bg-accent" />
                {primaryLabel}
              </span>
              <span className="tnum font-mono text-[11.5px] text-hi">{formatValue(tip.v)}</span>
            </div>
            {secondaryLabel && secondary?.[hover!] != null && (
              <div className="mt-0.5 flex items-baseline justify-between gap-3">
                <span className="flex items-center gap-1.5 text-[11.5px] text-mid">
                  <span className="size-1.5 rounded-full bg-err" />
                  {secondaryLabel}
                </span>
                <span className="tnum font-mono text-[11.5px] text-hi">
                  {formatValue(secondary[hover!].v)}
                </span>
              </div>
            )}
          </div>
        ))}
    </div>
  );
}

function compact(n: number): string {
  if (n >= 1_000_000) return `${Math.round(n / 100_000) / 10}M`;
  if (n >= 1_000) return `${Math.round(n / 100) / 10}k`;
  return String(Math.round(n));
}

/** Axis ticks stay distinct on quiet charts: 0 / 0.6 / 1.2, not 0 / 1 / 1. */
function axisLabel(n: number): string {
  if (n >= 1000) return compact(n);
  if (n < 10) return n.toFixed(1);
  return String(Math.round(n));
}

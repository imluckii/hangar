import { useState, type ReactNode, type CSSProperties } from "react";
import type { PointerEvent } from "react";
import { useMeasure } from "../../lib/hooks";
import { timePositions } from "../../lib/chart";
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
  height: desktopHeight = 216,
  mobileHeight,
  label,
  formatValue,
  primaryLabel = "requests",
  secondaryLabel,
  renderTip,
  maxValue,
}: {
  points: SeriesPoint[];
  secondary?: SeriesPoint[];
  height?: number;
  mobileHeight?: number;
  /** What the chart shows, for screen readers (the number is the alt). */
  label: string;
  formatValue: (n: number) => string;
  primaryLabel?: string;
  secondaryLabel?: string;
  renderTip?: (p: SeriesPoint) => ReactNode;
  maxValue?: number;
}) {
  const { ref, width, height: measuredHeight } = useMeasure<HTMLDivElement>();
  const [hover, setHover] = useState<number | null>(null);
  const height = measuredHeight || mobileHeight || desktopHeight;
  const chartStyle = {
    "--chart-height": `${desktopHeight}px`,
    "--chart-mobile-height": `${mobileHeight ?? desktopHeight}px`,
  } as CSSProperties;

  const padL = 44;
  const padR = 10;
  const padT = 12;
  const padB = 22;
  const innerW = Math.max(width - padL - padR, 0);
  const innerH = height - padT - padB;
  const n = points.length;

  /*
    Y domain: padded around the data and snapped to a 1/2/5 step, so the
    series fills the plot and ticks read as round numbers (30 / 40 / 50,
    never max*1.15 / mid / 0). The floor clamps at zero — counts and
    percents have no business below it.
  */
  const vals = [
    ...points.map((p) => p.v),
    ...(secondary?.map((p) => p.v) ?? []),
  ];
  const rawLo = Math.min(...vals);
  const rawHi = Math.max(...vals);
  const range = rawHi - rawLo || Math.max(Math.abs(rawHi) * 0.2, 1);
  const step = niceStep(range / 2);
  const yLo =
    rawLo >= 0
      ? Math.max(0, Math.floor((rawLo - range * 0.05) / step) * step)
      : Math.floor((rawLo - range * 0.05) / step) * step;
  const yHi = Math.min(
    maxValue ?? Infinity,
    Math.ceil((rawHi + range * 0.05) / step) * step,
  );
  if (yHi <= yLo)
    return <div ref={ref} className="area-chart w-full" style={chartStyle} />;
  const yTicks = Array.from(
    { length: Math.round((yHi - yLo) / step) + 1 },
    (_, i) => yLo + i * step,
  );
  const spanMs =
    n > 1 ? +new Date(points[n - 1].t) - +new Date(points[0].t) : 0;
  const longSpan = spanMs > 36 * 3600_000;

  const positions = timePositions(points);
  const x = (i: number) => padL + innerW * (positions[i] ?? 0);
  const y = (v: number) => padT + innerH * (1 - (v - yLo) / (yHi - yLo));

  const line = (data: SeriesPoint[]) =>
    data
      .map(
        (p, i) =>
          `${i === 0 ? "M" : "L"}${x(i).toFixed(1)},${y(p.v).toFixed(1)}`,
      )
      .join(" ");
  const area = `${line(points)} L${x(n - 1).toFixed(1)},${(padT + innerH).toFixed(1)} L${x(0).toFixed(1)},${(padT + innerH).toFixed(1)} Z`;

  const onMove = (e: PointerEvent<SVGRectElement>) => {
    const rect = e.currentTarget.getBoundingClientRect();
    const px = e.clientX - rect.left;
    const target = (px - padL) / innerW;
    const nearest = positions.reduce(
      (best, pos, i) =>
        Math.abs(pos - target) < Math.abs(positions[best] - target) ? i : best,
      0,
    );
    setHover(nearest);
  };

  // Day boundaries: an index per local midnight the window crosses. Up to
  // eight get a faint line + weekday label; beyond that (30d views) the
  // fractional weekday+time labels carry the days instead.
  const midnightIdx: number[] = [];
  for (let i = 1; i < n; i++) {
    if (localDay(points[i - 1].t) !== localDay(points[i].t))
      midnightIdx.push(i);
  }
  const showMidnights = midnightIdx.length > 0 && midnightIdx.length <= 8;

  const tickIdx = [
    0,
    Math.round((n - 1) / 3),
    Math.round((2 * (n - 1)) / 3),
    n - 1,
  ].filter((v, i, a) => a.indexOf(v) === i);
  // Reserve space for weekday marks, then keep time labels apart even
  // when irregular sampling puts adjacent indices almost on top of each other.
  const candidates = showMidnights
    ? tickIdx.filter(
        (i) =>
          !midnightIdx.some(
            (m) => Math.abs(x(m) - x(i)) < (longSpan ? 80 : 44),
          ),
      )
    : tickIdx;
  const ticks = [...candidates]
    .reverse()
    .reduce<number[]>((kept, i) => {
      if (kept.every((next) => x(next) - x(i) >= (longSpan ? 104 : 64)))
        kept.push(i);
      return kept;
    }, [])
    .reverse();

  const tip = hover != null && points[hover] ? points[hover] : null;
  const tipX = hover != null ? x(hover) : 0;
  const tipLeft = Math.min(Math.max(tipX - 70, 0), Math.max(width - 156, 0));

  // Empty series: no axes, no division by zero — the caller adds context.
  if (n === 0)
    return <div ref={ref} className="area-chart w-full" style={chartStyle} />;

  return (
    <div
      ref={ref}
      role="img"
      aria-label={label}
      className="area-chart relative w-full"
      style={chartStyle}
    >
      {width > 0 && (
        <svg width={width} height={height} className="block" aria-hidden>
          {yTicks.map((v) => {
            const gy = y(v);
            return (
              <g key={v}>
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
                  fontSize="12"
                  fill="var(--color-low)"
                  className="tnum font-sans"
                >
                  {axisLabel(v)}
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
                  textAnchor={x(i) > width - 24 ? "end" : "middle"}
                  fontSize="12"
                  fill="var(--color-mid)"
                  className="font-sans"
                >
                  {new Date(points[i].t).toLocaleDateString("en-US", {
                    weekday: "short",
                  })}
                </text>
              </g>
            ))}

          {ticks.map((i) => (
            <text
              key={i}
              x={x(i)}
              y={height - 6}
              textAnchor={i === 0 ? "start" : i === n - 1 ? "end" : "middle"}
              fontSize="12"
              fill="var(--color-low)"
              className="font-sans"
            >
              {fmtAxis(points[i].t, longSpan)}
            </text>
          ))}

          {/* Flat area fill — one value, no gradient ramp. Quiet enough
              that the 1.5px line, not the wash, is the data. */}
          <path d={area} fill="var(--color-accent)" fillOpacity="0.06" />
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

          {n === 1 && (
            <circle
              cx={x(0)}
              cy={y(points[0].v)}
              r="3"
              fill="var(--color-accent)"
            />
          )}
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
                <circle
                  cx={x(hover)}
                  cy={y(secondary[hover].v)}
                  r="3"
                  fill="var(--color-err)"
                />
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
            className="pointer-events-none absolute top-1 whitespace-nowrap rounded-md border border-line2 bg-bg2 px-3 py-2"
            style={{ left: tipLeft }}
          >
            {renderTip(tip)}
          </div>
        ) : (
          <div
            className="pointer-events-none absolute top-1 w-[148px] rounded-md border border-line2 bg-bg2 px-3 py-2"
            style={{ left: tipLeft }}
          >
            <div className="text-fine text-low">{fmtAxis(tip.t, longSpan)}</div>
            <div className="mt-1 flex items-baseline justify-between gap-3">
              <span className="flex items-center gap-1.5 text-fine text-mid">
                <span className="size-1.5 rounded-full bg-accent" />
                {primaryLabel}
              </span>
              <span className="tnum text-fine text-hi">
                {formatValue(tip.v)}
              </span>
            </div>
            {secondaryLabel && secondary?.[hover!] != null && (
              <div className="mt-0.5 flex items-baseline justify-between gap-3">
                <span className="flex items-center gap-1.5 text-fine text-mid">
                  <span className="size-1.5 rounded-full bg-err" />
                  {secondaryLabel}
                </span>
                <span className="tnum text-fine text-hi">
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
  if (n < 10) return Number.isInteger(n) ? String(n) : n.toFixed(1);
  return String(Math.round(n));
}

/** 1/2/5 ladder so domain ticks land on round values (30 / 40 / 50). */
function niceStep(raw: number): number {
  const pow = 10 ** Math.floor(Math.log10(raw));
  const unit = raw / pow;
  return (unit <= 1 ? 1 : unit <= 2 ? 2 : unit <= 5 ? 5 : 10) * pow;
}

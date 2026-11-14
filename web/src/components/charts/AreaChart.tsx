import { useId, useState, type ReactNode, type CSSProperties } from "react";
import { useMeasure } from "../../lib/hooks";
import { fmtTok } from "../../lib/format";
export interface SeriesPoint {
  t: string;
  v: number;
}
const niceStep = (raw: number) => {
  const pow = 10 ** Math.floor(Math.log10(raw));
  const unit = raw / pow;
  return (unit <= 1 ? 1 : unit <= 2 ? 2 : unit <= 5 ? 5 : 10) * pow;
};
const stamp = (t: string) =>
  new Date(t).toLocaleString(undefined, {
    weekday: "short",
    day: "numeric",
    month: "short",
    hour: "numeric",
    minute: "2-digit",
  });
/** Monotone cubic interpolation keeps quiet curves inside the recorded values. */
function pathOf(points: Array<[number, number]>, smooth: boolean) {
  if (!points.length) return "";
  if (!smooth || points.length < 3)
    return points.map(([x, y], i) => `${i ? "L" : "M"}${x},${y}`).join(" ");
  const slopes = points
    .slice(1)
    .map(([x, y], i) => (y - points[i][1]) / (x - points[i][0] || 1));
  const tangents = points.map((_, i) =>
    i === 0
      ? slopes[0]
      : i === points.length - 1
        ? slopes.at(-1)!
        : slopes[i - 1] * slopes[i] <= 0
          ? 0
          : 2 / (1 / slopes[i - 1] + 1 / slopes[i]),
  );
  return points.slice(1).reduce((path, [x, y], i) => {
    const [px, py] = points[i],
      dx = (x - px) / 3;
    return `${path} C${px + dx},${py + tangents[i] * dx} ${x - dx},${y - tangents[i + 1] * dx} ${x},${y}`;
  }, `M${points[0][0]},${points[0][1]}`);
}
export function AreaChart({
  points,
  secondary,
  capacity,
  projection,
  height: desktopHeight = 224,
  mobileHeight = 144,
  label,
  formatValue,
  primaryLabel = "Requests",
  secondaryLabel,
  renderTip,
  maxValue,
  revealKey = "initial",
  smooth = true,
  formatAxis,
  allowNegative = false,
}: {
  points: SeriesPoint[];
  secondary?: SeriesPoint[];
  capacity?: SeriesPoint[];
  projection?: SeriesPoint[];
  height?: number;
  mobileHeight?: number;
  label: string;
  formatValue: (n: number) => string;
  primaryLabel?: string;
  secondaryLabel?: string;
  renderTip?: (p: SeriesPoint) => ReactNode;
  maxValue?: number;
  revealKey?: string;
  smooth?: boolean;
  formatAxis?: (n: number) => string;
  allowNegative?: boolean;
}) {
  const { ref, width, height: measuredHeight } = useMeasure<HTMLDivElement>();
  const height = measuredHeight || mobileHeight;
  const clip = useId().replace(/:/g, "");
  const [hover, setHover] = useState<{
    index: number;
    projected: boolean;
  } | null>(null);
  const chartStyle = {
    "--chart-height": `${desktopHeight}px`,
    "--chart-mobile-height": `${mobileHeight}px`,
  } as CSSProperties;
  const padR = 12,
    padT = 16,
    padB = 24,
    innerH = height - padT - padB;
  const all = [
    ...points,
    ...(secondary ?? []),
    ...(capacity ?? []),
    ...(projection ?? []),
  ].filter((p) => Number.isFinite(p.v) && Number.isFinite(Date.parse(p.t)));
  const rawHi = Math.max(0, ...all.map((p) => p.v), maxValue ?? 0),
    rawLo = allowNegative ? Math.min(0, ...all.map((p) => p.v)) : 0;
  const step = niceStep((rawHi - rawLo || 1) / 3),
    yHi = Math.max(step, Math.ceil(rawHi / step) * step),
    yLo = Math.floor(rawLo / step) * step;
  const ticks = Array.from(
    { length: Math.round((yHi - yLo) / step) + 1 },
    (_, i) => yLo + i * step,
  );
  const axisLabel = (v: number) =>
    formatAxis
      ? formatAxis(v)
      : Math.abs(v) < 10 && !Number.isInteger(v)
        ? v.toFixed(1)
        : fmtTok(v);
  // Reserve room for the formatted value, including large token counts.
  const padL = Math.max(44, ...ticks.map((v) => axisLabel(v).length * 7 + 12)),
    innerW = Math.max(0, width - padL - padR);
  const first = Date.parse(points[0]?.t ?? ""),
    recordedLast = Date.parse(points.at(-1)?.t ?? ""),
    projectedLast = Date.parse(projection?.at(-1)?.t ?? points.at(-1)?.t ?? ""),
    last = projection?.length
      ? recordedLast +
        Math.max(
          (projectedLast - recordedLast) * 1.15,
          (recordedLast - first) * 0.06,
        )
      : recordedLast;
  const span = last - first;
  const x = (t: string) =>
    padL + innerW * (span > 0 ? (Date.parse(t) - first) / span : 0.5);
  const y = (v: number) => padT + innerH * (1 - (v - yLo) / (yHi - yLo));
  const coords = (data: SeriesPoint[]) =>
    data.map((p) => [x(p.t), y(p.v)] as [number, number]);
  const line = pathOf(coords(points), smooth);
  const area = points.length
    ? `${line} L${x(points.at(-1)!.t)},${y(yLo)} L${x(points[0].t)},${y(yLo)} Z`
    : "";
  const selected = hover?.projected ? projection : points;
  const tip = hover && selected?.[hover.index];
  const tickTimes =
    span > 0
      ? Array.from(
          { length: width < 480 ? 3 : 5 },
          (_, i) => first + (span * i) / (width < 480 ? 2 : 4),
        )
      : [first];
  const tipRow = (name: string, value: number, color: string) => (
    <div
      key={name}
      className="mt-2 flex items-center justify-between gap-3 text-fine"
    >
      <span className="flex items-center gap-2 text-mid">
        <span className="size-2 rounded-full" style={{ background: color }} />
        {name}
      </span>
      <span className="tnum text-hi">{formatValue(value)}</span>
    </div>
  );
  const handleMove = (clientX: number) => {
    const box = ref.current?.getBoundingClientRect();
    if (!box || innerW <= 0) return;
    const time =
      first +
      Math.max(0, Math.min(1, (clientX - box.left - padL) / innerW)) * span;
    const projected =
      !!projection?.length && time > Date.parse(points.at(-1)!.t);
    const candidates = projected ? projection! : points;
    const index = candidates.reduce(
      (best, p, i) =>
        Math.abs(Date.parse(p.t) - time) <
        Math.abs(Date.parse(candidates[best].t) - time)
          ? i
          : best,
      0,
    );
    setHover({ index, projected });
  };
  return (
    <div
      ref={ref}
      role="group"
      aria-label={label}
      className="area-chart relative w-full"
      style={chartStyle}
    >
      {width > 0 && points.length > 0 && (
        <svg width={width} height={height} className="block" aria-hidden>
          <defs>
            <clipPath id={clip}>
              <rect
                key={revealKey}
                x={padL}
                y={0}
                width={innerW}
                height={height}
                className="chart-reveal"
                style={{ transformOrigin: `${padL}px 0` }}
              />
            </clipPath>
          </defs>
          {ticks.map((v) => (
            <g key={v}>
              <line
                x1={padL}
                x2={width - padR}
                y1={y(v)}
                y2={y(v)}
                stroke="var(--color-line)"
              />
              <text
                x={padL - 8}
                y={y(v) + 4}
                textAnchor="end"
                fontSize={12}
                fill="var(--color-low)"
                className="tnum"
              >
                {axisLabel(v)}
              </text>
            </g>
          ))}
          {tickTimes.map((at, i) => (
            <text
              key={at}
              x={
                padL +
                (span > 0 ? (innerW * i) / (tickTimes.length - 1) : innerW / 2)
              }
              y={height - 6}
              textAnchor={
                i === 0
                  ? "start"
                  : i === tickTimes.length - 1
                    ? "end"
                    : "middle"
              }
              fontSize={12}
              fill="var(--color-low)"
            >
              {new Date(at).toLocaleString(
                undefined,
                span > 36 * 3600000
                  ? { month: "short", day: "numeric" }
                  : { hour: "numeric", minute: "2-digit" },
              )}
            </text>
          ))}
          <g clipPath={`url(#${clip})`}>
            <path
              d={area}
              fill="var(--color-accent-wash)"
              className="chart-area"
            />
            {capacity && (
              <path
                d={pathOf(coords(capacity), false)}
                fill="none"
                stroke="var(--color-line2)"
                strokeWidth={1}
              />
            )}
            {secondary && (
              <path
                d={pathOf(coords(secondary), smooth)}
                fill="none"
                stroke="var(--color-err)"
                strokeWidth={1.5}
              />
            )}
            <path
              d={line}
              fill="none"
              stroke="var(--color-accent)"
              strokeWidth={1.75}
              strokeLinejoin="round"
              strokeLinecap="round"
            />
            {points.length === 1 && (
              <circle
                cx={x(points[0].t)}
                cy={y(points[0].v)}
                r={3}
                fill="var(--color-accent)"
              />
            )}
            {projection && (
              <path
                d={pathOf(coords(projection), false)}
                fill="none"
                stroke="var(--color-accent)"
                opacity={0.6}
                strokeWidth={1.5}
                strokeDasharray="6 4"
              />
            )}
            {projection?.at(-1)?.v === 0 && (
              <g>
                <circle
                  cx={x(projection.at(-1)!.t)}
                  cy={y(0)}
                  r={3}
                  fill="var(--color-bg0)"
                  stroke="var(--color-accent)"
                />
                <text
                  x={x(projection.at(-1)!.t) - 8}
                  y={y(0) - 8}
                  textAnchor="end"
                  fill="var(--color-mid)"
                  fontSize={12}
                >
                  empty ~
                  {new Date(projection.at(-1)!.t).toLocaleTimeString(
                    undefined,
                    { hour: "numeric", minute: "2-digit" },
                  )}
                </text>
              </g>
            )}
          </g>
          {tip && (
            <g>
              <line
                x1={x(tip.t)}
                x2={x(tip.t)}
                y1={padT}
                y2={padT + innerH}
                stroke="var(--color-line2)"
              />
              <circle
                cx={x(tip.t)}
                cy={y(tip.v)}
                r={3.5}
                fill="var(--color-bg0)"
                stroke="var(--color-accent)"
                strokeWidth={2}
              />
            </g>
          )}
          <rect
            x={padL}
            y={padT}
            width={innerW}
            height={innerH}
            fill="transparent"
            onPointerMove={(e) => handleMove(e.clientX)}
            onPointerDown={(e) => handleMove(e.clientX)}
            onPointerLeave={() => setHover(null)}
          />
        </svg>
      )}
      {points.length > 0 && (
        <button
          type="button"
          aria-label={`Explore ${label}; use left and right arrow keys`}
          className="sr-only focus:not-sr-only focus:absolute focus:bottom-6 focus:left-12 focus:rounded-md focus:bg-bg2 focus:p-2"
          onFocus={() => setHover({ index: 0, projected: false })}
          onBlur={() => setHover(null)}
          onKeyDown={(e) => {
            if (e.key === "ArrowLeft" || e.key === "ArrowRight") {
              e.preventDefault();
              setHover((h) => ({
                projected: false,
                index: Math.max(
                  0,
                  Math.min(
                    points.length - 1,
                    (h?.index ?? 0) + (e.key === "ArrowRight" ? 1 : -1),
                  ),
                ),
              }));
            }
            if (e.key === "Escape") setHover(null);
          }}
        >
          Explore chart
        </button>
      )}
      {tip && (
        <div
          className="chart-tooltip"
          style={{
            left: Math.min(
              Math.max(x(tip.t) - 102, 0),
              Math.max(0, width - 204),
            ),
          }}
        >
          {hover?.projected ? (
            <>
              <p className="text-caption font-medium">Projected</p>
              <p className="mt-2 text-fine text-mid">{stamp(tip.t)}</p>
              {tipRow("Remaining", tip.v, "var(--color-accent)")}
            </>
          ) : renderTip ? (
            renderTip(tip)
          ) : (
            <>
              <p className="text-caption font-medium">{stamp(tip.t)}</p>
              {tipRow(primaryLabel, tip.v, "var(--color-accent)")}
              {secondaryLabel &&
                secondary?.[hover!.index] &&
                tipRow(
                  secondaryLabel,
                  secondary[hover!.index].v,
                  "var(--color-err)",
                )}
              {capacity?.[hover!.index] && (
                <>
                  {tipRow(
                    "Capacity",
                    capacity[hover!.index].v,
                    "var(--color-line2)",
                  )}
                  <div className="mt-2 border-t border-line pt-2">
                    {tipRow(
                      "In use",
                      Math.max(0, capacity[hover!.index].v - tip.v),
                      "var(--color-mid)",
                    )}
                  </div>
                </>
              )}
            </>
          )}
        </div>
      )}
    </div>
  );
}

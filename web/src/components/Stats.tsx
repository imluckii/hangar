import type { ReactNode } from "react";
import { useTweenNumber } from "../lib/hooks";
import { fmtInt } from "../lib/format";
export function TweenNumber({
  value,
  format = fmtInt,
}: {
  value: number;
  format?: (n: number) => string;
}) {
  const number = useTweenNumber(value);
  return <span aria-label={format(value)}>{format(number)}</span>;
}
export function StatStrip({
  items,
}: {
  items: Array<{ value: ReactNode; label: string; detail: ReactNode }>;
}) {
  return (
    <dl className="stat-strip">
      {items.map((item) => (
        <div key={item.label} className="stat-cell">
          <dd className="text-stat font-medium tracking-tight tnum">
            {item.value}
          </dd>
          <dt className="mt-2 text-fine text-mid">{item.label}</dt>
          <dd className="mt-2 text-fine leading-5 text-low">{item.detail}</dd>
        </div>
      ))}
    </dl>
  );
}
export function ChartSkeleton({
  mobileHeight = 144,
  height = 224,
}: {
  mobileHeight?: number;
  height?: number;
}) {
  return (
    <div
      role="status"
      aria-label="Loading chart"
      className="area-chart flex flex-col justify-between rounded-md bg-bg2/40 p-4"
      style={
        {
          "--chart-height": `${height}px`,
          "--chart-mobile-height": `${mobileHeight}px`,
        } as React.CSSProperties
      }
    >
      <span className="h-px bg-line" />
      <span className="h-px bg-line" />
      <span className="h-px bg-line" />
    </div>
  );
}

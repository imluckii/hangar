import type { ReactNode } from "react";
import { cn } from "../../lib/cn";

export function HBars({
  rows,
  formatValue,
}: {
  rows: Array<{ label: ReactNode; value: number; color?: string }>;
  formatValue: (n: number) => string;
}) {
  const max = Math.max(...rows.map((r) => r.value), 1);
  return (
    <div className="flex flex-col gap-3">
      {rows.map((row, i) => (
        <div
          key={i}
          className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 gap-y-1.5 sm:grid-cols-[150px_1fr_64px] sm:gap-y-0"
        >
          <div className="min-w-0 truncate text-caption text-mid sm:order-1">
            {row.label}
          </div>
          <div className="tnum text-caption text-hi sm:order-3 sm:text-right">
            {formatValue(row.value)}
          </div>
          <div className="col-span-2 h-2 overflow-hidden rounded-full bg-bg3 sm:order-2 sm:col-span-1">
            <div
              className={cn("h-full rounded-full", row.color ?? "bg-accent/80")}
              style={{ width: `${(row.value / max) * 100}%` }}
            />
          </div>
        </div>
      ))}
    </div>
  );
}

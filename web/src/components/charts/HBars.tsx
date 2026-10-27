import type { ReactNode } from "react";
import { motion, useReducedMotion } from "framer-motion";
import { cn } from "../../lib/cn";

export function HBars({
  rows,
  labelWidth = "150px",
  formatValue,
}: {
  rows: Array<{ label: ReactNode; value: number; color?: string }>;
  labelWidth?: string;
  formatValue: (n: number) => string;
}) {
  const reduced = useReducedMotion();
  const max = Math.max(...rows.map((r) => r.value), 1);
  return (
    <div className="flex flex-col gap-3.5">
      {rows.map((row, i) => (
        <div
          key={i}
          className="grid items-center gap-3"
          style={{ gridTemplateColumns: `${labelWidth} 1fr 64px` }}
        >
          <div className="truncate text-[12.5px] text-mid">{row.label}</div>
          <div className="h-2 overflow-hidden rounded-full bg-bg3">
            <motion.div
              className={cn("h-full rounded-full", row.color ?? "bg-accent/80")}
              initial={{ width: 0 }}
              animate={{ width: `${(row.value / max) * 100}%` }}
              transition={{
                duration: reduced ? 0 : 0.55,
                delay: reduced ? 0 : i * 0.05,
                ease: [0.22, 1, 0.36, 1],
              }}
            />
          </div>
          <div className="tnum text-right text-[12.5px] text-hi">{formatValue(row.value)}</div>
        </div>
      ))}
    </div>
  );
}

import { motion, useReducedMotion } from "framer-motion";
import type { QuotaWindow } from "../../api/types";
import { relTime } from "../../lib/format";
import { cn } from "../../lib/cn";

export function quotaTone(pct: number): string {
  if (pct >= 90) return "bg-err";
  if (pct >= 70) return "bg-warn";
  return "bg-ok";
}

export function WindowBar({
  pct,
  delay = 0,
  className,
}: {
  pct: number;
  delay?: number;
  className?: string;
}) {
  const reduced = useReducedMotion();
  return (
    <div className={cn("h-1.5 overflow-hidden rounded-full bg-bg3", className)}>
      <motion.div
        className={cn("h-full rounded-full", quotaTone(pct))}
        initial={{ width: 0 }}
        animate={{ width: `${Math.min(pct, 100)}%` }}
        transition={{ duration: reduced ? 0 : 0.5, delay: reduced ? 0 : delay, ease: [0.22, 1, 0.36, 1] }}
      />
    </div>
  );
}

/** A labeled quota cell: "5h · resets in 42m" over the bar and percent. */
export function WindowCell({
  name,
  window,
  delay = 0,
}: {
  name: string;
  window: QuotaWindow;
  delay?: number;
}) {
  return (
    <div>
      <div className="mb-1.5 flex items-baseline justify-between gap-2">
        <span className="text-[11.5px] text-low">
          {name}
          <span className="ml-1.5 text-low/80">{relTime(window.resetsAt)}</span>
        </span>
        <span className="tnum text-[11.5px] text-mid">{Math.round(window.usedPct)}%</span>
      </div>
      <WindowBar pct={window.usedPct} delay={delay} />
    </div>
  );
}

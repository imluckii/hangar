import type { ReactNode } from "react";
import { motion, type Variants } from "framer-motion";
import { cn } from "../lib/cn";

/** Route-level wrapper: the page crossfade. Keep durations in the 150-250ms band. */
export function Page({ children }: { children: ReactNode }) {
  return (
    <motion.main
      initial={{ opacity: 0, y: 10 }}
      animate={{ opacity: 1, y: 0 }}
      exit={{ opacity: 0, y: -6 }}
      transition={{ duration: 0.2, ease: [0.22, 1, 0.36, 1] }}
    >
      {children}
    </motion.main>
  );
}

/** One pulse block. Compose these into page-shaped loading states. */
export function Skeleton({ className }: { className?: string }) {
  return <div className={cn("animate-pulse rounded-md bg-bg2/60", className)} aria-hidden />;
}

const container: Variants = {
  hidden: {},
  show: { transition: { staggerChildren: 0.05 } },
};
const item: Variants = {
  hidden: { opacity: 0, y: 8 },
  show: { opacity: 1, y: 0, transition: { duration: 0.2, ease: [0.22, 1, 0.36, 1] } },
};

/**
 * Staggered card entrance: children pop in 50ms apart, once, on mount.
 * Wrap a grid of cards; each direct child should be a motion element
 * using `variants={staggerItem}`.
 */
export const staggerContainer = container;
export const staggerItem = item;

/** Generic loading page: N gently-pulsing panel rows. */
export function PageLoading({ rows = 3 }: { rows?: number }) {
  return (
    <div className="flex flex-col gap-4" aria-busy="true" aria-label="Loading">
      {Array.from({ length: rows }).map((_, i) => (
        <div
          key={i}
          className="h-20 animate-pulse rounded-lg border border-line bg-bg1"
          style={{ animationDelay: `${i * 120}ms` }}
        />
      ))}
    </div>
  );
}

/** Stat-tile grid skeleton (dashboard/usage totals). */
export function StatsSkeleton({ count = 4 }: { count?: number }) {
  return (
    <div
      className="grid grid-cols-2 gap-3 sm:gap-4 xl:grid-cols-4"
      aria-busy="true"
      aria-label="Loading"
    >
      {Array.from({ length: count }).map((_, i) => (
        <div
          key={i}
          className="h-[104px] animate-pulse rounded-lg border border-line bg-bg1 sm:h-[116px]"
          style={{ animationDelay: `${i * 120}ms` }}
        />
      ))}
    </div>
  );
}

/** One account/key-style card skeleton. */
export function CardSkeleton() {
  return (
    <div className="flex animate-pulse flex-col gap-4 rounded-lg border border-line bg-bg1 p-4 sm:p-5">
      <div className="flex items-start justify-between gap-3">
        <div className="w-1/2 space-y-2">
          <div className="h-3.5 w-3/5 rounded bg-bg2/70" />
          <div className="h-2.5 w-2/5 rounded bg-bg2/50" />
        </div>
        <div className="h-5 w-16 rounded-full bg-bg2/50" />
      </div>
      <div className="grid grid-cols-2 gap-3 border-t border-line pt-4 sm:grid-cols-4">
        {Array.from({ length: 4 }).map((_, i) => (
          <div key={i} className="space-y-2">
            <div className="h-2 w-3/5 rounded bg-bg2/40" />
            <div className="h-3 w-4/5 rounded bg-bg2/60" />
          </div>
        ))}
      </div>
    </div>
  );
}

/** Row-list skeleton (tables, live feed backlog). */
export function RowsSkeleton({ rows = 5 }: { rows?: number }) {
  return (
    <div className="overflow-hidden rounded-lg border border-line bg-bg1" aria-busy="true" aria-label="Loading">
      {Array.from({ length: rows }).map((_, i) => (
        <div
          key={i}
          className="flex items-center gap-4 border-b border-line px-4 py-3.5 last:border-0 sm:px-5"
        >
          <div
            className="h-3 animate-pulse rounded bg-bg2/60"
            style={{ width: `${34 + ((i * 13) % 22)}%`, animationDelay: `${i * 110}ms` }}
          />
          <div className="ml-auto h-3 w-14 animate-pulse rounded bg-bg2/40" />
        </div>
      ))}
    </div>
  );
}

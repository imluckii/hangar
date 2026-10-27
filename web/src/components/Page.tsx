import type { ReactNode } from "react";
import { motion } from "framer-motion";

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

import type { ReactNode } from "react";
import { cn } from "../lib/cn";

/** Route-level wrapper. No entrance animation — the page is just there. */
export function Page({ children }: { children: ReactNode }) {
  return <main>{children}</main>;
}

/** One loading block. Static by design: shape says "loading", nothing loops. */
export function Skeleton({ className }: { className?: string }) {
  return <div className={cn("rounded-md bg-bg2/60", className)} aria-hidden />;
}

/** Generic loading page: N panel rows. */
export function PageLoading({ rows = 3 }: { rows?: number }) {
  return (
    <div className="flex flex-col gap-3" aria-busy="true" aria-label="Loading">
      {Array.from({ length: rows }).map((_, i) => (
        <div key={i} className="h-20 rounded-lg border border-line bg-bg1" />
      ))}
    </div>
  );
}

/** One account/key-style card skeleton. */
export function CardSkeleton() {
  return (
    <div className="flex flex-col gap-4 rounded-lg border border-line bg-bg1 p-4 md:p-5">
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
    <div
      className="overflow-hidden rounded-lg border border-line bg-bg1"
      aria-busy="true"
      aria-label="Loading"
    >
      {Array.from({ length: rows }).map((_, i) => (
        <div
          key={i}
          className="flex items-center gap-4 border-b border-line px-4 py-3 last:border-0 md:px-5"
        >
          <div
            className="h-3 rounded bg-bg2/60"
            style={{ width: `${34 + ((i * 13) % 22)}%` }}
          />
          <div className="ml-auto h-3 w-14 rounded bg-bg2/40" />
        </div>
      ))}
    </div>
  );
}

export function PageError({
  title,
  message,
  onRetry,
}: {
  title: string;
  message: string;
  onRetry: () => void;
}) {
  return (
    <div>
      <h1 className="mb-4 text-title font-medium">{title}</h1>
      <LoadError message={message} onRetry={onRetry} />
    </div>
  );
}
export function LoadError({
  message,
  onRetry,
}: {
  message: string;
  onRetry: () => void;
}) {
  return (
    <div className="error-note" role="alert">
      <p className="text-small break-words">{message}</p>
      <button
        type="button"
        onClick={onRetry}
        className="mt-2 min-h-11 cursor-pointer text-small font-medium text-accent"
      >
        Try again
      </button>
    </div>
  );
}

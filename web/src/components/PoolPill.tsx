import { useEffect, useState } from "react";
import { api } from "../api/client";
import type { Summary } from "../api/types";
import { useInterval } from "../lib/hooks";
import { cn } from "../lib/cn";
export function PoolPill({
  className,
  compact = false,
}: {
  className?: string;
  compact?: boolean;
}) {
  const [data, setData] = useState<Summary | null>(null);
  const [failed, setFailed] = useState(false);
  const load = () =>
    api
      .summary()
      .then((d) => {
        setData(d);
        setFailed(false);
      })
      .catch(() => setFailed(true));
  useEffect(() => {
    void load();
  }, []);
  useInterval(() => void load(), 12000);
  return (
    <span
      className={cn(
        "flex min-h-11 min-w-0 items-center justify-center gap-2 text-caption text-mid",
        className,
      )}
      title={
        failed
          ? "Couldn’t refresh pool status. Open Dashboard and retry."
          : data
            ? `${data.pool.activeAccounts} of ${data.pool.totalAccounts} accounts can serve`
            : "Checking pool"
      }
    >
      <span
        className={cn(
          "size-2 shrink-0 rounded-full",
          failed ? "bg-warn" : data?.pool.activeAccounts ? "bg-ok" : "bg-low",
          data && data.requestsPerMinute > 0 && !failed ? "live-dot" : "",
        )}
      />
      <span className="truncate">
        {failed
          ? compact
            ? "?"
            : "Status unavailable"
          : data
            ? `${data.pool.activeAccounts}/${data.pool.totalAccounts}${compact ? "" : " serving"}`
            : compact
              ? "…"
              : "Checking pool"}
      </span>
    </span>
  );
}

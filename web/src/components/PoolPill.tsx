import { useEffect, useState } from "react";
import { api } from "../api/client";
import type { Summary } from "../api/types";
import { useInterval } from "../lib/hooks";
import { cn } from "../lib/cn";
export function PoolPill({ className }: { className?: string }) {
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
        "flex min-w-0 items-center gap-2 text-caption text-mid",
        className,
      )}
      title={
        failed
          ? "Couldn’t refresh pool status. Open Dashboard and retry."
          : undefined
      }
    >
      <span
        className={cn(
          "size-2 shrink-0 rounded-full",
          failed ? "bg-warn" : data?.pool.activeAccounts ? "bg-ok" : "bg-low",
        )}
      />
      <span className="truncate">
        {failed
          ? "Status unavailable"
          : data
            ? `${data.pool.activeAccounts} serving`
            : "Checking pool"}
      </span>
    </span>
  );
}

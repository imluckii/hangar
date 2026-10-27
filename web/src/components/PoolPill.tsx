import { useEffect, useState } from "react";
import { api } from "../api/client";
import type { Summary } from "../api/types";
import { Ticker } from "./Ticker";
import { useInterval } from "../lib/hooks";

/** Global pool pulse for the topbar: dot + "N up" + exceptions, and rpm. */
export function PoolPill() {
  const [s, setS] = useState<Summary | null>(null);

  useEffect(() => {
    let alive = true;
    api.summary().then((d) => alive && setS(d));
    return () => {
      alive = false;
    };
  }, []);
  useInterval(() => {
    api.summary().then(setS).catch(() => {});
  }, 12_000);

  if (!s) return null;
  const p = s.pool;
  const tone = p.errorAccounts > 0 ? "bg-err" : p.cooldownAccounts > 0 ? "bg-warn" : "bg-ok";
  const exceptions: string[] = [];
  if (p.cooldownAccounts) exceptions.push(`${p.cooldownAccounts} cooldown`);
  if (p.pausedAccounts) exceptions.push(`${p.pausedAccounts} paused`);
  if (p.errorAccounts) exceptions.push(`${p.errorAccounts} error`);

  return (
    <div className="flex items-center gap-4">
      <div className="flex h-7 items-center gap-2 rounded-full border border-line bg-bg1 px-3">
        <span className={`size-1.5 rounded-full ${tone}`} />
        <span className="tnum text-[12px] text-hi">{p.activeAccounts} up</span>
        {exceptions.length > 0 && (
          <span className="text-[12px] text-low">{exceptions.join(" · ")}</span>
        )}
      </div>
      <span className="tnum hidden text-[12px] text-mid sm:inline">
        <Ticker value={s.requestsPerMinute} /> rpm
      </span>
    </div>
  );
}

export function Clock() {
  const [now, setNow] = useState(() => new Date());
  useInterval(() => setNow(new Date()), 1000);
  const p = (n: number) => String(n).padStart(2, "0");
  return (
    <span className="tnum font-mono text-[12px] text-low">
      {p(now.getHours())}:{p(now.getMinutes())}:{p(now.getSeconds())}
    </span>
  );
}

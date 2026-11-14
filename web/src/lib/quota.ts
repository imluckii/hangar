import type { Account, QuotaAccount, QuotaPoint, RateLimits } from "../api/types";

/** Use the freshest capture; persisted history survives a process restart. */
export function accountLimits(account: Account, history?: QuotaAccount): RateLimits | null {
  if (!history || (account.limits && Date.parse(account.limits.capturedAt) >= Date.parse(history.t)))
    return account.limits;
  const window = (used: number, seconds: number) => used < 0 ? null : {
    percentUsed: used,
    windowSeconds: 0,
    resetsInSeconds: seconds,
  };
  return {
    capturedAt: history.t,
    primary: window(history.primaryUsed, history.primaryResetsS),
    secondary: window(history.secondaryUsed, history.secondaryResetsS),
  };
}

/** A reset that's passed isn't proof of replenishment; await a new capture. */
export function nextReset(limits: Array<RateLimits | null>, now: number): number | null {
  const times = limits.flatMap((limit) => limit ? [limit.primary, limit.secondary].flatMap((w) => {
    const at = w && w.resetsInSeconds > 0 ? Date.parse(limit.capturedAt) + w.resetsInSeconds * 1000 : NaN;
    return Number.isFinite(at) && at > now ? [at] : [];
  }) : []);
  return times.length ? Math.min(...times) : null;
}

/** Collapse simultaneous captures to their final pool state; exclude absent windows. */
export function quotaPoints(series: QuotaPoint[]): QuotaPoint[] {
  const points = new Map<number, QuotaPoint>();
  for (const point of series) {
    const at = Date.parse(point.t);
    if (Number.isFinite(at) && point.totalPct > 0 && Number.isFinite(point.remainingPct))
      points.set(at, point);
  }
  return [...points.entries()].sort(([a], [b]) => a - b).map(([, point]) => point);
}

/** Capacity changes aren't consumption; don't turn account arrivals into drain. */
export function quotaDrain(points: QuotaPoint[]): Array<{ t: string; v: number }> {
  return points.flatMap((point, i) => {
    const previous = points[i - 1];
    const hours = previous ? (Date.parse(point.t) - Date.parse(previous.t)) / 3600000 : 0;
    return previous && previous.totalPct === point.totalPct && hours > 0
      ? [{ t: point.t, v: (previous.remainingPct - point.remainingPct) / hours }]
      : [];
  });
}

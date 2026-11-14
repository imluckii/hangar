import type {
  Account,
  QuotaAccount,
  QuotaPoint,
  RateLimits,
} from "../api/types";

/** Use the freshest capture; persisted history survives a process restart. */
export function accountLimits(
  account: Account,
  history?: QuotaAccount,
): RateLimits | null {
  if (
    !history ||
    (account.limits &&
      Date.parse(account.limits.capturedAt) >= Date.parse(history.t))
  )
    return account.limits;
  const window = (used: number, seconds: number) =>
    used < 0
      ? null
      : {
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
export function nextReset(
  limits: Array<RateLimits | null>,
  now: number,
): number | null {
  const times = limits.flatMap((limit) =>
    limit
      ? [limit.primary, limit.secondary].flatMap((w) => {
          const at =
            w && w.resetsInSeconds > 0
              ? Date.parse(limit.capturedAt) + w.resetsInSeconds * 1000
              : NaN;
          return Number.isFinite(at) && at > now ? [at] : [];
        })
      : [],
  );
  return times.length ? Math.min(...times) : null;
}

/** Collapse simultaneous captures to their final pool state; exclude absent windows. */
export function quotaPoints(series: QuotaPoint[]): QuotaPoint[] {
  const points = new Map<number, QuotaPoint>();
  for (const point of series) {
    const at = Date.parse(point.t);
    if (
      Number.isFinite(at) &&
      point.totalPct > 0 &&
      Number.isFinite(point.remainingPct)
    )
      points.set(at, point);
  }
  return [...points.entries()]
    .sort(([a], [b]) => a - b)
    .map(([, point]) => point);
}

/** Capacity changes aren't consumption; don't turn account arrivals into drain. */
export function quotaDrain(
  points: QuotaPoint[],
): Array<{ t: string; v: number }> {
  return points.flatMap((point, i) => {
    const previous = points[i - 1];
    const hours = previous
      ? (Date.parse(point.t) - Date.parse(previous.t)) / 3600000
      : 0;
    return previous && previous.totalPct === point.totalPct && hours > 0
      ? [
          {
            t: point.t,
            v: (previous.remainingPct - point.remainingPct) / hours,
          },
        ]
      : [];
  });
}

/** Fit the latest stable-capacity segment, rather than averaging noisy per-capture rates. */
export function quotaTrend(points: QuotaPoint[], range: "6h" | "24h" | "7d") {
  const last = points.at(-1);
  if (!last) return { drain: null, samples: 0 };
  const horizon = (range === "6h" ? 3 : range === "24h" ? 12 : 84) * 3600000;
  let start = points.length - 1;
  while (
    start > 0 &&
    points[start - 1].totalPct === last.totalPct &&
    Date.parse(points[start - 1].t) >= Date.parse(last.t) - horizon
  )
    start--;
  const recent = points.slice(start);
  if (quotaDrain(recent).length < 2)
    return { drain: null, samples: recent.length };
  const t0 = Date.parse(recent[0].t);
  const n = recent.length;
  let sx = 0,
    sy = 0,
    sxx = 0,
    sxy = 0;
  for (const p of recent) {
    const x = (Date.parse(p.t) - t0) / 3600000;
    sx += x;
    sy += p.remainingPct;
    sxx += x * x;
    sxy += x * p.remainingPct;
  }
  const den = n * sxx - sx * sx;
  return { drain: den > 0 ? -(n * sxy - sx * sy) / den : null, samples: n };
}
export function quotaProjection(
  points: QuotaPoint[],
  range: "6h" | "24h" | "7d",
  now: number,
  resetAt: number | null = null,
) {
  const { drain, samples } = quotaTrend(points, range),
    last = points.at(-1);
  if (
    !last ||
    range === "7d" ||
    samples < 8 ||
    drain === null ||
    drain <= 0.1 ||
    now - Date.parse(last.t) > 30 * 60000
  )
    return undefined;
  const hours = Math.min(
    12,
    last.remainingPct / drain,
    resetAt ? (resetAt - Date.parse(last.t)) / 3600000 : 12,
  );
  const recordedSpan = Date.parse(last.t) - Date.parse(points[0].t);
  // A near reset can truncate the forecast to an unreadable dash; the reset
  // countdown still explains the horizon without promising a visible line.
  if (hours <= 0 || hours * 3600000 < recordedSpan * 0.05) return undefined;
  return [
    { t: last.t, v: last.remainingPct },
    {
      t: new Date(Date.parse(last.t) + hours * 3600000).toISOString(),
      v: Math.max(0, last.remainingPct - drain * hours),
    },
  ];
}

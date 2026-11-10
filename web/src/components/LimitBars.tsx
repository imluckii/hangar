import type { CSSProperties } from "react";
import type { LimitWindow, RateLimits } from "../api/types";
import { fmtPct, relTime } from "../lib/format";

/** 18000 -> "5h", 604800 -> "7d", 5400 -> "1h 30m" */
function windowLen(seconds: number): string {
  const d = Math.floor(seconds / 86400);
  const h = Math.floor((seconds % 86400) / 3600);
  const m = Math.round((seconds % 3600) / 60);
  if (d > 0) return h > 0 ? `${d}d ${h}h` : `${d}d`;
  if (h > 0) return m > 0 ? `${h}h ${m}m` : `${h}h`;
  return `${m}m`;
}

/**
 * Plain-words window name. The upstream's primary window is the ~5h
 * rolling one, secondary the weekly cap; when the length header was
 * absent we still say the conventional name instead of a bare "window".
 */
function windowName(w: LimitWindow, kind: "primary" | "secondary"): string {
  if (w.windowSeconds >= 6 * 86400 && w.windowSeconds <= 8 * 86400)
    return "Weekly window";
  if (w.windowSeconds > 0) return `${windowLen(w.windowSeconds)} window`;
  return kind === "primary" ? "5h window" : "Weekly window";
}

/**
 * The fill drifts from the calm accent toward the alarm red as the window
 * fills: untouched up to ~70%, fully red at 100%. One continuous shift,
 * no discrete color steps.
 */
function fillStyle(pct: number): CSSProperties {
  const t = Math.min(Math.max((pct - 70) / 30, 0), 1);
  return {
    background: `color-mix(in oklab, var(--color-accent), var(--color-err) ${(t * 100).toFixed(1)}%)`,
  };
}

function clampPct(w: LimitWindow): number {
  return Math.min(Math.max(w.percentUsed, 0), 100);
}

/** When this window opens again, as an ISO instant ("just past capture"). */
function resetISO(w: LimitWindow, capturedAt: string): string | null {
  if (w.resetsInSeconds <= 0 || !capturedAt) return null;
  const at = new Date(capturedAt).getTime() + w.resetsInSeconds * 1000;
  return Number.isFinite(at) ? new Date(at).toISOString() : null;
}

/** One window: name + percent line, thin bar, live resets countdown. */
function LimitBar({
  w,
  kind,
  capturedAt,
  now,
}: {
  w: LimitWindow;
  kind: "primary" | "secondary";
  capturedAt: string;
  now: number;
}) {
  const pct = clampPct(w);
  const reset = resetISO(w, capturedAt);
  const name = windowName(w, kind);
  const title = reset
    ? `${fmtPct(pct)} of the ${name.toLowerCase()} used, resets ${relTime(reset, now)}`
    : `${fmtPct(pct)} of the ${name.toLowerCase()} used`;
  return (
    <div title={title}>
      <div className="flex items-baseline justify-between gap-3">
        <span className="text-fine text-low">{name}</span>
        <span className="tnum text-fine text-mid">{fmtPct(pct, 0)}</span>
      </div>
      <div className="mt-2 flex items-center gap-2">
        <div className="h-[3px] min-w-0 flex-1 overflow-hidden rounded-full bg-bg3">
          <div
            className="h-full rounded-full"
            style={{ width: `${pct}%`, ...fillStyle(pct) }}
          />
        </div>
        {reset && (
          <span className="tnum max-w-[65%] text-right text-caption text-low">
            {Date.parse(reset) <= now
              ? "Reset passed; awaiting a request"
              : `Resets ${relTime(reset, now)}`}
          </span>
        )}
      </div>
    </div>
  );
}

/**
 * The full limit readout for an account card: one slim strip per window
 * the upstream reported. Without any capture it says so quietly — never a
 * broken chart.
 */
export function LimitBars({
  limits,
  now,
}: {
  limits: RateLimits | null | undefined;
  now: number;
}) {
  if (!limits || (!limits.primary && !limits.secondary)) {
    return (
      <p className="text-fine text-low">
        No quota reading yet. Updates when a served request reports it.
      </p>
    );
  }
  return (
    <div className="flex flex-col gap-3">
      {limits.primary && (
        <LimitBar
          w={limits.primary}
          kind="primary"
          capturedAt={limits.capturedAt}
          now={now}
        />
      )}
      {limits.secondary && (
        <LimitBar
          w={limits.secondary}
          kind="secondary"
          capturedAt={limits.capturedAt}
          now={now}
        />
      )}
    </div>
  );
}

/** Discrete fill tone by used percent: green ok, amber warn, red err. */
export function usedTone(pct: number): string {
  const u = Math.min(Math.max(pct, 0), 100);
  if (u >= 90) return "var(--color-err)";
  if (u >= 70) return "var(--color-warn)";
  return "var(--color-ok)";
}

/**
 * Segmented progress bar for the quota cards: fixed block count whose
 * filled count tracks the window fill, threshold-colored. The discrete
 * sibling of the continuous bars above.
 */
export function SegmentedBar({
  used,
  segments = 10,
  height = 5,
  label,
}: {
  /** Window fill percent (0-100). */
  used: number;
  segments?: number;
  height?: number;
  label?: string;
}) {
  const pct = Math.min(Math.max(used, 0), 100);
  const filled = Math.round((pct / 100) * segments);
  return (
    <div
      role="progressbar"
      aria-label={label}
      aria-valuenow={Math.round(pct)}
      aria-valuemin={0}
      aria-valuemax={100}
      className="flex w-full gap-px"
      style={{ height }}
    >
      {Array.from({ length: segments }, (_, i) => (
        <span
          key={i}
          className="h-full min-w-0 flex-1 rounded-xs"
          style={{
            background: i < filled ? usedTone(pct) : "var(--color-bg3)",
          }}
        />
      ))}
    </div>
  );
}

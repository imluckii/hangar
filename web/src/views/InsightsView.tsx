import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { api } from "../api/client";
import type { Account, ForecastWindow, InsightsReply } from "../api/types";
import { rangeKey, resolveWindow, type Range, type RangePresentation } from "../lib/ranges";
import { normalizeInsights, type TrackingDepth } from "../lib/insights";
import { Failed, Notice, Skeleton } from "../components/ui";
import { overlayOpen, useOverlayInterval } from "../charts/overlay";
import { FALLBACK_RANGE, failureNote, isMonth, isTimeout } from "../resilience";
import { StreamSection } from "./insights/StreamSection";
import { ToolsSection } from "./insights/ToolsSection";
import { PlansSection } from "./insights/PlansSection";

/**
 * Insights — the deeper read of the same window Usage shows: how smoothly
 * each model streamed, what its tools were used for, and what the plan
 * limits have been doing. Everything comes from one insights reply scoped to
 * the selected range (plan limits always cover the last 30 days).
 *
 * The reply is a store scan with percentiles, so it is read when this view is
 * first shown, on a range change, on focus, and on a calm interval — and
 * only while the view is on screen. Nothing is polled for a hidden tab.
 *
 * The scan has an engine budget a busy month can overrun. When it does the
 * view reads the last 7 days instead, once, and says so above the first
 * section; a read that fails outright leaves every section in place with its
 * own retry, and a refresh that fails keeps the last good reply on screen.
 * Nothing here ever blanks the view.
 */
const REFRESH_MS = 5 * 60_000;

const OFFLINE = "The engine didn’t answer. Try again in a moment";

/** The reply on screen, tagged with the range it answers. */
interface Loaded {
  range: string;
  data: TrackingDepth;
  /** True while the view shows the fallback window for a month that timed out. */
  fallback: boolean;
  presentation: RangePresentation;
}

type State = "ready" | "failed" | "loading";

export default function InsightsView({
  active,
  range,
  onRangeApplied,
}: {
  /** Whether this view is the one on screen. */
  active: boolean;
  /** The shell's range: the same window Usage reads, its control in the tab strip. */
  range: Range;
  onRangeApplied: (presentation: RangePresentation) => void;
}) {
  // the clock ticks: reset countdowns and reading ages must not go stale.
  // It stops while a menu or a sheet covers the page (useOverlayInterval).
  const [now, setNow] = useState(() => new Date());
  useOverlayInterval(() => setNow(new Date()), 60_000);

  const key = rangeKey(range);
  const [loaded, setLoaded] = useState<Loaded | null>(null);
  const current = loaded;
  const [failedWindow, setFailedWindow] = useState<string | null>(null);
  useLayoutEffect(() => {
    if (failedWindow === key) {
      // A settled failure still shows the last good window when there is one.
      onRangeApplied({ requested: key, applied: current?.presentation.applied ?? range, window: current?.presentation.window });
    } else if (current) {
      onRangeApplied(current.presentation);
    }
  }, [current, failedWindow, key, onRangeApplied, range]);

  /** The range's first read failed outright: every section says so. */
  const [error, setError] = useState<string | null>(null);
  /** A refresh failed while the last good reply stayed on screen. */
  const [refreshError, setRefreshError] = useState<string | null>(null);
  // A failed account read is only missing names, and a failed forecast is
  // only missing the projection lines: windows fall back to the provider's
  // name either way, so neither takes the sections down with it.
  const [accounts, setAccounts] = useState<{ done: boolean; list: Account[] | null }>({ done: false, list: null });
  const [forecast, setForecast] = useState<ForecastWindow[] | null>(null);
  const [nonce, setNonce] = useState(0);
  /** "Try this month again": that one read gets no fallback. */
  const insist = useRef(false);
  /** The reply on screen, for a read that lands between renders. */
  const shown = useRef<Loaded | null>(null);
  useEffect(() => {
    shown.current = current;
  }, [current]);

  useEffect(() => {
    if (!active) return;
    let dead = false;
    let retry = 0;
    setFailedWindow(null);
    setError(null);
    const requestTime = new Date();
    const read = (r: Range) =>
      api.insights(r, requestTime).then(
        (reply) => ({ ok: true as const, reply, r }),
        (err: unknown) => ({ ok: false as const, err, r }),
      );
    const show = (reply: InsightsReply, r: Range) => {
      if (dead) return;
      insist.current = false;
      setLoaded({ range: key, data: normalizeInsights(reply), fallback: r !== range, presentation: { requested: key, applied: r, window: resolveWindow(r, requestTime) } });
      setFailedWindow(null);
      setError(null);
      setRefreshError(null);
    };
    const fail = (err: unknown) => {
      if (dead) return;
      insist.current = false;
      const note = failureNote(err, OFFLINE);
      setFailedWindow(key);
      if (shown.current) setRefreshError(note);
      else setError(note);
    };
    const load = () => {
      // a reply landing under an open menu would redraw the page beneath it
      // (a card on its way out counts as open): read the moment it is gone,
      // not at the next five-minute tick
      if (overlayOpen()) {
        window.clearTimeout(retry);
        retry = window.setTimeout(load, 400);
        return;
      }
      read(range).then((first) => {
        if (dead) return;
        if (first.ok) {
          show(first.reply, range);
          return;
        }
        // a month overran the engine's budget: read the last 7 days instead,
        // once; never a loop, and never against an explicit "again"
        if (isTimeout(first.err) && isMonth(range) && !insist.current) {
          read(FALLBACK_RANGE).then((second) => {
            if (second.ok) show(second.reply, FALLBACK_RANGE);
            else fail(second.err);
          });
          return;
        }
        fail(first.err);
      });
    };
    void load();
    api
      .accounts()
      .then((r) => {
        if (!dead) setAccounts({ done: true, list: r.accounts });
      })
      .catch(() => {
        if (!dead) setAccounts({ done: true, list: null });
      });
    api
      .forecast()
      .then((r) => {
        if (!dead) setForecast(r.forecast ?? null);
      })
      .catch(() => {
        if (!dead) setForecast(null);
      });
    const timer = window.setInterval(load, REFRESH_MS);
    return () => {
      dead = true;
      window.clearInterval(timer);
      window.clearTimeout(retry);
    };
  }, [active, range, key, nonce]);

  const reload = () => setNonce((n) => n + 1);
  /** The month was swapped for a week: read the month again, as asked. */
  const tryAgain = () => {
    insist.current = true;
    reload();
  };

  const state: State = current ? "ready" : error ? "failed" : "loading";
  const section = (ready: ReactNode, skeleton: ReactNode) =>
    state === "ready" ? ready : state === "failed" ? <Failed note={error} onRetry={reload} /> : skeleton;

  return (
    <div className="view">
      <h1 className="sr-only">Insights</h1>
      {current?.fallback && (
        <Notice fallback action={{ label: "Try this month again", onClick: tryAgain }}>
          This month took too long, showing this week
        </Notice>
      )}
      {refreshError && current && (
        <Notice warn action={{ label: "Retry", onClick: reload }}>
          {refreshError}; showing the last good reading
        </Notice>
      )}

      {/* 1 · streaming quality — the gap chart leads the page. One line up
          front says how to read it; the section itself stays figures. */}
      <section>
        <h2 className="sec-title mb-1">Streaming quality</h2>
        <p className="sec-intro">
          How steadily each model streamed: p50 is the typical gap between tokens, p95 the worst stretch
        </p>
        {section(
          current && <StreamSection streams={current.data.streams} />,
          <StreamSkeleton />,
        )}
      </section>

      {/* 2 · tool usage — the totals, the leaderboard, the per-model breakdown */}
      <section className="sec">
        <h2 className="sec-title mb-1">Tool usage</h2>
        <p className="sec-intro">Tools the models called. Calls count every use; requests only the turns that used one</p>
        {section(
          current && <ToolsSection tools={current.data.tools} />,
          <ToolsSkeleton />,
        )}
      </section>

      {/* 3 · plan limits — the quota depth: current windows, their forecast,
          completed cycles and the change history. Always the retention
          horizon, whatever the range. */}
      <section className="sec">
        <div className="sec-head">
          <h2 className="sec-title">Plan limits</h2>
          <span className="sec-note">Last 30 days</span>
        </div>
        <p className="sec-intro">
          Quota as each provider reports it: percent used, never an absolute allowance. Usage checks run every 5
          minutes; Codex reports on its next request
        </p>
        {current && !accounts.done ? (
          <PlansSkeleton />
        ) : (
          section(
            current && (
              <PlansSection plan={current.data.plan_limits} accounts={accounts.list} forecast={forecast} now={now.getTime()} />
            ),
            <PlansSkeleton />,
          )
        )}
      </section>
    </div>
  );
}

/* ---------- skeletons: the cards where the sections' cards will stand ---------- */

/** Four figures, the way the streaming totals and the tool strip stand:
 *  a 2x2 on a phone, one row on a desk. */
function FigureSkeletons({ className = "" }: { className?: string }) {
  return (
    <div className={`kpi-grid kpi-grid--even ${className}`}>
      {Array.from({ length: 4 }, (_, i) => (
        <div key={i} className="card kpi sk kpi--bare">
          <span className="skeleton sk-text" />
          <span className="skeleton sk-bar" />
        </div>
      ))}
    </div>
  );
}

function StreamSkeleton() {
  return (
    <div className="duo duo--flush">
      <Skeleton className="span-8" rows={7} />
      <FigureSkeletons />
      <Skeleton className="span-12" rows={7} />
    </div>
  );
}

function ToolsSkeleton() {
  return (
    <div className="stack">
      {/* the strip of totals: its one-line label, then four cards */}
      <div className="stack stack--tight" aria-hidden="true">
        <span className="skeleton sk-text sk-text--loose" />
        <FigureSkeletons />
      </div>
      <div className="duo duo--flush">
        <Skeleton className="span-5" rows={8} />
        <Skeleton className="span-7" rows={9} />
      </div>
    </div>
  );
}

function PlansSkeleton() {
  return (
    <>
      <div className="plan-grid">
        {Array.from({ length: 5 }, (_, i) => (
          <Skeleton key={i} rows={2} h={150} />
        ))}
      </div>
      <Skeleton className="mt-3" rows={4} />
    </>
  );
}

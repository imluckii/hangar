import { useEffect, useState } from "react";
import { ApiError, api } from "../api/client";
import type { Account, ForecastWindow } from "../api/types";
import { RANGES, type RangeId } from "../lib/ranges";
import { normalizeInsights, type TrackingDepth } from "../lib/insights";
import { Empty, Glyph, MenuButton } from "../components/ui";
import { StreamSection } from "./insights/StreamSection";
import { ToolsSection } from "./insights/ToolsSection";
import { PlansSection } from "./insights/PlansSection";

/**
 * Insights — the deeper read of the same window Usage shows: how smoothly
 * each model streamed, what its tools were used for, and what the plan
 * limits have been doing. Everything comes from one insights reply scoped to
 * the selected range (plan limits always cover the last 30 days).
 *
 * The reply is a store scan with percentiles, so it is read when this view
 * is first shown, on a range change, on focus, and on a calm interval — and
 * only while the view is on screen. Nothing is polled for a hidden tab.
 */
const REFRESH_MS = 5 * 60_000;

const VIEW = "rise mx-auto w-full max-w-[880px] px-4 md:px-8 pt-[max(10px,env(safe-area-inset-top,0px))] md:pt-5 pb-[calc(112px+env(safe-area-inset-bottom,0px))] md:pb-14";

/** One reply, tagged with the range it answers. */
interface Loaded {
  range: RangeId;
  data: TrackingDepth;
  /** The configured accounts, for display names; null when that read failed. */
  accounts: Account[] | null;
  /** The quota forecast (its own endpoint); null when that read failed. */
  forecast: ForecastWindow[] | null;
}

export default function InsightsView({
  active,
  range,
  setRange,
}: {
  /** Whether this view is the one on screen. */
  active: boolean;
  range: RangeId;
  setRange: (r: RangeId) => void;
}) {
  // the clock ticks: reset countdowns and reading ages must not go stale
  const [now, setNow] = useState(() => new Date());
  useEffect(() => {
    const t = setInterval(() => setNow(new Date()), 60_000);
    return () => clearInterval(t);
  }, []);

  const [loaded, setLoaded] = useState<Loaded | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [nonce, setNonce] = useState(0);

  useEffect(() => {
    if (!active) return;
    let dead = false;
    // A failed account read is only missing names, and a failed forecast is
    // only missing the projection lines: windows fall back to the provider's
    // name either way, so neither takes the sections down with it.
    const load = () => {
      Promise.all([
        api.insights(range),
        api.accounts().then((r) => r.accounts).catch(() => null),
        api.forecast().then((r) => r.forecast ?? null).catch(() => null),
      ])
        .then(([reply, accounts, forecast]) => {
          if (dead) return;
          setLoaded({ range, data: normalizeInsights(reply), accounts, forecast });
          setError(null);
        })
        .catch((err) => {
          if (dead) return;
          const message = err instanceof ApiError ? err.message : "";
          setError(message || "the engine didn’t answer — try again in a moment");
        });
    };
    void load();
    const timer = window.setInterval(load, REFRESH_MS);
    return () => {
      dead = true;
      window.clearInterval(timer);
    };
  }, [active, range, nonce]);

  // refresh when the tab regains focus, like the Usage boards
  useEffect(() => {
    const onFocus = () => setNonce((n) => n + 1);
    window.addEventListener("focus", onFocus);
    return () => window.removeEventListener("focus", onFocus);
  }, []);

  const reload = () => setNonce((n) => n + 1);

  // Only the reply for the range on screen may render: a range change shows
  // the skeletons until that range's reply lands, so one range's numbers
  // never sit under another range's title. A same-range refresh keeps the
  // data on screen, and a failed one keeps the last good reply and says so.
  const current = loaded && loaded.range === range ? loaded : null;

  return (
    <div className={VIEW}>
      <div className="flex items-center justify-between gap-3 mb-4">
        <h1 className="large-title">Insights</h1>
        <MenuButton
          ariaLabel="Range"
          items={RANGES.map(({ id }) => ({ value: id, label: id === "all" ? "All" : id }))}
          value={range}
          onChange={(v) => setRange(v as RangeId)}
        />
      </div>

      {current ? (
        <>
          {error && (
            <div className="card mb-3" role="status">
              <p className="row !min-h-0 !py-2.5 text-footnote" style={{ color: "var(--color-orange)" }}>
                {error} — showing the last good reading
              </p>
              <button type="button" className="link-btn !min-h-[44px] border-t border-sep" onClick={reload}>
                Retry
              </button>
            </div>
          )}
          <Body data={current.data} accounts={current.accounts} forecast={current.forecast} now={now.getTime()} />
        </>
      ) : error ? (
        <div className="card">
          <Empty
            note={error}
            action={
              <button type="button" className="btn btn-secondary" onClick={reload}>
                Retry
              </button>
            }
          />
        </div>
      ) : (
        /* per-section skeletons that mirror the final shapes — no layout
           jump when the data lands */
        <div>
          <h2 className="sec-h">Streaming quality</h2>
          <div className="space-y-3">
            <div className="skeleton h-[338px]" />
            <div className="skeleton h-[196px]" />
          </div>
          <h2 className="sec-h mt-6">Tool usage</h2>
          <div className="space-y-3">
            <div className="skeleton h-[104px]" />
            <div className="skeleton h-[262px]" />
          </div>
          <h2 className="sec-h mt-6">Plan limits</h2>
          <div className="space-y-3">
            <div className="skeleton h-[196px]" />
            <div className="skeleton h-[132px]" />
          </div>
        </div>
      )}
    </div>
  );
}

function Body({ data, accounts, forecast, now }: { data: TrackingDepth; accounts: Account[] | null; forecast: ForecastWindow[] | null; now: number }) {
  return (
    <>
      {/* 1 · streaming quality — the gap chart leads the page. One line up
          front says how to read it; the section itself stays figures. */}
      <section className="card-in">
        <h2 className="sec-h flex items-center gap-2">
          <span className="flex items-center text-label2" aria-hidden><Glyph name="live" size={15} /></span>
          Streaming quality
        </h2>
        <p className="text-caption text-label2 px-4 mb-2 -mt-1">
          how steadily each model streamed: p50 is the typical gap between tokens, p95 the worst stretch
        </p>
        <StreamSection streams={data.streams} />
      </section>

      {/* 2 · tool usage — totals, the leaderboard, the per-model breakdown */}
      <section className="mt-6 card-in" style={{ animationDelay: "40ms" }}>
        <h2 className="sec-h flex items-center gap-2">
          <span className="flex items-center text-label2" aria-hidden><Glyph name="wrench" size={15} /></span>
          Tool usage
        </h2>
        <p className="text-caption text-label2 px-4 mb-2 -mt-1">
          tools the models called: calls count every use, requests only the turns that used one
        </p>
        <ToolsSection tools={data.tools} />
      </section>

      {/* 3 · plan limits — the quota depth: current windows, their forecast,
          completed cycles and the change history. Always the retention
          horizon, whatever the range. */}
      <section className="mt-6 card-in" style={{ animationDelay: "80ms" }}>
        <div className="flex items-center justify-between gap-3 mb-2">
          <h2 className="sec-h !mb-0 flex items-center gap-2">
            <span className="flex items-center text-label2" aria-hidden><Glyph name="gauge" size={15} /></span>
            Plan limits
          </h2>
          <span className="text-caption text-label2 tnum">last 30 days</span>
        </div>
        <p className="text-caption text-label2 px-4 mb-2">
          quota as each provider reports it — percent used, never an absolute allowance; usage checks run
          every 5 minutes, Codex reports on its next request
        </p>
        <PlansSection plan={data.plan_limits} accounts={accounts} forecast={forecast} now={now} />
      </section>
    </>
  );
}

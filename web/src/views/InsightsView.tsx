import { useEffect, useState } from "react";
import { ApiError, api } from "../api/client";
import type { Account, ForecastWindow } from "../api/types";
import { RANGES, type RangeId } from "../lib/ranges";
import { normalizeInsights, type TrackingDepth } from "../lib/insights";
import { Empty, Glyph, MenuButton } from "../components/ui";
import { overlayOpen, useOverlayInterval } from "../charts/overlay";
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
 */
const REFRESH_MS = 5 * 60_000;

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
  // the clock ticks: reset countdowns and reading ages must not go stale.
  // It stops while a menu or a sheet covers the page (useOverlayInterval).
  const [now, setNow] = useState(() => new Date());
  useOverlayInterval(() => setNow(new Date()), 60_000);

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
      // a reply landing under an open menu would redraw the page beneath it
      if (overlayOpen()) return;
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
          setError(message || "The engine didn’t answer. Try again in a moment");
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
    <div className="view">
      <div className="page-head">
        <h1 className="page-title">Insights</h1>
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
            <div className="card mb-4" role="status">
              <p className="row text-footnote text-warn">{error}; showing the last good reading</p>
              <button type="button" className="link-btn" onClick={reload}>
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
                <Glyph name="retry" />
                Retry
              </button>
            }
          />
        </div>
      ) : (
        /* per-section skeletons that mirror the final shapes — no layout
           jump when the data lands */
        <div>
          <h2 className="sec-title mb-3">Streaming quality</h2>
          <div className="stack">
            <div className="skeleton" style={{ height: 328 }} />
            <div className="skeleton" style={{ height: 132 }} />
          </div>
          <h2 className="sec-title mb-3 mt-10">Tool usage</h2>
          <div className="stack">
            <div className="skeleton" style={{ height: 104 }} />
            <div className="skeleton" style={{ height: 262 }} />
          </div>
          <h2 className="sec-title mb-3 mt-10">Plan limits</h2>
          <div className="stack">
            <div className="skeleton" style={{ height: 196 }} />
            <div className="skeleton" style={{ height: 132 }} />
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
        <h2 className="sec-title mb-1">Streaming quality</h2>
        <p className="sec-intro">
          How steadily each model streamed: p50 is the typical gap between tokens, p95 the worst stretch
        </p>
        <StreamSection streams={data.streams} />
      </section>

      {/* 2 · tool usage — the totals, the leaderboard, the per-model breakdown */}
      <section className="sec card-in" style={{ animationDelay: "40ms" }}>
        <h2 className="sec-title mb-1">Tool usage</h2>
        <p className="sec-intro">Tools the models called. Calls count every use; requests only the turns that used one</p>
        <ToolsSection tools={data.tools} />
      </section>

      {/* 3 · plan limits — the quota depth: current windows, their forecast,
          completed cycles and the change history. Always the retention
          horizon, whatever the range. */}
      <section className="sec card-in" style={{ animationDelay: "80ms" }}>
        <div className="sec-head">
          <h2 className="sec-title">Plan limits</h2>
          <span className="sec-note">Last 30 days</span>
        </div>
        <p className="sec-intro">
          Quota as each provider reports it: percent used, never an absolute allowance. Usage checks run every 5
          minutes; Codex reports on its next request
        </p>
        <PlansSection plan={data.plan_limits} accounts={accounts} forecast={forecast} now={now} />
      </section>
    </>
  );
}

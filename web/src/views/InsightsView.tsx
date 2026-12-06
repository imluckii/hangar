import { useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { overlayOpen } from "../charts/overlay";
import { Glyph } from "../components/ui";
import {
  accountLabel,
  fmtAgoSince,
  instant,
  quotaRows,
  rankStreams,
  readingSummary,
  streamSeries,
  toolBoard,
  type Finding,
} from "../lib/insights";
import {
  isCancelled,
  insightsApi,
  type AccountsReply,
  type ForecastReply,
  type PlanLimitsReply,
  type StreamsReply,
  type ToolsReply,
} from "../lib/insightsClient";
import { fmtDayTime } from "../lib/format";
import {
  INSIGHTS_DEFAULT_RANGE,
  rangeFromKey,
  rangeKey,
  rangeLabel,
  rangeSpanMs,
  resolveWindow,
  type Range,
  type RangePresentation,
  type Window,
} from "../lib/ranges";
import { PlansSection } from "./insights/PlansSection";
import { StreamSection } from "./insights/StreamSection";
import { ToolsSection } from "./insights/ToolsSection";
import "./insights/Insights.css";

/**
 * Insights: what needs attention right now, then the evidence for it.
 *
 * The page opens on a title, the window its numbers answer and how old the
 * reading is, then one reading summary (the most urgent plan window and the
 * worst stalled model), then three sections in the order they matter:
 * Plan limits (always the last 30 days of quota), Streaming quality and
 * Tool usage (both over the selected range, which starts at the last 24
 * hours and is Insights' own: it never changes the window Usage shows).
 *
 * Every section is one read with a life of its own. Each loads, empties,
 * fails and goes stale on its own, so a slow or failed read leaves the
 * others standing; a failed refresh keeps the last good reading on screen
 * and says how old it is; nothing is ever re-read into a narrower window
 * unless the operator presses the button that says so.
 *
 * Reads are aborted the moment they stop being wanted: the view is hidden,
 * the selection changes, the page goes away. A reply that lands after that
 * is dropped before it can reach the screen.
 */
const DAY_MS = 86_400_000;
/** The active view looks round this often: a due section is read again, the page clock moves. */
const TICK_MS = 10_000;
/** Streaming and the forecast re-read every minute; tools and plan limits every five. */
const FAST_TTL_MS = 60_000;
const SLOW_TTL_MS = 300_000;
/** A failed read is not repeated on its own sooner than this. Retry is the operator's call. */
const FAILED_TTL_MS = SLOW_TTL_MS;
const PLAN_KEY = "plan-limits";
const FORECAST_KEY = "forecast";
const ACCOUNTS_KEY = "accounts";

const OFFLINE = "The engine didn’t answer. Try again in a moment";

const failureNote = (err: unknown): string =>
  err instanceof Error && err.message ? err.message : OFFLINE;

/* ---------- one read, with a life of its own ---------- */

interface ReadState<T> {
  /** The last good reply. */
  data: T | null;
  /** The selection that reply answers: a range key, or a fixed read's own name. */
  dataKey: string | null;
  /** When that reply landed, epoch ms. */
  at: number | null;
  /** A read is wanted right now (one may still be settling after an abort). */
  loading: boolean;
  /** The latest failed attempt: its message, the selection it was for, and when. */
  error: string | null;
  failedKey: string | null;
  failedAt: number | null;
  /** The selection the latest settled attempt was for. */
  settledKey: string | null;
}

const EMPTY: ReadState<unknown> = {
  data: null, dataKey: null, at: null, loading: false, error: null, failedKey: null, failedAt: null, settledKey: null,
};

function useRead<T>(
  active: boolean,
  key: string,
  ttlMs: number,
  fetch: (signal: AbortSignal) => Promise<T>,
  rereadOnActivation = false,
) {
  const [state, setState] = useState<ReadState<T>>(EMPTY as ReadState<T>);
  const latest = useRef(state);
  const fetchRef = useRef(fetch);
  /** Every read gets a number; a reply whose number is no longer current is dropped. */
  const token = useRef(0);
  const flight = useRef<AbortController | null>(null);
  useLayoutEffect(() => {
    latest.current = state;
  });
  useLayoutEffect(() => {
    fetchRef.current = fetch;
  });

  const load = useCallback(
    (force: boolean) => {
      if (flight.current) return; // one read at a time: no refresh lands on a refresh
      const s = latest.current;
      // A selection that was refused waits before it is tried again on its
      // own; that comes first, or a page showing an older reading would
      // re-ask a failing read at every tick. Otherwise a selection is due
      // when it has never been answered, or when its reply has grown old.
      const due =
        force ||
        (s.failedKey === key
          ? Date.now() - (s.failedAt ?? 0) >= FAILED_TTL_MS
          : s.dataKey !== key || Date.now() - (s.at ?? 0) >= ttlMs);
      if (!due) {
        // a read aborted on the way out left the flag up: nothing is running
        if (s.loading) setState((prev) => ({ ...prev, loading: false }));
        return;
      }
      const controller = new AbortController();
      flight.current = controller;
      const mine = ++token.current;
      setState((prev) => (prev.loading ? prev : { ...prev, loading: true }));
      fetchRef.current(controller.signal).then(
        (reply) => {
          if (mine !== token.current) return;
          flight.current = null;
          setState({
            data: reply, dataKey: key, at: Date.now(), loading: false, error: null, failedKey: null, failedAt: null, settledKey: key,
          });
        },
        (err: unknown) => {
          if (mine !== token.current || isCancelled(err)) return;
          flight.current = null;
          setState((prev) => ({
            ...prev, loading: false, error: failureNote(err), failedKey: key, failedAt: Date.now(), settledKey: key,
          }));
        },
      );
    },
    [key, ttlMs],
  );

  // Shown, or moved to a new selection: read what is due. Hidden, or moved
  // on: abandon the read in flight, so a late reply has nowhere to land.
  useEffect(() => {
    if (!active) return;
    load(rereadOnActivation);
    return () => {
      token.current += 1;
      flight.current?.abort();
      flight.current = null;
    };
  }, [active, key, load, rereadOnActivation]);

  return { state, retry: () => load(true), refresh: () => load(false) };
}

/* ---------- the view ---------- */

export default function InsightsView({
  active,
  range,
  onRangeChange,
  onRangeApplied,
}: {
  /** Whether this view is the one on screen. */
  active: boolean;
  /** Insights' own selection; the shell's range control drives it. */
  range: Range;
  /** The way a shorter read is asked for: it moves the selection itself. */
  onRangeChange: (r: Range) => void;
  onRangeApplied: (presentation: RangePresentation) => void;
}) {
  const key = rangeKey(range);
  const streams = useRead<StreamsReply>(active, key, FAST_TTL_MS, (signal) => insightsApi.streams(range, signal));
  const tools = useRead<ToolsReply>(active, key, SLOW_TTL_MS, (signal) => insightsApi.tools(range, signal));
  const plan = useRead<PlanLimitsReply>(active, PLAN_KEY, SLOW_TTL_MS, (signal) => insightsApi.planLimits(signal));
  const forecast = useRead<ForecastReply>(active, FORECAST_KEY, FAST_TTL_MS, (signal) => insightsApi.forecast(signal));
  const accounts = useRead<AccountsReply>(active, ACCOUNTS_KEY, Infinity, (signal) => insightsApi.accounts(signal), true);
  const sS = streams.state;
  const tS = tools.state;
  const pS = plan.state;
  const fS = forecast.state;

  // The page clock: ages and countdowns must not go stale while it is open.
  // It moves when the minute turns, never under a menu or a sheet.
  const [minute, setMinute] = useState(() => Math.floor(Date.now() / 60_000));
  const [now, setNow] = useState(() => Date.now());
  const tickRef = useRef<() => void>(() => {});
  useLayoutEffect(() => {
    tickRef.current = () => {
      streams.refresh();
      tools.refresh();
      plan.refresh();
      forecast.refresh();
    };
  });
  useEffect(() => {
    if (!active) return;
    const tick = () => {
      if (document.visibilityState !== "visible" || overlayOpen()) return;
      const t = Date.now();
      if (Math.floor(t / 60_000) !== minute) {
        setMinute(Math.floor(t / 60_000));
        setNow(t);
      }
      tickRef.current();
    };
    tick();
    const timer = window.setInterval(tick, TICK_MS);
    return () => window.clearInterval(timer);
  }, [active, minute]);

  /* ---- which window the traffic numbers answer, and how old it is ---- */

  const onKey = [sS, tS].find((s) => s.data && s.dataKey === key) ?? null;
  const anyTraffic = sS.data ? sS : tS.data ? tS : null;
  const source = onKey ?? anyTraffic;
  const sourceKey = source === null ? null : onKey ? key : (sS.dataKey ?? tS.dataKey);
  const shownRange = useMemo(() => (sourceKey ? rangeFromKey(sourceKey) : null), [sourceKey]);
  // the bounds the engine applied, not the ones that were asked for
  const from = source?.data ? instant(source.data.from) : null;
  const to = source?.data ? instant(source.data.to) : null;
  /** The bounds the engine applied, as the shell's range control summarizes them. */
  const appliedWindow = useMemo<Window | undefined>(() => {
    if (!shownRange) return undefined;
    const own = resolveWindow(shownRange, new Date(now));
    return from !== null && to !== null
      ? { from: new Date(from), to: new Date(to), bucket: own.bucket, title: own.title }
      : own;
  }, [shownRange, from, to, now]);
  const shownLabel = shownRange ? rangeLabel(shownRange) : rangeLabel(range);
  const bounds = from !== null && to !== null ? `${fmtDayTime(new Date(from))} → ${fmtDayTime(new Date(to))}` : "";
  const trafficAges = [sS, tS]
    .filter((s) => s.data && s.dataKey === sourceKey)
    .map((s) => s.at ?? Number.POSITIVE_INFINITY);
  const oldest = trafficAges.length > 0 ? Math.min(...trafficAges) : null;

  // settled: both traffic reads have had their answer for this selection
  const trafficSettled =
    sS.settledKey === key && tS.settledKey === key && !sS.loading && !tS.loading;

  // the shell's range control shows what is on screen, not what was asked last
  const appliedRef = useRef(onRangeApplied);
  const reported = useRef("");
  useLayoutEffect(() => {
    appliedRef.current = onRangeApplied;
  });
  useLayoutEffect(() => {
    if (!active || !trafficSettled) return;
    const signature = `${key}|${sourceKey ?? ""}|${from ?? ""}|${to ?? ""}`;
    if (reported.current === signature) return;
    reported.current = signature;
    appliedRef.current({ requested: key, applied: shownRange ?? range, window: appliedWindow });
  });

  // One polite announcement each time a load settles: the first showing, a
  // selection change and a retry are news; a refresh the clock asked for is
  // not. The live region is written from here rather than through state, so
  // exactly one message goes out per load, once every section is quiet.
  const live = useRef<HTMLParagraphElement>(null);
  const [attempt, setAttempt] = useState(0);
  const announced = useRef("");
  const quiet = trafficSettled && pS.settledKey !== null && !pS.loading;
  const message = useMemo(() => {
    if (!quiet) return "";
    const missing = [
      pS.data ? null : "plan limits",
      sS.data ? null : "streaming quality",
      tS.data ? null : "tool usage",
    ].filter((name): name is string => name !== null);
    if (missing.length === 3) return "Couldn’t load Insights.";
    if (missing.length > 0) return `Loaded. Couldn’t load ${missing.join(" or ")}.`;
    return shownRange?.kind === "preset" ? `Insights loaded for the ${shownLabel.toLowerCase()}.` : "Insights loaded.";
  }, [quiet, pS.data, sS.data, tS.data, shownRange, shownLabel]);
  useEffect(() => {
    if (!quiet) return;
    const tag = `${key}#${attempt}`;
    if (announced.current === tag) return;
    announced.current = tag;
    if (live.current) live.current.textContent = message;
  }, [quiet, key, attempt, message]);

  /** Retry is the operator's call, so its outcome is announced. */
  const retryAndTell = (...reads: { retry: () => void }[]) => {
    setAttempt((n) => n + 1);
    for (const r of reads) r.retry();
  };

  /* ---- what the sections show ---- */

  const forecastState = fS.data ? "ok" : fS.error ? "failed" : "pending";
  const accountsList = accounts.state.data?.accounts ?? null;
  const quota = useMemo(
    () => (pS.data ? quotaRows(pS.data.windows, fS.data?.forecast ?? null, forecastState, now) : null),
    [pS.data, fS.data, forecastState, now],
  );
  // The ranking is whatever streaming is showing, current or kept.
  const ranking = useMemo(() => (sS.data ? rankStreams(streamSeries(sS.data)) : null), [sS.data]);
  const board = useMemo(() => (tS.data ? toolBoard(tS.data) : null), [tS.data]);
  // The summary speaks only from a reading that answers the selection in the
  // header. A section still showing an older reading (its new read failed or
  // is on the way) keeps its rows and is marked as old in its own place; its
  // stall figure for the last 24 hours is not the figure for the last 7 days.
  const streamsCurrent = sS.data !== null && sS.dataKey === key;
  const summary = useMemo<Finding[]>(
    () => readingSummary(quota, streamsCurrent ? ranking : null, (row) => accountLabel(accountsList, row.accountId, row.provider), now),
    [quota, ranking, streamsCurrent, accountsList, now],
  );

  // a selection longer than a day can be narrowed by hand, never by itself
  const longer = rangeSpanMs(range) > DAY_MS;
  const readDay = () => onRangeChange(INSIGHTS_DEFAULT_RANGE);

  const allSettled = pS.settledKey !== null && sS.settledKey === key && tS.settledKey === key && !pS.loading;
  const allFailed = pS.failedKey !== null && sS.failedKey === key && tS.failedKey === key;
  // a common outage: nothing has ever arrived and every read has refused
  const outage = allSettled && allFailed && !pS.data && !sS.data && !tS.data;

  const planId = useId();
  const streamId = useId();
  const toolsId = useId();

  const anyLoading = sS.loading || tS.loading;
  const anyFailed = sS.failedKey === key || tS.failedKey === key;
  let status = "";
  if (anyLoading) {
    status = sourceKey && sourceKey !== key
      ? `Updating. Showing the last reading for the ${shownLabel.toLowerCase()}.`
      : anyTraffic
        ? "Updating."
        : "Loading.";
  } else if (anyFailed && sourceKey !== key && shownRange) {
    status = `Couldn’t load the ${rangeLabel(range).toLowerCase()}. Showing the last reading for the ${shownLabel.toLowerCase()}, from ${fmtAgoSince(oldest, now)}.`;
  }

  /** A traffic section's own line while it is not simply showing the
   *  current selection: a short state in its head, the whole sentence (with
   *  the way back) once, in a notice of its own. */
  const trafficState = (s: ReadState<StreamsReply | ToolsReply>): string =>
    s.loading ? "Updating." : s.failedKey === key && s.data ? "Showing last reading" : "";
  const trafficSentence = (s: ReadState<StreamsReply | ToolsReply>): string => {
    const age = fmtAgoSince(s.at, now);
    if (s.dataKey === key) return `Couldn’t refresh. Showing the reading from ${age}.`;
    const label = rangeLabel(rangeFromKey(s.dataKey ?? "") ?? range).toLowerCase();
    return `Couldn’t load the ${rangeLabel(range).toLowerCase()}. Showing the ${label}, from ${age}.`;
  };

  const staleNotice = (note: ReactNode, onRetry: () => void) => (
    <div className="ins-stale" role="status">
      <Glyph name="alert" />
      <span className="min-w-0">{note}</span>
      <button type="button" className="ins-action" onClick={onRetry}>
        <Glyph name="retry" />
        Retry
      </button>
    </div>
  );

  const failedCard = (what: string, s: ReadState<unknown>, onRetry: () => void, shorten = false) => (
    <div className="card fail ins-fail" data-failed role="status">
      <Glyph name="alert" />
      {/* the engine's message is quoted as it came, lower case and all: a
          colon, not a full stop, is what reads before it */}
      <span className="min-w-0">
        Couldn’t load {what}: {s.error ?? OFFLINE}
      </span>
      {shorten && (
        <button type="button" className="ins-action" onClick={readDay}>
          Read last 24 hours
        </button>
      )}
      <button type="button" className="fail-retry" onClick={onRetry}>
        <Glyph name="retry" />
        Retry
      </button>
    </div>
  );

  const head = (id: string, title: string, meta: ReactNode) => (
    <div className="ins-sec-head">
      <h2 id={id} className="ins-sec-title">{title}</h2>
      <span className="ins-sec-meta">{meta}</span>
    </div>
  );

  const planMeta: string = pS.loading
    ? "Updating."
    : pS.data
      ? pS.failedKey === PLAN_KEY
        ? `Last 30 days · showing the reading from ${fmtAgoSince(pS.at, now)}`
        : `Last 30 days · read ${fmtAgoSince(pS.at, now)}`
      : "";

  return (
    <div className="view insights" aria-busy={anyLoading && !anyTraffic ? "true" : undefined}>
      <header className="ins-head">
        <h1 className="ins-title">Insights</h1>
        <p className="ins-window" data-insights-range={sourceKey ?? undefined}>
          <span className="ins-window-label">{shownLabel}</span>
          {bounds && <span className="ins-window-bounds">{bounds}</span>}
          {oldest !== null && !anyLoading && sourceKey === key && (
            <span className="ins-window-age">read {fmtAgoSince(oldest, now)}</span>
          )}
        </p>
        {status && <p className="ins-status">{status}</p>}
      </header>
      <p className="sr-only" role="status" ref={live} />

      {summary.length > 0 && (
        <section className="ins-summary" aria-label="What needs attention">
          {summary.map((f) => (
            <p key={f.text} className={`ins-finding${f.tone ? ` ins-tone--${f.tone}` : ""}`}>
              {f.text}
            </p>
          ))}
        </section>
      )}

      {outage ? (
        <div className="card fail ins-fail ins-outage" data-failed role="status">
          <Glyph name="alert" />
          <span className="min-w-0">Couldn’t load Insights: {sS.error ?? pS.error ?? OFFLINE}</span>
          {longer && (
            <button type="button" className="ins-action" onClick={readDay}>
              Read last 24 hours
            </button>
          )}
          <button type="button" className="fail-retry" onClick={() => retryAndTell(plan, streams, tools)}>
            <Glyph name="retry" />
            Retry
          </button>
        </div>
      ) : null}

      {/* 1 · Plan limits: which account window is likely to run out, and
          when it recovers. Always the last 30 days of quota, whatever the
          selected range: the list is ranked by urgency, most urgent first. */}
      <section className="ins-sec" aria-labelledby={planId}>
        {head(planId, "Plan limits", planMeta)}
        {outage ? null : (
          <p className="ins-gloss">
            A check is one provider quota reading. A cycle is the time between two quota resets.
          </p>
        )}
        {outage ? null : pS.data ? (
          <>
            {pS.failedKey === PLAN_KEY && staleNotice(
              `Couldn’t refresh plan limits. Showing the reading from ${fmtAgoSince(pS.at, now)}.`,
              () => retryAndTell(plan),
            )}
            <PlansSection
              rows={quota ?? []}
              accounts={accountsList}
              forecastState={forecastState}
              cycles={Array.isArray(pS.data.cycles) ? pS.data.cycles : null}
              events={Array.isArray(pS.data.events) ? pS.data.events : []}
              cyclesTruncated={pS.data.cycles_truncated === true}
              now={now}
            />
          </>
        ) : pS.loading ? (
          <SectionSkeleton rows={4} tall />
        ) : (
          failedCard("plan limits", pS, () => retryAndTell(plan))
        )}
      </section>

      {/* 2 · Streaming quality: which model and provider stalled, and how
          fast it wrote, over the selected range. */}
      <section className="ins-sec" aria-labelledby={streamId}>
        {head(streamId, "Streaming quality", trafficState(sS))}
        {outage ? null : (
          <p className="ins-gloss">
            Rows are ranked by the share of replies that stalled. A stall is a pause over 2 seconds. The longest pause is
            the 95th percentile: at most 1 reply in 20 paused longer. Output speed is tokens generated per second.
          </p>
        )}
        {outage ? null : sS.data && ranking ? (
          <>
            {sS.failedKey === key && staleNotice(trafficSentence(sS), () => retryAndTell(streams))}
            {/* keyed by the selection: a new range opens with its disclosures closed */}
            <StreamSection key={key} ranking={ranking} />
          </>
        ) : sS.loading ? (
          <SectionSkeleton rows={5} />
        ) : (
          failedCard("streaming quality", sS, () => retryAndTell(streams), longer)
        )}
      </section>

      {/* 3 · Tool usage: what the models called most often, over the
          selected range. */}
      <section className="ins-sec" aria-labelledby={toolsId}>
        {head(toolsId, "Tool usage", trafficState(tS))}
        {outage ? null : (
          <p className="ins-gloss">
            Calls count every use of a tool. Requests count the replies that used the tool at least once.
          </p>
        )}
        {outage ? null : tS.data && board ? (
          <>
            {tS.failedKey === key && staleNotice(trafficSentence(tS), () => retryAndTell(tools))}
            <ToolsSection key={key} board={board} />
          </>
        ) : tS.loading ? (
          <SectionSkeleton rows={6} />
        ) : (
          failedCard("tool usage", tS, () => retryAndTell(tools), longer)
        )}
      </section>
    </div>
  );
}

/* ---------- the shape of a section still loading ---------- */

/** Ghost rows where a list's rows will stand: as many as the list shows on
 *  its first view, so the page hardly moves when the content arrives. */
function SectionSkeleton({ rows, tall = false }: { rows: number; tall?: boolean }) {
  return (
    <div className={`card sk ins-sk${tall ? " ins-sk--tall" : ""}`} aria-hidden="true">
      {Array.from({ length: rows }, (_, i) => (
        <div key={i} className="sk-row ins-sk-row">
          <span className="skeleton sk-dot" />
          <span className="skeleton sk-text" />
          <span className="skeleton sk-text sk-text--end" />
        </div>
      ))}
    </div>
  );
}

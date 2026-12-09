import { lazy, memo, startTransition, Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type ReactNode } from "react";
import { ApiError, api } from "../api/client";
import { BOARD_FOLD_TOKENS, foldBoard, showMore } from "../lib/fold";
import type { AggRow } from "../lib/ranges";
import { isAll, parseDay, periodName, periodShort, previousWindow, rangeKey, resolveWindow, sumRows, windowDays, type Range, type RangePresentation, type Window } from "../lib/ranges";
import type { Account, AggRow as WireRow, ApiKey, LimitWindow, ModelInfo, QuotaReport, Summary, UsageWindow } from "../api/types";
import type { Stack } from "../charts/StackChart";
import type { Line } from "../charts/LineChart";
import { afterPaint } from "../lib/frame";
import { useBox } from "../charts/useMeasure";
import { useOverlayInterval } from "../charts/overlay";
import { providerColor, providerLabel, providerOrder, SERIES } from "../lib/palette";
import { displayAccountName, displayAccountScope, displayKeyName } from "../lib/identity";
import { Empty, Failed, Fold, Glyph, KpiCard, Mark, MenuButton, Notice, QuotaWindowRow, RankRow, Segmented, Skeleton, Switch } from "../components/ui";
import { EASE_OUT, DATA_MS, DATA_MORPH_MS, batchLayout, reducedMotion, useFlipPosition } from "../lib/motion";
import { MotionNumber, wholeNumber } from "../components/MotionNumber";
import { ChartSkeleton, SkLine, SkLines } from "../components/Boot";
import { useNarrow } from "../useNarrow";
import { useScrollFade } from "../useScrollFade";
import { FALLBACK_RANGE, failureNote, isMonth, isTimeout } from "../resilience";
import { fmtCompact, fmtDay, fmtInt, fmtMs, fmtPct, fmtRate, localDayKey, localMidnight, resetSpan, shortDuration, startOfHour } from "../lib/format";
import { cumulativeStacks, cumulativeTotal, eligibleModelGroups, MODEL_CHART_TOKEN_THRESHOLD } from "../lib/series";
import {
  attributeModel,
  firstTokenAvg as firstTokenMean,
  indexCatalog,
  knownProviders,
  meanLatency as responseMean,
  measure as measureOf,
  METRIC_LABELS,
  metricDefinition,
  modelMark,
  outputSpeed as outputPerSecond,
  type Measures,
  type SpeedMetric,
} from "../lib/metrics";

const loadStackChart = () => import("../charts/StackChart");
const StackChart = lazy(() => loadStackChart().then(({ StackChart }) => ({ default: StackChart })));
const loadLineChart = () => import("../charts/LineChart");
const LineChart = lazy(() => loadLineChart().then(({ LineChart }) => ({ default: LineChart })));

const CHART_COLORS = Object.values(SERIES);

type Metric = "tokens" | "requests";
type GroupBy = "none" | "provider" | "model" | "key" | "account" | "error_kind";

/** Wire row plus the fields the new contract carries but api/types may lag on. */
type Row = WireRow & { ttft_count?: number };

interface UsageReply {
  rows?: Row[];
  truncated?: boolean;
  /** unix ms of the oldest retained request, 0 = empty store */
  data_start?: number;
}

type PartName = "provider" | "model" | "key" | "account" | "errorKind";

/**
 * Where one sub-query's data is. Every section of the page renders on its
 * own data the moment that arrives; a sub-query that failed leaves its
 * section in place, and everything else keeps what it has.
 *
 * A failed part carries the note its sections show and the engine's own
 * message when it sent one (`reason`), which is what the read's one Retry
 * line says. The retry itself is not part of the state: each read is
 * retried from one place (the strip for the provider and model reads, the
 * section for the others, or one shared line when every read failed).
 */
type Part<T> = { kind: "loading" } | { kind: "failed"; message: string; reason: string | null } | { kind: "ready"; value: T };
type Parts = Record<PartName, Part<Row[]>>;

/** One sub-query's answer, tagged with the window it was asked for and
 *  which fetch of that sub-query it is. */
type Answer =
  | { name: PartName; window: string; fetch: number; ok: true; reply: UsageReply }
  | { name: PartName; window: string; fetch: number; ok: false; message: string; reason: string | null; timedOut: boolean };
type ChartGroup = Exclude<PartName, "errorKind">;

const STILL_LOADING: Part<Row[]> = { kind: "loading" };
const LOADING: Parts = {
  provider: STILL_LOADING,
  model: STILL_LOADING,
  key: STILL_LOADING,
  account: STILL_LOADING,
  errorKind: STILL_LOADING,
};
/** The five sub-queries the page is drawn from, and the engine's name for each. */
const ALL_PARTS: PartName[] = ["provider", "model", "key", "account", "errorKind"];
const GROUP_OF: Record<PartName, GroupBy> = {
  provider: "provider",
  model: "model",
  key: "key",
  account: "account",
  errorKind: "error_kind",
};

const OFFLINE = "The engine didn’t answer";

/** The two reads behind the KPI strip, named by what a failed one leaves
 *  blank (its one Retry sits on the line that says so): the band's figures,
 *  or its models count. */
const STRIP_READS: Readonly<Partial<Record<PartName, string>>> = {
  provider: "Figures",
  model: "Models",
};

/**
 * What the store holds against the range on screen, in the reply's own
 * timestamps and never a hard-coded retention (TRK-14): nothing to say when
 * the store covers the whole range. A range reaching back before the first
 * row kept says where the data starts; an "All time" that reads a shorter
 * span than the store keeps says both.
 */
function coverageNote(range: Range, win: Window, dataStart: number): string | null {
  if (!(dataStart > 0)) return null;
  const first = new Date(dataStart);
  const since = `${fmtDay(first)}, ${first.getFullYear()}`;
  // the range reaches back before the first row kept
  if (dataStart > win.from.getTime()) return `Data starts ${since}`;
  // the store holds more than this range reads ("All time" reads a fixed span)
  return isAll(range) ? `Data since ${since} · this view reads ${windowDays(win)}` : null;
}

/** summary() grew today/window_5m; keep the panel compiling against either. */
type SummaryX = Summary & {
  today?: { requests: number; errors: number; tokens_in: number; tokens_out: number; cached?: number };
  window_5m?: { requests: number; errors: number; error_rate: number } | null;
};

type UsageArgs = Parameters<typeof api.usage>[0];

/** The previous equal span, only when the store holds all of it: what the
 *  KPI deltas are measured against. */
interface Prev {
  tokens: number;
  requests: number;
  errors: number;
  /** Sum of every request's latency; the mean is this over `requests`. */
  latencySum: number;
  speed: number | null;
  period: string;
  /** The same period in the words that fit on show (`periodShort`). */
  vs: string;
}

/** Quota window label in people words. */
function windowLabel(seconds: number): string {
  if (seconds === 18000) return "5-hour window";
  if (seconds === 86400) return "Daily";
  if (seconds === 604800) return "Weekly";
  return shortDuration(seconds);
}

/** One quota window as the card renders it. */
interface QuotaWindowView {
  key: string;
  label: string;
  pct: number;
  reset: string;
}

/** One account's quota group in the card. */
interface QuotaAccountView {
  id: string;
  name: string;
  /** The pool provider — its dot heads the card. */
  provider: string;
  plan: string;
  windows: QuotaWindowView[];
  stale: boolean;
  error?: string;
}

/** Prefer the absolute reset reported by a polled usage endpoint; fall back
 *  to the relative one from a header snapshot (Codex). */
function resetFromWindow(w: UsageWindow): string {
  if (w.resets_at) {
    const at = Date.parse(w.resets_at);
    if (Number.isFinite(at)) return resetSpan((at - Date.now()) / 1000);
  }
  if (typeof w.resets_in_seconds === "number" && Number.isFinite(w.resets_in_seconds)) {
    return resetSpan(w.resets_in_seconds);
  }
  return "";
}

/** Legacy primary/secondary header window in the normalized shape. */
function legacyWindow(l: LimitWindow, key: string): UsageWindow {
  return {
    key,
    label: windowLabel(l.window_seconds),
    percent_used: l.percent_used,
    window_seconds: l.window_seconds,
    resets_in_seconds: l.resets_in_seconds,
  };
}

/** One honest period delta: the rounded change against the previous equal
 *  window, the caption that says what it compares with ("+12% from the
 *  previous 7 days"), and the few words of it that stay on show beside the
 *  share ("last week"), so the change never has to be hovered to be
 *  understood. Neutral for everything — no celebration either way; the
 *  green and red stay reserved for health. Null unless the numbers are
 *  real: no window to compare with, or nothing in it. */
function delta(cur: number, before: number | null | undefined, period: string, vs: string): { pct: number; text: string; vs: string } | null {
  if (before == null || !Number.isFinite(before) || before <= 0 || !period || !Number.isFinite(cur)) return null;
  const pct = Math.round(((cur - before) / before) * 100);
  if (pct === 0) return { pct: 0, text: `Flat from ${period}`, vs: "" };
  return { pct, text: `${pct > 0 ? "+" : "−"}${Math.abs(pct)}% from ${period}`, vs };
}

/**
 * One usage query, typed against the new contract. The cast bridges
 * api/types.ts while it is being retyped in parallel (group_by gained
 * error_kind, replies gained data_start/truncated, rows gained ttft_count).
 */
function fetchUsage(q: { from: Date; to: Date; bucket: Window["bucket"]; group_by: GroupBy; localDays?: boolean }) {
  return api.usage(q as unknown as UsageArgs) as unknown as Promise<UsageReply>;
}

/** Engine error kinds, in words people can read at a glance. "Quota" the
 *  error kind is a 429 rate limit — the limit windows keep the Quota name. */
const KIND_BUCKET: Record<string, string> = {
  quota: "quota",
  auth: "auth",
  client: "client",
  cancel: "client", // engine emits both spellings for one thing
  stream: "stream",
  transform: "transform",
  timeout: "timeout",
  transient: "transient",
};

const UsageView = memo(function UsageView({
  range,
  cumulative,
  setCumulative,
  onRangeApplied,
}: {
  range: Range;
  cumulative: boolean;
  setCumulative: (v: boolean) => void;
  onRangeApplied: (presentation: RangePresentation) => void;
}) {
  const [clock, setClock] = useState(0);
  const lastReadAt = useRef<Date | undefined>(undefined);
  useOverlayInterval(() => {
    const now = new Date();
    const last = lastReadAt.current;
    // A just-selected range already read through now. Closing its sheet
    // should not launch a second search for the same window.
    if (!last || now.getTime() - last.getTime() >= 60_000 || localDayKey(now) !== localDayKey(last)) {
      setClock((tick) => tick + 1);
    }
  }, 60_000);

  // the range is the shell's: Usage and Insights read the same window. When
  // a month's series overran the engine's budget the page reads this week
  // once and says so; the range itself is not changed.
  const key = rangeKey(range);
  const [fallbackFor, setFallbackFor] = useState<string | null>(null);
  useEffect(() => setFallbackFor((prior) => prior === key ? prior : null), [key]);
  const fallen = fallbackFor === key && isMonth(range);
  const shownRange: Range = fallen ? FALLBACK_RANGE : range;
  const win = useMemo(() => resolveWindow(shownRange, new Date()), [shownRange, clock]);

  const [display, setDisplay] = useState<{ range: Range; win: Window; requested: string } | null>(null);
  const visibleRange = display?.range ?? shownRange;
  const visibleWindow = display?.win ?? win;

  const [parts, setParts] = useState<Parts>(LOADING);
  const partsRef = useRef<Parts>(LOADING);
  /** What the sub-queries said about the store, each as it answered: where
   *  the retained data starts and whether the row cap cut its result. */
  const meta = useRef<{ start: number; truncated: Partial<Record<PartName, boolean>> }>({ start: 0, truncated: {} });
  const [dataStart, setDataStart] = useState(0);
  const [truncated, setTruncated] = useState(false);
  /** A refresh that failed while the last good numbers stayed on screen:
   *  which reads, and the engine's reason for each. */
  const stale = useRef(new Map<PartName, string | null>());
  const [staleParts, setStaleParts] = useState<ReadonlyMap<PartName, string | null>>(() => new Map());
  /** Which reads came from an engine that sends no first-token sample count. */
  const [ttftEstimated, setTtftEstimated] = useState<Partial<Record<PartName, boolean>>>({});
  const [nonce, setNonce] = useState(0);
  const [metric, setMetric] = useState<Metric>("tokens");
  const [groupBy, setGroupBy] = useState<ChartGroup>("provider");
  const [speedMetric, setSpeedMetric] = useState<SpeedMetric>("latency");
  const [accounts, setAccounts] = useState<Account[] | null>(null);
  const [quotaReporters, setQuotaReporters] = useState<QuotaReport[]>([]);
  const [accountsError, setAccountsError] = useState(false);
  const [keys, setKeys] = useState<ApiKey[] | null>(null);
  const [models, setModels] = useState<ModelInfo[] | null>(null);
  const [summary, setSummary] = useState<SummaryX | null>(null);
  const visibleSince = useRef(0);
  const [prev, setPrev] = useState<(Prev & { from: number; range: string }) | null>(null);
  const periodRef = useRef("");
  /** The fallback notice's Retry: the two series reads of that range get
   *  no fallback, once each. */
  const insist = useRef<{ key: string; left: number } | null>(null);
  const estimates = useRef<Partial<Record<PartName, boolean>>>({});
  /** The reads in flight for the window on screen, one promise per query. */
  const inflight = useRef(new Map<PartName, Promise<Answer>>());
  /** Which fetch of each query is the wanted one (a refresh asked later wins). */
  const fetchNo = useRef<Partial<Record<PartName, number>>>({});
  /** The window the figures on screen belong to; set by its first settled read. */
  const shownRef = useRef<string | null>(null);

  // accounts: the first read on mount, then every 30 s, paused while a popup
  // covers the page
  const accountsAlive = useRef(true);
  const loadAccounts = useCallback(
    () =>
      api
        .accounts()
        .then((r) => {
          if (!accountsAlive.current) return;
          setAccounts(r.accounts);
          setQuotaReporters(r.quota_reporters ?? []);
          setAccountsError(false);
        })
        .catch(() => {
          if (accountsAlive.current) setAccountsError(true);
        }),
    [],
  );
  useOverlayInterval(loadAccounts, 30_000);

  useEffect(() => {
    accountsAlive.current = true;
    // both chart chunks are asked for at mount: fetched on first use, the
    // Response time chart arrived a third of a second into the wake-up
    void loadStackChart();
    void loadLineChart();
    void loadAccounts();
    // null keeps the "revoked" tag honest: an unreadable key list is unknown
    api.keys().then(setKeys).catch(() => setKeys(null));
    api.models().then(setModels).catch(() => setModels([]));
    return () => {
      accountsAlive.current = false;
    };
  }, [loadAccounts]);

  // refresh when the tab regains focus — a dashboard left in a background
  // tab should not keep showing numbers from an hour ago
  useEffect(() => {
    const onFocus = () => setNonce((n) => n + 1);
    window.addEventListener("focus", onFocus);
    return () => window.removeEventListener("focus", onFocus);
  }, []);

  /**
   * Reads one sub-query for the window on screen, or joins the read of it
   * that is already in flight: one promise per query, so a Retry pressed
   * twice, and a refresh that lands meanwhile, are one request whose answer
   * is filed once under that query (BOTH-02: deduping the same promise).
   *
   * The engine buckets by UTC day, so the panel always asks for HOUR rows
   * and re-aggregates into the browser's own calendar days client-side.
   */
  const startRead = useCallback((name: PartName, w: Window, windowKey: string): Promise<Answer> => {
    const joined = inflight.current.get(name);
    if (joined) return joined;
    const fetch = (fetchNo.current[name] ?? 0) + 1;
    fetchNo.current[name] = fetch;
    const q = { from: w.from, to: w.to, bucket: "hour" as const, localDays: w.bucket === "day" };
    const slot: { promise: Promise<Answer> | null } = { promise: null };
    const promise: Promise<Answer> = fetchUsage({ ...q, group_by: GROUP_OF[name] })
      .then(
        (reply): Answer => ({ name, window: windowKey, fetch, ok: true, reply }),
        (err: unknown): Answer => ({
          name,
          window: windowKey,
          fetch,
          ok: false,
          message: failureNote(err, OFFLINE),
          reason: err instanceof ApiError ? err.message : null,
          timedOut: isTimeout(err),
        }),
      )
      .finally(() => {
        // only its own entry goes: a window change may have started another
        if (inflight.current.get(name) === slot.promise) inflight.current.delete(name);
      });
    slot.promise = promise;
    inflight.current.set(name, promise);
    return promise;
  }, []);

  /** The latest `settle` and the window being read; a promise's
   *  continuation reads them, so it never closes over a stale render. */
  const settleRef = useRef<(a: Answer) => void>(() => {});
  const windowRef = useRef<string | null>(null);

  const read = useCallback(
    (names: PartName[]) => {
      lastReadAt.current = new Date();
      const windowKey = windowRef.current;
      if (!windowKey) return;
      for (const name of names) void startRead(name, win, windowKey).then((a) => settleRef.current(a));
    },
    [startRead, win],
  );

  /**
   * Files one sub-query's answer where it belongs, the moment it arrives: a
   * section whose data is already on screen keeps it through a failed
   * refresh (the page then says so once); a section that never got its data
   * says so itself.
   */
  const settle = useCallback(
    (a: Answer) => {
      // an answer for a window that is gone, or one that a later read of the
      // same query has superseded, is dropped
      if (a.window !== windowRef.current || a.fetch !== fetchNo.current[a.name]) return;
      // an "again" belongs to the range it was pressed on, and covers the
      // two series reads once
      if (insist.current && insist.current.key !== key) insist.current = null;
      const series = a.name === "provider" || a.name === "model";
      const excused = series && insist.current !== null;
      if (insist.current && excused) {
        insist.current = { key, left: insist.current.left - 1 };
        if (insist.current.left <= 0) insist.current = null;
      }
      // The series themselves ran out of time on a month: read this week
      // instead, once. Never a loop, and never against an explicit "again".
      if (!a.ok && a.timedOut && series && !excused && !fallen && isMonth(range)) {
        setFallbackFor(key);
        return;
      }
      const before = partsRef.current;
      let next = before;
      if (a.ok) {
        const flag = { estimated: false };
        next = { ...before, [a.name]: { kind: "ready", value: normalize(a.reply.rows, flag) } };
        estimates.current[a.name] = flag.estimated;
        meta.current.truncated[a.name] = Boolean(a.reply.truncated);
        if (a.name === "provider") meta.current.start = a.reply.data_start ?? 0;
        stale.current.delete(a.name);
      } else if (before[a.name].kind === "ready") {
        // the last good numbers stay on screen
        stale.current.set(a.name, a.reason);
      } else {
        next = { ...before, [a.name]: { kind: "failed", message: a.message, reason: a.reason } };
      }
      partsRef.current = next;
      visibleSince.current = performance.now();
      const firstOfWindow = shownRef.current !== a.window;
      shownRef.current = a.window;
      startTransition(() => {
        setParts(next);
        setStaleParts(new Map(stale.current));
        setTtftEstimated({ ...estimates.current });
        setDataStart(meta.current.start);
        setTruncated(Object.values(meta.current.truncated).some(Boolean));
        if (firstOfWindow) {
          // the window on screen becomes this one with its first settled read
          setDisplay({ range: shownRange, win, requested: key });
          onRangeApplied({ requested: key, applied: shownRange, window: win });
        }
      });
    },
    [win, fallen, range, key, shownRange, onRangeApplied],
  );
  useEffect(() => {
    settleRef.current = settle;
  }, [settle]);

  useEffect(() => {
    // A minute tick moves `to` but not the period: refresh quietly instead of
    // flashing a skeleton every 60 seconds.
    const periodKey = `${rangeKey(shownRange)}|${win.from.getTime()}`;
    if (periodRef.current !== periodKey) {
      // Keep the displayed window together until the new period's first read
      // settles.
      periodRef.current = periodKey;
      meta.current = { start: 0, truncated: {} };
      partsRef.current = LOADING;
      stale.current.clear();
      shownRef.current = null;
      inflight.current.clear();
      setStaleParts(new Map());
    }
    windowRef.current = periodKey;
    read(ALL_PARTS);
    return () => {
      windowRef.current = null; // what this window started is no longer wanted
    };
  }, [win, shownRange, nonce, read]);

  // today's figures: one cheap row from summary()
  useEffect(() => {
    let dead = false;
    api
      .summary()
      .then((s) => {
        if (!dead) setSummary(s as SummaryX);
      })
      .catch(() => {
        if (!dead) setSummary(null);
      });
    return () => {
      dead = true;
    };
  }, [clock, nonce]);

  // Honest period deltas: the previous equal window, fetched from the same
  // usage API. Shown only when retention actually covers the previous window
  // and it held traffic — otherwise the line is omitted, never guessed.
  useEffect(() => {
    setPrev(null);
    if (!display || isAll(visibleRange) || visibleWindow.from >= visibleWindow.to) return; // nothing upstream of "All" to compare with
    const bounds = previousWindow(visibleWindow);
    if (dataStart > 0 && dataStart > bounds.from.getTime()) return;
    let dead = false;
    let publishTimer = 0;
    fetchUsage({ ...bounds, bucket: "hour", group_by: "none" })
      .then((r) => {
        if (dead || r.truncated) return;
        const t = sumRows(normalize(r.rows).map(toAgg));
        if (t.requests === 0) return;
        const next = {
          tokens: t.in + t.out,
          requests: t.requests,
          errors: t.errors,
          latencySum: t.latencySum,
          speed: t.latencySum > 0 ? t.out / (t.latencySum / 1000) : null,
          period: periodName(visibleRange, visibleWindow.to),
          vs: periodShort(visibleRange, visibleWindow.to),
          from: visibleWindow.from.getTime(),
          range: rangeKey(visibleRange),
        };
        publishTimer = window.setTimeout(() => {
          if (!dead) startTransition(() => setPrev(next));
        }, Math.max(0, visibleSince.current + DATA_MORPH_MS - performance.now()));
      })
      .catch(() => {
        if (!dead) setPrev(null);
      });
    return () => {
      dead = true;
      window.clearTimeout(publishTimer);
    };
  }, [display, visibleWindow, visibleRange, dataStart, nonce]);

  const reload = () => setNonce((n) => n + 1);
  /** The month was swapped for a week: read the month again, as asked, with
   *  no fallback for the two series reads this time. */
  const tryAgain = () => {
    insist.current = { key, left: 2 };
    setFallbackFor(null);
    reload();
  };
  /** Reads the given sub-queries again, and only those: a read's own Retry
   *  performs that query alone (and joins it if it is already in flight). */
  const readRef = useRef(read);
  useEffect(() => {
    readRef.current = read;
  }, [read]);
  const retryParts = useCallback((names: PartName[]) => readRef.current(names), []);

  // What did not load, for the page's notices (BOTH-02): one Retry per
  // failed read, and one shared line when every read failed.
  const failedParts = ALL_PARTS.filter((name) => parts[name].kind === "failed");
  const outage = failedParts.length === ALL_PARTS.length;
  const reasonsOf = (sources: readonly (string | null | undefined)[]): string[] => [
    ...new Set(sources.filter((r): r is string => Boolean(r))),
  ];
  const outageReasons = reasonsOf(failedParts.map((name) => (parts[name].kind === "failed" ? parts[name].reason : null)));
  const staleList = [...staleParts];
  const staleReasons = reasonsOf(staleList.map(([, reason]) => reason));
  const announce = outage
    ? "Usage didn’t load."
    : failedParts.length > 0
      ? "Some figures didn’t load."
      : staleList.length > 0
        ? "Some figures couldn’t be refreshed, showing the last reading."
        : "";


  return (
    <div className="view">
      <h1 className="sr-only">Usage</h1>
      {/* one polite status for the page's reads (it changes when a load
          outcome changes, never as figures update) */}
      <p role="status" className="sr-only" data-usage-status>{announce}</p>
      {fallen && (
        <Notice fallback action={{ label: "Retry", onClick: tryAgain }}>
          This month took too long, showing this week
        </Notice>
      )}
      {staleList.length > 0 && (
        <Notice warn action={{ label: "Retry", onClick: () => retryParts(staleList.map(([name]) => name)) }}>
          Some figures couldn’t be refreshed{staleReasons.length > 0 ? ` (${staleReasons.join("; ")})` : ""}, showing the last reading
        </Notice>
      )}
      {outage && (
        <Notice warn action={{ label: "Retry failed data", onClick: reload }}>
          Usage didn’t load{outageReasons.length > 0 ? `: ${outageReasons.join("; ")}` : ""}
        </Notice>
      )}
      <Body
        win={visibleWindow}
        range={visibleRange}
        dataStart={dataStart}
        truncated={truncated}
        metric={metric}
        setMetric={setMetric}
        groupBy={groupBy}
        setGroupBy={setGroupBy}
        speedMetric={speedMetric}
        setSpeedMetric={setSpeedMetric}
        cumulative={cumulative}
        setCumulative={setCumulative}
        parts={parts}
        retry={retryParts}
        outage={outage}
        outageReasons={outageReasons}
        ttftEstimated={ttftEstimated}
        accounts={accounts}
        accountsError={accountsError}
        quotaReporters={quotaReporters}
        keys={keys}
        models={models}
        summary={summary}
        prev={prev?.from === visibleWindow.from.getTime() && prev.range === rangeKey(visibleRange) ? prev : null}
      />
    </div>
  );
});

export default UsageView;

/* ---------- body ---------- */

const Body = memo(function Body({
  win,
  range,
  dataStart,
  truncated,
  metric,
  setMetric,
  groupBy,
  setGroupBy,
  speedMetric,
  setSpeedMetric,
  cumulative,
  setCumulative,
  parts,
  retry,
  outage,
  outageReasons,
  ttftEstimated,
  accounts,
  accountsError,
  quotaReporters,
  keys,
  models,
  summary,
  prev,
}: {
  win: Window;
  range: Range;
  dataStart: number;
  truncated: boolean;
  metric: Metric;
  setMetric: (m: Metric) => void;
  groupBy: ChartGroup;
  setGroupBy: (g: ChartGroup) => void;
  speedMetric: SpeedMetric;
  setSpeedMetric: (m: SpeedMetric) => void;
  /** Cumulative graph: each series' running total over the selected range,
   *  stacked. The switch lives in the tab strip (App); the caption that says
   *  what the drawing shows stays with the chart. */
  cumulative: boolean;
  setCumulative: (v: boolean) => void;
  /** Every sub-query's data, each on its own clock. */
  parts: Parts;
  /** Reads sub-queries again (a read's own retry). */
  retry: (names: PartName[]) => void;
  /** Every read failed: the page has one line and one Retry for all of
   *  them, so no section offers its own. */
  outage: boolean;
  /** The engine's reasons on the outage line, already said once. */
  outageReasons: string[];
  /** Which reads came from an engine that sends no first-token sample count. */
  ttftEstimated: Partial<Record<PartName, boolean>>;
  accounts: Account[] | null;
  accountsError: boolean;
  quotaReporters: QuotaReport[];
  keys: ApiKey[] | null;
  models: ModelInfo[] | null;
  summary: SummaryX | null;
  prev: Prev | null;
}) {
  const [stage, setStage] = useState(0);
  const resolved = parts.provider.kind !== 'loading';
  useEffect(() => {
    if (!resolved || stage >= 3) return;
    // The first data lands as KPI, chart, detail, then boards: each in its own
    // task, as soon as the one before it has painted. No stage waits on a
    // timer: the boards mounted 240ms late and their last row flip then ran
    // past the end of the 800ms wake-up.
    return afterPaint(() => startTransition(() => setStage(stage + 1)));
  }, [resolved, stage]);

  const boardsReady = stage >= 3;
  const detailReady = stage >= 2;
  const chartReady = stage >= 1;

  const bodyRef = useRef<HTMLDivElement>(null);
  const windowKey = rangeKey(range);
  const previousWindow = useRef(windowKey);
  useLayoutEffect(() => {
    const before = previousWindow.current;
    previousWindow.current = windowKey;
    if (before === windowKey || reducedMotion()) return;
    return batchLayout(() => {
      const body = bodyRef.current;
      if (!body || body.closest(".hidden")) return;
      const moves = [...body.querySelectorAll<HTMLElement>(".quota-row .pctbar > i")].map((bar) => {
        const ongoing = bar.getAnimations().find((animation) => !(animation instanceof CSSTransition));
        const from = ongoing ? getComputedStyle(bar).transform : "scaleX(0)";
        return { bar, from, ongoing };
      });
      return () => {
        for (const { bar, from, ongoing } of moves) {
          ongoing?.cancel();
          bar.animate([{ transform: from }, { transform: bar.style.transform }], { duration: DATA_MS, easing: EASE_OUT });
        }
      };
    });
  }, [windowKey]);

  const [modelsOpen, setModelsOpen] = useState(false);
  const [providersOpen, setProvidersOpen] = useState(false);
  const [accountsOpen, setAccountsOpen] = useState(false);
  // a phone in the hand shows fewer whole rows, and the chart's controls on
  // their own lines
  const narrow = useNarrow();
  // the two chip rows that scroll on a phone (the main chart's head and the
  // Reliability chart's key) fade their right edge while more is past it
  const chartHeadFade = useScrollFade<HTMLDivElement>();
  const speedLegendFade = useScrollFade<HTMLDivElement>();
  // a section draws on the rows its own sub-query brought; until they
  // arrive (or if they never do) it shows its own state, not another's zeros
  const rows = (name: PartName): Row[] => (parts[name].kind === "ready" ? parts[name].value : []);
  const state = (name: PartName) => parts[name].kind;
  const provRows = rows("provider");
  const modelRows = rows("model");
  const keyRows = rows("key");
  const acctRows = rows("account");
  const errRows = rows("errorKind");

  const totals = sumRows(provRows.map(toAgg));
  /** What the range measured, as the three shared figures read it
   *  (lib/metrics.ts): the same sums the Reliability chart works from. */
  const measures: Measures = {
    requests: totals.requests,
    latencySum: totals.latencySum,
    ttftSum: totals.ttftSum,
    ttftCount: totals.ttftCount,
    output: totals.out,
  };
  const tokenTotal = totals.in + totals.out;
  const freshTokens = Math.max(0, tokenTotal - totals.cached);
  // each figure is computed one way wherever it shows: the mean over the
  // rows that measured it, never over all the rows
  const ttftAvg = firstTokenMean(measures);
  const speedAvg = outputPerSecond(measures);
  const meanLatency = responseMean(measures);
  /** How each figure is taken, in one sentence with its samples; the cards
   *  and the chart carry them as tooltips and as the chart's note. */
  const ttftEstimatedHere = Boolean(ttftEstimated.provider);
  const responseNote = metricDefinition("latency", measures);
  const ttftNote = metricDefinition("ttft", measures, ttftEstimatedHere);
  const speedNote = metricDefinition("tok/s", measures);

  /* --- which provider a model row belongs to (BOTH-16): the provider the
         row's own id names, then the catalog when exactly one provider lists
         that exact id, then (where several do) the one serving in this
         range, and otherwise nobody: a neutral mark, never a guess from the
         model's name. The ids are data (the catalog's and the store's). --- */
  // (a few dozen lookups over the catalog and the provider rows: cheaper
  // to redo per render than to keep a memo the compiler cannot vouch for)
  const known = knownProviders(models ?? [], provRows.map((r) => r.group));
  const attribution = {
    known,
    catalog: indexCatalog(models ?? [], known),
    active: new Set(provRows.filter((r) => r.requests > 0).map((r) => r.group)),
  };

  /* --- boards, all over the same rows as the cards. Model ids are deduped
        across provider prefixes so pulse-alpha and opencode-go/pulse-alpha
        land on one row. --- */
  const modelBoardAll = useMemo(() => mergeRows(modelRows.map((r) => ({ ...r, group: dedupeModelKey(r.group) })))
    .filter((r) => r.requests > 0 && tok(r) > 0), [modelRows]);
  /** Each merged model's provider: read off the ids its rows were served
   *  under first (one of them may name the provider itself), else off the
   *  merged name. Null is "none known". */
  const groupProvider = new Map<string, string | null>();
  for (const r of modelRows) {
    const g = dedupeModelKey(r.group);
    if (groupProvider.get(g) == null) groupProvider.set(g, attributeModel(r.group, attribution));
  }
  for (const r of modelRows) {
    const g = dedupeModelKey(r.group);
    if (groupProvider.get(g) == null) groupProvider.set(g, attributeModel(g, attribution));
  }
  const providerForModel = (id: string): string | null => groupProvider.get(id) ?? attributeModel(id, attribution);
  const byVolume = [...modelBoardAll].sort((a, b) => tok(b) - tok(a));
  const modelTokensSum = modelBoardAll.reduce((s, r) => s + tok(r), 0);
  const fav = byVolume[0];

  /* --- latency series selection: the top 4 models by range token share.
        Automatic and honest: the four models the range actually used most. --- */
  const top4 = byVolume.slice(0, 4).map((r) => r.group);
  const seriesKeys: string[] = top4;

  /* board: the models with traffic in the range, by volume */
  const modelBoard = [...modelBoardAll].sort((a, b) => tok(b) - tok(a));

  const providerBoard = mergeRows(provRows).filter((r) => r.requests > 0).sort((a, b) => tok(b) - tok(a));
  const providerSum = providerBoard.reduce((s, r) => s + tok(r), 0);
  /* --- first view: every row over its board's token floor in the selected
        range; the rest folds behind the fade. --- */
  const modelFold = foldBoard(modelBoard, {
    tokensOf: tok,
    floor: BOARD_FOLD_TOKENS.model,
  });
  const providerFold = foldBoard(providerBoard, { tokensOf: tok, floor: BOARD_FOLD_TOKENS.provider });

  const accountById = new Map((accounts ?? []).map((a) => [a.id, a]));
  // Key scopes resolve to account labels; absent ids use a neutral provider
  // name instead of exposing the internal identifier.
  const scopeName = (id: string): string => displayAccountScope(id, accountById.get(id)?.label);

  /* --- api keys: one board from the key list, traffic joined in. Revoked
        and disabled keys collapse; usage rows without a key entry fall back. */
  const usageKeyRows = mergeRows(keyRows).filter((r) => r.requests > 0);
  const keyMeta = new Map((keys ?? []).map((k) => [k.name, k]));
  const keysBoard: { group: string; lastUsed: string; scope: string; tok: number }[] = (() => {
    if (keys === null) {
      return usageKeyRows
        .sort((a, b) => tok(b) - tok(a))
        .map((r) => ({ group: r.group, lastUsed: "—", scope: "—", tok: tok(r) }));
    }
    const fromList = keys.map((k) => {
      const u = usageKeyRows.find((r) => r.group === k.name);
      return {
        group: k.name,
        lastUsed: k.last_used ? humanStamp(new Date(k.last_used)) : "never",
        scope: k.accounts && k.accounts.length > 0 ? `only ${k.accounts.map(scopeName).join(", ")}` : "all clients",
        tok: u ? tok(u) : 0,
      };
    });
    return fromList.sort((a, b) => b.tok - a.tok || a.group.localeCompare(b.group));
  })();
  // every key's track is a share of the busiest key's traffic
  const keyTop = keysBoard.reduce((m, k) => Math.max(m, k.tok), 0);
  const activeKeys = keysBoard.filter((k) => {
    const meta = keyMeta.get(k.group);
    return keys === null || !meta?.disabled;
  });
  const revokedKeys = keysBoard.filter((k) => keyMeta.get(k.group)?.disabled);
  const [showAllKeys, setShowAllKeys] = useState(false);
  const [showRevokedKeys, setShowRevokedKeys] = useState(false);

  const accountBoard = mergeRows(acctRows).filter((r) => r.requests > 0).sort((a, b) => tok(b) - tok(a));
  const accountSum = accountBoard.reduce((s, r) => s + tok(r), 0);
  const accountFold = foldBoard(accountBoard, { tokensOf: tok, floor: BOARD_FOLD_TOKENS.account });
  const providerForAccount = (id: string, acct?: Account): string | undefined => {
    if (acct?.provider) return acct.provider;
    const low = (id || "").toLowerCase();
    for (const p of ["codex", "zai", "grok", "opencode-go"]) if (low.startsWith(p)) return p;
    return undefined;
  };
  // one row component per board; the shown rows and the fold's render the same
  const modelRow = (r: Row) => {
    const prov = providerForModel(r.group);
    return (
      <RankRow
        key={r.group || "unknown"}
        icon={prov ?? undefined}
        // the model's bar is its provider's hue too: a model belongs to a fleet
        barColor={providerColor(prov ?? undefined)}
        title={<span title={r.group || "Unknown"}>{r.group || "Unknown"}</span>}
        meta={`${fmtInt(r.requests)} req`}
        value={fmtCompact(tok(r))}
        share={modelTokensSum ? tok(r) / modelTokensSum : 0}
        bar
      />
    );
  };
  // a provider's row (and an account's, through its provider) wears the
  // provider's own series color on its dot and its bar
  const providerRow = (r: Row) => (
    <RankRow
      key={r.group || "other"}
      icon={r.group}
      barColor={providerColor(r.group)}
      title={providerLabel(r.group)}
      value={fmtCompact(tok(r))}
      share={providerSum ? tok(r) / providerSum : 0}
      bar
      pct={providerSum ? tok(r) / providerSum : 0}
    />
  );
  const accountRow = (r: Row) => {
    const acct = accountById.get(r.group);
    const prov = providerForAccount(r.group, acct);
    const series = prov === "cursor" ? "other" : prov;
    return (
      <RankRow
        key={r.group || "unknown"}
        icon={series}
        barColor={providerColor(series)}
        title={displayAccountName(acct?.label, acct?.provider ?? prov)}
        meta={`${fmtInt(r.requests)} req`}
        value={fmtCompact(tok(r))}
        share={accountSum ? tok(r) / accountSum : 0}
        bar
      />
    );
  };

  /* --- quota: every account that reports windows. Polled reporters keep
        all real windows (OpenCode Go: Rolling/Weekly/Monthly); Codex keeps
        its header pair; legacy records still parse. --- */
  const windowViews = (w: UsageWindow): QuotaWindowView => ({
    key: w.key || w.label,
    label: w.label || windowLabel(w.window_seconds ?? 0),
    pct: Math.max(0, Math.min(100, w.percent_used)),
    reset: resetFromWindow(w),
  });
  const quotaStrip: QuotaAccountView[] = (accounts ?? []).map((a) => {
    const reported = a.quota?.windows ?? [];
    const windows = reported.length > 0
      ? reported
      : a.limits?.windows?.length
        ? a.limits.windows
        : [
            a.limits?.primary ? legacyWindow(a.limits.primary, "primary") : null,
            a.limits?.secondary ? legacyWindow(a.limits.secondary, "secondary") : null,
          ].filter((w): w is UsageWindow => Boolean(w));
    return {
      id: a.id,
      name: displayAccountName(a.label, a.provider),
      provider: a.provider,
      plan: a.plan ?? providerLabel(a.provider),
      windows: windows.map(windowViews),
      stale: Boolean(a.quota?.stale),
      error: a.quota?.error,
    };
  });
  const quotaReported: QuotaAccountView[] = quotaStrip.filter((q) => q.windows.length > 0);
  // Cursor is not a pool account: its optional reporter contributes one
  // extra group when configured, and an honest "not connected" line when
  // not. Either way it is never invented.
  const cursorReport = quotaReporters.find((r) => r.provider === "cursor");
  if (cursorReport && cursorReport.windows.length > 0) {
    quotaReported.push({
      id: "cursor",
      name: displayAccountName(cursorReport.label, "cursor"),
      provider: "cursor",
      plan: "Cursor",
      windows: cursorReport.windows.map(windowViews),
      stale: Boolean(cursorReport.stale),
      error: cursorReport.error,
    });
  }
  const cursorDisconnected = cursorReport ? !cursorReport.connected && cursorReport.windows.length === 0 : false;

  /* --- failures by kind: cancel folds into client, quota reads as the 429
        rate limit it is; zeros and duplicates never render --- */
  const errAgg = new Map<string, number>();
  for (const r of errRows) {
    if (r.errors <= 0) continue;
    const raw = r.group || "other";
    const key = KIND_BUCKET[raw] ?? raw;
    errAgg.set(key, (errAgg.get(key) ?? 0) + r.errors);
  }
  const kindRows = [...errAgg.entries()]
    .map(([key, errors]) => ({
      key,
      raw: key,
      label: key === "quota" ? "Rate limit (429)" : key.charAt(0).toUpperCase() + key.slice(1),
      errors,
    }))
    .sort((a, b) => b.errors - a.errors || a.key.localeCompare(b.key));

  /* --- chart geometry: hour rows re-aggregated into LOCAL days/hours --- */
  let groups = bucketGroups(win);
  // All reads the whole store: the axis starts where the data starts, not at
  // two empty retention days
  if (isAll(range) && dataStart > 0) {
    const first = localDayKey(new Date(dataStart));
    groups = groups.filter((g) => g.key >= first);
  }
  const pick = metric === "tokens" ? tok : (r: Row) => r.requests;
  // an hour bucket maps to its local day (or its own hour slot on the 24h range)
  const localBuckets = new Map<string, string>();
  const keyOf = (r: Row): string => {
    const known = localBuckets.get(r.bucket);
    if (known !== undefined) return known;
    const local = win.bucket === "hour"
      ? String(Math.floor(Date.parse(r.bucket) / 3600_000))
      : localDayKey(new Date(r.bucket));
    localBuckets.set(r.bucket, local);
    return local;
  };
  // the last bucket is still filling in while the window ends inside it
  // (today on a day range, the running hour on a short custom span)
  const last = groups[groups.length - 1];
  const lastEnd = last
    ? win.bucket === "hour"
      ? (Number(last.key) + 1) * 3600_000
      : new Date(parseDay(last.key).setDate(parseDay(last.key).getDate() + 1)).getTime()
    : 0;
  const partial = lastEnd > win.to.getTime() ? 1 : 0;

  /* --- the KPI strip: each metric's own series over the range's buckets --- */
  const bucketIndex = new Map(groups.map((g, i) => [g.key, i]));
  const seriesOf = (fold: (acc: number, r: Row) => number, rows: Row[] = provRows) => {
    const out = groups.map(() => 0);
    for (const r of rows) {
      const i = bucketIndex.get(keyOf(r));
      if (i !== undefined) out[i] = fold(out[i], r);
    }
    return out;
  };
  const tokensSeries = seriesOf((s, r) => s + tok(r));
  const requestsSeries = seriesOf((s, r) => s + r.requests);
  const errorsSeries = seriesOf((s, r) => s + r.errors);
  const latencySeries = seriesOf((s, r) => s + r.latency_ms_sum).map((lat, i) => (requestsSeries[i] > 0 ? lat / requestsSeries[i] : null));
  // models with traffic in each bucket, from the deduped model rows
  const modelsSeen = groups.map(() => new Set<string>());
  for (const r of modelBoardAll) {
    const i = bucketIndex.get(keyOf(r));
    if (i !== undefined) modelsSeen[i].add(r.group);
  }
  const modelsSeries = modelsSeen.map((s) => s.size);
  const period = prev?.period ?? "";
  const vs = prev?.vs ?? "";

  /* --- per-model chart gating: models under 1M tokens in the selected
        range stay out of the Usage chart. The Models board and the latency
        series keep their own rules. --- */
  const modelChartSource = chartReady && groupBy === "model" ? modelRows.map((r) => ({ ...r, group: dedupeModelKey(r.group) })) : [];
  const modelChartGroups = eligibleModelGroups(modelChartSource, {
    groupOf: (r) => r.group,
    tokensOf: tok,
  });
  const modelChartRows = modelChartSource.filter((r) => modelChartGroups.has(r.group));

  const bucketKeys = groups.map((g) => g.key);
  let chartStacks: Stack[];
  if (!chartReady) chartStacks = [];
  else switch (groupBy) {
    case "model":
      chartStacks = stackSet(modelChartRows, bucketKeys, keyOf, pick,
        (g) => modelMark(g), (g) => providerColor(providerForModel(g) ?? undefined), (g) => providerForModel(g) ?? undefined);
      break;
    case "key":
      chartStacks = stackSet(keyRows, bucketKeys, keyOf, pick,
        displayKeyName, (_, index) => CHART_COLORS[index % CHART_COLORS.length], () => undefined);
      break;
    case "account":
      chartStacks = stackSet(acctRows, bucketKeys, keyOf, pick,
        (g) => displayAccountName(accountById.get(g)?.label, providerForAccount(g, accountById.get(g))),
        (_, index) => CHART_COLORS[index % CHART_COLORS.length], () => undefined);
      break;
    default:
      chartStacks = stackSet(provRows, bucketKeys, keyOf, pick);
  }

  // each series' range total: the figure beside its name in the legend
  const valueFmt = metric === "tokens" ? fmtCompact : fmtInt;
  const legendTotals = chartStacks.map((st) => st.values.reduce<number>((s, v) => s + (v ?? 0), 0));

  /* --- cumulative toggle: each series' running total over the selected
        range, stacked — the chart's top edge is the range total and the
        y-axis/tooltip follow those values. Never a fake full-store total. --- */
  const shownStacks = cumulative ? cumulativeStacks(chartStacks) : chartStacks;
  const shownTotal = cumulative ? cumulativeTotal(chartStacks) : 0;
  const chartEmpty = chartStacks.every((st) => st.values.every((v) => v == null || v === 0));

  /* --- model speed lines: latency / first token / tokens-per-second. The
        series are the top-4 models by range volume. Each line's legend
        figure is the same metric over the whole range, measured the same
        way (sums over sums, never an average of averages). --- */
  /** The figure as it is printed: a duration, or a rate with its unit. */
  const speedFmt = speedMetric === "tok/s" ? (v: number) => `${fmtRate(v)} tok/s` : fmtMs;
  /** One bucket's (or the whole range's) value for the metric on show: a
   *  request with nothing measured is no data, never an instant reply. */
  const measure = (m: Measures): number | null => measureOf(speedMetric, m);
  const speedLines: (Line & { avg: number | null; provider: string | null })[] = (() => {
    // no traffic in the range, no lines (read off the model rows this chart
    // is drawn from, whatever another sub-query is doing)
    if (!detailReady || !modelRows.some((r) => r.requests > 0) || groups.length < 2) return [];
    return seriesKeys
      .map((key) => {
        const rows = modelRows.filter((r) => dedupeModelKey(r.group) === key);
        const byBucket = new Map<string, Measures>();
        const zero = (): Measures => ({ requests: 0, latencySum: 0, ttftSum: 0, ttftCount: 0, output: 0 });
        const add = (into: Measures, r: Row) => {
          const n = ttftCountOf(r);
          into.requests += r.requests;
          into.latencySum += r.latency_ms_sum;
          into.output += r.output_tokens;
          if (n > 0) {
            into.ttftSum += r.ttft_ms_sum;
            into.ttftCount += n;
          }
        };
        const whole = zero();
        for (const r of rows) {
          const bucketKey = keyOf(r);
          const bucket = byBucket.get(bucketKey) ?? zero();
          add(bucket, r);
          add(whole, r);
          byBucket.set(bucketKey, bucket);
        }
        const values = groups.map((g) => {
          const bucket = byBucket.get(g.key);
          return bucket ? measure(bucket) : null;
        });
        const provider = providerForModel(key);
        return {
          key,
          // the compact name with its family kept (BOTH-12)
          label: modelMark(key),
          provider,
          color: providerColor(provider ?? undefined),
          icon: provider ?? undefined,
          values,
          avg: measure(whole),
        };
      })
      .sort(
        (a, b) =>
          providerOrder(providerForModel(a.key) ?? "") - providerOrder(providerForModel(b.key) ?? "") ||
          b.values.reduce<number>((s, v) => s + (v ?? 0), 0) - a.values.reduce<number>((s, v) => s + (v ?? 0), 0),
      );
  })();
  // two models whose compact names read alike are told apart by their ids
  const marksNamed = new Map<string, number>();
  for (const line of speedLines) marksNamed.set(line.label, (marksNamed.get(line.label) ?? 0) + 1);
  const speedLabel = (line: { key: string; label: string }): string => (marksNamed.get(line.label) === 1 ? line.label : line.key);

  /** The Reliability chart's title says what is drawn per; the metric's
   *  one name (BOTH-05) is the pressed option beside it, said once. */
  const speedTitle = "By model";
  const today = summary?.today;
  /** What the model rows measured over the range: the samples the chart's
   *  definition line counts. */
  const modelTotals = sumRows(modelRows.map(toAgg));
  const modelMeasures: Measures = {
    requests: modelTotals.requests,
    latencySum: modelTotals.latencySum,
    ttftSum: modelTotals.ttftSum,
    ttftCount: modelTotals.ttftCount,
    output: modelTotals.out,
  };
  const chartNote = metricDefinition(speedMetric, modelMeasures, Boolean(ttftEstimated.model));
  /** A failed read's engine message, with its colon: nothing when the engine
   *  sent none, and nothing once the same reason is already on the page. A
   *  page in outage says it in its one line above; a read that feeds more
   *  than one section (the provider read: the band, the chart, a board) says
   *  it at the first of them. */
  const said = new Set(outage ? outageReasons : []);
  const why = (part: Part<Row[]>): string => {
    if (part.kind !== "failed" || !part.reason || said.has(part.reason)) return "";
    said.add(part.reason);
    return `: ${part.reason}`;
  };
  /** The reads behind the KPI strip that failed: one line, one Retry each
   *  (none when the whole page is in outage: its one line says it). */
  const failedInStrip = outage ? [] : (Object.keys(STRIP_READS) as PartName[]).filter((name) => parts[name].kind === "failed");
  const coverage = coverageNote(range, win, dataStart);
  // phones and desks show different whole rows before "Show more"
  const shownRows = narrow ? 4 : 5;
  const chartPart = groupBy;
  const chartData = parts[chartPart];
  const modelPart = parts.model;
  const errorPart = parts.errorKind;
  // the chart's own caption is the exact days it covers, where the bar's
  // range button does not say them: a preset's or a custom span's days.
  // "All time" adds none (the button says it, the axis and the coverage
  // line say the rest)
  const rangeCaption = isAll(range) ? "" : windowDays(win);

  /* --- quota: one panel per account, one line per real usage window. The
     depth (forecast, cycles, change history) lives in Insights. --- */
  const quota = (
    <>
      {quotaReported.length === 0 && !cursorDisconnected ? (
        <div className="card">
          <p className="row text-footnote text-ink-2">No quota reported</p>
        </div>
      ) : (
        <div className="quota-grid quota-grid--fill">
          {quotaReported.map((q) => (
            <QuotaCard key={q.id} account={q} />
          ))}
          {cursorDisconnected && (
            <div className="card quota-card">
              <i className="edge" style={{ "--edge": providerColor("other") } as CSSProperties} aria-hidden="true" />
              <div className="quota-card-head">
                <span className="quota-card-title">
                  <span className="quota-card-name">Cursor</span>
                </span>
              </div>
              <p className="text-footnote text-ink-2">Not connected · no usage reporter</p>
            </div>
          )}
        </div>
      )}
    </>
  );

  const groupByControl = (
    <div className="groupby">
      <span>Group by</span>
      <MenuButton
        ariaLabel="Group by"
        caret="select"
        items={[
          { value: "provider", label: "Provider" },
          { value: "model", label: "Model" },
          { value: "key", label: "Key" },
          { value: "account", label: "Account" },
        ]}
        value={groupBy}
        onChange={(v) => setGroupBy(v as ChartGroup)}
      />
    </div>
  );

  /** One leaderboard: its title in the head, whole rows under it, the rest
   *  behind "Show more". A section still loading holds its card; one whose
   *  read failed says so where the rows would be. */
  const board = (
    name: PartName,
    title: string,
    emptyNote: string,
    rows: ReactNode[],
    hidden: ReactNode[],
    open: boolean,
    toggle: () => void,
    more: string,
    rest?: ReactNode,
  ) => {
    const part = parts[name];
    if (part.kind === "loading") return <Skeleton rows={4} />;
    if (part.kind === "failed") {
      // the provider and model reads are retried from the strip above; in an
      // outage the page's one line retries everything
      const own = !outage && name !== "provider" && name !== "model";
      return <Failed note={<>{title} didn’t load{why(part)}</>} onRetry={own ? () => retry([name]) : undefined} />;
    }
    if (rows.length + hidden.length === 0) {
      return (
        <div className="card">
          <Empty note={emptyNote} />
        </div>
      );
    }
    return (
      <div className="card barlist list-cq">
        <div className="list-head">
          <span>{title}</span>
        </div>
        {rows}
        {hidden.length > 0 && (
          <Fold
            open={open}
            // whole rows only, up to the count this screen shows: never a
            // half row under the button
            peekRows={Math.max(1, shownRows - rows.length)}
            moreLabel={more}
            lessLabel="Show fewer"
            onToggle={toggle}
          >
            {hidden}
          </Fold>
        )}
        {rest}
      </div>
    );
  };

  /** Top keys: the first rows whole, then "Show all" for the rest (the
      list is read, never folded by volume). */
  const keysCard = () => {
    const part = parts.key;
    if (part.kind === "loading") return <Skeleton rows={4} />;
    if (part.kind === "failed") return <Failed note={<>Top keys didn’t load{why(part)}</>} onRetry={outage ? undefined : () => retry(["key"])} />;
    if (activeKeys.length === 0 && revokedKeys.length === 0) {
      return (
        <div className="card">
          <Empty note="No keys yet" />
        </div>
      );
    }
    return (
      <div className="card barlist list-cq">
        <div className="list-head">
          <span>Top keys</span>
        </div>
        {(showAllKeys ? activeKeys : activeKeys.slice(0, shownRows)).map((r) => (
          <KeyRow key={r.group || "unknown"} row={r} top={keyTop} />
        ))}
        {activeKeys.length > shownRows && (
          <button onClick={() => setShowAllKeys((v) => !v)} className="link-btn link-btn--quiet">
            {showAllKeys ? "Show fewer" : `Show all ${fmtInt(activeKeys.length)} keys`}
          </button>
        )}
        {revokedKeys.length > 0 && (
          <button onClick={() => setShowRevokedKeys((v) => !v)} className="link-btn link-btn--quiet">
            {showRevokedKeys ? "Hide" : "Show"} {fmtInt(revokedKeys.length)} revoked
          </button>
        )}
        {showRevokedKeys && revokedKeys.map((r) => <KeyRow key={r.group || "unknown"} row={r} top={keyTop} revoked />)}
        <p className="list-foot list-foot--line">Revoke or enable in Settings</p>
      </div>
    );
  }

  /* --- the main chart's key: dot, name, value, one chip per series --- */
  const chartLegend = chartEmpty ? null : (
    <div className={`legend${narrow ? " legend--scroll" : ""}`}>
      {chartStacks.map((st, i) => (
        <LegendChip
          key={`${groupBy}:${st.key}`}
          series={st}
          value={legendTotals[i]}
          format={metric === "requests" ? wholeNumber : valueFmt}
          note={groupBy === "model" && providerForModel(st.key) !== null ? providerLabel(providerForModel(st.key) ?? undefined) : undefined}
        />
      ))}
    </div>
  );
  /* The key changes with the chart, in the same commit: its values count up
     and its chips FLIP while the paths morph, so one change is one wave. */

  /** The chart's key, the line it arrives on, or nothing (an empty chart). */
  const legendRow = !chartReady || chartData.kind === "loading" ? <SkLine wide /> : chartLegend;

  return (
    <div ref={bodyRef}>
      {/* 1 · overview — the range in five figures, each over its own series. */}
      <section>
        <div className="sec-head">
          <h2 className="sec-title">Overview</h2>
          {truncated && (
            <span role="status" className="text-caption tnum text-warn" title="The store's row cap cut this result short: the totals are partial">
              Partial data
            </span>
          )}
        </div>
        {/* A read behind these figures that did not load gets one line, with
            that read's one Retry (BOTH-02). The figures it left blank keep
            their labels over a dash; when every read failed, the page's one
            line above retries all of them and none of these show. */}
        {failedInStrip.map((name) => (
          <Notice key={name} warn className="notice-line--strip" action={{ label: "Retry", onClick: () => retry([name]) }}>
            {STRIP_READS[name]} didn’t load{why(parts[name])}
          </Notice>
        ))}
        {coverage && <p className="coverage">{coverage}</p>}
        <div className="kpi-grid">
          <KpiCard
            lead
            label="Tokens"
            figure={<MotionNumber value={tokenTotal} format={fmtCompact} />}
            state={state("provider")}
            delta={delta(tokenTotal, prev?.tokens, period, vs)}
            caption={
              <>
                {totals.cached > 0 && (
                  <span title={`${fmtCompact(freshTokens)} uncached`}>
                    {fmtPct(totals.cached, tokenTotal, 1)} cached
                  </span>
                )}
                {fav && (
                  <span title={`Top model: ${fav.group} (${fmtPct(tok(fav), modelTokensSum, 0)} of tokens)`}>
                    Top {modelMark(fav.group)} · {fmtPct(tok(fav), modelTokensSum, 0)}
                  </span>
                )}
                {today && (
                  <span data-secondary title="Tokens so far today (UTC day)">
                    Today {fmtCompact(today.tokens_in + today.tokens_out)}
                  </span>
                )}
              </>
            }
            series={tokensSeries}
            partial={partial}
          />
          <KpiCard
            label="Requests"
            figure={<MotionNumber value={totals.requests} format={wholeNumber} />}
            state={state("provider")}
            delta={delta(totals.requests, prev?.requests, period, vs)}
            caption={
              <>
                {/* every usage total leaves client cancels out, said once here */}
                <span title="Requests, failures, tokens and response time all leave out requests the client cancelled">
                  Excludes cancelled requests
                </span>
                {summary && <span title="Requests in the last minute">{fmtInt(summary.requests_per_minute)} req/min</span>}
                {today && (
                  <span data-secondary title="Requests so far today (UTC day)">
                    Today {fmtInt(today.requests)}
                  </span>
                )}
              </>
            }
            series={requestsSeries}
            partial={partial}
          />
          <KpiCard
            label={METRIC_LABELS.latency}
            about={responseNote}
            figure={meanLatency == null ? "—" : <MotionNumber value={meanLatency} format={fmtMs} />}
            state={state("provider")}
            delta={meanLatency == null ? null : delta(meanLatency, prev && prev.requests > 0 ? prev.latencySum / prev.requests : null, period, vs)}
            caption={
              <>
                <span title={ttftNote}>
                  {METRIC_LABELS.ttft} {ttftAvg == null ? "—" : fmtMs(ttftAvg)}
                </span>
                <span title={speedNote}>
                  {METRIC_LABELS["tok/s"]} {speedAvg == null ? "—" : fmtRate(speedAvg)}
                </span>
              </>
            }
            series={latencySeries}
            partial={partial}
          />
          <KpiCard
            label="Models"
            figure={<MotionNumber value={modelBoard.length} format={wholeNumber} />}
            state={state("model")}
            // the figure is the models that served traffic in this range and
            // the caption says so (BOTH-04: it used to show Settings' enabled
            // count, a different population, under this figure)
            caption={<span title="Models that served traffic in this range">with traffic</span>}
            series={modelsSeries}
            partial={partial}
          />
          <KpiCard
            label="Failures"
            figure={<MotionNumber value={totals.errors} format={wholeNumber} />}
            state={state("provider")}
            delta={delta(totals.errors, prev?.errors, period, vs)}
            caption={
              <>
                <span>{fmtPct(totals.errors, totals.requests, 1)} of requests</span>
                {today && (
                  <span data-secondary title="Errors so far today (UTC day)">
                    Today {fmtInt(today.errors)}
                  </span>
                )}
              </>
            }
            series={errorsSeries}
            partial={partial}
          />
        </div>
      </section>

      {/* 2 · the main chart, the whole row. Desk: its controls on one line,
          the key under them. Phone: the title and the metric on the first
          line, Group by and the key as one row that scrolls, then the days
          and the Cumulative switch (the strip's "..." card has no room
          there). The title names the chart once; the metric and the
          grouping are the controls' own words, beside it. */}
      <div className="card chart-card chart-panel mt-4" data-main-chart="">
        <div className="chart-head">
          <div className="chart-head-row">
            <div className="card-title">
              Over time
              {!narrow && rangeCaption && <span className="range-cap range-cap--desktop tnum">{rangeCaption}</span>}
            </div>
            <div className="card-tools">
              {narrow ? null : groupByControl}
              <Segmented
                ariaLabel="Metric"
                options={[
                  { value: "tokens", label: "Tokens" },
                  { value: "requests", label: "Requests" },
                ]}
                value={metric}
                onChange={setMetric}
              />
            </div>
          </div>
          {/* a phone's row always stands (it carries Group by); a desk's
              only while it has a key or the line where the key is arriving,
              so an empty chart leaves no blank row under its controls */}
          {(narrow || legendRow) && (
            <div ref={chartHeadFade} className={`chart-head-row${narrow ? " chart-head-row--scroll" : ""}`}>
              {narrow && groupByControl}
              {legendRow}
            </div>
          )}
          {cumulative && !chartEmpty && (
            <p className="legend-note">
              Total {metric === "tokens" ? `${fmtCompact(shownTotal)} tokens` : `${fmtInt(shownTotal)} requests`}
            </p>
          )}
          {narrow && (
            <div className="chart-head-row chart-head-row--sub">
              {rangeCaption && <span className="range-cap tnum">{rangeCaption}</span>}
              <label className="cum-toggle">
                Cumulative
                <Switch checked={cumulative} onChange={setCumulative} label="Cumulative graph" />
              </label>
            </div>
          )}
        </div>
        {(!chartReady || chartData.kind === "loading") ? (
          <div className={narrow ? "chart-phone" : ""}><SkLines tall /></div>
        ) : chartData.kind === "failed" ? (
          <Failed note={<>This chart didn’t load{why(chartData)}</>} />
        ) : chartEmpty ? (
          <Empty
            note={
              groupBy === "model" && modelChartSource.length > 0
                ? `No model over ${fmtCompact(MODEL_CHART_TOKEN_THRESHOLD)} tokens in this range`
                : "No traffic"
            }
          />
        ) : (
          <div className={narrow ? "chart-phone" : ""}>
            <UsageChart
              groups={groups}
              stacks={shownStacks.map((stack) => ({ ...stack, key: `${groupBy}:${stack.key}` }))}
              valueFmt={valueFmt}
              ariaLabel={`${cumulative ? "cumulative " : ""}${metric} by ${groupBy} for the selected range`}
              partial={partial}
            />
          </div>
        )}
      </div>

      {/* 3 · reliability: what was slow (the four models the range used
          most), and beside it what failed — or, on a good day, that nothing
          did. The column is always there: nothing below moves when the
          answer arrives. */}
      <div className="duo">
        <section className="sec span-7">
          <div className="sec-head">
            <h2 className="sec-title">Reliability</h2>
          </div>
          {(!detailReady || modelPart.kind === "loading") ? (
            <ChartSkeleton note />
          ) : modelPart.kind === "failed" ? (
            <Failed note={<>Model timings didn’t load{why(modelPart)}</>} />
          ) : speedLines.length === 0 ? (
            // nothing streamed in the window: nothing to time, said where
            // the chart would have stood
            <div className="card">
              <Empty note="No replies to time" />
            </div>
          ) : (
            <div className="card chart-card">
              <div className="chart-head">
                <div className="chart-head-row">
                  <div className="card-title">{speedTitle}</div>
                    <div className="card-tools">
                      {/* the three measurements under their one name each
                          (BOTH-05); where the card is too narrow for them on
                          one line, the names wrap inside their options */}
                      <Segmented
                        ariaLabel="Speed metric"
                        wrap
                        options={[
                          { value: "latency", label: METRIC_LABELS.latency },
                          { value: "ttft", label: METRIC_LABELS.ttft },
                          { value: "tok/s", label: METRIC_LABELS["tok/s"] },
                        ]}
                        value={speedMetric}
                        onChange={setSpeedMetric}
                      />
                    </div>
                  </div>
                  {/* the key, same row style as the Usage chart's: the plot
                      below keeps the whole card width for its lines. A model
                      is its compact name with the family kept, then the
                      provider it belongs to (BOTH-12). */}
                  <div ref={speedLegendFade} className={`legend${narrow ? " legend--scroll" : ""}`}>
                    {speedLines.map((line) => {
                      const measured = line.values.some((v) => typeof v === "number" && Number.isFinite(v));
                      return (
                        <span
                          key={line.key}
                          style={measured ? undefined : { color: "var(--color-ink-3)" }}
                          title={measured ? undefined : `${line.label}: no data in this range`}
                        >
                          <Mark color={line.color} />
                          <span className="legend-name">{speedLabel(line)}</span>
                          {line.provider && <span className="legend-prov">{providerLabel(line.provider)}</span>}
                          {measured && line.avg != null && <span className="legend-value tnum">{speedFmt(line.avg)}</span>}
                        </span>
                      );
                    })}
                  </div>
                  {/* how the metric on show is measured, and over how many samples */}
                  <p className="legend-note" data-metric-definition>{chartNote}</p>
                </div>
                <div className={narrow ? "chart-phone" : ""}>
                  <SpeedChart
                    groups={groups}
                    lines={speedLines}
                    valueFmt={speedFmt}
                    ariaLabel={`${METRIC_LABELS[speedMetric]} per model over the window`}
                    partial={partial}
                    duration={speedMetric !== "tok/s"}
                  />
                </div>
              </div>
          )}
        </section>

        <section className="sec span-5">
          <div className="sec-head">
            <h2 className="sec-title">Errors by kind</h2>
            {errorPart.kind === "ready" && kindRows.length > 0 && state("provider") !== "ready" && (
              <span className="sec-note" title="The failures total comes from the provider read, which didn’t load">Total unavailable</span>
            )}
          </div>
          {(!detailReady || errorPart.kind === "loading") ? (
            <Skeleton rows={4} />
          ) : errorPart.kind === "failed" ? (
            <Failed note={<>Failures by kind didn’t load{why(errorPart)}</>} onRetry={outage ? undefined : () => retry(["errorKind"])} />
          ) : kindRows.length === 0 ? (
            <div className="card">
              <Empty note="No failed requests" />
            </div>
          ) : (
            <ErrorsCard kindRows={kindRows.filter((r) => r.errors > 0)} narrow={narrow} />
          )}
        </section>
      </div>

      {/* 4 · quota: every account that reports a window, one panel each,
          its provider's mark on the leading edge. The depth (forecast,
          cycles, change history) lives in Insights. */}
      <section className="sec">
        <div className="sec-head">
          <h2 className="sec-title">Quota</h2>
          {accountsError && (
            <span role="status" className="sec-note text-warn flex items-center gap-1">
              <Glyph name="alert" />
              Stale reading
            </span>
          )}
        </div>
        {!detailReady || (accounts === null && !accountsError) ? (
          <div className="quota-grid quota-grid--fill">
            <Skeleton rows={2} />
            <Skeleton rows={3} />
            <Skeleton rows={2} />
            <Skeleton rows={1} />
          </div>
        ) : (
          quota
        )}
      </section>

      <div>
      {boardsReady ? (
        <>
          {/* 5 · models + providers — one row, one row component. */}
          <div className="duo">
            <section className="sec span-6">
              {board("model", "Top models", "No traffic", modelFold.shown.map(modelRow), modelFold.hidden.map(modelRow), modelsOpen, () => setModelsOpen((v) => !v), showMore(modelFold.hidden.length, "model"))}
            </section>
            <section className="sec span-6">
              {board("provider", "Top providers", "No traffic", providerFold.shown.map(providerRow), providerFold.hidden.map(providerRow), providersOpen, () => setProvidersOpen((v) => !v), showMore(providerFold.hidden.length, "provider"))}
            </section>
          </div>

          {/* 6 + 7 · accounts, and the keys that traffic came in on. */}
          <div className="duo">
            <section className="sec span-6">
              {board("account", "Top accounts", "No traffic", accountFold.shown.map(accountRow), accountFold.hidden.map(accountRow), accountsOpen, () => setAccountsOpen((v) => !v), showMore(accountFold.hidden.length, "account"))}
            </section>
            <section className="sec span-6">
              {keysCard()}
            </section>
          </div>
        </>
      ) : <Skeleton rows={4} className="mt-4" />}
      </div>
    </div>
  );
});

function LegendChip({ series, value, format, note }: {
  series: Stack;
  value: number;
  format: (value: number) => string;
  /** The provider a model's series belongs to, after its name: the dot
   *  carries the hue and the word says whose it is. */
  note?: string;
}) {
  const ref = useFlipPosition<HTMLSpanElement>();
  return (
    <span ref={ref}>
      <Mark color={series.color} />
      <span className="legend-name">{series.label}</span>
      {note && <span className="legend-prov">{note}</span>}
      <span className="legend-value tnum"><MotionNumber value={value} format={format} /></span>
    </span>
  );
}

/* ---------- pieces ---------- */

/** A plot fills whatever CSS gives `.chart-fill`: a share of the width on
 *  its own, or the room a column has beside a taller one (see index.css). */
function Plot({ children }: { children: (height: number, width: number) => ReactNode }) {
  const { ref, height, width } = useBox<HTMLDivElement>();
  return <div ref={ref} className="chart-fill">{width > 0 && <Suspense fallback={<SkLines />}>{children(Math.max(140, height), width)}</Suspense>}</div>;
}

function UsageChart({
  groups,
  stacks,
  valueFmt,
  ariaLabel,
  partial,
}: {
  groups: { key: string; label: string }[];
  stacks: Stack[];
  valueFmt: (n: number) => string;
  ariaLabel: string;
  partial: number;
}) {
  return (
    <Plot>
      {(height, width) => (
        <StackChart
          groups={groups}
          stacks={stacks}
          height={height}
          measuredWidth={width}
          valueFmt={valueFmt}
          ariaLabel={ariaLabel}
          partial={partial}
          draw
        />
      )}
    </Plot>
  );
}

function SpeedChart({
  groups,
  lines,
  valueFmt,
  ariaLabel,
  partial,
  duration,
}: {
  groups: { key: string; label: string }[];
  lines: Line[];
  valueFmt: (n: number) => string;
  ariaLabel: string;
  partial: number;
  /** The values are milliseconds: the axis reads as a duration. */
  duration: boolean;
}) {
  return (
    <Plot>
      {(height, width) => (
        <LineChart
          groups={groups}
          lines={lines}
          height={height}
          measuredWidth={width}
          valueFmt={valueFmt}
          ariaLabel={ariaLabel}
          partial={partial}
          // a duration axis reads in one unit for the whole scale: 45s, 30s,
          // 15s (ms under a second), never a raw count of milliseconds
          duration={duration}
        />
      )}
    </Plot>
  );
}

/** A moment in words: "Dec 7, 03:55", with the year once it is not this
 *  one. A key's last use reads as a time, not as a stamp to decode. */
function humanStamp(d: Date): string {
  const hm = `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
  return d.getFullYear() === new Date().getFullYear() ? `${fmtDay(d)}, ${hm}` : `${fmtDay(d)}, ${d.getFullYear()}, ${hm}`;
}

/** A key as one bar-list row: its name, then when it was last used and what
 *  it can reach, and the traffic it carried (its track is a share of the
 *  busiest key's). */
function KeyRow({ row, top, revoked }: { row: { group: string; lastUsed: string; scope: string; tok: number }; top: number; revoked?: boolean }) {
  const name = displayKeyName(row.group);
  return (
    <RankRow
      className={revoked ? "rank-row--muted" : ""}
      title={name}
      sub={`Last used ${row.lastUsed} · ${row.scope}`}
      value={row.tok > 0 ? fmtCompact(row.tok) : "—"}
      share={top > 0 ? row.tok / top : 0}
      bar
    />
  );
}

/* ---------- fold ---------- */

/** Whole rows before "Show more" on a phone; a desk shows one more. */
const ERROR_ROWS_PHONE = 3;
const ERROR_ROWS_DESK = 4;

/** The failures as a bar list: every kind on one line, its count, and a
 *  track proportional to the worst kind — whole rows, then "Show more",
 *  expanding in place. A list that fits shows no toggle. Its figures (the
 *  total, its share of requests) sit in the section's head. */
function ErrorsCard({ kindRows, narrow }: {
  kindRows: { key: string; raw: string; label: string; errors: number }[];
  narrow: boolean;
}) {
  const [open, setOpen] = useState(false);
  const shown = narrow ? ERROR_ROWS_PHONE : ERROR_ROWS_DESK;
  const most = kindRows[0]?.errors ?? 1;

  return (
    <div className="card barlist list-cq">
      <Fold
        open={open || kindRows.length <= shown}
        peekRows={shown}
        moreLabel="Show more"
        lessLabel="Show less"
        onToggle={kindRows.length > shown ? () => setOpen((v) => !v) : undefined}
      >
        {kindRows.map((r) => (
          <RankRow
            key={r.key}
            title={
              <span title={r.raw}>{r.label}</span>
            }
            value={fmtInt(r.errors)}
            share={r.errors / most}
            bar
            barColor="var(--color-bad)"
          />
        ))}
      </Fold>
    </div>
  );
}

/* ---------- helpers ---------- */

const tok = (r: Row) => r.input_tokens + r.output_tokens;

/** Model ids are deduped across the providers' own prefixes, so pulse-alpha
 *  and opencode-go/pulse-alpha land on one row. */
function dedupeModelKey(id: string): string {
  return id.replace(/^(opencode-go|openai|anthropic|zai|grok)\//, "");
}

/** ttft_count with a safe fallback for older backends that omit it. */
function ttftCountOf(r: Row): number {
  return r.ttft_count ?? (r.ttft_ms_sum > 0 ? r.requests : 0);
}

/* ---------- quota cards ---------- */

/** One account's quota as its own panel: a title row, then one line per real
 *  usage window — label, bar, percent, and when it resets. The reset column
 *  is captioned once per panel instead of repeating "resets in" on every
 *  row, which is what made the old shared strip read as a ledger. The
 *  provider's mark is the panel's leading edge; the forecast lines live in
 *  Insights. */
function QuotaCard({ account }: { account: QuotaAccountView }) {
  const hasReset = account.windows.some((w) => w.reset);
  return (
    <div className="card quota-card">
      <i className="edge" style={{ "--edge": providerColor(account.provider === "cursor" ? "other" : account.provider) } as CSSProperties} aria-hidden="true" />
      <div className="quota-card-head">
        <span className="quota-card-title">
          <span className="quota-card-name" title={account.name}>{account.name}</span>
        </span>
        {account.stale ? (
          <span className="quota-stale" title={account.error || "The last usage check failed"}>
            Stale
          </span>
        ) : (
          hasReset && <span className="quota-reset-hint">resets in</span>
        )}
      </div>
      {account.windows.map((w) => (
        <QuotaWindowRow key={w.key} label={w.label} pct={w.pct} reset={w.reset} />
      ))}
    </div>
  );
}

/* ---------- rows/format helpers ---------- */

/** `flag.estimated` is set when a row came without `ttft_count` (an engine
 *  before it sent one): the first-token average over these rows is then an
 *  estimate, which its definition says. */
function normalize(rows: Row[] | undefined, flag?: { estimated: boolean }): Row[] {
  // omitempty drops group on empty values; the page keys rows by it
  if (!rows) return [];
  for (const r of rows) {
    r.group ??= "";
    if (r.ttft_count === undefined) {
      if (flag) flag.estimated = true;
      r.ttft_count = r.ttft_ms_sum > 0 ? r.requests : 0;
    }
  }
  return rows;
}

function toAgg(r: Row): AggRow {
  return {
    bucket: r.bucket,
    group: r.group,
    requests: r.requests,
    errors: r.errors,
    input_tokens: r.input_tokens,
    output_tokens: r.output_tokens,
    cached_tokens: r.cached_tokens,
    latency_ms_sum: r.latency_ms_sum,
    ttft_ms_sum: r.ttft_ms_sum,
    ttft_count: ttftCountOf(r),
  };
}

/** Collapse bucket rows into one row per group (provider/model/key/account). */
function mergeRows(rows: Row[]): Row[] {
  const map = new Map<string, Row>();
  for (const r of rows) {
    const cur = map.get(r.group);
    if (!cur) {
      map.set(r.group, { ...r, ttft_count: ttftCountOf(r) });
      continue;
    }
    cur.requests += r.requests;
    cur.errors += r.errors;
    cur.input_tokens += r.input_tokens;
    cur.output_tokens += r.output_tokens;
    cur.cached_tokens += r.cached_tokens;
    cur.latency_ms_sum += r.latency_ms_sum;
    cur.ttft_ms_sum += r.ttft_ms_sum;
    cur.ttft_count = (cur.ttft_count ?? 0) + ttftCountOf(r);
  }
  return [...map.values()];
}

/**
 * The chart's x-axis, in the browser's timezone. Hour rows (always what the
 * engine is asked for) re-aggregate into LOCAL calendar days on the day
 * ranges — midnight boundaries are the browser's, not the engine's — and
 * into local hour slots on the 24h range.
 */
function bucketGroups(win: Window): { key: string; label: string }[] {
  const out: { key: string; label: string }[] = [];
  if (win.bucket === "hour") {
    // whole hours from the window start; a slot is its epoch-hour index
    let t = startOfHour(win.from).getTime();
    const end = win.to.getTime();
    while (t < end) {
      const d = new Date(t);
      out.push({
        key: String(Math.floor(t / 3600_000)),
        // uniform hour stamps — a date dropped among hour ticks reads as noise
        label: `${d.getHours()}h`,
      });
      t += 3600_000;
    }
    return out;
  }
  const start = localMidnight(win.from);
  const end = win.to.getTime();
  // setDate walks local midnights safely across DST; a bucket that starts at
  // or after `to` holds nothing (half-open window)
  for (let i = 0; ; i++) {
    const d = new Date(start);
    d.setDate(d.getDate() + i);
    if (d.getTime() >= end) break;
    out.push({ key: localDayKey(d), label: fmtDay(d) });
  }
  return out;
}

/** One series per group over an explicit key axis (empty buckets stay 0).
 *  labelOf/colorOf/iconOf let the same builder stack by provider or by
 *  model — the provider rides with the series. */
function stackSet(
  rows: Row[],
  keys: string[],
  keyOf: (r: Row) => string,
  pick: (r: Row) => number,
  labelOf: (group: string) => string = providerLabel,
  colorOf: (group: string, index: number) => string = providerColor,
  iconOf: (group: string) => string | undefined = (g) => g,
): Stack[] {
  const byGroup = new Map<string, Map<string, number>>();
  for (const r of rows) {
    const k = keyOf(r);
    const group = r.group || "other";
    let m = byGroup.get(group);
    if (!m) {
      m = new Map();
      byGroup.set(group, m);
    }
    m.set(k, (m.get(k) ?? 0) + pick(r));
  }
  return [...byGroup.entries()]
    .sort(
      (a, b) =>
        providerOrder(a[0]) - providerOrder(b[0]) ||
        [...b[1].values()].reduce((s, v) => s + v, 0) - [...a[1].values()].reduce((s, v) => s + v, 0),
    )
    .map(([group, m], index) => ({
      key: group,
      label: labelOf(group),
      color: colorOf(group, index),
      icon: iconOf(group),
      values: keys.map((k) => m.get(k) ?? 0),
    }));
}


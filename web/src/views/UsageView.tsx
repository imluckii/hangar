import { lazy, memo, startTransition, Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { api } from "../api/client";
import { BOARD_FOLD_TOKENS, foldBoard, showMore } from "../lib/fold";
import type { AggRow } from "../lib/ranges";
import { isAll, parseDay, periodName, previousWindow, rangeKey, rangeLabel, resolveWindow, sumRows, windowDays, type Range, type RangePresentation, type Window } from "../lib/ranges";
import type { Account, AggRow as WireRow, ApiKey, LimitWindow, ModelInfo, QuotaReport, Summary, UsageWindow } from "../api/types";
import type { Stack } from "../charts/StackChart";
import type { Line } from "../charts/LineChart";
import { afterPaint } from "../lib/frame";
import { useBox } from "../charts/useMeasure";
import { useOverlayInterval } from "../charts/overlay";
import { providerColor, providerLabel, providerOrder, SERIES, tailCode } from "../lib/palette";
import { displayAccountName, displayAccountScope, displayKeyName } from "../lib/identity";
import { Dot, Empty, Failed, Fold, Glyph, KpiCard, MenuButton, Notice, QuotaWindowRow, RankRow, Segmented, Skeleton, Switch } from "../components/ui";
import { DATA_MORPH_MS, SNAPPY, batchLayout, reducedMotion, useFlipPosition } from "../lib/motion";
import { MotionNumber, wholeNumber } from "../components/MotionNumber";
import { useNarrow } from "../useNarrow";
import { useScrollFade } from "../useScrollFade";
import { FALLBACK_RANGE, failureNote, isMonth, isTimeout } from "../resilience";
import { fmtCompact, fmtDay, fmtInt, fmtMs, fmtPct, fmtStamp, localDayKey, localMidnight, resetSpan, shortDuration, startOfHour } from "../lib/format";
import { cumulativeStacks, cumulativeTotal, eligibleModelGroups, MODEL_CHART_TOKEN_THRESHOLD } from "../lib/series";

const loadStackChart = () => import("../charts/StackChart");
const StackChart = lazy(() => loadStackChart().then(({ StackChart }) => ({ default: StackChart })));
const LineChart = lazy(() => import("../charts/LineChart").then(({ LineChart }) => ({ default: LineChart })));

const CHART_COLORS = Object.values(SERIES);

type Metric = "tokens" | "requests";
type SpeedMetric = "latency" | "ttft" | "tok/s";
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
 * section in place with a retry, and everything else keeps what it has.
 */
type Part<T> = { kind: "loading" } | { kind: "failed"; message: string } | { kind: "ready"; value: T };
type Parts = Record<PartName, Part<Row[]>>;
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

const OFFLINE = "The engine didn’t answer. Try again in a moment";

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
 *  window, and the caption that says what it compares with ("+12% from last
 *  7 days"). Neutral for everything — no celebration either way; the green
 *  and red stay reserved for health. Null unless the numbers are real: no
 *  window to compare with, or nothing in it. */
function delta(cur: number, before: number | null | undefined, period: string): { pct: number; text: string } | null {
  if (before == null || !Number.isFinite(before) || before <= 0 || !period || !Number.isFinite(cur)) return null;
  const pct = Math.round(((cur - before) / before) * 100);
  if (pct === 0) return { pct: 0, text: `Flat from ${period}` };
  return { pct, text: `${pct > 0 ? "+" : "−"}${Math.abs(pct)}% from ${period}` };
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
  /** A refresh failed while the last good numbers stayed on screen. */
  const [refreshError, setRefreshError] = useState<string | null>(null);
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
  /** "Try this month again": that one read gets no fallback. */
  const insist = useRef(false);
  /** The read in flight; an older one landing late is dropped. */
  const generation = useRef(0);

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
    void loadStackChart();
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
   * Reads the given sub-queries for the window on screen and files each
   * answer where it belongs. A section whose data is already on screen keeps
   * it through a failed refresh (the page then says so once); a section that
   * never got its data says so itself and offers its own retry.
   *
   * The engine buckets by UTC day, so the panel always asks for HOUR rows
   * and re-aggregates into the browser's own calendar days client-side.
   */
  const read = useCallback(
    async (names: PartName[]) => {
      const mine = ++generation.current;
      lastReadAt.current = new Date();
      const q = { from: win.from, to: win.to, bucket: "hour" as const, localDays: win.bucket === "day" };
      const answers = await Promise.all(
        names.map(async (name) => {
          try {
            return { name, ok: true as const, reply: await fetchUsage({ ...q, group_by: GROUP_OF[name] }) };
          } catch (err) {
            return { name, ok: false as const, err };
          }
        }),
      );
      if (mine !== generation.current) return; // a newer read supersedes this one
      // The series themselves ran out of time on a month: read this week
      // instead, once. Never a loop, and never against an explicit
      // "again".
      const seriesTimedOut = answers.some(
        (a) => !a.ok && isTimeout(a.err) && (a.name === "provider" || a.name === "model"),
      );
      if (seriesTimedOut && !fallen && isMonth(range) && !insist.current) {
        setFallbackFor(key);
        return;
      }
      insist.current = false;
      const before = partsRef.current;
      const next = { ...before };
      let missed: string | null = null;
      for (const a of answers) {
        if (a.ok) {
          next[a.name] = { kind: "ready", value: normalize(a.reply.rows) };
          meta.current.truncated[a.name] = Boolean(a.reply.truncated);
          if (a.name === "provider") meta.current.start = a.reply.data_start ?? 0;
        } else if (before[a.name].kind === "ready") {
          missed = failureNote(a.err, OFFLINE);
        } else {
          next[a.name] = { kind: "failed", message: failureNote(a.err, OFFLINE) };
        }
      }
      partsRef.current = next;
      visibleSince.current = performance.now();
      startTransition(() => {
        setParts(next);
        setDisplay({ range: shownRange, win, requested: key });
        setDataStart(meta.current.start);
        setTruncated(Object.values(meta.current.truncated).some(Boolean));
        setRefreshError(missed);
        onRangeApplied({ requested: key, applied: shownRange, window: win });
      });
    },
    [win, fallen, range, key, shownRange, onRangeApplied],
  );

  useEffect(() => {
    // A minute tick moves `to` but not the period: refresh quietly instead of
    // flashing a skeleton every 60 seconds.
    const periodKey = `${rangeKey(shownRange)}|${win.from.getTime()}`;
    if (periodRef.current !== periodKey) {
      // Keep the displayed window together until the next batch settles.
      periodRef.current = periodKey;
      meta.current = { start: 0, truncated: {} };
      partsRef.current = LOADING;
      setRefreshError(null);
    }
    void read(ALL_PARTS);
    return () => {
      generation.current += 1; // what this read started is no longer wanted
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
  /** The month was swapped for a week: read the month again, as asked. */
  const tryAgain = () => {
    insist.current = true;
    setFallbackFor(null);
    reload();
  };
  /** One section's own retry: only what it is missing is read again. */
  const latestRead = useRef(read);
  useEffect(() => { latestRead.current = read; }, [read]);
  const retryPart = useCallback((name: PartName) => void latestRead.current([name]), []);


  return (
    <div className="view">
      <h1 className="sr-only">Usage</h1>
      {fallen && (
        <Notice fallback action={{ label: "Try this month again", onClick: tryAgain }}>
          This month took too long, showing this week
        </Notice>
      )}
      {refreshError && <Notice warn action={{ label: "Retry", onClick: reload }}>{refreshError}</Notice>}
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
        retry={retryPart}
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
  /** Reads one sub-query again (a section's own retry). */
  retry: (name: PartName) => void;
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
    if (stage === 2) {
      // the boards follow the KPI and chart tweens (300ms), not a pause of their own
      const timer = window.setTimeout(() => startTransition(() => setStage(3)), 240);
      return () => window.clearTimeout(timer);
    }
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
          bar.animate([{ transform: from }, { transform: bar.style.transform }], { duration: 300, easing: SNAPPY });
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
  const tokenTotal = totals.in + totals.out;
  const freshTokens = Math.max(0, tokenTotal - totals.cached);
  const ttftAvg = totals.ttftCount > 0 ? totals.ttftSum / totals.ttftCount : null;
  // output tokens per second of generation across the whole range — the same
  // measured figure the Speed section charts per model
  const speedAvg = totals.latencySum > 0 ? totals.out / (totals.latencySum / 1000) : null;
  // the mean time a request took, end to end: the Speed chart's own
  // "Response time" metric, over every request of the range
  const meanLatency = totals.requests > 0 ? totals.latencySum / totals.requests : null;

  /* --- model catalog: model-family first (duplicate ids across catalogs
        resolve to the family that owns the model), catalog as backup --- */
  const MODEL_FAMILY: [RegExp, string][] = [
    [/^glm/, "zai"],
    [/^deepseek/, "opencode-go"],
    [/^pulse/, "opencode-go"],
    [/^mimo/, "opencode-go"],
    [/^muse/, "opencode-go"],
    [/^gpt|^codex/, "codex"],
    [/^grok/, "grok"],
  ];
  const providerForModel = (id: string): string => {
    const low = (id || "").toLowerCase();
    for (const [re, prov] of MODEL_FAMILY) if (re.test(low)) return prov;
    const hit = catalog.get(id) ?? catalog.get(id.split("/").pop() ?? "");
    return hit ?? guessProvider(id);
  };
  const catalog = useMemo(() => {
    const m = new Map<string, string>();
    for (const md of models ?? []) {
      if (!md?.id || !md.provider) continue;
      const add = (id: string, provider: string) => {
        const existing = m.get(id);
        if (existing === undefined || providerOrder(provider) < providerOrder(existing)) m.set(id, provider);
      };
      add(md.id, md.provider);
      const tail = md.id.split("/").pop();
      if (tail && tail !== md.id) add(tail, md.provider);
    }
    return m;
  }, [models]);

  /* --- boards, all over the same rows as the cards. Model ids are deduped
        across provider prefixes so pulse-alpha and opencode-go/pulse-alpha
        land on one row. --- */
  const dedupeModelKey = (id: string): string => id.replace(/^(opencode-go|openai|anthropic|zai|grok)\//, "");
  const modelBoardAll = useMemo(() => mergeRows(modelRows.map((r) => ({ ...r, group: dedupeModelKey(r.group) })))
    .filter((r) => r.requests > 0 && tok(r) > 0), [modelRows]);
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
        lastUsed: k.last_used ? fmtStamp(new Date(k.last_used)) : "never",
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
        icon={prov}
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
        (g) => tailCode(g) || g, (g) => providerColor(providerForModel(g)), providerForModel);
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
  const shownTotal = cumulativeTotal(chartStacks);
  const chartEmpty = chartStacks.every((st) => st.values.every((v) => v == null || v === 0));

  /* --- model speed lines: latency / first token / tokens-per-second. The
        series are the top-4 models by range volume. Each line's legend
        figure is the same metric over the whole range, measured the same
        way (sums over sums, never an average of averages). --- */
  const speedFmt = speedMetric === "tok/s" ? (v: number) => `${fmtCompact(v)}/s` : fmtMs;
  /** One bucket's (or the whole range's) value for the metric on show: a
   *  request with nothing measured is no data, never an instant reply. */
  const measure = (lat: number, req: number, ttft: number, ttftN: number, output: number): number | null => {
    if (req === 0) return null;
    if (speedMetric === "latency") return lat / req;
    // both averages divide by the rows that actually measured, never by all
    if (speedMetric === "ttft") return ttftN > 0 ? ttft / ttftN : null;
    // The API does not provide output or latency for only TTFT-bearing
    // requests. This is output per end-to-end second across all requests.
    return lat > 0 ? output / (lat / 1000) : null;
  };
  const speedLines: (Line & { avg: number | null })[] = (() => {
    // no traffic in the range, no lines (read off the model rows this chart
    // is drawn from, whatever another sub-query is doing)
    if (!detailReady || !modelRows.some((r) => r.requests > 0) || groups.length < 2) return [];
    return seriesKeys
      .map((key) => {
        const rows = modelRows.filter((r) => dedupeModelKey(r.group) === key);
        const byBucket = new Map<string, [number, number, number, number, number]>();
        let lat = 0;
        let req = 0;
        let ttft = 0;
        let ttftN = 0;
        let output = 0;
        for (const r of rows) {
          const bucketKey = keyOf(r);
          const bucket = byBucket.get(bucketKey) ?? [0, 0, 0, 0, 0];
          const n = ttftCountOf(r);
          lat += r.latency_ms_sum;
          req += r.requests;
          output += r.output_tokens;
          bucket[0] += r.latency_ms_sum;
          bucket[1] += r.requests;
          bucket[4] += r.output_tokens;
          if (n > 0) {
            ttft += r.ttft_ms_sum;
            ttftN += n;
            bucket[2] += r.ttft_ms_sum;
            bucket[3] += n;
          }
          byBucket.set(bucketKey, bucket);
        }
        const values = groups.map((g) => {
          const bucket = byBucket.get(g.key);
          return bucket ? measure(bucket[0], bucket[1], bucket[2], bucket[3], bucket[4]) : null;
        });
        return {
          key,
          label: tailCode(key) || "Unknown",
          color: providerColor(providerForModel(key)),
          icon: providerForModel(key),
          values,
          avg: measure(lat, req, ttft, ttftN, output),
        };
      })
      .sort(
        (a, b) =>
          providerOrder(providerForModel(a.key)) - providerOrder(providerForModel(b.key)) ||
          b.values.reduce<number>((s, v) => s + (v ?? 0), 0) - a.values.reduce<number>((s, v) => s + (v ?? 0), 0),
      );
  })();

  const speedTitle =
    speedMetric === "latency" ? "Response time" : speedMetric === "ttft" ? "Time to first token" : "Output per second";
  const today = summary?.today;
  const visibleModels = models?.filter((m) => m.visible).length ?? 0;
  // phones and desks show different whole rows before "Show more"
  const shownRows = narrow ? 4 : 5;
  const chartPart = groupBy;
  const chartData = parts[chartPart];
  const modelPart = parts.model;
  const errorPart = parts.errorKind;
  // the range on screen, as the strip's button names it (and, on a phone
  // where that button is only a glyph, as a caption under the chart's head)
  const rangeCaption = isAll(range)
    ? rangeLabel(range)
    : `${rangeLabel(range)} · ${windowDays(win)}`;

  /* --- quota: one card per account, one line per real usage window. The
        depth (forecast, cycles, change history) lives in Insights. --- */
  const quota = (
    <>
      {quotaReported.length === 0 && !cursorDisconnected ? (
        <div className="card">
          <p className="row text-footnote text-ink-2">No quota reported</p>
        </div>
      ) : (
        <div className="quota-grid quota-grid--pair">
          {quotaReported.map((q) => (
            <QuotaCard key={q.id} account={q} />
          ))}
          {cursorDisconnected && (
            <div className="card quota-card">
              <div className="quota-card-head">
                <span className="quota-card-title">
                  <Dot color={providerColor("other")} />
                  <span className="quota-card-name">Cursor</span>
                </span>
              </div>
              <p className="text-footnote text-ink-2">Not connected, no usage reporter</p>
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
    if (part.kind === "failed") return <Failed note={part.message} onRetry={() => retry(name)} />;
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
    if (part.kind === "failed") return <Failed note={part.message} onRetry={() => retry("key")} />;
    if (activeKeys.length === 0 && revokedKeys.length === 0) {
      return (
        <div className="card">
          <Empty note="No keys yet. Machines need one to send traffic" />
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
        <p className="list-foot list-foot--line">Revoke and enable live in Settings. This list reads traffic only</p>
      </div>
    );
  }

  /* --- the main chart's key: dot, name, value, one chip per series --- */
  const chartLegend = chartEmpty ? null : (
    <div className={`legend${narrow ? " legend--scroll" : ""}`}>
      {chartStacks.map((st, i) => <LegendChip key={`${groupBy}:${st.key}`} series={st} value={legendTotals[i]} format={metric === "requests" ? wholeNumber : valueFmt} />)}
    </div>
  );
  const legendKey = `${windowKey}:${groupBy}:${metric}`;
  const shownLegend = <AfterRangeChange change={legendKey}>{chartLegend}</AfterRangeChange>;

  const cumulativeNote = cumulative && !chartEmpty ? (
    <p className="legend-note">
      Running total, ends at {metric === "tokens" ? fmtCompact(shownTotal) : fmtInt(shownTotal)}
    </p>
  ) : null;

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
        <div className="kpi-grid">
          <KpiCard
            lead
            label="Tokens"
            figure={<MotionNumber value={tokenTotal} format={fmtCompact} />}
            state={state("provider")}
            onRetry={() => retry("provider")}
            delta={delta(tokenTotal, prev?.tokens, period)}
            caption={
              <>
                {totals.cached > 0 && (
                  <span title={`${fmtCompact(freshTokens)} uncached`}>
                    {fmtPct(totals.cached, tokenTotal, 1)} cached
                  </span>
                )}
                {fav && (
                  <span title={`Top model: ${fav.group} (${fmtPct(tok(fav), modelTokensSum, 0)} of tokens)`}>
                    Top {tailCode(fav.group)} · {fmtPct(tok(fav), modelTokensSum, 0)}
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
            onRetry={() => retry("provider")}
            delta={delta(totals.requests, prev?.requests, period)}
            caption={
              <>
                {today && (
                  <span data-secondary title="Requests so far today (UTC day)">
                    Today {fmtInt(today.requests)}
                  </span>
                )}
                {summary && <span title="Requests in the last minute">{fmtInt(summary.requests_per_minute)} req/min</span>}
              </>
            }
            series={requestsSeries}
            partial={partial}
          />
          <KpiCard
            label="Response time"
            figure={meanLatency == null ? "—" : <MotionNumber value={meanLatency} format={fmtMs} />}
            state={state("provider")}
            onRetry={() => retry("provider")}
            delta={meanLatency == null ? null : delta(meanLatency, prev && prev.requests > 0 ? prev.latencySum / prev.requests : null, period)}
            caption={
              <>
                <span title="Time to first token">TTFT {ttftAvg == null ? "—" : fmtMs(ttftAvg)}</span>
                <span title="Output tokens per second of generation across the range">
                  Speed {speedAvg == null ? "—" : `${fmtCompact(speedAvg)}/s`}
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
            onRetry={() => retry("model")}
            caption={
              models && models.length > 0 ? (
                <span title={`${fmtInt(modelBoard.length)} models with traffic`}>
                  {fmtInt(visibleModels)} of {fmtInt(models.length)} enabled
                </span>
              ) : (
                <span title={`${fmtInt(modelBoard.length)} models with traffic`}>with traffic</span>
              )
            }
            series={modelsSeries}
            partial={partial}
          />
          <KpiCard
            label="Failures"
            figure={<MotionNumber value={totals.errors} format={wholeNumber} />}
            state={state("provider")}
            onRetry={() => retry("provider")}
            delta={delta(totals.errors, prev?.errors, period)}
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

      {/* 2 · the main chart, the whole row. Desk: its title and its two
          selectors on one line, the key under them. Phone: the title and
          the metric on the first line, Group by and the key as one row that
          scrolls, then the range and the Cumulative switch (the strip's
          "..." card has no room there). */}
      <div className="card chart-card mt-3" data-main-chart="">
        <div className="chart-head">
          <div className="chart-head-row">
            <div className="card-title">
              {metric === "tokens" ? "Tokens" : "Requests"} over time
              {!narrow && <span className="range-cap range-cap--desktop tnum">{rangeCaption}</span>}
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
          <div ref={chartHeadFade} className={`chart-head-row${narrow ? " chart-head-row--scroll" : ""}`}>
            {narrow && groupByControl}
            {chartReady && chartData.kind === "ready" ? shownLegend : <SkLine wide />}
          </div>
          {cumulativeNote}
          {narrow && (
            <div className="chart-head-row chart-head-row--sub">
              <span className="range-cap tnum">{rangeCaption}</span>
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
          <Failed note={chartData.message} onRetry={() => retry(chartPart)} />
        ) : chartEmpty ? (
          <Empty
            note={
              groupBy === "model" && modelChartSource.length > 0
                ? `No model over ${fmtCompact(MODEL_CHART_TOKEN_THRESHOLD)} tokens in this range`
                : "No traffic in this window"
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

      <AfterRangeChange change={windowKey}>
      {/* 3 + 4 · reliability beside quota: one column ratio for every pair
          on the page, both columns ending on one line. */}
      <div className="duo">
        <section className="sec span-7">
          <div className="sec-head">
            <h2 className="sec-title">Reliability</h2>
          </div>
          {(!detailReady || modelPart.kind === "loading") ? (
            <Skeleton rows={2} className="sk--tall" />
          ) : modelPart.kind === "failed" ? (
            <Failed note={modelPart.message} onRetry={() => retry("model")} />
          ) : (
            speedLines.length > 0 && (
              <div className="card chart-card">
                <div className="chart-head">
                  <div className="chart-head-row">
                    <div className="card-title">{speedTitle}</div>
                    <div className="card-tools">
                      <Segmented
                        ariaLabel="Speed metric"
                        options={[
                          { value: "latency", label: "Latency" },
                          { value: "ttft", label: "TTFT" },
                          { value: "tok/s", label: "Output/s" },
                        ]}
                        value={speedMetric}
                        onChange={setSpeedMetric}
                      />
                    </div>
                  </div>
                  {/* the key, same row style as the Usage chart's: the plot
                      below keeps the whole card width for its lines */}
                  <div ref={speedLegendFade} className={`legend${narrow ? " legend--scroll" : ""}`}>
                    {speedLines.map((line) => {
                      const measured = line.values.some((v) => typeof v === "number" && Number.isFinite(v));
                      return (
                        <span
                          key={line.key}
                          style={measured ? undefined : { color: "var(--color-ink-3)" }}
                          title={measured ? undefined : `${line.label}: no data in this range`}
                        >
                          <Dot color={line.color} />
                          <span className="legend-name">{line.label}</span>
                          {measured && line.avg != null && <span className="legend-value tnum">{speedFmt(line.avg)}</span>}
                        </span>
                      );
                    })}
                  </div>
                  {speedMetric === "ttft" && <p className="legend-note">May include non-streaming samples</p>}
                </div>
                <div className={narrow ? "chart-phone" : ""}>
                  <SpeedChart
                    groups={groups}
                    lines={speedLines}
                    valueFmt={speedFmt}
                    ariaLabel={`${speedMetric === "ttft" ? "TTFT" : speedMetric} per model over the window`}
                    partial={partial}
                    duration={speedMetric !== "tok/s"}
                  />
                </div>
              </div>
            )
          )}
          {/* failures by kind — headed, period-scoped, totals up front; zero
              and duplicate rows never appear. Whole rows, then "Show more". */}
          {(!detailReady || errorPart.kind === "loading") ? (
            <Skeleton rows={3} />
          ) : errorPart.kind === "failed" ? (
            <Failed note={errorPart.message} onRetry={() => retry("errorKind")} />
          ) : (state("provider") === "ready" ? totals.errors > 0 : kindRows.length > 0) ? (
            <ErrorsCard
              kindRows={kindRows.filter((r) => r.errors > 0)}
              total={totals.errors}
              requests={totals.requests}
              narrow={narrow}
            />
          ) : null}
        </section>

        <section className="sec span-5">
          <div className="sec-head">
            <h2 className="sec-title">Quota</h2>
            {accountsError && (
              <span role="status" className="sec-note text-warn flex items-center gap-1">
                <Glyph name="alert" />
                Stale reading
              </span>
            )}
          </div>
          {!detailReady || accounts === null && !accountsError ? (
            <div className="quota-grid quota-grid--pair">
              <Skeleton rows={2} />
              <Skeleton rows={3} />
            </div>
          ) : (
            quota
          )}
        </section>
      </div>

      <div>
      {boardsReady ? (
        <>
          {/* 5 · models + providers — one row, one row component. */}
          <div className="duo">
            <section className="sec span-7">
              {board("model", "Top models", "No traffic in this window", modelFold.shown.map(modelRow), modelFold.hidden.map(modelRow), modelsOpen, () => setModelsOpen((v) => !v), showMore(modelFold.hidden.length, "model"))}
            </section>
            <section className="sec span-5">
              {board("provider", "Top providers", "No traffic in this window", providerFold.shown.map(providerRow), providerFold.hidden.map(providerRow), providersOpen, () => setProvidersOpen((v) => !v), showMore(providerFold.hidden.length, "provider"))}
            </section>
          </div>

          {/* 6 + 7 · accounts, and the keys that traffic came in on. */}
          <div className="duo">
            <section className="sec span-7">
              {board("account", "Top accounts", "No traffic in this window", accountFold.shown.map(accountRow), accountFold.hidden.map(accountRow), accountsOpen, () => setAccountsOpen((v) => !v), showMore(accountFold.hidden.length, "account"))}
            </section>
            <section className="sec span-5">
              {keysCard()}
            </section>
          </div>
        </>
      ) : <Skeleton rows={4} className="mt-3" />}
      </div>
      </AfterRangeChange>
    </div>
  );
});

function AfterRangeChange({ change, children }: { change: string; children: ReactNode }) {
  const [shown, setShown] = useState(change);
  const last = useRef(children);
  const settled = shown === change || reducedMotion();
  useLayoutEffect(() => {
    if (settled) last.current = children;
  }, [children, settled]);
  useEffect(() => {
    if (settled) return;
    const timer = window.setTimeout(() => setShown(change), DATA_MORPH_MS);
    return () => window.clearTimeout(timer);
  }, [change, settled]);
  return settled ? children : last.current;
}

function LegendChip({ series, value, format }: { series: Stack; value: number; format: (value: number) => string }) {
  const ref = useFlipPosition<HTMLSpanElement>();
  return (
    <span ref={ref}>
      <Dot color={series.color} />
      <span className="legend-name">{series.label}</span>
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

/** Lines where a chart is still arriving: a text line and a bar, and the
 *  room the plot will take. */
function SkLines({ tall = false }: { tall?: boolean }) {
  return (
    <div className={`sk sk--flush${tall ? " chart-fill" : ""}`} aria-hidden="true">
      <span className="skeleton sk-text" />
      <span className="skeleton sk-bar" />
    </div>
  );
}

/** One line where a legend or a title is still arriving. */
function SkLine({ wide = false }: { wide?: boolean }) {
  return <span className={`skeleton sk-text sk-text--loose${wide ? " sk-text--wide" : ""}`} aria-hidden="true" />;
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
          mode="stack"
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

/** A key as one bar-list row: its name, then when it was last used and what
 *  it can reach, and the traffic it carried (its track is a share of the
 *  busiest key's). */
function KeyRow({ row, top, revoked }: { row: { group: string; lastUsed: string; scope: string; tok: number }; top: number; revoked?: boolean }) {
  const name = displayKeyName(row.group);
  return (
    <RankRow
      className={revoked ? "rank-row--muted" : ""}
      title={name}
      sub={`Used ${row.lastUsed} · ${row.scope}`}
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

/** The failures ledger as a bar list: every kind on one line, its count, and
 *  a track proportional to the worst kind — whole rows, then "Show more",
 *  expanding in place. A ledger that fits shows no toggle. */
function ErrorsCard({
  kindRows,
  total,
  requests,
  narrow,
}: {
  kindRows: { key: string; raw: string; label: string; errors: number }[];
  total: number;
  requests: number;
  narrow: boolean;
}) {
  const [open, setOpen] = useState(false);
  const shown = narrow ? ERROR_ROWS_PHONE : ERROR_ROWS_DESK;
  const most = kindRows[0]?.errors ?? 1;

  return (
    <div className="card barlist list-cq">
      <div className="list-head">
        <span>Errors by kind</span>
        <span className="list-head-meta tnum">
          <span className="text-bad">{fmtInt(total)}</span>
          <span>{fmtPct(total, requests, 1)} of requests</span>
        </span>
      </div>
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
          />
        ))}
      </Fold>
    </div>
  );
}

/* ---------- helpers ---------- */

const tok = (r: Row) => r.input_tokens + r.output_tokens;

/** ttft_count with a safe fallback for older backends that omit it. */
function ttftCountOf(r: Row): number {
  return r.ttft_count ?? (r.ttft_ms_sum > 0 ? r.requests : 0);
}

/* ---------- quota cards ---------- */

/** One account's quota as its own card: a title row, then one line per real
 *  usage window — label, bar, percent, and when it resets. The reset column
 *  is captioned once per card instead of repeating "resets in" on every
 *  row, which is what made the old shared strip read as a ledger. The
 *  provider's dot heads the card; the forecast lines live in Insights. */
function QuotaCard({ account }: { account: QuotaAccountView }) {
  const hasReset = account.windows.some((w) => w.reset);
  return (
    <div className="card quota-card">
      <div className="quota-card-head">
        <span className="quota-card-title">
          <Dot color={providerColor(account.provider === "cursor" ? "other" : account.provider)} />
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

function normalize(rows: Row[] | undefined): Row[] {
  // omitempty drops group on empty values; the page keys rows by it
  if (!rows) return [];
  for (const r of rows) {
    r.group ??= "";
    r.ttft_count ??= r.ttft_ms_sum > 0 ? r.requests : 0;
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

/* model id -> provider, only when the catalog had no answer */
function guessProvider(modelId: string): string {
  const id = modelId.toLowerCase();
  if (id.startsWith("gpt") || id.includes("codex")) return "codex";
  if (id.startsWith("glm")) return "zai";
  if (id.startsWith("grok")) return "grok";
  return "opencode-go";
}

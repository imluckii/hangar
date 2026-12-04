import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { ApiError, api } from "../api/client";
import { BOARD_FOLD_TOKENS, BOARD_PEEK_PX, foldBoard, showMore } from "../lib/fold";
import type { AggRow } from "../lib/ranges";
import { isAll, parseDay, periodName, rangeKey, resolveWindow, sumRows, type Range, type Window } from "../lib/ranges";
import type { Account, AggRow as WireRow, ApiKey, LimitWindow, ModelInfo, QuotaReport, Summary, UsageWindow } from "../api/types";
import { StackChart, type Stack } from "../charts/StackChart";
import { LineChart, type Line } from "../charts/LineChart";
import { useBox } from "../charts/useMeasure";
import { useOverlayInterval } from "../charts/overlay";
import { providerColor, providerLabel, providerOrder, tailCode } from "../lib/palette";
import { displayAccountName, displayAccountScope, displayKeyName } from "../lib/identity";
import { Dot, Empty, Fold, Glyph, KpiCard, MenuButton, QuotaWindowRow, RankRow, Segmented } from "../components/ui";
import { fmtCompact, fmtDay, fmtInt, fmtMs, fmtPct, fmtStamp, localDayKey, localMidnight, resetSpan, shortDuration, startOfHour } from "../lib/format";
import { cumulativeStacks, cumulativeTotal, eligibleModelGroups, MODEL_CHART_TOKEN_THRESHOLD } from "../lib/series";

type Metric = "tokens" | "requests";
type SpeedMetric = "latency" | "ttft" | "tok/s";
type GroupBy = "none" | "provider" | "model" | "key" | "account" | "error_kind";

/** How many keys show before "Show all"; the token boards fold by volume
 *  instead (BOARD_FOLD_TOKENS). */
const KEYS_PREVIEW = 10;

/** Wire row plus the fields the new contract carries but api/types may lag on. */
type Row = WireRow & { ttft_count?: number };

interface UsageReply {
  rows?: Row[];
  truncated?: boolean;
  /** unix ms of the oldest retained request, 0 = empty store */
  data_start?: number;
}

interface Loaded {
  provider: Row[];
  model: Row[];
  key: Row[];
  account: Row[];
  errorKind: Row[];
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
function fetchUsage(q: { from: Date; to: Date; bucket: Window["bucket"]; group_by: GroupBy }) {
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

export default function UsageView({ range, cumulative }: { range: Range; cumulative: boolean }) {
  // the clock ticks: a panel left open must not report yesterday's window.
  // It stops while a menu or a sheet covers the page and ticks once that
  // closes (useOverlayInterval): nothing re-renders under a fixed card.
  const [now, setNow] = useState(() => new Date());
  useOverlayInterval(() => setNow(new Date()), 60_000);
  // the range is the shell's: Usage and Insights read the same window
  const win = useMemo(() => resolveWindow(range, now), [range, now]);

  const [data, setData] = useState<Loaded | null>(null);
  const [dataStart, setDataStart] = useState(0);
  const [truncated, setTruncated] = useState(false);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [nonce, setNonce] = useState(0);
  const [metric, setMetric] = useState<Metric>("tokens");
  const [groupBy, setGroupBy] = useState<"provider" | "model">("provider");
  const [speedMetric, setSpeedMetric] = useState<SpeedMetric>("latency");
  const [accounts, setAccounts] = useState<Account[] | null>(null);
  const [quotaReporters, setQuotaReporters] = useState<QuotaReport[]>([]);
  const [accountsError, setAccountsError] = useState(false);
  const [keys, setKeys] = useState<ApiKey[] | null>(null);
  const [models, setModels] = useState<ModelInfo[] | null>(null);
  const [summary, setSummary] = useState<SummaryX | null>(null);
  const [prev, setPrev] = useState<Prev | null>(null);
  /** The main chart's draw-in is the page's one reveal and plays once. The
   *  body remounts on every range change (skeleton, then content), so the
   *  flag that retires the draw lives here, above that cycle. */
  const [drawn, setDrawn] = useState(false);
  const periodRef = useRef("");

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
    void loadAccounts();
    // null keeps the "revoked" tag honest: an unreadable key list is unknown
    api.keys().then(setKeys).catch(() => setKeys(null));
    api.models().then(setModels).catch(() => setModels([]));
    return () => {
      accountsAlive.current = false;
    };
  }, [loadAccounts]);

  const reload = () => setNonce((n) => n + 1);

  // refresh when the tab regains focus — a dashboard left in a background
  // tab should not keep showing numbers from an hour ago
  useEffect(() => {
    const onFocus = () => setNonce((n) => n + 1);
    window.addEventListener("focus", onFocus);
    return () => window.removeEventListener("focus", onFocus);
  }, []);

  // everything the page draws comes from these five queries. The engine
  // buckets by UTC day, so the panel always asks for HOUR rows and
  // re-aggregates into the browser's own calendar days client-side.
  useEffect(() => {
    let dead = false;
    // A minute tick moves `to` but not the period: refresh quietly instead of
    // flashing a skeleton every 60 seconds.
    const periodKey = `${rangeKey(range)}|${win.from.getTime()}`;
    if (periodRef.current !== periodKey) setLoading(true);
    setError(null);
    const q = { from: win.from, to: win.to, bucket: "hour" as const };
    Promise.all([
      fetchUsage({ ...q, group_by: "provider" }),
      fetchUsage({ ...q, group_by: "model" }),
      fetchUsage({ ...q, group_by: "key" }),
      fetchUsage({ ...q, group_by: "account" }),
      fetchUsage({ ...q, group_by: "error_kind" }),
    ])
      .then(([p, m, k, a, e]) => {
        if (dead) return;
        setData({
          provider: normalize(p.rows),
          model: normalize(m.rows),
          key: normalize(k.rows),
          account: normalize(a.rows),
          errorKind: normalize(e.rows),
        });
        setDataStart(p.data_start ?? 0);
        setTruncated(Boolean(p.truncated || m.truncated || k.truncated || a.truncated || e.truncated));
        periodRef.current = periodKey;
        setLoading(false);
      })
      .catch((err) => {
        if (dead) return;
        const message = err instanceof ApiError ? err.message : "";
        setError(message || "The engine didn’t answer. Try again in a moment");
        // a failed period change must not leave another period's numbers
        // sitting under the new title
        if (periodRef.current !== periodKey) setData(null);
        setLoading(false);
      });
    return () => {
      dead = true;
    };
  }, [win, range, nonce]);

  // today strip: one cheap row from summary()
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
  }, [win, nonce]);

  // Honest period deltas: the previous equal window, fetched from the same
  // usage API. Shown only when retention actually covers the previous window
  // and it held traffic — otherwise the line is omitted, never guessed.
  useEffect(() => {
    setPrev(null);
    if (isAll(range)) return; // nothing upstream of "All" to compare with
    const end = win.from.getTime();
    const start = end - (win.to.getTime() - end);
    if (dataStart > 0 && dataStart > start) return;
    let dead = false;
    fetchUsage({ from: new Date(start), to: new Date(end), bucket: "hour", group_by: "none" })
      .then((r) => {
        if (dead || r.truncated) return;
        const t = sumRows(normalize(r.rows).map(toAgg));
        if (t.requests === 0) return;
        setPrev({
          tokens: t.in + t.out,
          requests: t.requests,
          errors: t.errors,
          latencySum: t.latencySum,
          speed: t.latencySum > 0 ? t.out / (t.latencySum / 1000) : null,
          period: periodName(range, now),
        });
      })
      .catch(() => {
        if (!dead) setPrev(null);
      });
    return () => {
      dead = true;
    };
  }, [win, range, dataStart, now, nonce]);

  return (
    <div className="view">
      <h1 className="sr-only">Usage</h1>
      {error && !data ? (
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
      ) : loading || !data ? (
        /* per-card skeletons that mirror the final shapes — no layout jump
           when the data lands */
        <div>
          <h2 className="sec-title mb-2">Overview</h2>
          <div className="kpi-grid">
            {Array.from({ length: 5 }, (_, i) => (
              <div key={i} className={`skeleton kpi-skel${i === 0 ? " kpi--lead" : ""}`} />
            ))}
          </div>
          <div className="skeleton mt-3" style={{ height: 384 }} />
          <div className="duo">
            <div className="sec span-7">
              <h2 className="sec-title mb-2">Reliability</h2>
              <div className="stack">
                <div className="skeleton" style={{ height: 372 }} />
                <div className="skeleton" style={{ height: 120 }} />
              </div>
            </div>
            <div className="sec span-5">
              <h2 className="sec-title mb-2">Quota</h2>
              <div className="stack">
                <div className="skeleton" style={{ height: 128 }} />
                <div className="skeleton" style={{ height: 128 }} />
              </div>
            </div>
          </div>
        </div>
      ) : (
        <>
          {/* a failed refresh keeps the last good numbers on screen */}
          {error && (
            <div role="status" className="banner banner--warn mb-4">
              <Glyph name="alert" />
              <span className="flex-1 min-w-0">{error}</span>
              <button type="button" onClick={reload} className="btn btn-secondary btn-sm">
                Retry
              </button>
            </div>
          )}
          <Body
            win={win}
            range={range}
            dataStart={dataStart}
            truncated={truncated}
            metric={metric}
            setMetric={setMetric}
            groupBy={groupBy}
            setGroupBy={setGroupBy}
            speedMetric={speedMetric}
            setSpeedMetric={setSpeedMetric}
            cumulative={cumulative}
            data={data}
            accounts={accounts}
            accountsError={accountsError}
            quotaReporters={quotaReporters}
            keys={keys}
            models={models}
            summary={summary}
            prev={prev}
            draw={!drawn}
            onDrawn={() => setDrawn(true)}
          />
        </>
      )}
    </div>
  );
}

/* ---------- body ---------- */

function Body({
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
  data,
  accounts,
  accountsError,
  quotaReporters,
  keys,
  models,
  summary,
  prev,
  draw,
  onDrawn,
}: {
  win: Window;
  range: Range;
  dataStart: number;
  truncated: boolean;
  metric: Metric;
  setMetric: (m: Metric) => void;
  groupBy: "provider" | "model";
  setGroupBy: (g: "provider" | "model") => void;
  speedMetric: SpeedMetric;
  setSpeedMetric: (m: SpeedMetric) => void;
  /** Cumulative graph: each series' running total over the selected range,
   *  stacked. The switch lives in the tab strip (App); the caption that says
   *  what the drawing shows stays with the chart. */
  cumulative: boolean;
  data: Loaded;
  accounts: Account[] | null;
  accountsError: boolean;
  quotaReporters: QuotaReport[];
  keys: ApiKey[] | null;
  models: ModelInfo[] | null;
  summary: SummaryX | null;
  prev: Prev | null;
  /** True while the main chart still owes the page its one draw-in. */
  draw: boolean;
  onDrawn: () => void;
}) {
  const [modelsOpen, setModelsOpen] = useState(false);
  const [providersOpen, setProvidersOpen] = useState(false);
  const [accountsOpen, setAccountsOpen] = useState(false);
  const provRows = data.provider;
  const modelRows = data.model;
  const keyRows = data.key;
  const acctRows = data.account;
  const errRows = data.errorKind;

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
  const modelBoardAll = mergeRows(modelRows.map((r) => ({ ...r, group: dedupeModelKey(r.group) })))
    .filter((r) => r.requests > 0 && tok(r) > 0);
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
  const providerRow = (r: Row) => (
    <RankRow
      key={r.group || "other"}
      icon={r.group}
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
    return (
      <RankRow
        key={r.group || "unknown"}
        icon={prov === "cursor" ? "other" : prov}
        title={displayAccountName(acct?.label, acct?.provider ?? providerForAccount(r.group, acct))}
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
  const keyOf = (r: Row): string =>
    win.bucket === "hour"
      ? String(Math.floor(Date.parse(r.bucket) / 3600_000))
      : localDayKey(new Date(r.bucket));
  // the last bucket is still filling in while the window ends inside it
  // (today on a day range, the running hour on a short custom span)
  const last = groups[groups.length - 1];
  const lastEnd = last
    ? win.bucket === "hour"
      ? (Number(last.key) + 1) * 3600_000
      : parseDay(last.key).getTime() + 86400_000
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
  const modelChartSource = data.model.map((r) => ({ ...r, group: dedupeModelKey(r.group) }));
  const modelChartGroups = eligibleModelGroups(modelChartSource, {
    groupOf: (r) => r.group,
    tokensOf: tok,
  });
  const modelChartRows = modelChartSource.filter((r) => modelChartGroups.has(r.group));

  const chartStacks: Stack[] =
    groupBy === "model"
      ? stackSet(
          modelChartRows,
          groups.map((g) => g.key),
          keyOf,
          pick,
          (g) => tailCode(g) || g,
          (g) => providerColor(providerForModel(g)),
          (g) => providerForModel(g),
        )
      : stackSet(
          data.provider,
          groups.map((g) => g.key),
          keyOf,
          pick,
        );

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
    if (totals.requests === 0 || groups.length < 2) return [];
    return seriesKeys
      .map((key) => {
        const rows = modelRows.filter((r) => dedupeModelKey(r.group) === key);
        const values = groups.map((g) => {
          let lat = 0;
          let req = 0;
          let ttft = 0;
          let ttftN = 0;
          let output = 0;
          for (const r of rows) {
            if (keyOf(r) !== g.key) continue;
            lat += r.latency_ms_sum;
            req += r.requests;
            output += r.output_tokens;
            const n = ttftCountOf(r);
            if (n > 0) {
              ttft += r.ttft_ms_sum;
              ttftN += n;
            }
          }
          return measure(lat, req, ttft, ttftN, output);
        });
        // the whole range, measured exactly as each bucket is
        let lat = 0;
        let req = 0;
        let ttft = 0;
        let ttftN = 0;
        let output = 0;
        for (const r of rows) {
          lat += r.latency_ms_sum;
          req += r.requests;
          output += r.output_tokens;
          const n = ttftCountOf(r);
          if (n > 0) {
            ttft += r.ttft_ms_sum;
            ttftN += n;
          }
        }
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
  const quotaHead = (
    <div className="sec-head">
      <h2 className="sec-title">Quota</h2>
      {accountsError && (
        <span role="status" className="sec-note text-warn flex items-center gap-1">
          <Glyph name="alert" />
          Stale reading
        </span>
      )}
    </div>
  );

  return (
    <div>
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
            figure={fmtCompact(tokenTotal)}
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
                  <span title="Tokens so far today (UTC day)">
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
            figure={fmtInt(totals.requests)}
            delta={delta(totals.requests, prev?.requests, period)}
            caption={
              <>
                {today && (
                  <span title="Requests so far today (UTC day)">Today {fmtInt(today.requests)}</span>
                )}
                {summary && <span title="Requests in the last minute">{fmtInt(summary.requests_per_minute)} req/min</span>}
              </>
            }
            series={requestsSeries}
            partial={partial}
          />
          <KpiCard
            label="Response time"
            figure={meanLatency == null ? "—" : fmtMs(meanLatency)}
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
            figure={fmtInt(modelBoard.length)}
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
            figure={fmtInt(totals.errors)}
            delta={delta(totals.errors, prev?.errors, period)}
            caption={
              <>
                <span>{fmtPct(totals.errors, totals.requests, 1)} of requests</span>
                {today && (
                  <span title="Errors so far today (UTC day)">Today {fmtInt(today.errors)}</span>
                )}
              </>
            }
            series={errorsSeries}
            partial={partial}
          />
        </div>
      </section>

      {/* 2 · the main chart, the whole row: its two selectors in the head,
          its key as chips above the plot. */}
      <div className="card chart-card mt-3">
        <div className="card-head">
          <div className="card-title">{metric === "tokens" ? "Tokens" : "Requests"} over time</div>
          <div className="card-tools">
            <div className="groupby">
              <span>Group by</span>
              <MenuButton
                ariaLabel="Group by"
                caret="select"
                items={[
                  { value: "provider", label: "Provider" },
                  { value: "model", label: "Model" },
                ]}
                value={groupBy}
                onChange={(v) => setGroupBy(v as "provider" | "model")}
              />
            </div>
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
        {chartEmpty ? (
          <Empty
            note={
              groupBy === "model" && modelChartSource.length > 0
                ? `No model over ${fmtCompact(MODEL_CHART_TOKEN_THRESHOLD)} tokens in this range`
                : "No traffic in this window"
            }
          />
        ) : (
          <>
            <div className="legend">
              {chartStacks.map((st, i) => (
                <span key={st.key}>
                  <Dot color={st.color} />
                  <span className="legend-name">{st.label}</span>
                  <span className="legend-value tnum">{valueFmt(legendTotals[i])}</span>
                </span>
              ))}
            </div>
            {cumulative && (
              <p className="legend-note">
                Running total, ends at {metric === "tokens" ? fmtCompact(shownTotal) : fmtInt(shownTotal)}
              </p>
            )}
            <div className="mt-3">
              <UsageChart
                groups={groups}
                stacks={shownStacks}
                valueFmt={valueFmt}
                ariaLabel={`${cumulative ? "cumulative " : ""}${metric} by ${groupBy} for the selected range`}
                partial={partial}
                draw={draw}
                onDrawn={onDrawn}
              />
            </div>
          </>
        )}
      </div>

      {/* 3 + 4 · reliability beside quota — a wide chart and the failures
          ledger next to a column of meters. */}
      {speedLines.length > 0 || totals.errors > 0 ? (
        <div className="duo">
          <section className="sec span-7">
            <h2 className="sec-title mb-2">Reliability</h2>
            <div className="stack">
              {speedLines.length > 0 && (
                <div className="card chart-card">
                  <div className="card-head">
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
                  <div className="legend">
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
                  <div className="mt-3">
                    <SpeedChart
                      groups={groups}
                      lines={speedLines}
                      valueFmt={speedFmt}
                      ariaLabel={`${speedMetric === "ttft" ? "TTFT" : speedMetric} per model over the window`}
                      partial={partial}
                    />
                  </div>
                </div>
              )}
              {/* failures by kind — headed, period-scoped, totals up front;
                  zero and duplicate rows never appear. Collapsed to the first
                  rows with a fade; expands in place. */}
              {totals.errors > 0 && <ErrorsCard kindRows={kindRows.filter((r) => r.errors > 0)} total={totals.errors} requests={totals.requests} />}
            </div>
          </section>
          <section className="sec span-5">
            {quotaHead}
            {quota}
          </section>
        </div>
      ) : (
        <section className="sec">
          {quotaHead}
          {quota}
        </section>
      )}

      {/* 5 · models + providers — one row, one row component. */}
      <div className="duo">
        <section className="sec span-7">
          {modelBoard.length === 0 ? (
            <div className="card">
              <Empty note="No traffic in this window" />
            </div>
          ) : (
            <div className="card barlist list-cq">
              <div className="list-head">
                <span>Top models</span>
              </div>
              {modelFold.shown.map(modelRow)}
              {modelFold.hidden.length > 0 && (
                <Fold
                  open={modelsOpen}
                  collapsedPx={BOARD_PEEK_PX}
                  board
                  moreLabel={showMore(modelFold.hidden.length, "model")}
                  lessLabel="Show fewer"
                  onToggle={() => setModelsOpen((v) => !v)}
                >
                  {modelFold.hidden.map(modelRow)}
                </Fold>
              )}
            </div>
          )}
        </section>

        <section className="sec span-5">
          {providerBoard.length === 0 ? (
            <div className="card">
              <Empty note="No traffic in this window" />
            </div>
          ) : (
            <div className="card barlist list-cq">
              <div className="list-head">
                <span>Top providers</span>
              </div>
              {providerFold.shown.map(providerRow)}
              {providerFold.hidden.length > 0 && (
                <Fold
                  open={providersOpen}
                  collapsedPx={BOARD_PEEK_PX}
                  board
                  moreLabel={showMore(providerFold.hidden.length, "provider")}
                  lessLabel="Show fewer"
                  onToggle={() => setProvidersOpen((v) => !v)}
                >
                  {providerFold.hidden.map(providerRow)}
                </Fold>
              )}
            </div>
          )}
        </section>
      </div>

      {/* 6 + 7 · accounts, and the keys that traffic came in on. */}
      <div className="duo">
        <section className="sec span-7">
          {accountBoard.length === 0 ? (
            <div className="card">
              <Empty note="No traffic in this window" />
            </div>
          ) : (
            <div className="card barlist list-cq">
              <div className="list-head">
                <span>Top accounts</span>
              </div>
              {accountFold.shown.map(accountRow)}
              {accountFold.hidden.length > 0 && (
                <Fold
                  open={accountsOpen}
                  collapsedPx={BOARD_PEEK_PX}
                  board
                  moreLabel={showMore(accountFold.hidden.length, "account")}
                  lessLabel="Show fewer"
                  onToggle={() => setAccountsOpen((v) => !v)}
                >
                  {accountFold.hidden.map(accountRow)}
                </Fold>
              )}
            </div>
          )}
        </section>

        <section className="sec span-5">
          {activeKeys.length === 0 && revokedKeys.length === 0 ? (
            <div className="card">
              <Empty note="No keys yet. Machines need one to send traffic" />
            </div>
          ) : (
            <div className="card barlist list-cq">
              <div className="list-head">
                <span>Top keys</span>
              </div>
              {(showAllKeys ? activeKeys : activeKeys.slice(0, KEYS_PREVIEW)).map((r) => (
                <KeyRow key={r.group || "unknown"} row={r} top={keyTop} />
              ))}
              {activeKeys.length > KEYS_PREVIEW && (
                <button onClick={() => setShowAllKeys((v) => !v)} className="link-btn">
                  {showAllKeys ? "Show fewer" : `Show all ${fmtInt(activeKeys.length)} keys`}
                </button>
              )}
              {revokedKeys.length > 0 && (
                <button onClick={() => setShowRevokedKeys((v) => !v)} className="link-btn">
                  {showRevokedKeys ? "Hide" : "Show"} {fmtInt(revokedKeys.length)} revoked
                </button>
              )}
              {showRevokedKeys &&
                revokedKeys.map((r) => <KeyRow key={r.group || "unknown"} row={r} top={keyTop} revoked />)}
              <p className="list-foot list-foot--line">Revoke and enable live in Settings. This list reads traffic only</p>
            </div>
          )}
        </section>
      </div>
    </div>
  );
}

/* ---------- pieces ---------- */

/** A plot fills whatever CSS gives `.chart-fill`: a share of the width on
 *  its own, or the whole height beside a taller column (see index.css). */
function Plot({ children }: { children: (height: number) => ReactNode }) {
  const { ref, height } = useBox<HTMLDivElement>();
  return <div ref={ref} className="chart-fill">{children(Math.max(140, height))}</div>;
}

function UsageChart({
  groups,
  stacks,
  valueFmt,
  ariaLabel,
  partial,
  draw,
  onDrawn,
}: {
  groups: { key: string; label: string }[];
  stacks: Stack[];
  valueFmt: (n: number) => string;
  ariaLabel: string;
  partial: number;
  draw: boolean;
  onDrawn: () => void;
}) {
  return (
    <Plot>
      {(height) => (
        <StackChart
          groups={groups}
          stacks={stacks}
          height={height}
          valueFmt={valueFmt}
          mode="stack"
          ariaLabel={ariaLabel}
          partial={partial}
          draw={draw}
          onDrawn={onDrawn}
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
}: {
  groups: { key: string; label: string }[];
  lines: Line[];
  valueFmt: (n: number) => string;
  ariaLabel: string;
  partial: number;
}) {
  return (
    <Plot>
      {(height) => (
        <LineChart groups={groups} lines={lines} height={height} valueFmt={valueFmt} ariaLabel={ariaLabel} partial={partial} />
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

/** Collapsed-height rows before the fade hides the rest. */
const ERRORS_COLLAPSED_PX = 92;

/** The failures ledger as a bar list: every kind on one line, its count, and
 *  a track proportional to the worst kind — collapsed behind the fade and
 *  expanding in place. Three kinds or fewer fit the collapsed height whole,
 *  so only a longer ledger gets the toggle. */
function ErrorsCard({
  kindRows,
  total,
  requests,
}: {
  kindRows: { key: string; raw: string; label: string; errors: number }[];
  total: number;
  requests: number;
}) {
  const [open, setOpen] = useState(false);
  const folds = kindRows.length > 3;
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
        open={open || !folds}
        collapsedPx={ERRORS_COLLAPSED_PX}
        moreLabel="Show more"
        lessLabel="Show less"
        onToggle={folds ? () => setOpen((v) => !v) : undefined}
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
  return (rows ?? []).map((r) => ({ ...r, group: r.group ?? "", ttft_count: r.ttft_count ?? (r.ttft_ms_sum > 0 ? r.requests : 0) }));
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
  colorOf: (group: string) => string = providerColor,
  iconOf: (group: string) => string = (g) => g,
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
    .map(([group, m]) => ({
      key: group,
      label: labelOf(group),
      color: colorOf(group),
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

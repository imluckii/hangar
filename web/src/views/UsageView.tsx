import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ApiError, api } from "../api/client";
import { BOARD_FOLD_TOKENS, BOARD_PEEK_PX, foldBoard, showMore } from "../lib/fold";
import type { AggRow } from "../lib/ranges";
import { RANGES, resolveWindow, sumRows, type RangeId, type Window } from "../lib/ranges";
import type { Account, AggRow as WireRow, ApiKey, ForecastReply, ForecastWindow, LimitWindow, ModelInfo, QuotaReport, Summary, UsageWindow } from "../api/types";
import { StackChart, type Stack } from "../charts/StackChart";
import { LineChart, type Line } from "../charts/LineChart";
import { providerColor, providerLabel, providerOrder, tailCode } from "../lib/palette";
import { displayAccountName, displayAccountScope, displayKeyName } from "../lib/identity";
import { Empty, Figure, Fold, MenuButton, QuotaWindowRow, RankRow, Segmented, StatStrip, Switch } from "../components/ui";
import { ForecastLine } from "../components/ForecastLine";
import { forecastAccounts, matchForecast } from "../lib/forecast";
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

/** The delta caption's period name for each range. "All" has none — there
 *  is nothing upstream of the whole store to compare against. */
const PERIOD_NAME: Record<RangeId, string> = {
  "24h": "last 24 hours",
  "7d": "last 7 days",
  "30d": "last 30 days",
  all: "",
};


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
  plan: string;
  windows: QuotaWindowView[];
  stale: boolean;
  error?: string;
  /** A window the forecast still projects, for an account that is no
   *  longer configured: its rows leave the fit 48 hours after removal. */
  removed?: boolean;
  /** The account's forecast rows, attached once the forecast reply lands. */
  forecast?: ForecastWindow[];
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

/** One honest period-delta caption: "▲ 12% from last 7 days". Neutral
 *  white for tokens and latency — no fake celebration; the green/red
 *  semantics stay reserved for errors. Omitted unless the numbers are real. */
function DeltaCaption({ cur, before, period }: { cur: number; before: number | undefined; period: string }) {
  if (!before || before <= 0 || !period) return null;
  const pct = Math.round(((cur - before) / before) * 100);
  if (pct === 0) return <span className="whitespace-nowrap">flat from {period}</span>;
  const up = pct > 0;
  return (
    <span className="tnum whitespace-nowrap">
      {up ? "▲" : "▼"} {Math.abs(pct)}% from {period}
    </span>
  );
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

const VIEW = "rise mx-auto w-full max-w-[880px] px-4 md:px-8 pt-[max(10px,env(safe-area-inset-top,0px))] md:pt-5 pb-[calc(112px+env(safe-area-inset-bottom,0px))] md:pb-14";

export default function UsageView({ range, setRange }: { range: RangeId; setRange: (r: RangeId) => void }) {
  // the clock ticks: a panel left open must not report yesterday's window
  const [now, setNow] = useState(() => new Date());
  useEffect(() => {
    const t = setInterval(() => setNow(new Date()), 60_000);
    return () => clearInterval(t);
  }, []);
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
  /** User-pinned latency-chart models. Automatic ranking can't be trusted to
   *  surface an actively-used model — the person watching can. */
  const [pinned, setPinned] = useState<string[]>(() => {
    try {
      const v = JSON.parse(localStorage.getItem("hangar.pinnedModels") ?? "[]");
      return Array.isArray(v) ? v.filter((x) => typeof x === "string") : [];
    } catch {
      return [];
    }
  });
  useEffect(() => {
    try {
      localStorage.setItem("hangar.pinnedModels", JSON.stringify(pinned));
    } catch {
      /* private mode — pins live for the session */
    }
  }, [pinned]);
  const togglePin = useCallback((g: string) => {
    setPinned((p) => (p.includes(g) ? p.filter((x) => x !== g) : [...p, g]));
  }, []);
  const [accounts, setAccounts] = useState<Account[] | null>(null);
  const [quotaReporters, setQuotaReporters] = useState<QuotaReport[]>([]);
  const [accountsError, setAccountsError] = useState(false);
  const [keys, setKeys] = useState<ApiKey[] | null>(null);
  const [models, setModels] = useState<ModelInfo[] | null>(null);
  const [summary, setSummary] = useState<SummaryX | null>(null);
  /** The previous equal span, only when the store holds all of it. "All" has
   *  nothing upstream to compare against — no caption is shown there. */
  const [prev, setPrev] = useState<{ tokens: number; latency: number; period: string } | null>(null);
  const periodRef = useRef("");

  useEffect(() => {
    let dead = false;
    const loadAccounts = () => api.accounts().then((r) => { if (!dead) { setAccounts(r.accounts); setQuotaReporters(r.quota_reporters ?? []); setAccountsError(false); } }).catch(() => { if (!dead) setAccountsError(true); });
    void loadAccounts();
    const timer = window.setInterval(loadAccounts, 30_000);
    // null keeps the "revoked" tag honest: an unreadable key list is unknown
    api.keys().then(setKeys).catch(() => setKeys(null));
    api.models().then(setModels).catch(() => setModels([]));
    return () => { dead = true; window.clearInterval(timer); };
  }, []);

  // the quota forecast: each polled window's burn, for the lines under the
  // quota rows. Windows are polled every five minutes, so a minute keeps
  // "seen ago" honest between polls; a failed read keeps the last good
  // lines and the section says so.
  const [forecast, setForecast] = useState<ForecastReply | null>(null);
  const [forecastFailed, setForecastFailed] = useState(false);
  useEffect(() => {
    let dead = false;
    const loadForecast = () =>
      api.forecast()
        .then((r) => { if (!dead) { setForecast(r); setForecastFailed(false); } })
        .catch(() => { if (!dead) setForecastFailed(true); });
    void loadForecast();
    const timer = window.setInterval(loadForecast, 60_000);
    return () => { dead = true; window.clearInterval(timer); };
  }, [nonce]);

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
    const periodKey = `${range}|${win.from.getTime()}`;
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
        setError(message || "the engine didn’t answer — try again in a moment");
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
    if (range === "all") return; // nothing upstream of "All" to compare with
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
          latency: t.latencySum / t.requests,
          period: PERIOD_NAME[range],
        });
      })
      .catch(() => {
        if (!dead) setPrev(null);
      });
    return () => {
      dead = true;
    };
  }, [win, range, dataStart, nonce]);

  return (
    <div className={VIEW}>
      {/* the header scrolls with the page — one quiet row: title + range.
          No timezone/updated meta: the range trigger already says the window. */}
      <div className="flex items-center justify-between gap-3 mb-4">
        <h1 className="large-title">Usage</h1>
        <div className="flex items-center gap-2">
          {truncated && (
            <span className="text-caption tnum" style={{ color: "var(--color-orange)" }}>
              partial data
            </span>
          )}
          <MenuButton
            ariaLabel="Range"
            items={RANGES.map(({ id }) => ({ value: id, label: id === "all" ? "All" : id }))}
            value={range}
            onChange={(v) => setRange(v as RangeId)}
          />
        </div>
      </div>

      {error && !data ? (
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
      ) : loading || !data ? (
        /* per-card skeletons that mirror the final shapes — no layout jump
           when the data lands */
        <div>
          <h2 className="sec-h">Overview</h2>
          <div className="space-y-3">
            <div className="skeleton h-[96px]" />
            <div className="skeleton h-[172px]" />
          </div>
          <h2 className="sec-h mt-6">Usage</h2>
          <div className="skeleton h-[420px]" />
          <div className="board-grid list-cq mt-6">
            <div>
              <h2 className="sec-h">Models</h2>
              <div className="skeleton h-[264px]" />
            </div>
            <div>
              <h2 className="sec-h">Providers</h2>
              <div className="skeleton h-[264px]" />
            </div>
          </div>
        </div>
      ) : (
        <>
          {/* a failed refresh keeps the last good numbers on screen */}
          {error && (
            <div
              role="status"
              className="card flex flex-wrap items-center justify-between gap-3 px-4 py-2.5 mb-3 text-footnote"
              style={{ color: "var(--color-orange)" }}
            >
              <span className="truncate">{error}</span>
              <button type="button" onClick={reload} className="btn btn-secondary btn-sm">
                Retry
              </button>
            </div>
          )}
          <Body
            win={win}
            range={range}
            dataStart={dataStart}
            metric={metric}
            setMetric={setMetric}
            groupBy={groupBy}
            setGroupBy={setGroupBy}
            speedMetric={speedMetric}
            setSpeedMetric={setSpeedMetric}
            pinned={pinned}
            togglePin={togglePin}
            data={data}
            accounts={accounts}
            accountsError={accountsError}
            quotaReporters={quotaReporters}
            keys={keys}
            models={models}
            summary={summary}
            prev={prev}
            now={now.getTime()}
            forecast={forecast?.forecast ?? null}
            forecastFailed={forecastFailed}
            reload={reload}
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
  metric,
  setMetric,
  groupBy,
  setGroupBy,
  speedMetric,
  setSpeedMetric,
  pinned,
  togglePin,
  data,
  accounts,
  accountsError,
  quotaReporters,
  keys,
  models,
  summary,
  prev,
  now,
  forecast,
  forecastFailed,
  reload,
}: {
  win: Window;
  range: RangeId;
  dataStart: number;
  metric: Metric;
  setMetric: (m: Metric) => void;
  groupBy: "provider" | "model";
  setGroupBy: (g: "provider" | "model") => void;
  speedMetric: SpeedMetric;
  setSpeedMetric: (m: SpeedMetric) => void;
  pinned: string[];
  togglePin: (g: string) => void;
  data: Loaded;
  accounts: Account[] | null;
  accountsError: boolean;
  quotaReporters: QuotaReport[];
  keys: ApiKey[] | null;
  models: ModelInfo[] | null;
  summary: SummaryX | null;
  prev: { tokens: number; latency: number; period: string } | null;
  /** The page clock, epoch ms — the forecast lines age against it. */
  now: number;
  /** Every polled window's projection; null until the first reply. */
  forecast: ForecastWindow[] | null;
  /** The last forecast read failed: the quota rows stay, the section says so. */
  forecastFailed: boolean;
  /** Re-runs the page's reads; the forecast card's Retry. */
  reload: () => void;
}) {
  // phones: shorter plots, and the legend rides above the chart
  const [narrow, setNarrow] = useState(() =>
    typeof window !== "undefined" ? window.matchMedia("(max-width: 767px)").matches : false,
  );
  useEffect(() => {
    const mq = window.matchMedia("(max-width: 767px)");
    const on = () => setNarrow(mq.matches);
    mq.addEventListener("change", on);
    return () => mq.removeEventListener("change", on);
  }, []);
  const [modelsOpen, setModelsOpen] = useState(false);
  const [providersOpen, setProvidersOpen] = useState(false);
  const [accountsOpen, setAccountsOpen] = useState(false);
  /** Cumulative graph: off by default, toggled from the Usage header line.
   *  The running sum covers the selected range only. */
  const [cumulative, setCumulative] = useState(false);
  const provRows = data.provider;
  const modelRows = data.model;
  const keyRows = data.key;
  const acctRows = data.account;
  const errRows = data.errorKind;

  const totals = sumRows(provRows.map(toAgg));
  const tokenTotal = totals.in + totals.out;
  const freshTokens = Math.max(0, tokenTotal - totals.cached);
  const latencyAvg = totals.requests ? totals.latencySum / totals.requests : 0;
  const ttftAvg = totals.ttftCount > 0 ? totals.ttftSum / totals.ttftCount : null;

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

  /* --- latency series selection: top 4 by range token share ∪ user pins,
      no cap on pins, deduped. No hidden heuristics — if a model matters,
      the person reading the chart pins it. --- */
  const top4 = byVolume.slice(0, 4).map((r) => r.group);
  const seriesKeys: string[] = [...new Set([...pinned, ...top4])];

  /* board: pinned rows first (always reachable, even with no traffic in the
     range), then the rest by volume */
  const pinnedWithTraffic = pinned.filter((g) => modelBoardAll.some((r) => r.group === g));
  const pinnedNoData = pinned.filter((g) => !modelBoardAll.some((r) => r.group === g));
  const modelBoard = [
    ...pinnedWithTraffic.map((g) => modelBoardAll.find((r) => r.group === g)!),
    ...modelBoardAll.filter((r) => !pinned.includes(r.group)).sort((a, b) => tok(b) - tok(a)),
  ];

  const providerBoard = mergeRows(provRows).filter((r) => r.requests > 0).sort((a, b) => tok(b) - tok(a));
  const providerSum = providerBoard.reduce((s, r) => s + tok(r), 0);
  /* --- first view: every row over its board's token floor in the selected
      range; the rest folds behind the fade. A pinned model stays up whatever
      it carries — the same override the latency chart gives pins. --- */
  const modelFold = foldBoard(modelBoard, {
    tokensOf: tok,
    floor: BOARD_FOLD_TOKENS.model,
    keep: (r) => pinned.includes(r.group),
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
        color={providerColor(prov)}
        title={
          <span className="flex items-baseline gap-2 min-w-0">
            <span className="tailcode shrink-0" style={{ color: providerColor(prov) }}>
              {tailCode(r.group)}
            </span>
            <span className="min-w-0">{r.group || "Unknown"}</span>
          </span>
        }
        meta={`${fmtInt(r.requests)} req`}
        value={fmtCompact(tok(r))}
        share={modelTokensSum ? tok(r) / modelTokensSum : 0}
        bar
        pinned={pinned.includes(r.group)}
        onPin={() => togglePin(r.group)}
        pinLabel={r.group}
      />
    );
  };
  const providerRow = (r: Row) => (
    <RankRow
      key={r.group || "other"}
      color={providerColor(r.group)}
      title={providerLabel(r.group)}
      value={fmtCompact(tok(r))}
      share={providerSum ? tok(r) / providerSum : 0}
      bar
      pct={providerSum ? tok(r) / providerSum : 0}
    />
  );
  const accountRow = (r: Row) => {
    const acct = accountById.get(r.group);
    return (
      <RankRow
        key={r.group || "unknown"}
        color={providerColor(providerForAccount(r.group, acct))}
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
      plan: "Cursor",
      windows: cursorReport.windows.map(windowViews),
      stale: Boolean(cursorReport.stale),
      error: cursorReport.error,
    });
  }
  const cursorDisconnected = cursorReport ? !cursorReport.connected && cursorReport.windows.length === 0 : false;

  /* --- forecast: each account's projection rows ride its card. A polled
       window no configured account claims — an account removed inside the
       48h fit — still gets a card, marked removed, so nothing the engine
       projects is dropped. Only once the account list itself is in hand:
       while it is unreadable, "not in the list" would claim nothing. --- */
  const forecastRows = forecast ?? [];
  for (const q of quotaReported) q.forecast = forecastRows.filter((f) => f.account_id === q.id);
  const configured = new Set(quotaReported.map((q) => q.id));
  if (accounts !== null) {
    for (const id of forecastAccounts(forecastRows)) {
      if (configured.has(id)) continue;
      const rows = forecastRows.filter((f) => f.account_id === id);
      quotaReported.push({
        id,
        name: displayAccountName(undefined, rows[0].provider),
        plan: providerLabel(rows[0].provider),
        windows: rows.map((f) =>
          windowViews({
            key: f.window_key,
            label: f.window_label,
            percent_used: f.percent_used,
            window_seconds: f.window_seconds,
            resets_at: f.resets_at,
          }),
        ),
        stale: false,
        removed: true,
        forecast: rows,
      });
    }
  }
  const hasForecast = quotaReported.some((q) => matchForecast(q.windows, q.forecast).size > 0);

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
  if (range === "all" && dataStart > 0) {
    const first = localDayKey(new Date(dataStart));
    groups = groups.filter((g) => g.key >= first);
  }
  const pick = metric === "tokens" ? tok : (r: Row) => r.requests;
  // an hour bucket maps to its local day (or its own hour slot on the 24h range)
  const keyOf = (r: Row): string =>
    win.bucket === "hour"
      ? String(Math.floor(Date.parse(r.bucket) / 3600_000))
      : localDayKey(new Date(r.bucket));
  /* --- per-model chart gating: models under 1M tokens in the selected
      range stay out of the Usage chart; pins always override. The Models
      board and the latency series keep their own rules. --- */
  const modelChartSource = data.model.map((r) => ({ ...r, group: dedupeModelKey(r.group) }));
  const modelChartGroups = eligibleModelGroups(modelChartSource, {
    groupOf: (r) => r.group,
    tokensOf: tok,
    pinned,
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
        )
      : stackSet(
          data.provider,
          groups.map((g) => g.key),
          keyOf,
          pick,
        );

  /* --- cumulative toggle: each series' running total over the selected
      range, stacked — the chart's top edge is the range total and the
      y-axis/tooltip follow those values. Never a fake full-store total. --- */
  const shownStacks = cumulative ? cumulativeStacks(chartStacks) : chartStacks;
  const shownTotal = cumulativeTotal(chartStacks);

  /* --- model speed lines: latency / first token / tokens-per-second. The
      series are top-4-by-volume ∪ pins; a pinned model with no rows in the
      range stays as an all-null line so its label (dimmed, "no data")
      never silently vanishes. --- */
  const speedFmt = speedMetric === "tok/s" ? (v: number) => `${fmtCompact(v)}/s` : fmtMs;
  const speedLines: Line[] = (() => {
    if (totals.requests === 0 || groups.length < 2) return [];
    return seriesKeys.map((key) => {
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
        if (req === 0) return null;
        if (speedMetric === "latency") return lat / req;
        // both averages divide by the rows that actually measured, never by all
        if (speedMetric === "ttft") return ttftN > 0 ? ttft / ttftN : null;
        // The API does not provide output or latency for only TTFT-bearing
        // requests. This is output per end-to-end second across all requests.
        return lat > 0 ? output / (lat / 1000) : null;
      });
      return {
        key,
        label: tailCode(key) || "Unknown",
        color: providerColor(providerForModel(key)),
        values,
      };
    }).sort(
      (a, b) =>
        providerOrder(providerForModel(a.key)) - providerOrder(providerForModel(b.key)) ||
        b.values.reduce<number>((s, v) => s + (v ?? 0), 0) - a.values.reduce<number>((s, v) => s + (v ?? 0), 0),
    );
  })();

  return (
    <div>
      {/* 1 · overview — today strip, the hero figures and the failures
          ledger: everything judged at a glance, in one place. */}
      <section className="card-in">
        <h2 className="sec-h">Overview</h2>
        <div className="space-y-3">
          <TodayStrip summary={summary} />
          <div className="card">
            <div className="grid grid-cols-2 gap-4 p-4">
              <Figure
                label="Tokens"
                value={fmtCompact(tokenTotal)}
                sub={
                  <span className="hero-sub flex flex-col items-start gap-[3px]" title={`tokens: ${fmtCompact(tokenTotal)}${totals.cached > 0 ? `, ${fmtPct(totals.cached, tokenTotal, 1)} cached` : ""}${fav ? `, top model ${fav.group} (${fmtPct(tok(fav), modelTokensSum, 0)})` : ""}`}>
                    <DeltaCaption cur={tokenTotal} before={prev?.tokens} period={prev?.period ?? ""} />
                    {totals.cached > 0 && (
                      <span className="whitespace-nowrap" title={`${fmtCompact(freshTokens)} uncached`}>
                        {fmtPct(totals.cached, tokenTotal, 1)} cached
                      </span>
                    )}
                    {fav && (
                      <span className="whitespace-nowrap" title={`top model: ${fav.group} (${fmtPct(tok(fav), modelTokensSum, 0)} of tokens)`}>
                        top {tailCode(fav.group)} · {fmtPct(tok(fav), modelTokensSum, 0)}
                      </span>
                    )}
                  </span>
                }
              />
              <Figure
                label="Response time"
                value={fmtMs(latencyAvg)}
                sub={
                  <span className="hero-sub flex flex-col items-start gap-[3px]" title="average end-to-end response time per request; TTFT = time to first token, may include non-streaming samples">
                    <DeltaCaption cur={latencyAvg} before={prev?.latency} period={prev?.period ?? ""} />
                    <span className="whitespace-nowrap" title="time to first token">{ttftAvg == null ? "—" : `TTFT ${fmtMs(ttftAvg)}`}</span>
                  </span>
                }
              />
            </div>
            <div className="row !min-h-0 !py-2.5 text-footnote text-label2 tnum">
              {fmtInt(modelBoard.length)} models with traffic
              {models && models.length > 0
                ? ` · ${fmtInt(models.filter((m) => m.visible).length)} of ${fmtInt(models.length)} enabled`
                : ""}
            </div>
          </div>

          {/* failures by kind — headed, period-scoped, totals up front; zero and
              duplicate rows never appear. Collapsed to the first rows with a
              blur fade; expands in place. */}
          {totals.errors > 0 && <ErrorsCard kindRows={kindRows.filter((r) => r.errors > 0)} total={totals.errors} requests={totals.requests} />}
        </div>
      </section>

      {/* 2 · usage — the hero chart in a card. Keep its two selectors in
          one compact row on phones; right-aligned beside the title on desktop. */}
      <section className="mt-6 card-in" style={{ animationDelay: "40ms" }}>
        <div className="flex flex-wrap items-center justify-between gap-2 mb-2">
          <h2 className="sec-h !mb-0">Usage</h2>
          <div className="flex items-center gap-1 md:order-3">
            <span className="text-caption text-label2">Cumulative</span>
            <Switch checked={cumulative} onChange={setCumulative} label="Cumulative graph" />
          </div>
          <div className="seg-row md:order-2">
            <Segmented
              ariaLabel="Series"
              options={[
                { value: "provider", label: "Provider" },
                { value: "model", label: "Model" },
              ]}
              value={groupBy}
              onChange={setGroupBy}
            />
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
        <div className="card p-4">
          {chartStacks.every((st) => st.values.every((v) => v == null || v === 0)) ? (
            <Empty
              note={
                groupBy === "model" && modelChartSource.length > 0
                  ? `No model over ${fmtCompact(MODEL_CHART_TOKEN_THRESHOLD)} tokens in this range`
                  : "No traffic in this window"
              }
            />
          ) : (
            <>
              {/* legend above the plot: dates and key stay visible even when a
                  phone screen ends mid-chart */}
              <div className="flex flex-wrap gap-x-4 gap-y-1 mb-3 min-w-0">
                {chartStacks.map((st) => (
                  <span key={st.key} className="flex items-center gap-1.5 text-caption text-label2">
                    <i className="dot !w-2 !h-2" style={{ background: st.color }} />
                    {st.label}
                  </span>
                ))}
              </div>
              {cumulative && (
                <p className="text-caption text-label2 mb-1">
                  running total · ends at {metric === "tokens" ? fmtCompact(shownTotal) : fmtInt(shownTotal)}
                </p>
              )}
              <StackChart
                groups={groups}
                stacks={shownStacks}
                height={narrow ? 220 : 300}
                valueFmt={metric === "tokens" ? fmtCompact : fmtInt}
                mode="stack"
                animKey={`${win.title}-${cumulative ? "cumulative" : "daily"}-${metric}-${groupBy}-${groups.length}`}
                ariaLabel={`${cumulative ? "cumulative " : ""}${metric} by ${groupBy} for the selected range`}
              />
            </>
          )}
        </div>
      </section>

      {/* 3 · speed — the title says what the lines are; each line names itself
          at its end, so there is no legend to match by eye */}
      {speedLines.length > 0 && (
        <section className="mt-6 card-in" style={{ animationDelay: "80ms" }}>
          <div className="flex flex-wrap items-center justify-between gap-2 mb-2">
            <h2 className="sec-h !mb-0">
              {speedMetric === "latency"
                ? "Response time"
                : speedMetric === "ttft"
                  ? "Time to first token"
                  : "Output per second"}
            </h2>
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
          <div className="card p-4">
            {speedMetric === "ttft" && (
              <p className="text-caption text-label2 mb-2">may include non-streaming samples</p>
            )}
            <LineChart
              groups={groups}
              lines={speedLines}
              height={narrow ? 160 : 180}
              valueFmt={speedFmt}
              ariaLabel={`${speedMetric === "ttft" ? "TTFT" : speedMetric} per model over the window`}
            />
          </div>
        </section>
      )}

      {/* 4 · quota — one card per account, one line per real usage window,
          and under each polled window the forecast: what its burn projects.
          Accounts without snapshots get one quiet line. */}
      <section className="mt-6 card-in" style={{ animationDelay: "120ms" }}>
        <h2 className="sec-h">Quota</h2>
        {accountsError && (
          <p role="status" className="text-footnote px-1 mb-2" style={{ color: "var(--color-orange)" }}>
            Stale reading — the last update failed
          </p>
        )}
        {quotaReported.length === 0 && !cursorDisconnected ? (
          <div className="card"><p className="row text-footnote text-label2">No quota reported</p></div>
        ) : (
          <>
            <div className="quota-grid">
              {quotaReported.map((q) => (
                <QuotaCard key={q.id} account={q} now={now} />
              ))}
              {cursorDisconnected && (
                <div className="card quota-card">
                  <div className="quota-card-head">
                    <span className="quota-card-title">
                      <span className="quota-card-name">Cursor</span>
                    </span>
                  </div>
                  <p className="text-footnote text-label2">not connected — no usage reporter</p>
                </div>
              )}
            </div>
            {hasForecast && (
              <p className="text-caption text-label2 px-4 mt-2.5">
                forecast lines are estimates: each window’s burn over its current cycle, from the last 48 hours
              </p>
            )}
            <p className="text-caption text-label2 px-4 mt-2.5">
              background usage checks every 5 minutes; Codex updates on its next request
            </p>
            {forecastFailed && (
              <div className="card mt-3" role="status">
                <p className="row !min-h-0 !py-2.5 text-footnote" style={{ color: "var(--color-orange)" }}>
                  forecast unavailable — the quota readings above are unaffected
                </p>
                <button type="button" className="link-btn !min-h-[44px] border-t border-sep" onClick={reload}>
                  Retry
                </button>
              </div>
            )}
          </>
        )}
      </section>

      {/* 5 · models + providers — one row, one row component. The split is a
          content-width decision (container query), not the sidebar's. */}
      <div className="list-cq mt-6 card-in" style={{ animationDelay: "160ms" }}>
      <div className="board-grid">
        <section className="min-w-0">
          <h2 className="sec-h">Models</h2>
          {modelBoard.length === 0 && pinnedNoData.length === 0 ? (
            <div className="card"><Empty note="No traffic in this window" /></div>
          ) : (
            <div className="card list-cq">
              {pinnedNoData.map((g) => (
                <RankRow
                  key={`nodata-${g}`}
                  color={providerColor(providerForModel(g))}
                  title={
                    <span className="flex items-baseline gap-2 min-w-0">
                      <span className="tailcode shrink-0" style={{ color: providerColor(providerForModel(g)) }}>
                        {tailCode(g)}
                      </span>
                      <span className="min-w-0">{g}</span>
                    </span>
                  }
                  meta="no data"
                  value="—"
                  share={0}
                  bar={false}
                  pinned
                  onPin={() => togglePin(g)}
                  pinLabel={g}
                />
              ))}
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

        <section className="min-w-0">
          <h2 className="sec-h">Providers</h2>
          {providerBoard.length === 0 ? (
            <div className="card"><Empty note="No traffic in this window" /></div>
          ) : (
            <div className="card list-cq">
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
      </div>

      {/* 6 · accounts — the heavy ones, the rest folded */}
      <section className="mt-6 card-in" style={{ animationDelay: "200ms" }}>
        <h2 className="sec-h">Accounts</h2>
        {accountBoard.length === 0 ? (
          <div className="card"><Empty note="No traffic in this window" /></div>
        ) : (
          <div className="card list-cq">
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

      {/* 7 · api keys — one table: key, last used, scope */}
      <section className="mt-6 card-in" style={{ animationDelay: "240ms" }}>
        <h2 className="sec-h">API keys</h2>
        {activeKeys.length === 0 && revokedKeys.length === 0 ? (
          <div className="card"><Empty note="No keys yet — machines need one to send traffic" /></div>
        ) : (
          <div className="card">
            {(showAllKeys ? activeKeys : activeKeys.slice(0, KEYS_PREVIEW)).map((r) => (
              <div
                key={r.group || "unknown"}
                className="row grid grid-cols-[minmax(0,1fr)_auto_auto] gap-x-2 !py-3 text-caption"
              >
                <span className="text-callout text-label min-w-0 truncate" title={displayKeyName(r.group)}>{displayKeyName(r.group)}</span>
                <span className="text-label2 tnum whitespace-nowrap">{r.lastUsed}</span>
                <span className="text-label2 truncate max-w-[42vw] md:max-w-[240px]" title={r.scope}>
                  <span aria-hidden>· </span>
                  {r.scope}
                </span>
              </div>
            ))}
            {activeKeys.length > KEYS_PREVIEW && (
              <button
                onClick={() => setShowAllKeys((v) => !v)}
                className="link-btn !min-h-[44px] border-t border-sep"
              >
                {showAllKeys ? "Show fewer" : `Show all ${fmtInt(activeKeys.length)} keys`}
              </button>
            )}
            {revokedKeys.length > 0 && (
              <button
                onClick={() => setShowRevokedKeys((v) => !v)}
                className="link-btn !min-h-[44px] border-t border-sep"
              >
                {showRevokedKeys ? "Hide" : "Show"} {fmtInt(revokedKeys.length)} revoked
              </button>
            )}
            {showRevokedKeys &&
              revokedKeys.map((r) => (
                <div
                  key={r.group || "unknown"}
                  className="row grid grid-cols-[minmax(0,1fr)_auto_auto] gap-x-2 !py-3 text-caption opacity-60"
                >
                  <span className="text-callout text-label2 min-w-0 truncate" title={displayKeyName(r.group)}>{displayKeyName(r.group)}</span>
                  <span className="text-label2 tnum whitespace-nowrap">{r.lastUsed}</span>
                  <span className="text-label2 truncate max-w-[42vw] md:max-w-[240px]" title={r.scope}>
                    <span aria-hidden>· </span>
                    {r.scope}
                  </span>
                </div>
              ))}
            <p className="row !min-h-0 !py-2.5 text-caption text-label2">revoke and enable live in Settings — this list reads traffic only</p>
          </div>
        )}
      </section>
    </div>
  );
}

/* ---------- fold ---------- */

/** Collapsed-height rows before the fade hides the rest. */
const ERRORS_COLLAPSED_PX = 92;

/* ---------- today strip ---------- */

/** The failures ledger: collapsed by default behind the blur fade, expands
 *  in place. Three kinds or fewer fit the collapsed height whole, so only a
 *  longer ledger gets the toggle. */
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

  return (
    <div className="card">
      <div className="row !min-h-[44px] !py-3">
        <span className="text-footnote font-semibold text-label">Errors</span>
        <span className="ml-auto text-footnote tnum" style={{ color: "var(--color-orange)" }}>
          {fmtInt(total)} · {fmtPct(total, requests, 1)} of requests
        </span>
      </div>
      <Fold
        open={open || !folds}
        collapsedPx={ERRORS_COLLAPSED_PX}
        moreLabel="Show more"
        lessLabel="Show less"
        onToggle={folds ? () => setOpen((v) => !v) : undefined}
      >
        <div className="px-4 py-3">
          <div className="sm:hidden flex flex-col gap-2">
            {kindRows.map((r) => (
              <div key={r.key} className="flex items-baseline justify-between gap-4 text-footnote">
                <span className="text-label2 truncate">{r.label}</span>
                <span className="text-label font-semibold tnum">{fmtInt(r.errors)}</span>
              </div>
            ))}
          </div>
          <div className="hidden sm:grid sm:grid-cols-2 lg:grid-cols-3 gap-x-8 gap-y-2">
            {kindRows.map((r) => (
              <div key={r.key} className="flex items-baseline justify-between gap-4 text-footnote">
                <span className="text-label2 truncate" title={r.raw}>{r.label}</span>
                <span className="text-label font-semibold tnum shrink-0">{fmtInt(r.errors)}</span>
              </div>
            ))}
          </div>
        </div>
      </Fold>
    </div>
  );
}

function TodayStrip({ summary }: { summary: SummaryX | null }) {
  if (!summary?.today) return null;
  const t = summary.today;
  const cells: { label: string; value: string; tone?: string }[] = [
    { label: "requests", value: fmtInt(t.requests) },
    { label: "tokens", value: fmtCompact(t.tokens_in + t.tokens_out) },
    { label: "errors", value: fmtInt(t.errors), tone: t.errors > 0 ? "var(--color-orange)" : undefined },
    { label: "req/min", value: fmtInt(summary.requests_per_minute) },
  ];
  return <StatStrip label="Today" cells={cells} />;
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
 *  row, which is what made the old shared strip read as a ledger. Under a
 *  polled window sits its forecast line; windows the engine cannot project
 *  (Codex's header snapshots are never polled) simply have none. */
function QuotaCard({ account, now }: { account: QuotaAccountView; now: number }) {
  const hasReset = account.windows.some((w) => w.reset);
  const forecastBy = matchForecast(account.windows, account.forecast);
  return (
    <div className="card quota-card">
      <div className="quota-card-head">
        <span className="quota-card-title">
          <span className="quota-card-name" title={account.name}>{account.name}</span>
          {account.stale && (
            <span className="quota-stale" title={account.error || "the last usage check failed"}>
              stale
            </span>
          )}
          {account.removed && (
            <span className="quota-stale" title="no longer a configured account — its projection leaves the list after 48 hours">
              removed
            </span>
          )}
        </span>
        {hasReset && <span className="quota-reset-hint">resets in</span>}
      </div>
      {account.windows.map((w) => {
        const fc = forecastBy.get(w.key);
        return (
          <div key={w.key}>
            <QuotaWindowRow label={w.label} pct={w.pct} reset={w.reset} />
            {fc && <ForecastLine forecast={fc} now={now} />}
          </div>
        );
      })}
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
 *  labelOf/colorOf let the same builder stack by provider or by model. */
function stackSet(
  rows: Row[],
  keys: string[],
  keyOf: (r: Row) => string,
  pick: (r: Row) => number,
  labelOf: (group: string) => string = providerLabel,
  colorOf: (group: string) => string = providerColor,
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

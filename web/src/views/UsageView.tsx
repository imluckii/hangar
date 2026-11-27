import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { ApiError, api } from "../api/client";
import { BOARD_FOLD_TOKENS, BOARD_PEEK_PX, foldBoard, showMore } from "../lib/fold";
import type { AggRow } from "../lib/ranges";
import { RANGES, resolveWindow, sumRows, type RangeId, type Window } from "../lib/ranges";
import type { Account, AggRow as WireRow, ApiKey, LimitWindow, ModelInfo, QuotaReport, Summary, UsageWindow } from "../api/types";
import { StackChart, type Stack } from "../charts/StackChart";
import { LineChart, type Line } from "../charts/LineChart";
import { useBox } from "../charts/useMeasure";
import { providerColor, providerLabel, providerOrder, tailCode } from "../lib/palette";
import { displayAccountName, displayAccountScope, displayKeyName } from "../lib/identity";
import { Empty, Figure, Fold, Glyph, MenuButton, ProviderIcon, QuotaWindowRow, RankRow, Segmented, StatStrip, Switch } from "../components/ui";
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
  /** The pool provider — its mark heads the card. */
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

/** One honest period-delta caption: "+12% from last 7 days". Neutral ink
 *  for tokens and latency — no celebration either way; the green and red
 *  stay reserved for health. Omitted unless the numbers are real. */
function DeltaCaption({ cur, before, period }: { cur: number; before: number | undefined; period: string }) {
  if (!before || before <= 0 || !period) return null;
  const pct = Math.round(((cur - before) / before) * 100);
  if (pct === 0) return <span className="whitespace-nowrap">Flat from {period}</span>;
  const up = pct > 0;
  return (
    <span className="tnum whitespace-nowrap">
      {up ? "+" : "−"}
      {Math.abs(pct)}% from {period}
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
  const [prev, setPrev] = useState<{ tokens: number; speed: number | null; period: string } | null>(null);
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
          speed: t.latencySum > 0 ? t.out / (t.latencySum / 1000) : null,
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
    <div className="view">
      {/* the header scrolls with the page: the title and the range. No
          timezone or "updated" meta — the range trigger already says the window. */}
      <div className="page-head">
        <h1 className="page-title">Usage</h1>
        <div className="head-tools">
          {truncated && (
            <span className="text-caption tnum text-warn" title="The store's row cap cut this result short: the totals are partial">
              Partial data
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
          <h2 className="sec-title mb-3">Overview</h2>
          <div className="stack">
            <div className="skeleton" style={{ height: 148 }} />
            <div className="skeleton" style={{ height: 72 }} />
          </div>
          <h2 className="sec-title mb-3 mt-10">Usage</h2>
          <div className="skeleton" style={{ height: 392 }} />
          <div className="duo">
            <div>
              <h2 className="sec-title mb-3">Response time</h2>
              <div className="skeleton" style={{ height: 264 }} />
            </div>
            <div>
              <h2 className="sec-title mb-3">Quota</h2>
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
              <span className="flex-1 min-w-0 truncate">{error}</span>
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
  prev: { tokens: number; speed: number | null; period: string } | null;
}) {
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
  const ttftAvg = totals.ttftCount > 0 ? totals.ttftSum / totals.ttftCount : null;
  // output tokens per second of generation across the whole range — the same
  // measured figure the Speed section charts per model
  const speedAvg = totals.latencySum > 0 ? totals.out / (totals.latencySum / 1000) : null;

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
        icon={prov}
        title={r.group || "Unknown"}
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
          (g) => providerForModel(g),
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
        icon: providerForModel(key),
        values,
      };
    }).sort(
      (a, b) =>
        providerOrder(providerForModel(a.key)) - providerOrder(providerForModel(b.key)) ||
        b.values.reduce<number>((s, v) => s + (v ?? 0), 0) - a.values.reduce<number>((s, v) => s + (v ?? 0), 0),
    );
  })();

  const speedTitle =
    speedMetric === "latency" ? "Response time" : speedMetric === "ttft" ? "Time to first token" : "Output per second";

  return (
    <div>
      {/* 1 · overview — today, the two figures the range is judged by, and
          the failures ledger: everything read at a glance, in one place. */}
      <section className="card-in">
        <h2 className="sec-title mb-3">Overview</h2>
        <div className="stack">
          <div className="card">
            <div className="overview">
              <div className="overview-hero">
                <Figure
                  label="Tokens"
                  value={fmtCompact(tokenTotal)}
                  sub={
                    <span className="flex flex-col gap-0" title={`tokens: ${fmtCompact(tokenTotal)}${totals.cached > 0 ? `, ${fmtPct(totals.cached, tokenTotal, 1)} cached` : ""}${fav ? `, top model ${fav.group} (${fmtPct(tok(fav), modelTokensSum, 0)})` : ""}`}>
                      <DeltaCaption cur={tokenTotal} before={prev?.tokens} period={prev?.period ?? ""} />
                      {totals.cached > 0 && (
                        <span className="whitespace-nowrap" title={`${fmtCompact(freshTokens)} uncached`}>
                          {fmtPct(totals.cached, tokenTotal, 1)} cached
                        </span>
                      )}
                      {fav && (
                        <span className="whitespace-nowrap" title={`Top model: ${fav.group} (${fmtPct(tok(fav), modelTokensSum, 0)} of tokens)`}>
                          Top {tailCode(fav.group)} · {fmtPct(tok(fav), modelTokensSum, 0)}
                        </span>
                      )}
                    </span>
                  }
                />
                <Figure
                  label="Speed"
                  value={speedAvg == null ? "—" : `${fmtCompact(speedAvg)}/s`}
                  sub={
                    <span className="flex flex-col gap-0" title="Output tokens per second of generation across the range. TTFT is the time to the first token">
                      <DeltaCaption cur={speedAvg ?? 0} before={prev?.speed ?? undefined} period={prev?.period ?? ""} />
                      <span className="whitespace-nowrap" title="Time to first token">
                        TTFT {ttftAvg == null ? "—" : fmtMs(ttftAvg)}
                      </span>
                    </span>
                  }
                />
              </div>
              <div className="overview-today">
                <TodayStrip summary={summary} />
              </div>
            </div>
            <div className="list-foot list-foot--line tnum">
              {fmtInt(modelBoard.length)} models with traffic
              {models && models.length > 0
                ? ` · ${fmtInt(models.filter((m) => m.visible).length)} of ${fmtInt(models.length)} enabled`
                : ""}
            </div>
          </div>

          {/* failures by kind — headed, period-scoped, totals up front; zero and
              duplicate rows never appear. Collapsed to the first rows with a
              fade; expands in place. */}
          {totals.errors > 0 && <ErrorsCard kindRows={kindRows.filter((r) => r.errors > 0)} total={totals.errors} requests={totals.requests} />}
        </div>
      </section>

      {/* 2 · usage — the main chart in a card, its two selectors beside the
          title on a desk and on their own row on a phone. */}
      <section className="sec card-in" style={{ animationDelay: "40ms" }}>
        <div className="sec-head flex-wrap">
          <h2 className="sec-title">Usage</h2>
          <div className="head-tools flex-wrap">
            <div className="seg-row">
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
            <div className="flex items-center gap-2 text-footnote text-ink-2">
              Cumulative
              <Switch checked={cumulative} onChange={setCumulative} label="Cumulative graph" />
            </div>
          </div>
        </div>
        <ChartCard>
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
              {/* legend above the plot: the key stays visible even when a
                  phone screen ends mid-chart */}
              <div className="flex flex-wrap gap-x-4 gap-y-1 mb-3 text-caption text-ink-2">
                {chartStacks.map((st) => (
                  <span key={st.key} className="flex items-center gap-2">
                    <ProviderIcon provider={st.icon ?? "other"} size={12} color={st.color} />
                    {st.label}
                  </span>
                ))}
              </div>
              {cumulative && (
                <p className="text-caption text-ink-3 mb-1">
                  Running total, ends at {metric === "tokens" ? fmtCompact(shownTotal) : fmtInt(shownTotal)}
                </p>
              )}
              <UsageChart
                groups={groups}
                stacks={shownStacks}
                valueFmt={metric === "tokens" ? fmtCompact : fmtInt}
                animKey={`${win.title}-${cumulative ? "cumulative" : "daily"}-${metric}-${groupBy}-${groups.length}`}
                ariaLabel={`${cumulative ? "cumulative " : ""}${metric} by ${groupBy} for the selected range`}
              />
            </>
          )}
        </ChartCard>
      </section>

      {/* 3 + 4 · response time beside quota — a wide chart next to a narrow
          list of meters. Each line names itself where it ends, so there is
          no legend to match by eye. */}
      <div className="duo">
        {speedLines.length > 0 && (
          <section className="sec sec--fill span-7 card-in" style={{ animationDelay: "80ms" }}>
            <div className="sec-head flex-wrap">
              <h2 className="sec-title">{speedTitle}</h2>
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
            <ChartCard>
              {speedMetric === "ttft" && <p className="text-caption text-ink-3 mb-2">May include non-streaming samples</p>}
              <SpeedChart
                groups={groups}
                lines={speedLines}
                valueFmt={speedFmt}
                ariaLabel={`${speedMetric === "ttft" ? "TTFT" : speedMetric} per model over the window`}
              />
            </ChartCard>
          </section>
        )}

        {/* 4 · quota — one card per account, one line per real usage window.
            The depth (forecast, cycles, change history) lives in Insights. */}
        <section className="sec span-5 card-in" style={{ animationDelay: "120ms" }}>
          <div className="sec-head">
            <h2 className="sec-title">Quota</h2>
            {accountsError && (
              <span role="status" className="sec-note text-warn flex items-center gap-1">
                <Glyph name="alert" />
                Stale reading
              </span>
            )}
          </div>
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
                      <span className="quota-card-name">Cursor</span>
                    </span>
                  </div>
                  <p className="text-footnote text-ink-2">Not connected, no usage reporter</p>
                </div>
              )}
            </div>
          )}
        </section>
      </div>

      {/* 5 · models + providers — one row, one row component. */}
      <div className="duo">
        <section className="sec span-7 card-in" style={{ animationDelay: "160ms" }}>
          <h2 className="sec-title mb-3">Models</h2>
          {modelBoard.length === 0 && pinnedNoData.length === 0 ? (
            <div className="card">
              <Empty note="No traffic in this window" />
            </div>
          ) : (
            <div className="card list-cq">
              {pinnedNoData.map((g) => (
                <RankRow
                  key={`nodata-${g}`}
                  icon={providerForModel(g)}
                  title={g}
                  meta="No data"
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

        <section className="sec span-5 card-in" style={{ animationDelay: "160ms" }}>
          <h2 className="sec-title mb-3">Providers</h2>
          {providerBoard.length === 0 ? (
            <div className="card">
              <Empty note="No traffic in this window" />
            </div>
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

      {/* 6 + 7 · accounts, and the keys that traffic came in on. */}
      <div className="duo">
        <section className="sec span-7 card-in" style={{ animationDelay: "200ms" }}>
          <h2 className="sec-title mb-3">Accounts</h2>
          {accountBoard.length === 0 ? (
            <div className="card">
              <Empty note="No traffic in this window" />
            </div>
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

        <section className="sec span-5 card-in" style={{ animationDelay: "200ms" }}>
          <h2 className="sec-title mb-3">API keys</h2>
          {activeKeys.length === 0 && revokedKeys.length === 0 ? (
            <div className="card">
              <Empty note="No keys yet. Machines need one to send traffic" />
            </div>
          ) : (
            <div className="card">
              {(showAllKeys ? activeKeys : activeKeys.slice(0, KEYS_PREVIEW)).map((r) => (
                <KeyRow key={r.group || "unknown"} name={displayKeyName(r.group)} lastUsed={r.lastUsed} scope={r.scope} />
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
                revokedKeys.map((r) => (
                  <KeyRow key={r.group || "unknown"} name={displayKeyName(r.group)} lastUsed={r.lastUsed} scope={r.scope} revoked />
                ))}
              <p className="list-foot list-foot--line">Revoke and enable live in Settings. This list reads traffic only</p>
            </div>
          )}
        </section>
      </div>
    </div>
  );
}

/* ---------- pieces ---------- */

/** A card that holds a chart, and measures the room it has so the plot can
 *  be as tall as the width allows (and no taller than it needs). */
function ChartCard({ children }: { children: ReactNode }) {
  return <div className="card body-pad">{children}</div>;
}

/** A plot fills whatever CSS gives `.chart-fill`: a share of the width on
 *  its own, or the whole height beside a taller column (see index.css). */
function Plot({ children }: { children: (height: number) => ReactNode }) {
  const { ref, height } = useBox<HTMLDivElement>();
  return <div ref={ref} className="chart-fill">{children(Math.max(140, height))}</div>;
}

function UsageChart({ groups, stacks, valueFmt, animKey, ariaLabel }: {
  groups: { key: string; label: string }[];
  stacks: Stack[];
  valueFmt: (n: number) => string;
  animKey: string;
  ariaLabel: string;
}) {
  return (
    <Plot>
      {(height) => (
        <StackChart groups={groups} stacks={stacks} height={height} valueFmt={valueFmt} mode="stack" animKey={animKey} ariaLabel={ariaLabel} />
      )}
    </Plot>
  );
}

function SpeedChart({ groups, lines, valueFmt, ariaLabel }: {
  groups: { key: string; label: string }[];
  lines: Line[];
  valueFmt: (n: number) => string;
  ariaLabel: string;
}) {
  return (
    <Plot>
      {(height) => <LineChart groups={groups} lines={lines} height={height} valueFmt={valueFmt} ariaLabel={ariaLabel} />}
    </Plot>
  );
}

/** A key as one list row: its name, then when it was last used and what it
 *  can reach — the same two-line row as an account or an environment, so
 *  the three lists read alike on a desk and on a phone. */
function KeyRow({ name, lastUsed, scope, revoked }: { name: string; lastUsed: string; scope: string; revoked?: boolean }) {
  return (
    <div className={`row ${revoked ? "opacity-60" : ""}`}>
      <span className="row-main">
        <span className="row-title" title={name}>{name}</span>
        <span className="row-sub">
          {lastUsed === "never" || lastUsed === "—" ? `Used ${lastUsed}` : `Used ${lastUsed}`} · {scope}
        </span>
      </span>
    </div>
  );
}

/* ---------- fold ---------- */

/** Collapsed-height rows before the fade hides the rest. */
const ERRORS_COLLAPSED_PX = 92;

/** The failures ledger: every kind on one line with its count and its share
 *  of the failures, collapsed behind the fade and expanding in place. Three
 *  kinds or fewer fit the collapsed height whole, so only a longer ledger
 *  gets the toggle. */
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
    <div className="card">
      <div className="list-head">
        <span>Errors</span>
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
        <div className="px-4 py-2">
          {kindRows.map((r) => (
            <div key={r.key} className="err-row">
              <span className="err-label" title={r.raw}>{r.label}</span>
              <span className="err-count tnum">{fmtInt(r.errors)}</span>
              <span className="sharebar mt-0!" aria-hidden>
                <i style={{ transform: `scaleX(${r.errors / most})`, background: "var(--color-ink-3)" }} />
              </span>
            </div>
          ))}
        </div>
      </Fold>
    </div>
  );
}

/* ---------- today strip ---------- */

function TodayStrip({ summary }: { summary: SummaryX | null }) {
  if (!summary?.today) return null;
  const t = summary.today;
  const cells: { label: string; value: string; tone?: string }[] = [
    { label: "Requests", value: fmtInt(t.requests) },
    { label: "Tokens", value: fmtCompact(t.tokens_in + t.tokens_out) },
    { label: "Errors", value: fmtInt(t.errors), tone: t.errors > 0 ? "var(--color-bad)" : undefined },
    { label: "Req/min", value: fmtInt(summary.requests_per_minute) },
  ];
  return <StatStrip label="Today" cells={cells} bare />;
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
 *  provider's mark heads the card; the forecast lines live in Insights. */
function QuotaCard({ account }: { account: QuotaAccountView }) {
  const hasReset = account.windows.some((w) => w.reset);
  return (
    <div className="card quota-card">
      <div className="quota-card-head">
        <span className="quota-card-title">
          <ProviderIcon provider={account.provider === "cursor" ? "other" : account.provider} size={14} />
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
 *  model — the mark rides with the series. */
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

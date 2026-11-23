import { useEffect, useMemo, useRef, useState } from "react";
import { ApiError, api } from "../api/client";
import type { AggRow } from "../lib/ranges";
import { RANGES, resolveWindow, sumRows, type RangeId, type Window } from "../lib/ranges";
import { DAY_MS, MIN_BASELINE_DAYS } from "../lib/ranges";
import type { Account, AggRow as WireRow, ApiKey, LimitWindow, ModelInfo, Summary } from "../api/types";
import { StackChart, type Stack } from "../charts/StackChart";
import { LineChart, type Line } from "../charts/LineChart";
import { providerColor, providerLabel, providerOrder, tailCode } from "../lib/palette";
import { Dropdown } from "../components/Dropdown";
import { fmtAgo, fmtCompact, fmtDay, fmtInt, fmtMs, fmtPct, fmtStamp, localDayKey, localMidnight, shortDuration, startOfHour, tzLabel } from "../lib/format";
import { Empty, Kpi, OpButton, RankRow, segArrowNav, Section } from "../components/ui";

type Metric = "tokens" | "requests";
type SpeedMetric = "latency" | "ttft" | "tok/s";
type GroupBy = "none" | "provider" | "model" | "key" | "account" | "error_kind";

/** How much of the long boards shows before "Show all". */
const MODELS_PREVIEW = 5;
const KEYS_PREVIEW = 10;
const ACCOUNTS_PREVIEW = 3;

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

export default function UsageView() {
  // the clock ticks: a panel left open must not report yesterday's window
  const [now, setNow] = useState(() => new Date());
  useEffect(() => {
    const t = setInterval(() => setNow(new Date()), 60_000);
    return () => clearInterval(t);
  }, []);
  const [clock, setClock] = useState(() => Date.now());
  useEffect(() => {
    const t = setInterval(() => setClock(Date.now()), 10_000);
    return () => clearInterval(t);
  }, []);

  const [range, setRange] = useState<RangeId>("30d");
  const win = useMemo(() => resolveWindow(range, now), [range, now]);

  const [data, setData] = useState<Loaded | null>(null);
  const [dataStart, setDataStart] = useState(0);
  const [truncated, setTruncated] = useState(false);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [updatedAt, setUpdatedAt] = useState<number | null>(null);
  const [nonce, setNonce] = useState(0);
  const [metric, setMetric] = useState<Metric>("tokens");
  const [speedMetric, setSpeedMetric] = useState<SpeedMetric>("latency");
  const [accounts, setAccounts] = useState<Account[] | null>(null);
  const [accountsError, setAccountsError] = useState(false);
  const [keys, setKeys] = useState<ApiKey[] | null>(null);
  const [models, setModels] = useState<ModelInfo[] | null>(null);
  const [summary, setSummary] = useState<SummaryX | null>(null);
  const [chartShape, setChartShape] = useState<"daily" | "cumulative">("daily");
  /** The previous equal span, only when the store holds all of it. */
  const [prev, setPrev] = useState<{ tokens: number; latency: number; span: string } | null>(null);
  const periodRef = useRef("");

  useEffect(() => {
    let dead = false;
    const loadAccounts = () => api.accounts().then((a) => { if (!dead) { setAccounts(a); setAccountsError(false); } }).catch(() => { if (!dead) setAccountsError(true); });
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
        setUpdatedAt(Date.now());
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

  // Honest deltas: the previous equal span, only when retention holds all of
  // it — a partial baseline is not a growth rate.
  useEffect(() => {
    setPrev(null);
    const end = win.from.getTime();
    const start = end - (win.to.getTime() - end);
    if (end - start < MIN_BASELINE_DAYS * DAY_MS) return;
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
          span: RANGES.find((x) => x.id === range)?.label ?? "prior period",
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
    <div className="px-4 md:px-7 pt-5 md:pt-8 pb-24 md:pb-14 max-w-[1400px] mx-auto rise">
      {/* the h1 is the view; the range is ONE control beside it. The header is
          a fixed two-line slot so switching ranges moves nothing. */}
      <div className="md:flex md:items-center md:justify-between gap-x-6 mb-8">
        <div className="min-w-0 md:w-[560px] md:shrink-0">
          <div className="flex items-center gap-3">
            <h1 className="text-lead font-medium tracking-normal leading-none truncate">Usage</h1>
            <Dropdown
              ariaLabel="Range"
              items={RANGES.map(({ id, label }) => ({ value: id, label }))}
              value={range}
              onChange={(v) => setRange(v as RangeId)}
            />
          </div>
          <p className="font-mono text-[12px] text-low mt-1.5 truncate">
            {[
              tzLabel(),
              dataStart > 0 && dataStart > win.from.getTime() ? `data from ${fmtDay(new Date(dataStart))}` : null,
              truncated ? "truncated" : null,
              updatedAt != null ? `updated ${fmtAgo((clock - updatedAt) / 1000)}` : null,
            ]
              .filter(Boolean)
              .join(" · ")}
          </p>
        </div>
      </div>

      {error && !data ? (
        <Empty
          note={error}
          action={<OpButton onClick={reload}>Retry</OpButton>}
        />
      ) : loading || !data ? (
        <div className="space-y-10">
          <div className="skeleton h-[110px] rounded-[6px]" />
          <div className="skeleton h-[330px] rounded-[6px]" />
        </div>
      ) : (
        <>
          {/* a failed refresh keeps the last good numbers on screen */}
          {error && (
            <div className="flex items-center justify-between gap-4 border border-line rounded-ctrl px-4 py-2.5 mb-8">
              <span className="font-mono text-tiny text-mid truncate">{error}</span>
              <OpButton onClick={reload}>Retry</OpButton>
            </div>
          )}
          <Body
            win={win}
            range={range}
            dataStart={dataStart}
            metric={metric}
            setMetric={setMetric}
            chartShape={chartShape}
            setChartShape={setChartShape}
            speedMetric={speedMetric}
            setSpeedMetric={setSpeedMetric}
            data={data}
            accounts={accounts}
            accountsError={accountsError}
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
  chartShape,
  setChartShape,
  speedMetric,
  setSpeedMetric,
  data,
  accounts,
  accountsError,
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
  chartShape: "daily" | "cumulative";
  setChartShape: (m: "daily" | "cumulative") => void;
  speedMetric: SpeedMetric;
  setSpeedMetric: (m: SpeedMetric) => void;
  data: Loaded;
  accounts: Account[] | null;
  accountsError: boolean;
  keys: ApiKey[] | null;
  models: ModelInfo[] | null;
  summary: SummaryX | null;
  prev: { tokens: number; latency: number; span: string } | null;
}) {
  // phones: shorter plots, and the legend rides above the chart
  const [narrow, setNarrow] = useState(() =>
    typeof window !== "undefined" ? window.matchMedia("(max-width: 639px)").matches : false,
  );
  useEffect(() => {
    const mq = window.matchMedia("(max-width: 639px)");
    const on = () => setNarrow(mq.matches);
    mq.addEventListener("change", on);
    return () => mq.removeEventListener("change", on);
  }, []);
  const [showAllModels, setShowAllModels] = useState(false);
  const [showAllAccounts, setShowAllAccounts] = useState(false);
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
  const pctDelta = (cur: number, before: number): string => {
    if (!before || before <= 0) return "";
    const pct = Math.round(((cur - before) / before) * 100);
    return `${cur >= before ? "▲" : "▼"} ${Math.abs(pct)}%`;
  };
  const tokensDelta = prev ? `${pctDelta(tokenTotal, prev.tokens)} vs prior ${prev.span}` : "";
  const latencyDelta = prev?.latency ? `${pctDelta(latencyAvg, prev.latency)} vs prior ${prev.span}` : "";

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
  const modelBoard = mergeRows(modelRows.map((r) => ({ ...r, group: dedupeModelKey(r.group) })))
    .filter((r) => r.requests > 0 && tok(r) > 0)
    .sort((a, b) => tok(b) - tok(a) || providerOrder(providerForModel(a.group)) - providerOrder(providerForModel(b.group)));
  const modelTokensSum = modelBoard.reduce((s, r) => s + tok(r), 0);
  const fav = modelBoard[0];

  const providerBoard = mergeRows(provRows).filter((r) => r.requests > 0).sort((a, b) => tok(b) - tok(a));
  const providerSum = providerBoard.reduce((s, r) => s + tok(r), 0);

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
        scope: k.accounts && k.accounts.length > 0 ? `only ${k.accounts.join(", ")}` : "all clients",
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

  const accountById = new Map((accounts ?? []).map((a) => [a.id, a]));
  const accountBoard = mergeRows(acctRows).filter((r) => r.requests > 0).sort((a, b) => tok(b) - tok(a));
  const accountSum = accountBoard.reduce((s, r) => s + tok(r), 0);
  const providerForAccount = (id: string, acct?: Account): string | undefined => {
    if (acct?.provider) return acct.provider;
    const low = (id || "").toLowerCase();
    for (const p of ["codex", "zai", "grok", "opencode-go"]) if (low.startsWith(p)) return p;
    return undefined;
  };

  /* --- quota strip: every account that reports windows, compact --- */
  const quotaStrip = (accounts ?? [])
    .filter((a) => a.limits?.primary || a.limits?.secondary)
    .map((a) => {
      const windows = [a.limits?.primary, a.limits?.secondary]
        .filter((l): l is LimitWindow => Boolean(l))
        .map((l) => {
          const pct = Math.max(0, Math.min(100, l.percent_used));
          const lamp = pct >= 90 ? "var(--color-err)" : pct >= 50 ? "var(--color-warn)" : "var(--color-ok)";
          return { label: shortDuration(l.window_seconds), pct, lamp, resets: shortDuration(l.resets_in_seconds) };
        });
      return { id: a.id, name: a.label, plan: a.plan ?? providerLabel(a.provider), windows };
    });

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
  const chartStacks: Stack[] = stackSet(
    data.provider,
    groups.map((g) => g.key),
    keyOf,
    pick,
  );

  /* --- cumulative shape: each provider's running total, stacked — the top
      edge is the all-time-in-window curve the owner asked for --- */
  const cumulativeStacks: Stack[] = chartStacks.map((st) => {
    let run = 0;
    return { ...st, values: st.values.map((v) => (run += typeof v === "number" ? v : 0)) };
  });

  /* --- model speed lines: latency / first token / tokens-per-second --- */
  const speedFmt = speedMetric === "tok/s" ? (v: number) => `${fmtCompact(v)}/s` : fmtMs;
  const speedLines: Line[] = (() => {
    if (totals.requests === 0 || groups.length < 2) return [];
    return modelBoard.slice(0, 3).map((m) => {
      const rows = modelRows.filter((r) => r.group === m.group);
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
        key: m.group || "unknown",
        label: tailCode(m.group) || "Unknown",
        color: providerColor(providerForModel(m.group)),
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
      {/* 1 · overview — today strip, the KPI cards, the quota strip and the
          failures ledger: everything judged at a glance, in one place. */}
      <Section
        icon="activity"
        title="Overview"
      >
        <TodayStrip summary={summary} />
        <div className="bg-bg1 border border-line rounded-panel p-3">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <Kpi
              label="Tokens"
              value={tokenTotal}
              fmt={fmtCompact}
              sub={
                <span title={`tokens: ${fmtCompact(tokenTotal)}${totals.cached > 0 ? `, ${fmtPct(totals.cached, tokenTotal, 1)} cached` : ""}${fav ? `, top model ${fav.group} (${fmtPct(tok(fav), modelTokensSum, 0)})` : ""}`}>
                  {tokensDelta}
                  {totals.cached > 0 && (
                    <span title={`${fmtCompact(freshTokens)} uncached`}>
                      {tokensDelta ? " · " : ""}
                      {fmtPct(totals.cached, tokenTotal, 1)} cached
                    </span>
                  )}
                  {fav && (
                    <>
                      {(tokensDelta || totals.cached > 0) && " · "}
                      <span title={`top model: ${fav.group} (${fmtPct(tok(fav), modelTokensSum, 0)} of tokens)`}>
                        top {tailCode(fav.group)} {fmtPct(tok(fav), modelTokensSum, 0)}
                      </span>
                    </>
                  )}
                </span>
              }
            />
            <Kpi
              label="Response time"
              value={latencyAvg}
              fmt={fmtMs}
              sub={
                <span title="average end-to-end response time per request; TTFT = time to first token, may include non-streaming samples">
                  {latencyDelta}
                  <span title="time to first token">{ttftAvg == null ? "—" : `TTFT ${fmtMs(ttftAvg)}`}</span>
                </span>
              }
            />
          </div>
          <p className="font-mono text-tiny text-low mt-3 pt-3 border-t border-line">
            {fmtInt(modelBoard.length)} models with traffic
            {models && models.length > 0 ? ` · ${fmtInt(models.length)} enabled` : ""}
          </p>
          {quotaStrip.length > 0 && (
            <div className="mt-3 pt-3 border-t border-line space-y-1.5">
              {quotaStrip.map((q) => (
                <div key={q.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 font-mono text-[13px]">
                  <span className="text-mid w-28 truncate" title={q.id}>{q.id}</span>
                  {q.windows.map((w, i) => (
                    <span key={i} className="flex items-center gap-1.5">
                      <span className="text-low">{w.label}</span>
                      <span className="w-20 h-1 rounded-full bg-line overflow-hidden">
                        <i className="block h-full rounded-full" style={{ width: `${w.pct}%`, background: w.lamp }} />
                      </span>
                      <span className="tabular" style={{ color: w.lamp }}>{Math.round(w.pct)}% used</span>
                    </span>
                  ))}
                </div>
              ))}
              <p className="font-mono text-[13px] text-low">updates on the next request each account serves</p>
            </div>
          )}
        </div>

        {/* failures by kind — headed, period-scoped, totals up front; zero and
            duplicate rows never appear, and the block keeps its height. */}
        {totals.errors > 0 && (
          <div className="mt-5 min-h-[120px]">
            <div className="flex items-baseline justify-between gap-4 mb-1">
              <span className="font-mono text-mono font-medium text-mid">Errors · {win.title}</span>
              <span className="font-mono text-[12px] tabular" style={{ color: "var(--color-warn)" }}>
                {fmtInt(totals.errors)} · {fmtPct(totals.errors, totals.requests, 1)} of requests
              </span>
            </div>
            <div className="sm:hidden flex flex-wrap gap-x-4 gap-y-0.5 font-mono text-[13px] pt-1">
              {kindRows.filter((r) => r.errors > 0).map((r) => (
                <span key={r.key} className="text-mid">
                  {r.label} <span className="text-hi tabular">{fmtInt(r.errors)}</span>
                </span>
              ))}
            </div>
            <div className="hidden sm:grid sm:grid-cols-2 xl:grid-cols-3 gap-x-10">
              {kindRows.filter((r) => r.errors > 0).map((r) => (
                <div
                  key={r.key}
                  className="flex items-baseline justify-between gap-4 py-2 border-b border-line font-mono text-[13px]"
                >
                  <span className="text-mid truncate" title={r.raw}>{r.label}</span>
                  <span className="text-hi tabular shrink-0">{fmtInt(r.errors)}</span>
                </div>
              ))}
            </div>
          </div>
        )}
      </Section>

      {/* 2 · usage — the hero: the chart sits straight on the panel, no box.
          The metric and shape toggles live here, on the thing they control. */}
      <Section
        icon="trend"
        title="Usage"
        className="mt-8"
        right={
          <div className="flex flex-wrap items-center gap-2">
            <nav className="seg" aria-label="Chart shape" onKeyDown={segArrowNav}>
              <button aria-pressed={chartShape === "daily"} onClick={() => setChartShape("daily")}>
                Daily
              </button>
              <button aria-pressed={chartShape === "cumulative"} onClick={() => setChartShape("cumulative")}>
                Cumulative
              </button>
            </nav>
            <nav className="seg" aria-label="Metric" onKeyDown={segArrowNav}>
              <button aria-pressed={metric === "tokens"} onClick={() => setMetric("tokens")}>
                Tokens
              </button>
              <button aria-pressed={metric === "requests"} onClick={() => setMetric("requests")}>
                Requests
              </button>
            </nav>
          </div>
        }
      >
        {chartStacks.every((st) => st.values.every((v) => v == null || v === 0)) ? (
          <Empty note="No traffic in this window" />
        ) : (
          <>
            {/* legend above the plot: dates and key stay visible even when a
                phone screen ends mid-chart */}
            <div className="flex flex-wrap gap-x-4 gap-y-1 mb-1">
              {chartStacks.map((st) => (
                <span key={st.key} className="flex items-center gap-1.5 font-mono text-tiny text-mid">
                  <i className="w-[7px] h-[7px] rounded-full" style={{ background: st.color }} />
                  {st.label}
                </span>
              ))}
            </div>
            {chartShape === "cumulative" && (
              <p className="font-mono text-tiny text-low mb-1">y-axis: cumulative total · {win.title}</p>
            )}
            <StackChart
              groups={groups}
              stacks={chartShape === "cumulative" ? cumulativeStacks : chartStacks}
              height={narrow ? 220 : 300}
              valueFmt={metric === "tokens" ? fmtCompact : fmtInt}
              mode="stack"
              animKey={`${win.title}-${metric}-${chartShape}-${groups.length}`}
              ariaLabel={`${chartShape === "cumulative" ? "cumulative total" : metric} for ${win.title}`}
            />
          </>
        )}
      </Section>

      {/* 3 · speed — the title says what the lines are; each line names itself
          at its end, so there is no legend to match by eye */}
      {speedLines.length > 0 && (
        <Section
          icon="gauge"
          title={
            speedMetric === "latency"
              ? "Response time per request"
              : speedMetric === "ttft"
                ? "TTFT per model"
                : "Output tokens per second"
          }
          className="mt-8"
          right={
            <nav className="seg" aria-label="Speed metric" onKeyDown={segArrowNav}>
              {(["latency", "ttft", "tok/s"] as const).map((sm) => (
                <button key={sm} aria-pressed={speedMetric === sm} onClick={() => setSpeedMetric(sm)}>
                  {sm === "tok/s" ? "Output/s" : sm === "ttft" ? "TTFT" : "Latency"}
                </button>
              ))}
            </nav>
          }
        >
          {speedMetric === "ttft" && (
            <p className="font-mono text-tiny text-low mb-2">may include non-streaming samples</p>
          )}
          <LineChart
            groups={groups}
            lines={speedLines}
            height={narrow ? 150 : 170}
            valueFmt={speedFmt}
            ariaLabel={`${speedMetric === "ttft" ? "TTFT" : speedMetric} per model over the window`}
          />
        </Section>
      )}

      {/* 4 · models + providers — one row, one row component */}
      <div className="grid gap-10 md:grid-cols-12 mt-6">
        <Section icon="layers" title="Models" className="md:col-span-7 min-w-0 mt-8">
          {modelBoard.length === 0 ? (
            <Empty note="No traffic in this window" />
          ) : (
            <>
              <div className="ledger">
                {(showAllModels ? modelBoard : modelBoard.slice(0, MODELS_PREVIEW)).map((r) => {
                  const prov = providerForModel(r.group);
                  return (
                    <RankRow
                      key={r.group || "unknown"}
                      color={providerColor(prov)}
                      title={
                        <span className="flex items-center gap-2 min-w-0">
                          <span className="tail" style={{ color: providerColor(prov), borderColor: `${providerColor(prov)}44` }}>
                            {tailCode(r.group)}
                          </span>
                          <span className="truncate text-[15px] text-hi max-[430px]:whitespace-normal max-[430px]:leading-snug">{r.group || "Unknown"}</span>
                        </span>
                      }
                      meta={`${fmtInt(r.requests)} req`}
                      value={fmtCompact(tok(r))}
                      share={modelTokensSum ? tok(r) / modelTokensSum : 0}
                      bar
                    />
                  );
                })}
              </div>
              {modelBoard.length > MODELS_PREVIEW && (
                <button
                  onClick={() => setShowAllModels((v) => !v)}
                  className="block w-full text-left min-h-[40px] font-mono text-[12px] text-low hover:text-hi transition-colors mt-1"
                >
                  {showAllModels ? "Show fewer" : `Show all ${fmtInt(modelBoard.length)} models`}
                </button>
              )}
            </>
          )}
        </Section>

        <Section icon="boxes" title="Providers" className="md:col-span-5 min-w-0 mt-8">
          {providerBoard.length === 0 ? (
            <Empty note="No traffic in this window" />
          ) : (
            <div className="ledger">
              {providerBoard.map((r) => (
                <RankRow
                  key={r.group || "other"}
                  color={providerColor(r.group)}
                  title={providerLabel(r.group)}
                  value={fmtCompact(tok(r))}
                  share={providerSum ? tok(r) / providerSum : 0}
                  bar
                  pct={providerSum ? tok(r) / providerSum : 0}
                />
              ))}
            </div>
          )}
        </Section>
      </div>

      {/* 5 · accounts — top three, expand on demand */}
      <Section icon="users" title="Accounts" className="mt-8">
        {accountBoard.length === 0 ? (
          <Empty note="No traffic in this window" />
        ) : (
          <>
            <div className="ledger">
              {(showAllAccounts ? accountBoard : accountBoard.slice(0, ACCOUNTS_PREVIEW)).map((r) => {
                const acct = accountById.get(r.group);
                return (
                  <RankRow
                    key={r.group || "unknown"}
                    color={providerColor(providerForAccount(r.group, acct))}
                    title={acct?.label ?? (r.group || "Unknown")}
                    meta={`${fmtInt(r.requests)} req`}
                    value={fmtCompact(tok(r))}
                    share={accountSum ? tok(r) / accountSum : 0}
                    bar
                  />
                );
              })}
            </div>
            {accountBoard.length > ACCOUNTS_PREVIEW && (
              <button
                onClick={() => setShowAllAccounts((v) => !v)}
                className="block w-full text-left min-h-[40px] font-mono text-[12px] text-low hover:text-hi transition-colors mt-1"
              >
                {showAllAccounts ? "Show fewer" : `Show all ${fmtInt(accountBoard.length)} accounts`}
              </button>
            )}
          </>
        )}
      </Section>

      {/* 6 · quota — every account that reports windows, full width */}
      <Section icon="gauge" title="Quota" className="mt-8">
        {quotaStrip.length === 0 ? (
          <p className="text-caption text-low py-3">Appears after the first served request</p>
        ) : (
          <div className="space-y-5">
            {accountsError && <p role="status" className="font-mono text-tiny text-warn">Stale reading — the last update failed</p>}
            {quotaStrip.map((q) => (
              <div key={q.id}>
                <div className="flex items-baseline justify-between gap-3 mb-1">
                  <span className="text-small text-hi truncate">{q.name}</span>
                  <span className="font-mono text-tiny text-low shrink-0">{q.plan}</span>
                </div>
                <div className="ledger">
                  {q.windows.map((w, i) => (
                    <div key={i} className="flex items-center gap-3 py-2.5 border-b border-line last:border-0 min-h-[36px]">
                      <span className="font-mono text-tiny text-low w-12 shrink-0 tabular">{w.label}</span>
                      <div className="h-1 flex-1 rounded-full bg-line overflow-hidden min-w-0" title={`${Math.round(w.pct)}% of the ${w.label} window used`}>
                        <i
                          className="quota-fill block h-full w-full rounded-full"
                          style={{ transform: `scaleX(${w.pct / 100})`, background: w.lamp }}
                        />
                      </div>
                      <span className="font-mono text-[13px] tabular text-right w-10 shrink-0" style={{ color: w.lamp }}>
                        {Math.round(w.pct)}%
                      </span>
                      <span className="font-mono text-tiny text-low tabular shrink-0">used · resets {w.resets}</span>
                    </div>
                  ))}
                </div>
              </div>
            ))}
          </div>
        )}
      </Section>

      {/* 7 · api keys — one table: key, last used, scope, actions */}
      <Section icon="wrench" title="API keys" className="mt-8">
        {activeKeys.length === 0 && revokedKeys.length === 0 ? (
          <Empty note="No keys yet — machines need one to send traffic" />
        ) : (
          <>
            <div className="hidden md:grid grid-cols-[minmax(0,1fr)_140px_minmax(0,180px)_auto] gap-4 py-2 font-mono text-tiny text-low">
              <span>Key</span>
              <span>Last used</span>
              <span>Scope</span>
              <span />
            </div>
            <div className="ledger">
              {(showAllKeys ? activeKeys : activeKeys.slice(0, KEYS_PREVIEW)).map((r) => (
                <div key={r.group || "unknown"} className="grid md:grid-cols-[minmax(0,1fr)_140px_minmax(0,180px)_auto] gap-x-4 gap-y-1 items-center py-2.5 border-b border-line hover:bg-bg1 transition-colors">
                  <span className="font-mono text-[13px] text-hi min-w-0 truncate" title={r.group || "Unknown"}>{r.group || "Unknown"}</span>
                  <span className="font-mono text-[12px] text-mid">{r.lastUsed}</span>
                  <span className="font-mono text-[12px] text-low truncate" title={r.scope}>{r.scope}</span>
                </div>
              ))}
            </div>
            {activeKeys.length > KEYS_PREVIEW && (
              <button
                onClick={() => setShowAllKeys((v) => !v)}
                className="block w-full text-left min-h-[40px] font-mono text-[12px] text-low hover:text-hi transition-colors"
              >
                {showAllKeys ? "Show fewer" : `Show all ${fmtInt(activeKeys.length)} keys`}
              </button>
            )}
            {revokedKeys.length > 0 && (
              <div className="mt-2">
                <button
                  onClick={() => setShowRevokedKeys((v) => !v)}
                  className="block w-full text-left min-h-[40px] font-mono text-[12px] text-low hover:text-mid transition-colors"
                >
                  {showRevokedKeys ? "▾" : "▸"} {fmtInt(revokedKeys.length)} revoked
                </button>
                {showRevokedKeys && (
                  <div className="ledger mt-2">
                    {revokedKeys.map((r) => (
                      <div key={r.group || "unknown"} className="grid md:grid-cols-[minmax(0,1fr)_140px_minmax(0,180px)_auto] gap-x-4 items-center py-2.5 border-b border-line">
                        <span className="font-mono text-[13px] text-mid min-w-0 truncate" title={r.group || "Unknown"}>{r.group || "Unknown"}</span>
                        <span className="font-mono text-tiny text-low">{r.lastUsed}</span>
                        <span className="font-mono text-tiny text-low truncate" title={r.scope}>{r.scope}</span>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            )}
            <p className="font-mono text-tiny text-low mt-3">revoke and enable live in Settings — this list reads traffic only</p>
          </>
        )}
      </Section>
    </div>
  );
}


/* ---------- today strip ---------- */

function TodayStrip({ summary }: { summary: SummaryX | null }) {
  if (!summary?.today) return null;
  const t = summary.today;
  return (
    <div className="flex flex-wrap items-baseline gap-x-4 gap-y-1 mb-4 font-mono text-[13px">
      <span className="text-low">Today</span>
      <span className="text-hi tabular">
        {fmtInt(t.requests)} <span className="text-low">req</span>
      </span>
      <span className="text-hi tabular">
        {fmtCompact(t.tokens_in + t.tokens_out)} <span className="text-low">tok</span>
      </span>
      <span className="tabular" style={{ color: t.errors > 0 ? "var(--color-warn)" : "var(--color-low)" }}>
        {fmtInt(t.errors)} <span className="text-low">err</span>
      </span>
      <span className="text-mid tabular" title="Requests per minute, last few minutes">
        {fmtInt(summary.requests_per_minute)} <span className="text-low">req/min</span>
      </span>
    </div>
  );
}

/* ---------- quota (codex windows, live) ---------- */

/* ---------- helpers ---------- */

const tok = (r: Row) => r.input_tokens + r.output_tokens;

/** ttft_count with a safe fallback for older backends that omit it. */
function ttftCountOf(r: Row): number {
  return r.ttft_count ?? (r.ttft_ms_sum > 0 ? r.requests : 0);
}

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

/** One series per group over an explicit key axis (empty buckets stay 0). */
function stackSet(rows: Row[], keys: string[], keyOf: (r: Row) => string, pick: (r: Row) => number): Stack[] {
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
      label: providerLabel(group),
      color: providerColor(group),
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

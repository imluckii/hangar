import { useEffect, useMemo, useRef, useState } from "react";
import { ApiError, api } from "../api/client";
import type { AggRow } from "../lib/ranges";
import { RANGES, resolveWindow, sumRows, type RangeId, type Window } from "../lib/ranges";
import type { Account, AggRow as WireRow, ApiKey, ModelInfo, Summary } from "../api/types";
import { StackChart, type Stack } from "../charts/StackChart";
import { LineChart, type Line } from "../charts/LineChart";
import { providerColor, providerLabel, providerOrder, tailCode } from "../lib/palette";
import { Dropdown } from "../components/Dropdown";
import { fmtAgo, fmtCompact, fmtDay, fmtInt, fmtMs, fmtPct, localDayKey, localMidnight, shortDuration, startOfHour, tzLabel } from "../lib/format";
import { Empty, Kpi, OpButton, RankRow, Section } from "../components/ui";

type Metric = "tokens" | "requests";
type SpeedMetric = "latency" | "ttft" | "tok/s";
type GroupBy = "none" | "provider" | "model" | "key" | "account" | "error_kind";

/** How much of the long boards shows before "Show all". */
const MODELS_PREVIEW = 8;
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

/**
 * One usage query, typed against the new contract. The cast bridges
 * api/types.ts while it is being retyped in parallel (group_by gained
 * error_kind, replies gained data_start/truncated, rows gained ttft_count).
 */
function fetchUsage(q: { from: Date; to: Date; bucket: Window["bucket"]; group_by: GroupBy }) {
  return api.usage(q as unknown as UsageArgs) as unknown as Promise<UsageReply>;
}

/** Engine error kinds, in words people can read at a glance. */
const KIND_LABEL: Record<string, string> = {
  quota: "Quota",
  auth: "Auth",
  client: "Client cancel",
  cancel: "Client cancel",
  stream: "Stream cut",
  transform: "Transform",
  timeout: "Timeout",
  unknown: "Other",
};

const kindLabel = (kind: string): string =>
  KIND_LABEL[kind] ?? (kind ? kind.charAt(0).toUpperCase() + kind.slice(1) : "Other");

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

  return (
    <div className="px-4 md:px-7 pt-5 md:pt-8 pb-24 md:pb-14 max-w-[1400px] mx-auto rise">
      {/* header — the period is the title; the meta line carries only what the
          title cannot say. The title block is a fixed two-line slot and the
          tools row its own grid cell, so switching ranges moves nothing. */}
      <div className="md:flex md:items-end md:justify-between gap-x-6 mb-8">
        <div className="min-w-0 h-[58px] overflow-hidden md:w-[560px] md:shrink-0">
          <h1 className="text-lead font-medium tracking-normal leading-tight truncate">{win.title}</h1>
          <p className="font-mono text-tiny text-low mt-1.5 truncate">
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
        {/* the view-tools row: the range lives here; the metric toggle sits on
            the chart it controls */}
        <div className="flex items-center gap-2 shrink-0 mt-3 md:mt-0">
          <Dropdown
            ariaLabel="Range"
            items={RANGES.map(({ id, label, note }) => ({ value: id, label, note }))}
            value={range}
            onChange={(v) => setRange(v as RangeId)}
            faceLabel={win.title}
          />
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
            speedMetric={speedMetric}
            setSpeedMetric={setSpeedMetric}
            data={data}
            accounts={accounts}
            accountsError={accountsError}
            keys={keys}
            models={models}
            summary={summary}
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
  speedMetric,
  setSpeedMetric,
  data,
  accounts,
  accountsError,
  keys,
  models,
  summary,
}: {
  win: Window;
  range: RangeId;
  dataStart: number;
  metric: Metric;
  setMetric: (m: Metric) => void;
  speedMetric: SpeedMetric;
  setSpeedMetric: (m: SpeedMetric) => void;
  data: Loaded;
  accounts: Account[] | null;
  accountsError: boolean;
  keys: ApiKey[] | null;
  models: ModelInfo[] | null;
  summary: SummaryX | null;
}) {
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

  /* --- model catalog: the real provider, heuristic only as a fallback --- */
  const catalog = useMemo(() => {
    const m = new Map<string, string>();
    for (const md of models ?? []) {
      if (!md?.id || !md.provider) continue;
      const add = (id: string, provider: string) => {
        // the same model id can be served by two pools — keep the
        // highest-priority provider so badges always match the legend hue
        const existing = m.get(id);
        if (existing === undefined || providerOrder(provider) < providerOrder(existing)) m.set(id, provider);
      };
      add(md.id, md.provider);
      const tail = md.id.split("/").pop();
      if (tail && tail !== md.id) add(tail, md.provider);
    }
    return m;
  }, [models]);
  const modelProviderOf = (id: string) => catalog.get(id) ?? catalog.get(id.split("/").pop() ?? "") ?? guessProvider(id);

  /* --- boards, all over the same rows as the cards. Model ids are deduped
      across provider prefixes so pulse-alpha and opencode-go/pulse-alpha
      land on one row. --- */
  const dedupeModelKey = (id: string): string => id.replace(/^(opencode-go|openai|anthropic|zai|grok)\//, "");
  const modelBoard = mergeRows(modelRows.map((r) => ({ ...r, group: dedupeModelKey(r.group) })))
    .filter((r) => r.requests > 0 && tok(r) > 0)
    .sort((a, b) => tok(b) - tok(a));
  const modelTokensSum = modelBoard.reduce((s, r) => s + tok(r), 0);
  const fav = modelBoard[0];

  const providerBoard = mergeRows(provRows).filter((r) => r.requests > 0).sort((a, b) => tok(b) - tok(a));
  const providerSum = providerBoard.reduce((s, r) => s + tok(r), 0);

  const keyBoard = mergeRows(keyRows).filter((r) => r.requests > 0).sort((a, b) => tok(b) - tok(a));
  const keySum = keyBoard.reduce((s, r) => s + tok(r), 0);
  const liveKeyNames = keys ? new Set(keys.map((k) => k.name)) : null;
  // active keys lead; revoked ones collapse behind a disclosure
  const activeKeys = keyBoard.filter((r) => liveKeyNames === null || liveKeyNames.has(r.group));
  const revokedKeys = keyBoard.filter((r) => liveKeyNames !== null && !liveKeyNames.has(r.group));
  const [showAllModels, setShowAllModels] = useState(false);
  const [chartShape, setChartShape] = useState<"daily" | "cumulative">("daily");
  const [showAllKeys, setShowAllKeys] = useState(false);
  const [showRevokedKeys, setShowRevokedKeys] = useState(false);

  const accountById = new Map((accounts ?? []).map((a) => [a.id, a]));
  const accountBoard = mergeRows(acctRows).filter((r) => r.requests > 0).sort((a, b) => tok(b) - tok(a));
  const accountSum = accountBoard.reduce((s, r) => s + tok(r), 0);

  const errorKinds = mergeRows(errRows).filter((r) => r.errors > 0).sort((a, b) => b.errors - a.errors);
  // The kind set is stable across ranges: the canonical kinds stay listed at
  // zero and unknown kinds fold into "Other", so the ledger never reshuffles.
  const KIND_STABLE = ["quota", "auth", "client", "stream", "transform", "timeout", "transient"];
  const kindRows = [...new Set([...KIND_STABLE, ...errorKinds.map((r) => r.group || "other")])]
    .map((k) => ({ group: k, errors: errorKinds.find((r) => (r.group || "other") === k)?.errors ?? 0 }))
    .sort((a, b) => b.errors - a.errors || a.group.localeCompare(b.group));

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
        color: providerColor(modelProviderOf(m.group)),
        values,
      };
    });
  })();

  return (
    <div>
      {/* 1 · overview — today strip, the KPI cards in a panel, failures by kind.
          Three identical cards on a clean panel: label whispers, figure leads,
          one quiet secondary line. The chip states the window they cover. */}
      <Section
        icon="activity"
        title="Overview"
        right={<span className="font-mono text-tiny text-low border border-line rounded-chip px-2 py-0.5">{RANGES.find((r) => r.id === range)?.label}</span>}
      >
        <TodayStrip summary={summary} />
        <div className="bg-bg1 border border-line rounded-panel p-3">
          <div className="grid grid-cols-3 gap-3">
            <Kpi
              label="Tokens"
              value={tokenTotal}
              fmt={fmtCompact}
              sub={
                <span>
                  {totals.cached > 0 && (
                    <span title={`${fmtCompact(freshTokens)} uncached`}>
                      {fmtPct(totals.cached, tokenTotal, 1)} cached
                    </span>
                  )}
                  {fav && (
                    <>
                      {totals.cached > 0 ? " · " : ""}
                      <span title={fav.group}>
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
              sub={<span title="Average time to first token; may include non-streaming samples">{ttftAvg == null ? "—" : `TTFT ${fmtMs(ttftAvg)}`}</span>}
            />
            <Kpi
              label="Models"
              value={modelBoard.length}
              fmt={fmtInt}
              sub={models && models.length > 0 ? `of ${fmtInt(models.length)} enabled` : undefined}
            />
          </div>
        </div>

        {/* failures by kind — headed, period-scoped, totals up front. The kind
            set is stable across ranges (zeros stay), so rows never jump. */}
        {totals.errors > 0 && (
          <div className="mt-5">
            <div className="flex items-baseline justify-between gap-4 mb-1">
              <span className="font-mono text-mono font-medium text-mid">Errors · {win.title}</span>
              <span className="font-mono text-tiny text-low tabular">
                {fmtInt(totals.errors)} · {fmtPct(totals.errors, totals.requests, 1)} of requests
              </span>
            </div>
            <div className="sm:hidden flex flex-wrap gap-x-4 gap-y-0.5 font-mono text-tiny pt-1">
              {kindRows.map((r) => (
                <span key={r.group || "other"} className="text-mid">
                  {kindLabel(r.group || "")} <span className={r.errors > 0 ? "text-hi tabular" : "text-low tabular"}>{fmtInt(r.errors)}</span>
                </span>
              ))}
            </div>
            <div className="hidden sm:grid sm:grid-cols-2 xl:grid-cols-3 gap-x-10">
              {kindRows.map((r) => (
                <div
                  key={r.group || "other"}
                  className="flex items-baseline justify-between gap-4 py-2 border-b border-line font-mono text-tiny"
                >
                  <span className={r.errors > 0 ? "text-mid truncate" : "text-low truncate"} title={r.group || "unknown"}>{kindLabel(r.group || "")}</span>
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
        className="mt-10"
        right={
          <div className="flex flex-wrap items-center gap-2">
            <nav className="seg" aria-label="Chart shape">
              <button aria-pressed={chartShape === "daily"} onClick={() => setChartShape("daily")}>
                Daily
              </button>
              <button aria-pressed={chartShape === "cumulative"} onClick={() => setChartShape("cumulative")}>
                Cumulative
              </button>
            </nav>
            <nav className="seg" aria-label="Metric">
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
            {chartShape === "cumulative" && (
              <p className="font-mono text-tiny text-low mb-1">cumulative total · {win.title}</p>
            )}
            <StackChart
              groups={groups}
              stacks={chartShape === "cumulative" ? cumulativeStacks : chartStacks}
              height={300}
              valueFmt={metric === "tokens" ? fmtCompact : fmtInt}
              mode="stack"
              animKey={`${win.title}-${metric}-${chartShape}-${groups.length}`}
              ariaLabel={`${chartShape === "cumulative" ? "cumulative total" : metric} for ${win.title}`}
            />
            <div className="flex flex-wrap gap-x-4 gap-y-1 mt-2">
              {chartStacks.map((st) => (
                <span key={st.key} className="flex items-center gap-1.5 font-mono text-tiny text-mid">
                  <i className="w-[7px] h-[7px] rounded-full" style={{ background: st.color }} />
                  {st.label}
                </span>
              ))}
            </div>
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
          className="mt-10"
          right={
            <nav className="seg" aria-label="Speed metric">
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
            height={170}
            valueFmt={speedFmt}
            ariaLabel={`${speedMetric === "ttft" ? "TTFT" : speedMetric} per model over the window`}
          />
        </Section>
      )}

      {/* 4-8 · models left, providers / accounts / quota / keys right */}
      <div className="grid gap-10 md:grid-cols-12 mt-10">
        <Section icon="layers" title="Models" className="md:col-span-7 min-w-0">
          {modelBoard.length === 0 ? (
            <Empty note="No traffic in this window" />
          ) : (
            <>
              <div className="ledger">
                {(showAllModels ? modelBoard : modelBoard.slice(0, MODELS_PREVIEW)).map((r) => {
                  const prov = modelProviderOf(r.group);
                  return (
                    <RankRow
                      key={r.group || "unknown"}
                      color={providerColor(prov)}
                      title={
                        <span className="flex items-center gap-2 min-w-0">
                          <span className="tail" style={{ color: providerColor(prov), borderColor: `${providerColor(prov)}44` }}>
                            {tailCode(r.group)}
                          </span>
                          <span className="text-mid text-caption truncate">{r.group || "Unknown"}</span>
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
                  className="font-mono text-tiny text-low hover:text-hi transition-colors mt-3"
                >
                  {showAllModels ? "Show fewer" : `Show all ${fmtInt(modelBoard.length)}`}
                </button>
              )}
            </>
          )}
        </Section>

        <div className="md:col-span-5 space-y-10 min-w-0">
          <Section icon="boxes" title="Providers">
            {providerBoard.length === 0 ? (
              <Empty note="No traffic in this window" />
            ) : (
              <>
                <div className="flex h-1.5 rounded-full overflow-hidden gap-px mb-4" aria-hidden>
                  {providerBoard.map((r) => (
                    <i
                      key={r.group || "other"}
                      style={{ width: `${(tok(r) / (providerSum || 1)) * 100}%`, background: providerColor(r.group) }}
                    />
                  ))}
                </div>
                <div className="ledger">
                  {providerBoard.map((r) => (
                    <RankRow
                      key={r.group || "other"}
                      color={providerColor(r.group)}
                      title={providerLabel(r.group)}
                      value={fmtCompact(tok(r))}
                      share={providerSum ? tok(r) / providerSum : 0}
                      bar={false}
                      pct={providerSum ? tok(r) / providerSum : 0}
                    />
                  ))}
                </div>
              </>
            )}
          </Section>

          <Section icon="users" title="Accounts">
            {accountBoard.length === 0 ? (
              <Empty note="No traffic in this window" />
            ) : (
              <div className="ledger">
                {accountBoard.map((r) => {
                  const acct = accountById.get(r.group);
                  return (
                    <RankRow
                      key={r.group || "unknown"}
                      color={providerColor(acct?.provider)}
                      title={acct?.label ?? (r.group || "Unknown")}
                      meta={`${fmtInt(r.requests)} req`}
                      value={fmtCompact(tok(r))}
                      share={accountSum ? tok(r) / accountSum : 0}
                      bar
                    />
                  );
                })}
              </div>
            )}
          </Section>

          <Section icon="gauge" title="Quota">
            <PoolWindows accounts={accounts} error={accountsError} />
          </Section>

          <Section icon="wrench" title="API keys">
            {keyBoard.length === 0 && revokedKeys.length === 0 ? (
              <Empty note="No traffic in this window" />
            ) : (
              <>
                <div className="ledger">
                  {(showAllKeys ? activeKeys : activeKeys.slice(0, KEYS_PREVIEW)).map((r) => (
                    <RankRow
                      key={r.group || "unknown"}
                      title={<span className="truncate">{r.group || "Unknown"}</span>}
                      value={fmtCompact(tok(r))}
                      share={keySum ? tok(r) / keySum : 0}
                      bar={false}
                    />
                  ))}
                </div>
                {activeKeys.length > KEYS_PREVIEW && (
                  <button
                    onClick={() => setShowAllKeys((v) => !v)}
                    className="font-mono text-tiny text-low hover:text-hi transition-colors mt-3"
                  >
                    {showAllKeys ? "Show fewer" : `Show all ${fmtInt(activeKeys.length)}`}
                  </button>
                )}
                {revokedKeys.length > 0 && (
                  <div className="mt-3">
                    <button
                      onClick={() => setShowRevokedKeys((v) => !v)}
                      className="font-mono text-tiny text-low hover:text-mid transition-colors"
                    >
                      {showRevokedKeys ? "▾" : "▸"} {fmtInt(revokedKeys.length)} revoked
                    </button>
                    {showRevokedKeys && (
                      <div className="ledger mt-2">
                        {revokedKeys.map((r) => (
                          <RankRow
                            key={r.group || "unknown"}
                            title={
                              <span className="flex items-center gap-2 min-w-0">
                                <span className="truncate text-mid">{r.group || "Unknown"}</span>
                                <span className="font-mono text-tiny text-low border border-line rounded px-1 leading-4 shrink-0">
                                  revoked
                                </span>
                              </span>
                            }
                            value={fmtCompact(tok(r))}
                            share={keySum ? tok(r) / keySum : 0}
                            bar={false}
                          />
                        ))}
                      </div>
                    )}
                  </div>
                )}
              </>
            )}
          </Section>
        </div>
      </div>
    </div>
  );
}

/* ---------- today strip ---------- */

function TodayStrip({ summary }: { summary: SummaryX | null }) {
  if (!summary?.today) return null;
  const t = summary.today;
  return (
    <div className="flex flex-wrap items-baseline gap-x-4 gap-y-1 mb-4 font-mono text-tiny">
      <span className="text-low">Today</span>
      <span className="text-hi tabular">
        {fmtInt(t.requests)} <span className="text-low">req</span>
      </span>
      <span className="text-hi tabular">
        {fmtCompact(t.tokens_in + t.tokens_out)} <span className="text-low">tok</span>
      </span>
      <span className={t.errors > 0 ? "text-hi tabular" : "text-low tabular"}>
        {fmtInt(t.errors)} <span className="text-low">err</span>
      </span>
      <span className="text-mid tabular" title="Requests per minute, last few minutes">
        {fmtInt(summary.requests_per_minute)}/min
      </span>
    </div>
  );
}

/* ---------- quota (codex windows, live) ---------- */

function PoolWindows({ accounts, error }: { accounts: Account[] | null; error: boolean }) {
  if (!accounts) {
    return <p className="font-mono text-tiny text-low py-3">{error ? "Quota unavailable — retrying" : "Loading…"}</p>;
  }
  const withLimits = accounts.filter((a) => a.limits?.primary || a.limits?.secondary);
  if (withLimits.length === 0) {
    return <p className="text-caption text-low py-3">Appears after the first served request</p>;
  }
  return (
    <div className="space-y-6">
      {error && <p role="status" className="font-mono text-tiny text-warn -mt-1">Stale reading — the last update failed</p>}
      {withLimits.map((a) => (
        <div key={a.id}>
          <div className="flex items-baseline justify-between gap-3 mb-1">
            <span className="text-small text-hi truncate">{a.label}</span>
            <span className="font-mono text-tiny text-low shrink-0">{a.plan ?? a.provider}</span>
          </div>
          <div className="ledger">
            {[a.limits?.primary, a.limits?.secondary].map((l, i) =>
              l ? (
                <QuotaRow
                  key={i}
                  label={shortDuration(l.window_seconds)}
                  pct={l.percent_used}
                  resets={l.resets_in_seconds}
                  color={providerColor(a.provider)}
                />
              ) : null,
            )}
          </div>
        </div>
      ))}
    </div>
  );
}

/** One window per ledger row: label, fill, percent, reset. The lamp color on
 *  the fill and the percent carries the state — no words needed. */
function QuotaRow({ label, pct, resets, color }: { label: string; pct: number; resets: number; color: string }) {
  const clamped = Math.max(0, Math.min(100, pct));
  const lamp = clamped >= 90 ? "var(--color-err)" : clamped >= 50 ? "var(--color-warn)" : color;
  return (
    <div className="flex items-center gap-3 py-2.5 border-b border-line last:border-0 min-h-[36px]">
      <span className="font-mono text-tiny text-low w-12 shrink-0 tabular">{label}</span>
      <div className="h-1 flex-1 rounded-full bg-line overflow-hidden min-w-0" title={`${Math.round(clamped)}% used`}>
        <i
          className="quota-fill block h-full w-full rounded-full"
          style={{ transform: `scaleX(${clamped / 100})`, background: lamp }}
        />
      </div>
      <span className="font-mono text-[13px] tabular text-right w-10 shrink-0" style={{ color: lamp }}>
        {Math.round(clamped)}%
      </span>
      <span className="font-mono text-tiny text-low tabular shrink-0" title="Resets in">
        resets {shortDuration(resets)}
      </span>
    </div>
  );
}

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

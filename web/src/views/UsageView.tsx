import { useEffect, useMemo, useRef, useState } from "react";
import { ApiError, api } from "../api/client";
import type { AggRow, Baseline } from "../lib/ranges";
import { DAY_MS, MIN_BASELINE_DAYS, RANGES, resolveWindow, sumRows, type RangeId, type Window } from "../lib/ranges";
import type { Account, AggRow as WireRow, ApiKey, ModelInfo, Summary } from "../api/types";
import { StackChart, type Stack } from "../charts/StackChart";
import { LineChart, type Line } from "../charts/LineChart";
import { providerColor, providerLabel, providerOrder, tailCode } from "../lib/palette";
import { Dropdown } from "../components/Dropdown";
import {
  fmtAgo, fmtCompact, fmtDay, fmtInt, fmtMs,
  fmtPct, shortDuration, startOfHour, utcMidnight,
} from "../lib/format";
import { Empty, Kpi, KpiText, OpButton, RankRow, Section } from "../components/ui";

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
  const [prevTotals, setPrevTotals] = useState<Baseline | null>(null);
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

  // everything the page draws comes from these five queries
  useEffect(() => {
    let dead = false;
    // A minute tick moves `to` but not the period: refresh quietly instead of
    // flashing a skeleton and dropping the delta baseline every 60 seconds.
    const periodKey = `${range}|${win.bucket}|${win.from.getTime()}`;
    if (periodRef.current !== periodKey) {
      setLoading(true);
      // never carry a stale baseline under a newly selected period
      setPrevTotals(null);
    }
    setError(null);
    const q = { from: win.from, to: win.to, bucket: win.bucket };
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

  // Compare equal windows only, and only when the store actually holds the
  // whole baseline — a partial retention baseline is not a growth rate.
  useEffect(() => {
    setPrevTotals(null);
    if (dataStart <= 0) return;
    const end = win.from.getTime();
    const start = end - (win.to.getTime() - end);
    // Even a small retained fragment changes the denominator and makes the
    // percentage misleading, so omit it until the entire baseline is present.
    if (dataStart > start || end <= start || end - start < MIN_BASELINE_DAYS * DAY_MS) return;
    let dead = false;
    fetchUsage({ from: new Date(start), to: new Date(end), bucket: "day", group_by: "none" })
      .then((r) => {
        if (dead || r.truncated) return;
        const t = sumRows(normalize(r.rows).map(toAgg));
        if (t.requests === 0) return;
        setPrevTotals({ requests: t.requests, tokens: t.in + t.out, errors: t.errors, label: "prior period" });
      })
      .catch(() => { if (!dead) setPrevTotals(null); });
    return () => { dead = true; };
  }, [win, dataStart, nonce]);

  return (
    <div className="px-4 md:px-7 pt-5 md:pt-8 pb-24 md:pb-14 max-w-[1400px] mx-auto rise">
      {/* header — the period is the title; the meta line carries only what the title cannot say */}
      <div className="flex flex-wrap items-end justify-between gap-x-6 gap-y-3 mb-8">
        <div>
          <h1 className="text-lead font-medium tracking-normal leading-tight">{win.title}</h1>
          <p className="font-mono text-tiny text-low mt-1.5">
            {[
              "UTC",
              dataStart > 0 && dataStart > win.from.getTime() ? `data from ${fmtDay(new Date(dataStart))}` : null,
              truncated ? "truncated" : null,
              updatedAt != null ? `updated ${fmtAgo((clock - updatedAt) / 1000)}` : null,
            ]
              .filter(Boolean)
              .join(" · ")}
          </p>
        </div>
        {/* the view-tools row: range + metric, the two decisions this page makes */}
        <div className="flex flex-wrap items-center gap-2">
          <Dropdown
            ariaLabel="Range"
            items={RANGES.map(({ id, label, note }) => ({ value: id, label, note }))}
            value={range}
            onChange={(v) => setRange(v as RangeId)}
          />
          <nav className="seg" aria-label="Metric">
            <button aria-pressed={metric === "tokens"} onClick={() => setMetric("tokens")}>
              Tokens
            </button>
            <button aria-pressed={metric === "requests"} onClick={() => setMetric("requests")}>
              Requests
            </button>
          </nav>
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
            metric={metric}
            speedMetric={speedMetric}
            setSpeedMetric={setSpeedMetric}
            data={data}
            accounts={accounts}
            accountsError={accountsError}
            keys={keys}
            models={models}
            summary={summary}
            prevTotals={prevTotals}
          />
        </>
      )}
    </div>
  );
}

/* ---------- body ---------- */

function Body({
  win,
  metric,
  speedMetric,
  setSpeedMetric,
  data,
  accounts,
  accountsError,
  keys,
  models,
  summary,
  prevTotals,
}: {
  win: Window;
  metric: Metric;
  speedMetric: SpeedMetric;
  setSpeedMetric: (m: SpeedMetric) => void;
  data: Loaded;
  accounts: Account[] | null;
  accountsError: boolean;
  keys: ApiKey[] | null;
  models: ModelInfo[] | null;
  summary: SummaryX | null;
  prevTotals: Baseline | null;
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
  const base = prevTotals;

  /* --- model catalog: the real provider, heuristic only as a fallback --- */
  const catalog = useMemo(() => {
    const m = new Map<string, string>();
    for (const md of models ?? []) {
      if (!md?.id || !md.provider) continue;
      const add = (id: string) => {
        const existing = m.get(id);
        m.set(id, existing && existing !== md.provider ? "other" : md.provider);
      };
      add(md.id);
      const tail = md.id.split("/").pop();
      if (tail && tail !== md.id) add(tail);
    }
    return m;
  }, [models]);
  const modelProviderOf = (id: string) => catalog.get(id) ?? catalog.get(id.split("/").pop() ?? "") ?? guessProvider(id);

  /* --- boards, all over the same rows as the cards --- */
  const modelBoard = mergeRows(modelRows).filter((r) => r.requests > 0).sort((a, b) => tok(b) - tok(a));
  const modelTokensSum = modelBoard.reduce((s, r) => s + tok(r), 0);
  const fav = modelBoard[0];

  const providerBoard = mergeRows(provRows).filter((r) => r.requests > 0).sort((a, b) => tok(b) - tok(a));
  const providerSum = providerBoard.reduce((s, r) => s + tok(r), 0);

  const keyBoard = mergeRows(keyRows).filter((r) => r.requests > 0).sort((a, b) => tok(b) - tok(a));
  const keySum = keyBoard.reduce((s, r) => s + tok(r), 0);
  const liveKeyNames = keys ? new Set(keys.map((k) => k.name)) : null;

  const accountById = new Map((accounts ?? []).map((a) => [a.id, a]));
  const accountBoard = mergeRows(acctRows).filter((r) => r.requests > 0).sort((a, b) => tok(b) - tok(a));
  const accountSum = accountBoard.reduce((s, r) => s + tok(r), 0);

  const errorKinds = mergeRows(errRows).filter((r) => r.errors > 0).sort((a, b) => b.errors - a.errors);

  /* --- chart geometry --- */
  const groups = bucketKeys(win).map((k) => ({ key: k, label: bucketLabel(k, win.bucket) }));
  const pick = metric === "tokens" ? tok : (r: Row) => r.requests;
  const chartStacks: Stack[] = stackSet(
    data.provider,
    groups.map((g) => g.key),
    (r) => r.bucket.slice(0, win.bucket === "hour" ? 13 : 10),
    pick,
  );

  /* --- model speed lines: latency / first token / tokens-per-second --- */
  const speedFmt = speedMetric === "tok/s" ? (v: number) => `${fmtCompact(v)}/s` : fmtMs;
  const speedLines: Line[] = (() => {
    if (totals.requests === 0 || groups.length < 2) return [];
    const keyOf = (bucket: string): string => bucket.slice(0, win.bucket === "hour" ? 13 : 10);
    return modelBoard.slice(0, 3).map((m) => {
      const rows = modelRows.filter((r) => r.group === m.group);
      const values = groups.map((g) => {
        let lat = 0;
        let req = 0;
        let ttft = 0;
        let ttftN = 0;
        let output = 0;
        for (const r of rows) {
          if (keyOf(r.bucket) !== g.key) continue;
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
      {/* 1 · overview — today strip, the KPI ledger, failures by kind */}
      <Section icon="activity" title="Overview">
        <TodayStrip summary={summary} />
        <div className="grid grid-cols-2 md:grid-cols-5 gap-x-6 gap-y-6 md:gap-x-0 border-y border-line py-5 md:py-6">
          <Kpi
            label="Requests"
            value={totals.requests}
            fmt={fmtInt}
            sub={base ? <Delta cur={totals.requests} prev={base.requests} vs="vs prior period" /> : undefined}
          />
          <Kpi
            label="Tokens"
            value={tokenTotal}
            fmt={fmtCompact}
            sub={
              totals.cached > 0 ? (
                <span title={`${fmtCompact(freshTokens)} uncached`}>{fmtPct(totals.cached, tokenTotal, 1)} cached</span>
              ) : base ? (
                <Delta cur={tokenTotal} prev={base.tokens} vs="vs prior period" />
              ) : undefined
            }
          />
          <Kpi
            label="Errors"
            value={totals.errors}
            fmt={fmtInt}
            sub={
              <span>
                {fmtPct(totals.errors, totals.requests, 1)}
                {base ? " · " : ""}
                {base ? <Delta cur={totals.errors} prev={base.errors} vs="vs prior period" /> : null}
              </span>
            }
          />
          <Kpi
            label="Latency"
            value={latencyAvg}
            fmt={fmtMs}
            sub={<span title="Average time to first token; may include non-streaming samples">{ttftAvg == null ? "—" : `ttft ${fmtMs(ttftAvg)}`}</span>}
          />
          {fav ? (
            <div className="max-md:col-span-2">
              <KpiText
                label="Top model"
                text={fav.group ? tailCode(fav.group) : "Unknown"}
                sub={<span title={fav.group}>{fmtPct(tok(fav), modelTokensSum, 0)}</span>}
              />
            </div>
          ) : (
            <div className="max-md:col-span-2">
              <Kpi label="Top model" value={0} fmt={() => "—"} />
            </div>
          )}
        </div>

        {/* failures by kind — one aligned ledger row per kind, never wraps */}
        {errorKinds.length > 0 && (
          <div className="grid sm:grid-cols-2 xl:grid-cols-3 gap-x-10 mt-4">
            {errorKinds.map((r) => (
              <div
                key={r.group || "other"}
                className="flex items-baseline justify-between gap-4 py-2 border-b border-line font-mono text-tiny"
              >
                <span className="text-mid truncate" title={r.group || "unknown"}>{kindLabel(r.group || "")}</span>
                <span className="text-hi tabular shrink-0">{fmtInt(r.errors)}</span>
              </div>
            ))}
          </div>
        )}
      </Section>

      {/* 2 · usage — the hero: the chart sits straight on the panel, no box */}
      <Section icon="trend" title="Usage" className="mt-10">
        {chartStacks.every((st) => st.values.every((v) => v == null || v === 0)) ? (
          <Empty note="No traffic in this window" />
        ) : (
          <>
            <StackChart
              groups={groups}
              stacks={chartStacks}
              height={300}
              valueFmt={metric === "tokens" ? fmtCompact : fmtInt}
              mode="stack"
              animKey={`${win.title}-${metric}-${groups.length}`}
              ariaLabel={`${metric} for ${win.title}`}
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

      {/* 3 · speed — response time / first token / throughput for the top models */}
      {speedLines.length > 0 && (
        <Section
          icon="gauge"
          title="Speed"
          className="mt-10"
          right={
            <nav className="seg" aria-label="Speed metric">
              {(["latency", "ttft", "tok/s"] as const).map((sm) => (
                <button key={sm} aria-pressed={speedMetric === sm} onClick={() => setSpeedMetric(sm)}>
                  {sm === "tok/s" ? "Output/s" : sm === "ttft" ? "First token" : "Latency"}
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
            ariaLabel={`${speedMetric === "ttft" ? "first token" : speedMetric} per model over the window`}
          />
          <div className="flex flex-wrap gap-x-4 gap-y-1 mt-2">
            {speedLines.map((l) => (
              <span key={l.key} className="flex items-center gap-1.5 font-mono text-tiny text-mid">
                <i className="w-[7px] h-[7px] rounded-full" style={{ background: l.color }} />
                {l.label}
              </span>
            ))}
          </div>
        </Section>
      )}

      {/* 4-8 · models left, providers / accounts / quota / keys right */}
      <div className="grid gap-10 md:grid-cols-12 mt-10">
        <Section icon="layers" title="Models" className="md:col-span-7 min-w-0">
          {modelBoard.length === 0 ? (
            <Empty note="No traffic in this window" />
          ) : (
            <div className="ledger">
              {modelBoard.map((r) => {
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
            {keyBoard.length === 0 ? (
              <Empty note="No traffic in this window" />
            ) : (
              <div className="ledger">
                {keyBoard.map((r) => {
                  const revoked = liveKeyNames !== null && !liveKeyNames.has(r.group);
                  return (
                    <RankRow
                      key={r.group || "unknown"}
                      title={
                        <span className="flex items-center gap-2 min-w-0">
                          <span className="truncate">{r.group || "Unknown"}</span>
                          {revoked && (
                            <span className="font-mono text-[10px] text-low border border-line rounded px-1 leading-4 shrink-0">
                              revoked
                            </span>
                          )}
                        </span>
                      }
                      value={fmtCompact(tok(r))}
                      share={keySum ? tok(r) / keySum : 0}
                      bar
                    />
                  );
                })}
              </div>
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

/** Bucket keys covering [from, to) at the window's resolution (UTC). */
function bucketKeys(win: Window): string[] {
  const keys: string[] = [];
  const hourly = win.bucket === "hour";
  const step = hourly ? 3600_000 : DAY_MS;
  let t = hourly ? startOfHour(win.from).getTime() : utcMidnight(win.from).getTime();
  const end = win.to.getTime();
  // half-open: a bucket that starts at `to` holds nothing
  while (t < end) {
    const d = new Date(t);
    keys.push(hourly ? d.toISOString().slice(0, 13) : d.toISOString().slice(0, 10));
    t += step;
  }
  return keys;
}

function bucketLabel(k: string, bucket: Window["bucket"]): string {
  if (bucket === "hour") {
    return k.endsWith("T00") ? fmtDay(new Date(`${k}:00:00Z`)) : `${k.slice(11)}h`;
  }
  return k.slice(5);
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

/** One number per cell: the delta, the comparison only where the title
 *  doesn't already say it. The baseline lives in the title attribute. */
function Delta({ cur, prev, vs }: { cur: number; prev: number; vs?: string }) {
  if (!prev) return null;
  const pct = ((cur - prev) / prev) * 100;
  return (
    <span className="text-mid" title={`baseline: ${fmtInt(Math.round(prev))}`}>
      {pct >= 0 ? "+" : ""}
      {pct.toFixed(0)}%
      {vs ? ` ${vs}` : ""}
    </span>
  );
}

/* model id -> provider, only when the catalog had no answer */
function guessProvider(modelId: string): string {
  const id = modelId.toLowerCase();
  if (id.startsWith("gpt") || id.includes("codex")) return "codex";
  if (id.startsWith("glm")) return "zai";
  if (id.startsWith("grok")) return "grok";
  return "opencode-go";
}

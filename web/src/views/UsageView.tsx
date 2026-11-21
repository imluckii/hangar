import { useEffect, useMemo, useRef, useState } from "react";
import { ApiError, api } from "../api/client";
import type { AggRow, Baseline, ViewId, Window } from "../lib/ranges";
import {
  MIN_BASELINE_DAYS, monthAxis, resolveWindow, splitCurrent, sumRows, VIEW_TABS, weekAxis,
} from "../lib/ranges";
import type { Account, AggRow as WireRow, ApiKey, ModelInfo, Summary } from "../api/types";
import { StackChart, type Stack } from "../charts/StackChart";
import { LineChart, type Line } from "../charts/LineChart";
import { PREV_SERIES_COLOR } from "../charts/theme";
import { providerColor, providerLabel, providerOrder, tailCode } from "../lib/palette";
import {
  addDays, firstOfMonth, fmtAgo, fmtCompact, fmtDay, fmtInt, fmtMs,
  fmtPct, isoMonday, parseDateTimeInput, shortDuration, startOfHour, toDateTimeInput, utcMidnight,
} from "../lib/format";
import { Empty, RankRow, Section, StatCard, StatCardText } from "../components/ui";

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

/** The previous period a delta is measured against (already clamped). */

/** summary() grew today/window_5m; keep the panel compiling against either. */
type SummaryX = Summary & {
  today?: { requests: number; errors: number; tokens_in: number; tokens_out: number; cached?: number };
  window_5m?: { requests: number; errors: number; error_rate: number } | null;
};

/** Shortest baseline that is still worth a percentage. */
const DAY_MS = 86400_000;

type UsageArgs = Parameters<typeof api.usage>[0];

/**
 * One usage query, typed against the new contract. The cast bridges
 * api/types.ts while it is being retyped in parallel (group_by gained
 * error_kind, replies gained data_start/truncated, rows gained ttft_count).
 */
function fetchUsage(q: { from: Date; to: Date; bucket: Window["bucket"]; group_by: GroupBy }) {
  return api.usage(q as unknown as UsageArgs) as unknown as Promise<UsageReply>;
}

export default function UsageView({ view, setView }: { view: ViewId; setView: (v: ViewId) => void }) {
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

  const [customInput, setCustomInput] = useState(() => {
    const n = new Date();
    return { from: toDateTimeInput(addDays(n, -13)), to: toDateTimeInput(n) };
  });
  const [custom, setCustom] = useState(() => {
    const n = new Date();
    return { from: addDays(n, -13), to: n };
  });
  // Edits are debounced. Unparseable or inverted input keeps the last valid
  // range, so half-typed dates never crash or silently move the window.
  useEffect(() => {
    const t = setTimeout(() => {
      const from = parseDateTimeInput(customInput.from);
      const to = parseDateTimeInput(customInput.to);
      if (!from || !to || from.getTime() >= to.getTime() || to.getTime() > Date.now() || from.getUTCFullYear() < 2007 || to.getTime() - from.getTime() > 366 * DAY_MS) return;
      setCustom({ from, to });
    }, 400);
    return () => clearTimeout(t);
  }, [customInput]);

  const inputFrom = parseDateTimeInput(customInput.from);
  const inputTo = parseDateTimeInput(customInput.to);
  const customError = !inputFrom || !inputTo ? "Enter valid UTC dates" :
    inputFrom >= inputTo ? "The end must be after the start" :
    inputFrom.getUTCFullYear() < 2007 ? "Choose a date in 2007 or later" :
    inputTo > now ? "The end cannot be in the future" :
    inputTo.getTime() - inputFrom.getTime() > 366 * DAY_MS ? "Choose a range of 366 days or less" : null;
  const win = useMemo(() => resolveWindow(view, now, custom), [view, now, custom]);

  const [data, setData] = useState<Loaded | null>(null);
  const [dataStart, setDataStart] = useState(0);
  const [truncated, setTruncated] = useState(false);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [updatedAt, setUpdatedAt] = useState<number | null>(null);
  const [nonce, setNonce] = useState(0);
  const periodNav = useRef<HTMLElement>(null);
  useEffect(() => {
    const nav = periodNav.current;
    const active = nav?.querySelector<HTMLElement>('button[aria-pressed="true"]');
    if (!nav || !active) return;
    const rail = nav.getBoundingClientRect();
    const tab = active.getBoundingClientRect();
    if (tab.right > rail.right) nav.scrollLeft += tab.right - rail.right + 4;
    else if (tab.left < rail.left) nav.scrollLeft -= rail.left - tab.left + 4;
  }, [view]);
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
    const periodKey = `${view}|${win.bucket}|${win.from.getTime()}|${view === "custom" ? win.to.getTime() : ""}`;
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
        setError(message || "The engine didn't answer — try again in a moment");
        // a failed period change must not leave another period's numbers
        // sitting under the new title
        if (periodRef.current !== periodKey) setData(null);
        setLoading(false);
      });
    return () => {
      dead = true;
    };
  }, [win, view, nonce]);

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

  // Compare equal windows only. A partial retention baseline is not a growth rate.
  useEffect(() => {
    setPrevTotals(null);
    if (dataStart <= 0) return;
    let start: number;
    let end: number;
    if (view === "current") {
      const currentStart = firstOfMonth(now).getTime();
      start = win.from.getTime();
      end = start + (win.to.getTime() - currentStart);
      if (end > currentStart) return;
    } else {
      end = win.from.getTime();
      start = end - (win.to.getTime() - end);
    }
    // Even a small retained fragment changes the denominator and makes the
    // percentage misleading, so omit it until the entire baseline is present.
    if (dataStart > start || end <= start || end - start < MIN_BASELINE_DAYS * DAY_MS) return;
    let dead = false;
    fetchUsage({ from: new Date(start), to: new Date(end), bucket: "day", group_by: "none" })
      .then((r) => {
        if (dead || r.truncated) return;
        const t = sumRows(normalize(r.rows).map(toAgg));
        if (t.requests === 0) return;
        setPrevTotals({ requests: t.requests, tokens: t.in + t.out, errors: t.errors,
          label: view === "current" ? "vs same days last month" : "vs previous period" });
      })
      .catch(() => { if (!dead) setPrevTotals(null); });
    return () => { dead = true; };
  }, [win, view, dataStart, nonce, now]);

  const preset = (hours: number) => {
    // whole hours: 24H is 24 buckets, not 25 uneven ones
    const to = startOfHour(new Date());
    const from = new Date(to.getTime() - hours * 3600_000);
    setCustom({ from, to });
    setCustomInput({ from: toDateTimeInput(from), to: toDateTimeInput(to) });
  };

  return (
    <div className="px-4 md:px-7 pt-5 md:pt-8 pb-24 md:pb-14 max-w-[1400px] mx-auto rise">
      {/* header */}
      <div className="flex flex-wrap items-end justify-between gap-x-6 gap-y-3 mb-7">
        <div>
          <h1 className="text-lead font-semibold tracking-tight leading-tight">{win.title}</h1>
          <p className="font-mono text-tiny text-low mt-1">
            {view === "custom" ? `${toDateTimeInput(win.from).replace("T", " ")} – ${toDateTimeInput(win.to).replace("T", " ")}` : `${fmtDay(win.from)} – ${fmtDay(win.to)}`} · UTC
            {dataStart > 0 && dataStart > win.from.getTime()
              ? ` · data from ${fmtDay(new Date(dataStart))}`
              : ""}
            {truncated ? " · truncated" : ""}
            {updatedAt != null ? ` · updated ${fmtAgo((clock - updatedAt) / 1000)}` : ""}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2 min-w-0 max-w-full">
          {view === "custom" && (
            <>
              <span className="flex flex-wrap items-center gap-1.5">
                {(["24H", "7D", "30D"] as const).map((p) => {
                  const hours = p === "24H" ? 24 : p === "7D" ? 168 : 720;
                  return (
                    <button
                      key={p}
                      onClick={() => preset(hours)}
                      className="font-mono text-tiny text-mid border border-line rounded-ctrl px-2 py-1.5 hover:text-hi transition-colors"
                    >
                      {p}
                    </button>
                  );
                })}
              </span>
              <span className="flex flex-wrap items-center gap-1.5 font-mono text-[12px] text-mid">
                <input
                  type="datetime-local"
                  value={customInput.from}
                  max={customInput.to}
                  onChange={(e) => setCustomInput((c) => ({ ...c, from: e.target.value }))}
                  className="bg-bg1 border border-line rounded-ctrl px-2 py-1.5 text-hi"
                  aria-label="From (UTC)"
                />
                <span className="text-low">→</span>
                <input
                  type="datetime-local"
                  value={customInput.to}
                  min={customInput.from}
                  onChange={(e) => setCustomInput((c) => ({ ...c, to: e.target.value }))}
                  className="bg-bg1 border border-line rounded-ctrl px-2 py-1.5 text-hi"
                  aria-label="To (UTC)"
                />
                <span className="text-low">UTC</span>
              </span>
            </>
          )}
          <nav ref={periodNav} className="seg overflow-x-auto max-w-full min-w-0" aria-label="Period">
            {VIEW_TABS.map((t) => (
              <button key={t.id} aria-pressed={view === t.id} onClick={() => setView(t.id)}>
                {t.label}
              </button>
            ))}
          </nav>
        </div>
      </div>

      {view === "custom" && customError && <p role="status" className="text-caption text-warn mb-4">{customError}. Showing the last valid range.</p>}

      {error && !data ? (
        <Empty
          note={error}
          action={<RetryButton onClick={reload} />}
        />
      ) : loading || !data ? (
        <div className="space-y-5">
          <div className="grid grid-cols-2 md:grid-cols-3 xl:grid-cols-5 gap-3">
            {Array.from({ length: 5 }).map((_, i) => (
              <div key={i} className="skeleton h-[104px] rounded-[14px]" />
            ))}
          </div>
          <div className="skeleton h-[330px] rounded-2xl" />
        </div>
      ) : (
        <>
          {/* a failed refresh keeps the last good numbers on screen */}
          {error && (
            <div className="flex items-center justify-between gap-4 bg-bg1 border border-line rounded-2xl px-4 py-3 mb-5">
              <span className="font-mono text-tiny text-mid truncate">{error}</span>
              <RetryButton onClick={reload} />
            </div>
          )}
          <Body
            win={win}
            view={view}
            metric={metric}
            setMetric={setMetric}
            speedMetric={speedMetric}
            setSpeedMetric={setSpeedMetric}
            data={data}
            dataStart={dataStart}
            now={now}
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

function RetryButton({ onClick }: { onClick: () => void }) {
  return (
    <button
      onClick={onClick}
      className="font-mono text-tiny text-hi border border-line rounded-ctrl px-3 py-1.5 hover:bg-bg2 transition-colors shrink-0"
    >
      Retry
    </button>
  );
}

/* ---------- body ---------- */

function Body({
  win,
  view,
  metric,
  setMetric,
  speedMetric,
  setSpeedMetric,
  data,
  dataStart,
  now,
  accounts,
  accountsError,
  keys,
  models,
  summary,
  prevTotals,
}: {
  win: Window;
  view: ViewId;
  metric: Metric;
  setMetric: (m: Metric) => void;
  speedMetric: SpeedMetric;
  setSpeedMetric: (m: SpeedMetric) => void;
  data: Loaded;
  dataStart: number;
  now: Date;
  accounts: Account[] | null;
  accountsError: boolean;
  keys: ApiKey[] | null;
  models: ModelInfo[] | null;
  summary: SummaryX | null;
  prevTotals: Baseline | null;
}) {
  /* --- one scope: on the month-compare tab every board and card is MTD --- */
  const isCompare = view === "current";
  const boundary = firstOfMonth(now).toISOString().slice(0, 10);
  const scope = <T extends { bucket: string }>(rows: T[]): T[] =>
    isCompare ? rows.filter((r) => r.bucket >= boundary) : rows;

  const provRows = scope(data.provider);
  const modelRows = scope(data.model);
  const keyRows = scope(data.key);
  const acctRows = scope(data.account);
  const errRows = scope(data.errorKind);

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

  /* --- delta against a retention-honest baseline --- */
  const aggProvider = data.provider.map(toAgg);
  const base = prevTotals;

  /* --- chart geometry --- */
  const split = isCompare ? splitCurrent(aggProvider, now) : null;
  let groups: { key: string; label: string }[] = [];
  if (isCompare && split) {
    groups = split.days.map((d) => ({ key: String(d), label: String(d) }));
  } else if (view === "weekly") {
    groups = weekAxis(win.from, win.to);
  } else if (view === "monthly") {
    groups = monthAxis(win.from, win.to);
  } else {
    groups = bucketKeys(win).map((k) => ({ key: k, label: bucketLabel(k, win.bucket) }));
  }

  const pick = metric === "tokens" ? tok : (r: Row) => r.requests;
  let chartStacks: Stack[];
  if (isCompare && split) {
    const cur = daySums(split.current, pick);
    const prev = daySums(split.previous, pick);
    chartStacks = [
      { key: "cur", label: win.title.split(" vs ")[0], color: "#eaf2f8", values: split.days.map((d) => cur.get(d) ?? 0) },
      { key: "prev", label: win.title.split(" vs ")[1], color: PREV_SERIES_COLOR, values: split.days.map((d) => {
        const dayStart = win.from.getTime() + (d - 1) * DAY_MS;
        return dataStart === 0 || dayStart < dataStart ? null : prev.get(d) ?? 0;
      }) },
    ];
  } else if (view === "weekly") {
    chartStacks = stackSet(data.provider, groups.map((g) => g.key), (r) => weekKeyOf(r.bucket), pick);
  } else if (view === "monthly") {
    chartStacks = stackSet(data.provider, groups.map((g) => g.key), (r) => r.bucket.slice(0, 7), pick);
  } else {
    chartStacks = stackSet(data.provider, groups.map((g) => g.key), (r) => r.bucket.slice(0, win.bucket === "hour" ? 13 : 10), pick);
  }

  /* --- model speed lines: latency / first token / tokens-per-second --- */
  const speedFmt = speedMetric === "tok/s" ? (v: number) => `${fmtCompact(v)}/s` : fmtMs;
  const speedLines: Line[] = (() => {
    if (totals.requests === 0 || groups.length < 2) return [];
    const keyOf = (bucket: string): string => {
      if (isCompare) return String(bucketDate(bucket).getUTCDate());
      if (view === "weekly") return weekKeyOf(bucket);
      if (view === "monthly") return bucket.slice(0, 7);
      return win.bucket === "hour" ? bucket.slice(0, 13) : bucket.slice(0, 10);
    };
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
      {/* 1 · overview — today strip, five cards, failures by kind */}
      <Section icon="activity" title="Overview">
        <TodayStrip summary={summary} />
        <div className="grid grid-cols-2 md:grid-cols-3 xl:grid-cols-5 gap-3">
          <StatCard
            label="Requests"
            value={totals.requests}
            fmt={fmtInt}
            sub={base ? <Delta cur={totals.requests} prev={base.requests} label={base.label} /> : <span className="text-low">no comparable period</span>}
          />
          <StatCard
            label="Tokens"
            value={tokenTotal}
            fmt={fmtCompact}
            sub={
              totals.cached > 0 ? (
                <span>
                  {fmtPct(totals.cached, tokenTotal, 1)} cached · {fmtCompact(freshTokens)} new
                </span>
              ) : base ? (
                <Delta cur={tokenTotal} prev={base.tokens} label={base.label} />
              ) : (
                <span className="text-low">—</span>
              )
            }
          />
          <StatCard
            label="Failures"
            value={totals.errors}
            fmt={fmtInt}
            sub={
              <span>
                {fmtPct(totals.errors, totals.requests, 1)} of requests
                {base ? (
                  <>
                    {" · "}
                    <Delta cur={totals.errors} prev={base.errors} label={base.label} />
                  </>
                ) : null}
              </span>
            }
          />
          <StatCard
            label="Response time"
            value={latencyAvg}
            fmt={fmtMs}
            sub={<span title="The engine may include non-streaming requests in first-token samples">first token {ttftAvg == null ? "—" : fmtMs(ttftAvg)}*</span>}
          />
          {fav ? (
            <div className="max-md:col-span-2">
              <StatCardText
                label="Top model"
                text={fav.group ? tailCode(fav.group) : "Unknown"}
                sub={
                  <span>
                    {fmtCompact(tok(fav))} · {fmtPct(tok(fav), modelTokensSum, 0)}
                  </span>
                }
              />
            </div>
          ) : (
            <div className="max-md:col-span-2">
              <StatCard label="Top model" value={0} fmt={() => "—"} />
            </div>
          )}
        </div>
        <p className="text-tiny text-low mt-3">* First-token figures may include non-streaming samples reported by the engine.</p>
        {errorKinds.length > 0 && (
          <div className="flex flex-wrap items-baseline gap-x-4 gap-y-1 mt-3 font-mono text-tiny">
            <span className="text-low">Failures by kind</span>
            {errorKinds.slice(0, 4).map((r) => (
              <span key={r.group || "unknown"} className="text-mid">
                {r.group || "unknown"} <span className="text-hi tabular">{fmtInt(r.errors)}</span>
              </span>
            ))}
            {errorKinds.length > 4 && (
              <span className="text-low">+{errorKinds.length - 4} more kinds</span>
            )}
          </div>
        )}
      </Section>

      {/* 2 · usage — smooth area over time, month compare stays bars */}
      <Section
        icon="trend"
        title="Usage"
        className="mt-8"
        right={
          <nav className="seg" aria-label="Metric">
            <button aria-pressed={metric === "tokens"} onClick={() => setMetric("tokens")}>
              Tokens
            </button>
            <button aria-pressed={metric === "requests"} onClick={() => setMetric("requests")}>
              Requests
            </button>
          </nav>
        }
      >
        <div className="bg-bg1 border border-line rounded-2xl p-4 md:p-5">
          {chartStacks.every((st) => st.values.every((v) => v == null || v === 0)) ? (
            <Empty note="No traffic in this window" />
          ) : (
            <>
              <StackChart
                groups={groups}
                stacks={chartStacks}
                height={280}
                valueFmt={metric === "tokens" ? fmtCompact : fmtInt}
                mode={isCompare ? "compare" : "stack"}
                animKey={`${view}-${metric}-${groups.length}-${groups[0]?.key ?? ""}`}
                ariaLabel={`${metric} for ${win.title}`}
              />
              {isCompare && data.provider.length > 0 && <p className="text-caption text-mid mt-3">Daily totals; today is partial. Days outside retained history have no recorded data.</p>}
              <div className="flex flex-wrap gap-x-4 gap-y-1 mt-3">
                {chartStacks.map((st) => (
                  <span key={st.key} className="flex items-center gap-1.5 font-mono text-tiny text-mid">
                    <i className="w-[7px] h-[7px] rounded-full" style={{ background: st.color }} />
                    {st.label}
                  </span>
                ))}
              </div>
            </>
          )}
        </div>
      </Section>

      {/* 3 · speed — response time / first token / throughput for the top models */}
      {speedLines.length > 0 && (
        <Section
          icon="gauge"
          title="Speed"
          className="mt-8"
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
          <div className="bg-bg1 border border-line rounded-2xl p-4 md:p-5">
            {speedMetric === "tok/s" && <p className="text-caption text-mid mb-3">Output tokens per end-to-end request second</p>}
            {speedMetric === "ttft" && <p className="text-caption text-mid mb-3">First-token figures may include non-streaming samples reported by the engine.</p>}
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
          </div>
        </Section>
      )}

      {/* 4-8 · models left, providers / accounts / quota / keys right */}
      <div className="grid gap-8 md:grid-cols-12 mt-8">
        <Section icon="layers" title="Models" className="md:col-span-7 min-w-0">
          <div className="bg-bg1 border border-line rounded-2xl px-4 md:px-5 py-2">
            {modelBoard.length === 0 ? (
              <Empty note="No traffic in this window" />
            ) : (
              modelBoard.map((r) => {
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
              })
            )}
          </div>
        </Section>

        <div className="md:col-span-5 space-y-8 min-w-0">
          <Section icon="boxes" title="Providers">
            <div className="bg-bg1 border border-line rounded-2xl p-4 md:p-5">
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
                </>
              )}
            </div>
          </Section>

          <Section icon="users" title="Accounts">
            <div className="bg-bg1 border border-line rounded-2xl px-4 md:px-5 py-2">
              {accountBoard.length === 0 ? (
                <Empty note="No traffic in this window" />
              ) : (
                accountBoard.map((r) => {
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
                })
              )}
            </div>
          </Section>

          <Section icon="gauge" title="Quota">
            <PoolWindows accounts={accounts} error={accountsError} />
          </Section>

          <Section icon="wrench" title="API keys">
            <div className="bg-bg1 border border-line rounded-2xl px-4 md:px-5 py-2">
              {keyBoard.length === 0 ? (
                <Empty note="No traffic in this window" />
              ) : (
                keyBoard.map((r) => {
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
                })
              )}
            </div>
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
    <div className="flex flex-wrap items-baseline gap-x-5 gap-y-1 mb-3 font-mono text-tiny">
      <span className="text-low">Today</span>
      <span className="text-hi">{fmtInt(t.requests)} requests</span>
      <span className="text-hi">{fmtCompact(t.tokens_in + t.tokens_out)} tokens</span>
      <span className={t.errors > 0 ? "text-hi" : "text-low"}>{fmtInt(t.errors)} errors</span>
      <span className="text-mid">{fmtInt(summary.requests_per_minute)} req/min</span>
    </div>
  );
}

/* ---------- quota (codex windows, live) ---------- */

function PoolWindows({ accounts, error }: { accounts: Account[] | null; error: boolean }) {
  if (!accounts) return <div className="bg-bg1 border border-line rounded-2xl p-5 text-caption text-mid">{error ? "Quota unavailable. Retrying automatically." : "Loading quota…"}</div>;
  const withLimits = accounts.filter((a) => a.limits?.primary || a.limits?.secondary);
  if (withLimits.length === 0) {
    return (
      <div className="bg-bg1 border border-line rounded-2xl p-4 md:p-5">
        <Empty note="Appears after the first served request" />
      </div>
    );
  }
  return (
    <div className="space-y-3">
      {error && <p role="status" className="text-caption text-warn">Quota update failed; showing the last reading.</p>}
      {withLimits.map((a) => (
        <div key={a.id} className="bg-bg1 border border-line rounded-2xl p-4 md:p-5">
          <div className="flex items-center justify-between gap-3 mb-3">
            <span className="text-small text-hi truncate">{a.label}</span>
            <span className="font-mono text-tiny text-low shrink-0">{a.plan ?? a.provider}</span>
          </div>
          <div className="grid grid-cols-2 gap-3">
            {a.limits?.primary && (
              <Gauge
                label={shortDuration(a.limits.primary.window_seconds) + " window"}
                pct={a.limits.primary.percent_used}
                resets={a.limits.primary.resets_in_seconds}
                color={providerColor(a.provider)}
              />
            )}
            {a.limits?.secondary && (
              <Gauge
                label={shortDuration(a.limits.secondary.window_seconds) + " window"}
                pct={a.limits.secondary.percent_used}
                resets={a.limits.secondary.resets_in_seconds}
                color={providerColor(a.provider)}
              />
            )}
          </div>
        </div>
      ))}
    </div>
  );
}

function Gauge({ label, pct, resets, color }: { label: string; pct: number; resets: number; color: string }) {
  const clamped = Math.max(0, Math.min(100, pct));
  const state =
    clamped >= 90
      ? { word: "Nearly full", color: "var(--color-err)" }
      : clamped >= 50
        ? { word: "High", color: "var(--color-warn)" }
        : { word: "OK", color: "var(--color-ok)" };
  return (
    <div className="bg-bg2 border border-line rounded-xl p-3.5">
      <div className="font-mono text-tiny text-low mb-2">{label}</div>
      <div className="font-mono text-[26px] leading-none text-hi tabular">
        {Math.round(clamped)}
        <span className="text-mid text-[15px]">%</span>
        <span className="text-[11px] text-low ml-1.5">used</span>
      </div>
      <div className="h-1 rounded-full bg-line overflow-hidden my-2.5">
        <i
          className="quota-fill block h-full w-full rounded-full"
          style={{ transform: `scaleX(${clamped / 100})`, background: clamped >= 90 ? "var(--color-err)" : color }}
        />
      </div>
      <div className="flex items-center justify-between gap-2">
        <span className="font-mono text-tiny flex items-center gap-1.5" style={{ color: state.color }}>
          <i className="w-[6px] h-[6px] rounded-full" style={{ background: state.color }} />
          {state.word}
        </span>
        <span className="font-mono text-tiny text-low tabular">resets {shortDuration(resets)}</span>
      </div>
    </div>
  );
}

/* ---------- helpers ---------- */

const DAY = 86400_000;

const tok = (r: Row) => r.input_tokens + r.output_tokens;

/** Server buckets are RFC3339 with Z; hour keys are truncated by us. */
function bucketDate(bucket: string): Date {
  return new Date(bucket.length === 16 ? `${bucket}:00Z` : bucket);
}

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
  const step = hourly ? 3600_000 : DAY;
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

function weekKeyOf(dayBucket: string): string {
  return isoMonday(bucketDate(dayBucket)).toISOString().slice(0, 10);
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

/** Month-to-date by day-of-month; the axis is short, so rows past today are ignored. */
function daySums(rows: AggRow[], pick: (r: AggRow) => number): Map<number, number> {
  const m = new Map<number, number>();
  for (const r of rows) {
    const day = bucketDate(r.bucket).getUTCDate();
    m.set(day, (m.get(day) ?? 0) + pick(r));
  }
  return m;
}

function Delta({ cur, prev, label }: { cur: number; prev: number; label: string }) {
  if (!prev) return <span className="text-low">—</span>;
  const pct = ((cur - prev) / prev) * 100;
  return (
    <span className="text-mid" title={`baseline: ${fmtInt(Math.round(prev))}`}>
      {pct >= 0 ? "+" : ""}
      {pct.toFixed(0)}% {label}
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

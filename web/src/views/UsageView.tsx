import { useEffect, useMemo, useState } from "react";
import { api } from "../api/client";
import type { AggRow, Totals, ViewId, Window } from "../lib/ranges";
import { resolveWindow, splitCurrent, sumRows, groupByMonth, groupByWeek, VIEW_TABS } from "../lib/ranges";
import type { AggRow as WireRow, Account } from "../api/types";
import { StackChart, type Stack } from "../charts/StackChart";
import { LineChart } from "../charts/LineChart";
import { providerColor, providerLabel, providerOrder, tailCode } from "../lib/palette";
import {
  addDays, fmtCompact, fmtDay, fmtInt, fmtMs, fmtPct, shortDuration,
  firstOfMonth, fromDateTimeInput, isoMonday, toDateTimeInput, utcMidnight,
} from "../lib/format";
import { Empty, RankRow, Section, StatCard, StatCardText } from "../components/ui";

type Metric = "tokens" | "requests";

interface Loaded {
  provider: WireRow[];
  model: WireRow[];
  key: WireRow[];
}

const DELTA_LABEL: Partial<Record<ViewId, string>> = {
  daily: "vs prev 30d",
  weekly: "vs prev 8w",
  custom: "vs prev period",
};

export default function UsageView({ view, setView }: { view: ViewId; setView: (v: ViewId) => void }) {
  const now = useMemo(() => new Date(), []);
  const [custom, setCustom] = useState(() => ({
    from: toDateTimeInput(addDays(now, -13)),
    to: toDateTimeInput(now),
  }));
  const win = useMemo(
    () => resolveWindow(view, now, { from: fromDateTimeInput(custom.from), to: fromDateTimeInput(custom.to) }),
    [view, now, custom],
  );
  const [metric, setMetric] = useState<Metric>("tokens");
  const [data, setData] = useState<Loaded | null>(null);
  const [loading, setLoading] = useState(true);
  const [failed, setFailed] = useState(false);
  const [accounts, setAccounts] = useState<Account[] | null>(null);
  const [prevTotals, setPrevTotals] = useState<Totals | null>(null);

  useEffect(() => {
    api.accounts().then(setAccounts).catch(() => setAccounts([]));
  }, []);

  // the window immediately before the viewed one — the delta baseline for
  // daily / weekly / custom (current + monthly compare inside their own rows)
  useEffect(() => {
    if (view === "current" || view === "monthly") {
      setPrevTotals(null);
      return;
    }
    const len = win.to.getTime() - win.from.getTime();
    let dead = false;
    api
      .usage({ from: new Date(win.from.getTime() - len), to: win.from, bucket: "day", group_by: "none" })
      .then((r) => {
        if (!dead) setPrevTotals(sumRows(r.rows));
      })
      .catch(() => {
        if (!dead) setPrevTotals(null);
      });
    return () => {
      dead = true;
    };
  }, [win, view]);

  useEffect(() => {
    let dead = false;
    setLoading(true);
    setFailed(false);
    const q = { from: win.from, to: win.to, bucket: win.bucket };
    Promise.all([
      api.usage({ ...q, group_by: "provider" }),
      api.usage({ ...q, group_by: "model" }),
      api.usage({ ...q, group_by: "key" }),
    ])
      .then(([p, m, k]) => {
        if (dead) return;
        // old rows can carry an empty model/key; omitempty drops the field
        const fix = (rows: WireRow[]) => rows.map((r) => ({ ...r, group: r.group ?? "" }));
        setData({ provider: fix(p.rows), model: fix(m.rows), key: fix(k.rows) });
        setLoading(false);
      })
      .catch(() => {
        if (!dead) {
          setFailed(true);
          setLoading(false);
        }
      });
    return () => {
      dead = true;
    };
  }, [win]);

  return (
    <div className="px-4 md:px-7 pt-5 md:pt-8 pb-24 md:pb-14 max-w-[1400px] mx-auto rise">
      {/* header */}
      <div className="flex flex-wrap items-end justify-between gap-x-6 gap-y-3 mb-7">
        <div>
          <h1 className="text-lead font-semibold tracking-tight leading-tight">{win.title}</h1>
          <p className="font-mono text-tiny text-low mt-1">
            {fmtDay(win.from)} – {fmtDay(win.to)} · UTC
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {view === "custom" && (
            <>
              <span className="flex flex-wrap items-center gap-1.5">
                {(["24H", "7D", "30D"] as const).map((p) => {
                  const hours = p === "24H" ? 24 : p === "7D" ? 168 : 720;
                  return (
                    <button
                      key={p}
                      onClick={() =>
                        setCustom({
                          from: toDateTimeInput(new Date(now.getTime() - hours * 3600_000)),
                          to: toDateTimeInput(now),
                        })
                      }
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
                  value={custom.from}
                  max={custom.to}
                  onChange={(e) => setCustom((c) => ({ ...c, from: e.target.value }))}
                  className="bg-bg1 border border-line rounded-ctrl px-2 py-1.5 text-hi"
                  aria-label="From (UTC)"
                />
                <span className="text-low">→</span>
                <input
                  type="datetime-local"
                  value={custom.to}
                  min={custom.from}
                  onChange={(e) => setCustom((c) => ({ ...c, to: e.target.value }))}
                  className="bg-bg1 border border-line rounded-ctrl px-2 py-1.5 text-hi"
                  aria-label="To (UTC)"
                />
                <span className="text-low">UTC</span>
              </span>
            </>
          )}
          <nav className="seg overflow-x-auto max-w-full" aria-label="Period">
            {VIEW_TABS.map((t) => (
              <button key={t.id} aria-pressed={view === t.id} onClick={() => setView(t.id)}>
                {t.label}
              </button>
            ))}
          </nav>
        </div>
      </div>

      {failed ? (
        <Empty note="The engine didn't answer — try again in a moment" />
      ) : loading || !data ? (
        <div className="space-y-5">
          <div className="grid grid-cols-2 md:grid-cols-4 gap-3">
            {Array.from({ length: 4 }).map((_, i) => (
              <div key={i} className="skeleton h-[104px] rounded-[14px]" />
            ))}
          </div>
          <div className="skeleton h-[330px] rounded-2xl" />
        </div>
      ) : (
        <Body
          win={win}
          view={view}
          metric={metric}
          setMetric={setMetric}
          data={data}
          now={now}
          accounts={accounts}
          prevTotals={prevTotals}
        />
      )}
    </div>
  );
}

/* ---------- body ---------- */

function Body({
  win,
  view,
  metric,
  setMetric,
  data,
  now,
  accounts,
  prevTotals,
}: {
  win: Window;
  view: ViewId;
  metric: Metric;
  setMetric: (m: Metric) => void;
  data: Loaded;
  now: Date;
  accounts: Account[] | null;
  prevTotals: Totals | null;
}) {
  /* --- chart geometry --- */
  const isCompare = view === "current";
  let groups: { key: string; label: string }[] = [];
  let stacks: Stack[] = [];

  if (isCompare) {
    const { days, current, previous } = splitCurrent(data.provider, now);
    const cur = sumsByDay(current);
    const prev = sumsByDay(previous);
    groups = days.map((d) => ({ key: String(d), label: String(d) }));
    stacks = [
      { key: "cur", label: win.title.split(" vs ")[0], color: "#eaf2f8", values: days.map((d) => cur.get(d) ?? 0) },
      { key: "prev", label: win.title.split(" vs ")[1], color: "#3c5262", values: days.map((d) => prev.get(d) ?? 0) },
    ];
  } else if (view === "weekly") {
    const weeks = groupByWeek(data.provider);
    groups = weeks.map((w) => ({ key: w.key, label: w.label }));
    stacks = buildStacks(weeks.flatMap((w) => w.rows), weeks.map((w) => w.key), (r) =>
      weekKeyOf(r.bucket),
    );
  } else if (view === "monthly") {
    const months = groupByMonth(data.provider);
    groups = months.map((mth) => ({ key: mth.key, label: mth.label.split(" ")[0] }));
    stacks = buildStacks(months.flatMap((m) => m.rows), months.map((m) => m.key), (r) =>
      r.bucket.slice(0, 7),
    );
  } else {
    // daily + custom: natural buckets
    const keys = bucketKeys(win);
    groups = keys.map((k) => ({
      key: k,
      label:
        win.bucket === "hour"
          ? k.endsWith("T00") ? fmtDay(new Date(k + ":00Z")) : k.slice(11) + "h"
          : k.slice(5),
    }));
    stacks = buildStacks(data.provider, keys, (r) => r.bucket.slice(0, win.bucket === "hour" ? 13 : 10));
  }

  const totals = sumRows(pickRowsForTotals(data.provider, view, now));

  /* --- delta vs the previous period, on every tab --- */
  const delta = useMemo(() => {
    if (view === "current") {
      const c = compareTotals(data.provider, now);
      if (!c) return null;
      return {
        req: { cur: c.cur.requests, prev: c.prev.requests },
        tok: { cur: toks(c.cur), prev: toks(c.prev) },
        label: c.prevLabel,
      };
    }
    if (view === "monthly") {
      const months = groupByMonth(data.provider);
      if (months.length < 2) return null;
      const cur = sumRows(months[months.length - 1].rows.map(wireToAgg));
      const prev = sumRows(months[months.length - 2].rows.map(wireToAgg));
      const mon = months[months.length - 2].label.split(" ")[0];
      return {
        req: { cur: cur.requests, prev: prev.requests },
        tok: { cur: cur.in + cur.out, prev: prev.in + prev.out },
        label: `vs ${mon}`,
      };
    }
    if (!prevTotals) return null;
    return {
      req: { cur: totals.requests, prev: prevTotals.requests },
      tok: { cur: totals.in + totals.out, prev: prevTotals.in + prevTotals.out },
      label: DELTA_LABEL[view] ?? "vs prev period",
    };
  }, [view, data.provider, now, prevTotals, totals]);

  /* --- boards --- */
  const modelBoard = useMemo(() => {
    const map = new Map<string, WireRow>();
    for (const r of data.model) {
      const cur = map.get(r.group);
      if (cur) {
        cur.requests += r.requests;
        cur.errors += r.errors;
        cur.input_tokens += r.input_tokens;
        cur.output_tokens += r.output_tokens;
        cur.cached_tokens += r.cached_tokens;
        cur.latency_ms_sum += r.latency_ms_sum;
        cur.ttft_ms_sum += r.ttft_ms_sum;
      } else {
        map.set(r.group, { ...r });
      }
    }
    return [...map.values()].filter((r) => r.requests > 0).sort((a, b) => tok(b) - tok(a));
  }, [data.model]);
  const modelTokensSum = modelBoard.reduce((s, r) => s + tok(r), 0);
  const fav = modelBoard[0];

  const keyBoard = useMemo(() => {
    const map = new Map<string, WireRow>();
    for (const r of data.key) {
      const cur = map.get(r.group);
      if (cur) {
        cur.requests += r.requests;
        cur.input_tokens += r.input_tokens;
        cur.output_tokens += r.output_tokens;
      } else {
        map.set(r.group, { ...r });
      }
    }
    return [...map.values()].filter((r) => r.requests > 0).sort((a, b) => tok(b) - tok(a));
  }, [data.key]);

  const providerBoard = useMemo(() => {
    const map = new Map<string, WireRow>();
    for (const r of data.provider) {
      const cur = map.get(r.group);
      if (cur) {
        cur.requests += r.requests;
        cur.errors += r.errors;
        cur.input_tokens += r.input_tokens;
        cur.output_tokens += r.output_tokens;
      } else {
        map.set(r.group, { ...r });
      }
    }
    return [...map.values()].filter((r) => r.requests > 0).sort((a, b) => tok(b) - tok(a));
  }, [data.provider]);
  const providerSum = providerBoard.reduce((s, r) => s + tok(r), 0);

  /* --- model speed lines: latency / ttft / tokens-per-second per bucket --- */
  const [speedMetric, setSpeedMetric] = useState<"latency" | "ttft" | "tok/s">("latency");
  const speedFmt = speedMetric === "tok/s" ? (v: number) => `${fmtCompact(v)}/s` : fmtMs;
  const speedLines = useMemo(() => {
    if (totals.requests === 0 || groups.length < 2) return [];
    const keyOf = (bucket: string): string => {
      if (isCompare) return String(new Date(bucket).getUTCDate());
      if (view === "weekly") return weekKeyOf(bucket);
      if (view === "monthly") return bucket.slice(0, 7);
      return win.bucket === "hour" ? bucket.slice(0, 13) : bucket.slice(0, 10);
    };
    return modelBoard.slice(0, 3).map((m) => {
      const rows = data.model.filter((r) => r.group === m.group);
      const values = groups.map((g) => {
        let lat = 0;
        let ttft = 0;
        let out = 0;
        let req = 0;
        let ttftReq = 0;
        for (const r of rows) {
          if (keyOf(r.bucket) === g.key) {
            lat += r.latency_ms_sum;
            // pre-v3 rows report ttft 0 — unknown, not instant
            if (r.ttft_ms_sum > 0) {
              ttft += r.ttft_ms_sum;
              ttftReq += r.requests;
            }
            out += r.output_tokens;
            req += r.requests;
          }
        }
        if (req === 0) return null;
        if (speedMetric === "latency") return lat / req;
        if (speedMetric === "ttft") return ttftReq > 0 ? ttft / ttftReq : null;
        const genMs = lat - ttft;
        return genMs > 0 ? (out / (genMs / 1000)) : null;
      });
      return {
        key: m.group,
        label: tailCode(m.group) || m.group || "unknown",
        color: providerColor(modelProvider(m.group)),
        values,
      };
    });
  }, [modelBoard, data.model, groups, isCompare, view, win.bucket, totals.requests, speedMetric]);

  const chartStacks = metric === "tokens" ? stacks : requestsStacks(stacks, data, view, win, now, isCompare);
  const ttftAvg = totals.requests ? totals.ttftSum / totals.requests : 0;

  return (
    <div>
      {/* 1 · overview — four cards, clean 2×2 on mobile, delta on every tab */}
      <Section icon="activity" title="Overview">
        <div className="grid grid-cols-2 md:grid-cols-4 gap-3">
          <StatCard label="Requests" value={totals.requests} fmt={fmtInt}
            sub={delta ? <Delta cur={delta.req.cur} prev={delta.req.prev} label={delta.label} /> : undefined} />
          <StatCard label="Tokens" value={totals.in + totals.out} fmt={fmtCompact}
            sub={delta ? <Delta cur={delta.tok.cur} prev={delta.tok.prev} label={delta.label} /> : <span>{fmtCompact(totals.cached)} cached</span>} />
          {fav ? (
            <StatCardText
              label="Top model"
              text={tailCode(fav.group) || fav.group || "—"}
              sub={<span>{fmtCompact(tok(fav))} · {fmtPct(tok(fav), modelTokensSum, 0)}</span>}
            />
          ) : (
            <StatCard label="Top model" value={0} fmt={() => "—"} />
          )}
          <StatCard
            label="Avg speed"
            value={totals.requests ? totals.latencySum / totals.requests : 0}
            fmt={fmtMs}
            sub={<span>ttft {fmtMs(ttftAvg)}</span>}
          />
        </div>
      </Section>

      {/* 2 · usage — smooth area over time, month compare stays bars */}
      <Section icon="trend" title="Usage" className="mt-8"
        right={
          <nav className="seg" aria-label="Metric">
            <button aria-pressed={metric === "tokens"} onClick={() => setMetric("tokens")}>Tokens</button>
            <button aria-pressed={metric === "requests"} onClick={() => setMetric("requests")}>Requests</button>
          </nav>
        }>
        <div className="bg-bg1 border border-line rounded-2xl p-4 md:p-5">
          {totals.requests === 0 ? (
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

      {/* 3 · speed — latency / ttft / throughput for the top models */}
      {speedLines.length > 0 && (
        <Section icon="gauge" title="Speed" className="mt-8"
          right={
            <nav className="seg" aria-label="Speed metric">
              {(["latency", "ttft", "tok/s"] as const).map((sm) => (
                <button key={sm} aria-pressed={speedMetric === sm} onClick={() => setSpeedMetric(sm)}>
                  {sm === "tok/s" ? "Tok/s" : sm === "ttft" ? "TTFT" : "Latency"}
                </button>
              ))}
            </nav>
          }>
          <div className="bg-bg1 border border-line rounded-2xl p-4 md:p-5">
            <LineChart groups={groups} lines={speedLines} height={170} valueFmt={speedFmt}
              ariaLabel={`${speedMetric} per model over the window`} />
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

      {/* 4-7 · models left, providers / quota / keys right */}
      <div className="grid gap-8 md:grid-cols-12 mt-8">
        <Section icon="layers" title="Models" className="md:col-span-7 min-w-0">
          <div className="bg-bg1 border border-line rounded-2xl px-4 md:px-5 py-2">
            {modelBoard.length === 0 ? (
              <Empty note="No traffic in this window" />
            ) : (
              modelBoard.map((r) => {
                const prov = modelProvider(r.group);
                return (
                  <RankRow
                    key={r.group}
                    color={providerColor(prov)}
                    title={
                      <span className="flex items-center gap-2 min-w-0">
                        <span className="tail" style={{ color: providerColor(prov), borderColor: `${providerColor(prov)}44` }}>
                          {tailCode(r.group)}
                        </span>
                        <span className="text-mid text-caption truncate">{r.group || "unknown"}</span>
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
                      <i key={r.group} style={{ width: `${(tok(r) / providerSum) * 100}%`, background: providerColor(r.group) }} />
                    ))}
                  </div>
                  {providerBoard.map((r) => (
                    <RankRow
                      key={r.group}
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

          <Section icon="gauge" title="Quota">
            <PoolWindows accounts={accounts} />
          </Section>

          <Section icon="users" title="Keys">
            <div className="bg-bg1 border border-line rounded-2xl px-4 md:px-5 py-2">
              {keyBoard.length === 0 ? (
                <Empty note="No traffic in this window" />
              ) : (
                <>
                  {keyBoard.slice(0, 7).map((r) => {
                    const sum = keyBoard.reduce((s, x) => s + tok(x), 0);
                    return (
                      <RankRow
                        key={r.group}
                        title={r.group}
                        value={fmtCompact(tok(r))}
                        share={sum ? tok(r) / sum : 0}
                        bar
                      />
                    );
                  })}
                  {keyBoard.length > 7 && (
                    <p className="font-mono text-tiny text-low py-3">+{keyBoard.length - 7} more</p>
                  )}
                </>
              )}
            </div>
          </Section>
        </div>
      </div>
    </div>
  );
}

/* ---------- quota (codex windows, live) ---------- */

function PoolWindows({ accounts }: { accounts: Account[] | null }) {
  if (!accounts) return null;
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
      {withLimits.map((a) => (
        <div key={a.id} className="bg-bg1 border border-line rounded-2xl p-4 md:p-5">
          <div className="flex items-center justify-between gap-3 mb-3">
            <span className="text-small text-hi truncate">{a.label}</span>
            <span className="font-mono text-tiny text-low shrink-0">{a.plan ?? a.provider}</span>
          </div>
          <div className="grid grid-cols-2 gap-3">
            {a.limits?.primary && (
              <Gauge
                label="5-hour"
                pct={a.limits.primary.percent_used}
                resets={a.limits.primary.resets_in_seconds}
                color={providerColor(a.provider)}
              />
            )}
            {a.limits?.secondary && (
              <Gauge
                label="Weekly"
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
      ? { word: "Near limit", color: "var(--color-err)" }
      : clamped >= 50
        ? { word: "Heating up", color: "var(--color-warn)" }
        : { word: "Healthy", color: "var(--color-ok)" };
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
          className="block h-full rounded-full transition-[width] duration-500"
          style={{ width: `${Math.max(clamped, 1.5)}%`, background: clamped >= 90 ? "var(--color-err)" : color }}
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

const tok = (r: WireRow) => r.input_tokens + r.output_tokens;
const toks = (t: { in: number; out: number }) => t.in + t.out;

/** Totals for the active period (this month only on the current view). */
function pickRowsForTotals(rows: WireRow[], view: ViewId, now: Date): WireRow[] {
  if (view !== "current") return rows;
  const boundary = firstOfMonth(now).toISOString().slice(0, 10);
  return rows.filter((r) => r.bucket >= boundary);
}

/** Bucket keys covering [from,to) at the window's resolution (UTC). */
function bucketKeys(win: Window): string[] {
  const keys: string[] = [];
  const step = win.bucket === "hour" ? 3600_000 : 86400_000;
  let t = win.bucket === "hour" ? win.from.getTime() : utcMidnight(win.from).getTime();
  const end = win.to.getTime();
  while (t <= end) {
    const d = new Date(t);
    keys.push(
      win.bucket === "hour" ? d.toISOString().slice(0, 13) : d.toISOString().slice(0, 10),
    );
    t += step;
  }
  return keys;
}

function weekKeyOf(dayBucket: string): string {
  const d = new Date(dayBucket.slice(0, 10) + "T00:00:00Z");
  return isoMonday(d).toISOString().slice(0, 10);
}

/** Stacks for a window with natural buckets (daily/custom). */
function buildStacks(
  rows: WireRow[],
  keys: string[],
  keyOf: (r: WireRow) => string,
): Stack[] {
  const byProv = new Map<string, Map<string, number>>();
  for (const r of rows) {
    const k = keyOf(r);
    const prov = r.group || "other";
    if (!byProv.has(prov)) byProv.set(prov, new Map());
    const m = byProv.get(prov)!;
    m.set(k, (m.get(k) ?? 0) + tok(r));
  }
  const ordered = [...byProv.entries()].sort(
    (a, b) =>
      providerOrder(a[0]) - providerOrder(b[0]) ||
      [...b[1].values()].reduce((s, v) => s + v, 0) - [...a[1].values()].reduce((s, v) => s + v, 0),
  );
  return ordered.map(([prov, m]) => ({
    key: prov,
    label: providerLabel(prov),
    color: providerColor(prov),
    values: keys.map((k) => m.get(k) ?? 0),
  }));
}

function requestsStacks(
  tokenStacks: Stack[],
  data: Loaded,
  view: ViewId,
  win: Window,
  now: Date,
  isCompare: boolean,
): Stack[] {
  void tokenStacks;
  if (isCompare) {
    const { days, current, previous } = splitCurrent(data.provider, now);
    const cur = reqsByDay(current);
    const prev = reqsByDay(previous);
    const curLabel = win.title.split(" vs ")[0];
    const prevLabel = win.title.split(" vs ")[1];
    return [
      { key: "cur", label: curLabel, color: "#eaf2f8", values: days.map((d) => cur.get(d) ?? 0) },
      { key: "prev", label: prevLabel, color: "#3c5262", values: days.map((d) => prev.get(d) ?? 0) },
    ];
  }
  if (view === "weekly" || view === "monthly") {
    const grouped = view === "weekly" ? groupByWeek(data.provider) : groupByMonth(data.provider);
    const keys = grouped.map((g) => g.key);
    return buildStacks(
      grouped.flatMap((g) => g.rows),
      keys,
      (r) => (view === "weekly" ? weekKeyOf(r.bucket) : r.bucket.slice(0, 7)),
    );
  }
  const keys = bucketKeys(win);
  return buildStacks(
    data.provider,
    keys,
    (r) => (win.bucket === "hour" ? r.bucket.slice(0, 13) : r.bucket.slice(0, 10)),
  );
}

function sumsByDay(rows: WireRow[]): Map<number, number> {
  const m = new Map<number, number>();
  for (const r of rows) {
    const day = new Date(r.bucket).getUTCDate();
    m.set(day, (m.get(day) ?? 0) + tok(r));
  }
  return m;
}

function reqsByDay(rows: WireRow[]): Map<number, number> {
  const m = new Map<number, number>();
  for (const r of rows) {
    const day = new Date(r.bucket).getUTCDate();
    m.set(day, (m.get(day) ?? 0) + r.requests);
  }
  return m;
}

function compareTotals(rows: WireRow[], now: Date): {
  cur: { requests: number; in: number; out: number };
  prev: { requests: number; in: number; out: number };
  prevLabel: string;
} | null {
  const { current, previous } = splitCurrent(rows, now);
  const c = sumRows(current.map(wireToAgg));
  const p = sumRows(previous.map(wireToAgg));
  const prevLabel = previous.length
    ? MONTHS_SHORT[Number(previous[0].bucket.slice(5, 7)) - 1] + " full"
    : "";
  return { cur: { requests: c.requests, in: c.in, out: c.out }, prev: { requests: p.requests, in: p.in, out: p.out }, prevLabel };
}

const MONTHS_SHORT = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

function Delta({ cur, prev, label }: { cur: number; prev: number; label: string }) {
  if (!prev) return <span>—</span>;
  const pct = ((cur - prev) / prev) * 100;
  // usage growth is not a "good" state — deltas stay ink, never green
  return (
    <span className="text-mid">
      {pct >= 0 ? "+" : ""}
      {pct.toFixed(0)}% {label}
    </span>
  );
}

function wireToAgg(r: WireRow): AggRow {
  return {
    bucket: r.bucket, group: r.group, requests: r.requests, errors: r.errors,
    input_tokens: r.input_tokens, output_tokens: r.output_tokens, cached_tokens: r.cached_tokens,
    latency_ms_sum: r.latency_ms_sum, ttft_ms_sum: r.ttft_ms_sum,
  };
}

/* model id -> provider, from the id alone (no fetch needed) */
function modelProvider(modelId: string): string {
  const id = modelId.toLowerCase();
  if (id.startsWith("gpt") || id.includes("codex")) return "codex";
  if (id.startsWith("glm")) return "zai";
  if (id.startsWith("grok")) return "grok";
  return "opencode-go";
}

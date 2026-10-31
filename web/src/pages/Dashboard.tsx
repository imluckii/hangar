import { useEffect, useMemo, useState } from "react";
import { motion } from "framer-motion";
import { ArrowUpRight, ChevronDown, LogOut, Pause, Play, Plus, RefreshCw } from "lucide-react";
import { Link } from "react-router-dom";
import { api, forceUnauthed } from "../api/client";
import type {
  Account,
  AccountState,
  LimitWindow,
  QuotaAccount,
  QuotaHistory,
  QuotaRange,
  RequestEvent,
  Summary,
} from "../api/types";
import { Page, RowsSkeleton, Skeleton, staggerContainer, staggerItem } from "../components/Page";
import { Panel } from "../components/Panel";
import { Ticker } from "../components/Ticker";
import { AreaChart } from "../components/charts/AreaChart";
import { SegmentedBar } from "../components/LimitBars";
import { StatusPill, ProviderDot } from "../components/Status";
import { IconButton } from "../components/Button";
import { Segmented } from "../components/Segmented";
import { fmtDayTime, fmtInt, fmtStamp, fmtTok, relTime } from "../lib/format";
import { useInterval, useNow } from "../lib/hooks";
import { cn } from "../lib/cn";

type FleetTab = "all" | "active" | "cooldown" | "error";
type ChartMode = "remaining" | "drain";

const TAB_LABEL: Record<FleetTab, string> = {
  all: "All",
  active: "Active",
  cooldown: "Cooldown",
  error: "Error",
};

function statusColor(status: number): string {
  if (status < 300) return "text-ok";
  if (status === 429) return "text-warn";
  return "text-err";
}

/** Window state resolved for one card: fresh capture first, persisted row
 * second (restarts), null before the account has ever served a request. */
interface CardWindow {
  primary: LimitWindow | null;
  secondary: LimitWindow | null;
  capturedAt: string;
}

function resolveCardWindow(a: Account, hist: QuotaAccount | undefined): CardWindow | null {
  if (a.limits && (a.limits.primary || a.limits.secondary)) {
    return {
      primary: a.limits.primary,
      secondary: a.limits.secondary,
      capturedAt: a.limits.capturedAt,
    };
  }
  if (!hist) return null;
  return {
    primary:
      hist.primaryUsed >= 0
        ? { percentUsed: hist.primaryUsed, windowSeconds: 0, resetsInSeconds: hist.primaryResetsS }
        : null,
    secondary:
      hist.secondaryUsed >= 0
        ? {
            percentUsed: hist.secondaryUsed,
            windowSeconds: 0,
            resetsInSeconds: hist.secondaryResetsS,
          }
        : null,
    capturedAt: hist.t,
  };
}

/** "in 3h 12m · 10/31, 21:58" / "No reset pending" / honest when stale. */
function resetLine(w: LimitWindow | null, capturedAt: string, now: number): string {
  if (!w || w.resetsInSeconds <= 0) return "No reset pending";
  const at = new Date(capturedAt).getTime() + w.resetsInSeconds * 1000;
  if (!Number.isFinite(at)) return "No reset pending";
  if (at <= now) return "window rolled · updates on next request";
  return `${relTime(new Date(at).toISOString(), now)} · ${fmtStamp(at)}`;
}

function QuotaAccountCard({
  a,
  hist,
  now,
  busy,
  onToggle,
}: {
  a: Account;
  hist: QuotaAccount | undefined;
  now: number;
  busy: boolean;
  onToggle: (a: Account) => void;
}) {
  const win = resolveCardWindow(a, hist);
  const remaining = win?.primary != null ? 100 - win.primary.percentUsed : null;
  const weeklyRemaining = win?.secondary != null ? 100 - win.secondary.percentUsed : null;

  return (
    <article className="flex flex-col rounded-lg border border-line bg-bg1 p-4">
      <div className="flex items-start justify-between gap-2">
        <span className="flex min-w-0 items-center gap-2">
          <ProviderDot provider={a.provider} />
          <span className="truncate text-[13.5px] text-hi" title={a.id}>
            {a.label}
          </span>
          {a.plan && (
            <span className="shrink-0 rounded border border-line px-1 py-px text-[10px] text-mid">
              {a.plan}
            </span>
          )}
        </span>
        <span className="flex shrink-0 items-center gap-1.5">
          <StatusPill status={a.state} />
          {a.state === "cooldown" && a.cooldownUntil && (
            <span className="tnum font-mono text-[10.5px] text-warn">
              {relTime(a.cooldownUntil, now).replace(/^in /, "")}
            </span>
          )}
        </span>
      </div>

      {win === null || (win.primary === null && win.secondary === null) ? (
        <div className="mt-3 flex-1 rounded-md border border-line bg-bg0 px-3 py-3">
          <p className="text-[12.5px] text-mid">Not loaded yet</p>
          <p className="mt-1 text-[11.5px] leading-relaxed text-low">
            The first request this account serves reports its windows — quota data updates on next
            request, never by probing.
          </p>
        </div>
      ) : (
        <div className="mt-3 flex items-start gap-4">
          {win.primary && remaining != null && (
            <div className="w-16 shrink-0 text-right">
              <p
                className="tnum font-mono text-[30px] leading-8 font-semibold text-hi"
                title={`${remaining.toFixed(1)}% of the 5h window left`}
              >
                {Math.round(Math.max(remaining, 0))}
                <span className="text-[15px] text-mid">%</span>
              </p>
              <p className="mt-0.5 text-[10px] text-low">5h left</p>
            </div>
          )}
          <div className="min-w-0 flex-1">
            <div className="flex items-baseline justify-between gap-3">
              <span className="text-[11px] text-low">5h window</span>
              <span className="tnum font-mono text-[10.5px] text-low">
                {win.primary ? `${Math.round(win.primary.percentUsed)}% used` : "not reported"}
              </span>
            </div>
            <div className="mt-1.5">
              <SegmentedBar used={win.primary?.percentUsed ?? 0} label="5h window fill" />
            </div>
            <p className="tnum mt-1.5 font-mono text-[10.5px] text-low">
              {resetLine(win.primary, win.capturedAt, now)}
            </p>

            {win.secondary && (
              <div className="mt-2.5">
                <div className="flex items-baseline justify-between gap-3">
                  <span className="text-[11px] text-low">Weekly</span>
                  <span className="tnum font-mono text-[10.5px] text-low">
                    {weeklyRemaining != null ? `${Math.round(weeklyRemaining)}% left` : ""}
                  </span>
                </div>
                <div className="mt-1">
                  <SegmentedBar
                    used={win.secondary.percentUsed}
                    segments={10}
                    height={3}
                    label="Weekly window fill"
                  />
                </div>
                <p className="tnum mt-1 font-mono text-[10.5px] text-low">
                  {resetLine(win.secondary, win.capturedAt, now)}
                </p>
              </div>
            )}
          </div>
        </div>
      )}

      <div className="mt-3 flex items-center justify-between gap-2 border-t border-line pt-2.5">
        <p className="tnum truncate font-mono text-[10.5px] text-low">
          {a.lastSeenAt ? `seen ${relTime(a.lastSeenAt, now).replace(/ ago$/, "")} ago` : "never seen"}
          {" · "}
          {fmtInt(a.requests24h)} req 24h
        </p>
        <IconButton
          label={a.state === "paused" ? `Enable ${a.label}` : `Pause ${a.label}`}
          className="hit size-8 shrink-0"
          disabled={busy}
          onClick={() => onToggle(a)}
        >
          {a.state === "paused" ? <Play size={13} /> : <Pause size={13} />}
        </IconButton>
      </div>
    </article>
  );
}

export default function DashboardPage() {
  const [summary, setSummary] = useState<Summary | null>(null);
  const [accounts, setAccounts] = useState<Account[] | null>(null);
  const [recent, setRecent] = useState<RequestEvent[] | null>(null);
  const [quota, setQuota] = useState<QuotaHistory | null>(null);
  const [range, setRange] = useState<QuotaRange>("24h");
  const [tab, setTab] = useState<FleetTab>("all");
  const [chartMode, setChartMode] = useState<ChartMode>("remaining");
  const [heroOpen, setHeroOpen] = useState(true);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [spinning, setSpinning] = useState(false);
  const now = useNow(15_000);

  const loadQuota = (r: QuotaRange) => {
    api.quotaHistory(r).then(setQuota).catch(() => {});
  };

  const refresh = () => {
    api.summary().then(setSummary).catch(() => {});
    api.accounts.list().then(setAccounts).catch(() => {});
    api.events.recent(7).then(setRecent).catch(() => {});
    loadQuota(range);
  };

  // The icon cluster's refresh: same fetches, with the spinner honestly
  // tracking the round-trip (the 10s poll stays quiet).
  const refreshNow = () => {
    setSpinning(true);
    Promise.allSettled([
      api.summary().then(setSummary),
      api.accounts.list().then(setAccounts),
      api.events.recent(7).then(setRecent),
      api.quotaHistory(range).then(setQuota),
    ]).finally(() => setSpinning(false));
  };

  useEffect(() => {
    refresh();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  useInterval(refresh, 10_000);
  // Range switches reload history immediately; the 10s poll reuses range.
  useEffect(() => {
    loadQuota(range);
  }, [range]);

  const signOut = async () => {
    try {
      await api.auth.logout();
    } finally {
      forceUnauthed();
    }
  };

  const counts = useMemo(() => {
    const c: Record<FleetTab, number> = { all: 0, active: 0, cooldown: 0, error: 0 };
    for (const a of accounts ?? []) {
      c.all++;
      if (a.state === "active") c.active++;
      else if (a.state === "cooldown") c.cooldown++;
      else if (a.state === "error") c.error++;
    }
    return c;
  }, [accounts]);

  const visible = useMemo(() => {
    const list = accounts ?? [];
    if (tab === "all") return list;
    return list.filter((a) => a.state === (tab as AccountState));
  }, [accounts, tab]);

  const histById = useMemo(
    () => new Map((quota?.accounts ?? []).map((a) => [a.accountId, a])),
    [quota],
  );

  const remainingSeries = useMemo(
    () => (quota?.series ?? []).map((p) => ({ t: p.t, v: p.remainingPct })),
    [quota],
  );
  const drainSeries = useMemo(
    () =>
      (quota?.series ?? [])
        .filter((p) => p.drainPerHour != null)
        .map((p) => ({ t: p.t, v: p.drainPerHour as number })),
    [quota],
  );
  const peakDrain = drainSeries.length ? Math.max(...drainSeries.map((p) => p.v)) : null;

  const togglePause = async (a: Account) => {
    setBusyId(a.id);
    try {
      if (a.state === "paused") {
        await api.accounts.resume(a.id);
      } else {
        await api.accounts.pause(a.id);
      }
      api.accounts.list().then(setAccounts).catch(() => {});
    } catch {
      /* the fleet row reflects the failed state on next poll */
    } finally {
      setBusyId(null);
    }
  };

  if (!summary || !accounts) {
    return (
      <div className="flex flex-col gap-4">
        <Skeleton className="h-10 w-56" />
        <Skeleton className="h-28 w-full" />
        <Skeleton className="h-64 w-full" />
        <RowsSkeleton rows={3} />
      </div>
    );
  }

  const pooled = quota?.pooled;
  const pooledWeekly = quota?.pooledWeekly;
  const hasPooled = !!pooled && pooled.accounts > 0;
  const drain = pooled?.drainPerHour ?? 0;

  const cooling = accounts.filter((a) => a.state === "cooldown");
  const allCooling =
    counts.all > 0 && counts.active === 0 && cooling.length === counts.all;

  const labels = new Map(accounts.map((a) => [a.id, a.label]));
  const today = summary.today;

  return (
    <Page>
      {/* Header row: heavy title, fleet status line, action cluster. */}
      <header className="mb-4 flex flex-wrap items-end justify-between gap-x-4 gap-y-3 sm:mb-5">
        <div className="min-w-0">
          <h1 className="text-[24px] leading-8 font-semibold tracking-tight text-hi sm:text-[26px] sm:leading-9">
            Dashboard
          </h1>
          <p className="mt-1 text-[13px] text-mid">
            <span className="tnum font-mono">{counts.all}</span> accounts ·{" "}
            <span className="tnum font-mono font-medium text-ok">{counts.active}</span> active
            {counts.all > 0 && counts.active === 0 ? " — pool idle" : ""}
          </p>
        </div>
        <div className="flex items-center gap-1.5 sm:gap-2">
          <IconButton
            label="Refresh panel data"
            className="hit h-11 w-11 sm:h-9 sm:w-9"
            onClick={refreshNow}
          >
            <RefreshCw size={15} className={cn(spinning && "animate-spin")} />
          </IconButton>
          <IconButton
            label="Sign out"
            className="hit h-11 w-11 sm:h-9 sm:w-9"
            onClick={() => void signOut()}
          >
            <LogOut size={15} />
          </IconButton>
          <Link
            to="/accounts"
            className="hit inline-flex h-11 items-center gap-1.5 rounded-full border border-transparent bg-accent px-4 text-[13px] font-medium text-[#1d1503] transition-colors hover:bg-accent-hi sm:h-9"
          >
            <Plus size={14} strokeWidth={2.25} />
            Add account
          </Link>
        </div>
      </header>

      {/* Attention strip, only when the whole pool is cooling. */}
      {allCooling && (
        <div className="mb-4 rounded-lg border border-warn/30 bg-warn/5 px-4 py-2.5 text-[13px] text-warn">
          All accounts are cooling. Next window opens{" "}
          {relTime(
            cooling
              .map((a) => a.cooldownUntil)
              .filter((t): t is string => !!t)
              .sort()[0],
            now,
          )}
          .
        </div>
      )}

      {/* Filter tabs with counts (Theo-style underline). */}
      <div className="mb-4 flex gap-1 overflow-x-auto" role="tablist" aria-label="Filter accounts">
        {(Object.keys(TAB_LABEL) as FleetTab[]).map((t) => (
          <button
            key={t}
            role="tab"
            aria-selected={tab === t}
            onClick={() => setTab(t)}
            className={cn(
              "hit relative min-h-11 shrink-0 cursor-pointer px-3 pb-2.5 pt-2 text-[13px] transition-colors",
              tab === t ? "text-hi" : "text-mid hover:text-hi",
            )}
          >
            {TAB_LABEL[t]}{" "}
            <span className={cn("tnum font-mono text-[11.5px]", tab === t ? "text-mid" : "text-low")}>
              {counts[t]}
            </span>
            {tab === t && (
              <motion.span
                layoutId="fleet-tab-underline"
                className="absolute inset-x-2 bottom-0 h-[2px] rounded-full bg-accent"
                transition={{ type: "spring", stiffness: 500, damping: 40 }}
              />
            )}
          </button>
        ))}
      </div>

      {/* Hero: the page's anchor. Collapsible like the reference console. */}
      <section className="rounded-lg border border-line bg-bg1">
        <button
          type="button"
          onClick={() => setHeroOpen((v) => !v)}
          aria-expanded={heroOpen}
          className="hit flex w-full cursor-pointer items-center justify-between gap-3 px-4 py-3.5 text-left sm:px-5"
        >
          <span className="min-w-0">
            <span className="block text-[11.5px] tracking-wide text-low uppercase">
              Pooled remaining · 5h windows
            </span>
            {heroOpen ? (
              hasPooled ? (
                <span className="mt-1 flex items-baseline gap-2.5">
                  <span className="tnum font-mono text-[44px] leading-[1.05] font-semibold tracking-tight text-hi sm:text-[48px]">
                    {Math.round(pooled!.remainingPct)}%
                  </span>
                  <span className="tnum font-mono text-[17px] text-low">
                    / {Math.round(pooled!.totalPct)}%
                  </span>
                </span>
              ) : (
                <span className="mt-1 block text-[13px] text-low">
                  No window data yet — updates on the next proxied request.
                </span>
              )
            ) : (
              <span className="tnum mt-1 block font-mono text-[15px] text-mid">
                {hasPooled
                  ? `${Math.round(pooled!.remainingPct)}% / ${Math.round(pooled!.totalPct)}%`
                  : "no data yet"}
              </span>
            )}
          </span>
          <ChevronDown
            size={16}
            className={cn(
              "shrink-0 text-low transition-transform duration-200",
              heroOpen ? "" : "-rotate-90",
            )}
          />
        </button>

        {heroOpen && (
          <div className="border-t border-line px-4 py-3 sm:px-5">
            <p className="text-[13px] text-mid">
              {hasPooled && drain > 0.05 && (
                <>
                  ~<span className="tnum font-mono text-hi">{drain.toFixed(1)}</span>% per hour
                </>
              )}
              {hasPooled && drain < -0.05 && (
                <>
                  refilling ~<span className="tnum font-mono text-hi">{Math.abs(drain).toFixed(1)}</span>% per hour
                </>
              )}
              {hasPooled && Math.abs(drain) <= 0.05 && (
                <>no drain recorded in this window</>
              )}
              {pooledWeekly && pooledWeekly.accounts > 0 && (
                <>
                  {" · "}
                  weekly{" "}
                  <span className="tnum font-mono text-hi">
                    {Math.round(pooledWeekly.remainingPct)}%
                  </span>
                  <span className="tnum font-mono text-low">
                    {" "}
                    / {Math.round(pooledWeekly.totalPct)}%
                  </span>
                </>
              )}
            </p>
            <p className="mt-1 text-[11.5px] text-low">
              {hasPooled ? (
                <>
                  <span className="tnum">{pooled!.accounts}</span> of {counts.all} accounts
                  reporting · quota windows update on next request
                </>
              ) : (
                <>windows come from real traffic headers — nothing probes upstream</>
              )}
            </p>
          </div>
        )}
      </section>

      {/* Drain chart: remaining over time, or the %/h slope. */}
      <section className="mt-4 rounded-lg border border-line bg-bg1">
        <header className="flex min-h-12 flex-wrap items-center justify-between gap-x-4 gap-y-2 px-4 py-2 sm:px-5">
          <Segmented<ChartMode>
            size="sm"
            value={chartMode}
            onChange={setChartMode}
            options={[
              { value: "remaining", label: "Remaining quota" },
              { value: "drain", label: "Drain rate" },
            ]}
          />
          <Segmented<QuotaRange>
            size="sm"
            value={range}
            onChange={setRange}
            options={[
              { value: "6h", label: "6h" },
              { value: "24h", label: "24h" },
              { value: "7d", label: "7d" },
            ]}
          />
        </header>
        <div className="px-4 pb-2 sm:px-5">
          {quota === null ? (
            <Skeleton className="h-52 w-full" />
          ) : chartMode === "remaining" ? (
            remainingSeries.length > 0 ? (
              <AreaChart
                points={remainingSeries}
                height={216}
                formatValue={(n) => `${Math.round(n)}%`}
                renderTip={(p) => (
                  <span className="tnum font-mono text-[11px] text-hi">
                    {fmtDayTime(p.t)} · {Math.round(p.v)}% remaining
                  </span>
                )}
              />
            ) : (
              <p className="flex h-52 items-center justify-center px-6 text-center text-[12.5px] text-low">
                No history in this window yet — the first proxied request starts the line.
              </p>
            )
          ) : drainSeries.length > 1 ? (
            <AreaChart
              points={drainSeries}
              height={216}
              formatValue={(n) => `${n.toFixed(1)}%/h`}
              renderTip={(p) => (
                <span className="tnum font-mono text-[11px] text-hi">
                  {fmtDayTime(p.t)} · {p.v.toFixed(1)}% per hour
                </span>
              )}
            />
          ) : (
            <p className="flex h-52 items-center justify-center px-6 text-center text-[12.5px] text-low">
              No drain recorded yet — it appears once quota moves between two points.
            </p>
          )}
        </div>
        <p className="border-t border-line px-4 py-2.5 text-[11.5px] text-low sm:px-5">
          {peakDrain != null && peakDrain > 0 ? (
            <>
              Peak drain <span className="tnum font-mono text-mid">{peakDrain.toFixed(1)}% per hour</span>
              {" · "}
            </>
          ) : null}
          All accounts · Gaps mean missing history
        </p>
      </section>

      {/* Account cards. */}
      {accounts.length === 0 ? (
        <p className="mt-4 rounded-lg border border-line bg-bg1 px-4 py-10 text-center text-[12.5px] text-low">
          No accounts parked yet — add one from the Accounts page.
        </p>
      ) : visible.length === 0 ? (
        <p className="mt-4 rounded-lg border border-line bg-bg1 px-4 py-10 text-center text-[12.5px] text-low">
          No accounts in this state.
        </p>
      ) : (
        <motion.div
          variants={staggerContainer}
          initial="hidden"
          animate="show"
          className="mt-4 grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-3"
        >
          {visible.map((a) => (
            <motion.div key={a.id} variants={staggerItem}>
              <QuotaAccountCard
                a={a}
                hist={histById.get(a.id)}
                now={now}
                busy={busyId === a.id}
                onToggle={(acc) => void togglePause(acc)}
              />
            </motion.div>
          ))}
        </motion.div>
      )}

      {/* Traffic: page two of the same scroll. The live feed owns deep traffic. */}
      <div className="mt-6 grid grid-cols-1 gap-4 xl:grid-cols-5">
        <Panel
          title="Requests, last hour"
          className="xl:col-span-3"
          right={
            <div className="flex items-center gap-3 text-[11.5px] text-mid sm:gap-4">
              <span className="flex items-center gap-1.5">
                <span className="size-1.5 rounded-full bg-accent" />
                per minute
              </span>
              <span className="flex items-center gap-1.5">
                <span className="size-1.5 rounded-full bg-err" />
                errors
              </span>
            </div>
          }
        >
          <AreaChart
            points={summary.rpmSeries.map((pt) => ({ t: pt.t, v: pt.requests }))}
            secondary={summary.rpmSeries.map((pt) => ({ t: pt.t, v: pt.errors }))}
            primaryLabel="rpm"
            secondaryLabel="errors"
            formatValue={(n) => fmtInt(n)}
          />
          <p className="mt-3 flex flex-wrap items-baseline gap-x-4 gap-y-1 text-[11.5px] text-low">
            <span className="tnum font-mono">
              <span className="text-hi">{fmtInt(today?.requests ?? 0)}</span> today
            </span>
            <span className="tnum font-mono">
              <span className="text-hi">{fmtTok((today?.tokensIn ?? 0) + (today?.tokensOut ?? 0))}</span> tokens
            </span>
            <span className="tnum font-mono">
              <Ticker value={(summary.window5m?.errorRate ?? 0) * 100} format={(n) => `${n.toFixed(1)}%`} /> errors 5m
            </span>
          </p>
        </Panel>

        <Panel
          title="Latest requests"
          className="xl:col-span-2"
          bodyClassName="p-0"
          right={
            <Link
              to="/feed"
              className="hit inline-flex h-11 items-center gap-1 text-[12px] text-mid transition-colors hover:text-accent"
            >
              Live feed <ArrowUpRight size={12} />
            </Link>
          }
        >
          {recent === null ? (
            <div className="p-4 sm:p-5">
              <Skeleton className="h-32 w-full" />
            </div>
          ) : recent.length === 0 ? (
            <p className="px-4 py-8 text-center text-[12.5px] text-low sm:px-5">
              No requests yet — the feed lights up on the first proxied call.
            </p>
          ) : (
            <ul className="divide-y divide-line font-mono text-[11.5px]">
              {recent
                .slice(-7)
                .reverse()
                .map((e) => (
                  <li key={e.id} className="flex items-center gap-3 px-4 py-[9px] sm:px-5">
                    <span className={cn("tnum w-7 shrink-0", statusColor(e.status))}>
                      {e.status}
                    </span>
                    <span className="min-w-0 flex-1 truncate text-mid" title={e.model}>
                      {e.model}
                    </span>
                    <span
                      className="hidden w-20 shrink-0 truncate text-low sm:inline-block"
                      title={e.accountId}
                    >
                      {labels.get(e.accountId) ?? e.accountId}
                    </span>
                    <span className="tnum w-12 shrink-0 text-right text-low">
                      {e.status < 400 ? fmtTok(e.tokensOut) : "—"}
                    </span>
                    <span
                      className="tnum w-14 shrink-0 whitespace-nowrap text-right text-low"
                      title={new Date(e.ts).toLocaleString()}
                    >
                      {relTime(e.ts, now).replace(/ ago$/, "")}
                    </span>
                  </li>
                ))}
            </ul>
          )}
        </Panel>
      </div>
    </Page>
  );
}

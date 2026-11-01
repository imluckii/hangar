import { useEffect, useMemo, useState } from "react";
import { Pause, Play, RefreshCw } from "lucide-react";
import { api } from "../api/client";
import type {
  Account,
  AccountState,
  LimitWindow,
  QuotaAccount,
  QuotaHistory,
  QuotaRange,
  Summary,
} from "../api/types";
import { Page, RowsSkeleton, Skeleton } from "../components/Page";
import { AreaChart } from "../components/charts/AreaChart";
import { SegmentedBar, usedTone } from "../components/LimitBars";
import { StatusPill, ProviderDot } from "../components/Status";
import { IconButton } from "../components/Button";
import { Segmented } from "../components/Segmented";
import { fmtDayTime, fmtRate, relTime } from "../lib/format";
import { useInterval, useNow } from "../lib/hooks";
import { cn } from "../lib/cn";

type FleetTab = "all" | "active" | "cooldown" | "error";

const TAB_LABEL: Record<FleetTab, string> = {
  all: "All",
  active: "Active",
  cooldown: "Cooldown",
  error: "Error",
};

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

/** "resets in 3h 12m" / "resets 21:58" for long targets / honest when stale. */
function resetLine(w: LimitWindow | null, capturedAt: string, now: number): string {
  if (!w || w.resetsInSeconds <= 0) return "No reset pending";
  const at = new Date(capturedAt).getTime() + w.resetsInSeconds * 1000;
  if (!Number.isFinite(at)) return "No reset pending";
  if (at <= now) return "window rolled · updates on next request";
  return `resets ${relTime(new Date(at).toISOString(), now)}`;
}

/**
 * The hero: both quota clocks as equal citizens. One block per window —
 * percent remaining, a thin threshold-colored bar, reset in human words.
 * Pooled reset = the soonest reset among reporting accounts.
 */
function WindowBlock({
  name,
  remaining,
  resetsIn,
  drain,
}: {
  name: string;
  remaining: number | null;
  resetsIn: string | null;
  drain?: number;
}) {
  const used = remaining == null ? null : 100 - remaining;
  return (
    <div className="min-w-0 flex-1 px-4 py-3.5 sm:px-5">
      <p className="text-caption text-mid">{name}</p>
      {remaining == null ? (
        <p className="mt-2 text-small text-low">no data yet</p>
      ) : (
        <>
          <p
            className="tnum mt-1 font-mono text-display leading-9 font-semibold tracking-tight text-hi"
            title={`${remaining.toFixed(1)}% of the ${name.toLowerCase()} left`}
          >
            {Math.round(Math.max(remaining, 0))}
            <span className="text-lead text-mid">%</span>
            <span className="ml-2 align-middle text-small font-normal text-low">left</span>
          </p>
          <div
            role="progressbar"
            aria-label={`${name} fill`}
            aria-valuenow={Math.round(used ?? 0)}
            aria-valuemin={0}
            aria-valuemax={100}
            className="mt-1 h-[3px] overflow-hidden rounded-full bg-bg3"
          >
            <div
              className="h-full rounded-full"
              style={{ width: `${Math.min(Math.max(used ?? 0, 0), 100)}%`, background: usedTone(used ?? 0) }}
            />
          </div>
          <p className="tnum mt-1.5 font-mono text-fine text-low">
            {resetsIn ?? ""}
            {drain != null && drain > 0.05 && <> · {fmtRate(drain)}%/h drain</>}
          </p>
        </>
      )}
    </div>
  );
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
          <span className="truncate text-small text-hi" title={a.id}>
            {a.label}
          </span>
          {a.plan && (
            <span className="shrink-0 rounded-md border border-line px-1 py-px text-micro text-mid">
              {a.plan}
            </span>
          )}
        </span>
        <span className="flex shrink-0 items-center gap-1.5">
          <StatusPill status={a.state} />
          {a.state === "cooldown" && a.cooldownUntil && (
            <span className="tnum font-mono text-fine text-warn">
              {relTime(a.cooldownUntil, now).replace(/^in /, "")}
            </span>
          )}
          <IconButton
            label={
              a.state === "paused"
                ? `Resume ${a.label} — routes requests to it again`
                : `Pause ${a.label} — stops routing to it until you resume`
            }
            className="hit size-8 shrink-0"
            disabled={busy}
            onClick={() => onToggle(a)}
          >
            {a.state === "paused" ? <Play size={13} /> : <Pause size={13} />}
          </IconButton>
        </span>
      </div>

      {win === null || (win.primary === null && win.secondary === null) ? (
        <div className="mt-3 flex-1 rounded-md border border-line bg-bg0 px-3 py-3">
          <p className="text-caption text-mid">No window data yet</p>
          <p className="mt-1 text-fine leading-relaxed text-low">
            The first request this account serves reports its windows.
          </p>
        </div>
      ) : (
        <div className="mt-3 flex items-start gap-4">
          {win.primary && remaining != null && (
            <div className="w-16 shrink-0 text-right">
              <p
                className="tnum font-mono text-display leading-8 font-semibold text-hi"
                title={`${remaining.toFixed(1)}% of the 5h window left`}
              >
                {Math.round(Math.max(remaining, 0))}
                <span className="text-lead text-mid">%</span>
              </p>
              <p className="mt-0.5 text-micro text-low">5h left</p>
            </div>
          )}
          <div className="min-w-0 flex-1">
            <div className="mt-1.5">
              <SegmentedBar used={win.primary?.percentUsed ?? 0} label="5h window fill" />
            </div>
            <p className="tnum mt-1.5 font-mono text-fine text-low">
              {resetLine(win.primary, win.capturedAt, now)}
            </p>

            {win.secondary && (
              <div className="mt-2.5">
                <div className="flex items-baseline justify-between gap-3">
                  <span className="text-fine text-low">Weekly</span>
                  <span className="tnum font-mono text-fine text-low">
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
                <p className="tnum mt-1 font-mono text-fine text-low">
                  {resetLine(win.secondary, win.capturedAt, now)}
                </p>
              </div>
            )}
          </div>
        </div>
      )}
    </article>
  );
}

export default function DashboardPage() {
  const [summary, setSummary] = useState<Summary | null>(null);
  const [accounts, setAccounts] = useState<Account[] | null>(null);
  const [quota, setQuota] = useState<QuotaHistory | null>(null);
  const [range, setRange] = useState<QuotaRange>("24h");
  const [tab, setTab] = useState<FleetTab>("all");
  const [busyId, setBusyId] = useState<string | null>(null);
  const [spinning, setSpinning] = useState(false);
  const now = useNow(15_000);

  const loadQuota = (r: QuotaRange) => {
    api.quotaHistory(r).then(setQuota).catch(() => {});
  };

  const refresh = () => {
    api.summary().then(setSummary).catch(() => {});
    api.accounts.list().then(setAccounts).catch(() => {});
    loadQuota(range);
  };

  // The icon cluster's refresh: same fetches, with the spinner honestly
  // tracking the round-trip (the 10s poll stays quiet).
  const refreshNow = () => {
    setSpinning(true);
    Promise.allSettled([
      api.summary().then(setSummary),
      api.accounts.list().then(setAccounts),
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
  const hasWeekly = !!pooledWeekly && pooledWeekly.accounts > 0;
  const drain = pooled?.drainPerHour ?? 0;

  const cooling = accounts.filter((a) => a.state === "cooldown");
  const allCooling =
    counts.all > 0 && counts.active === 0 && cooling.length === counts.all;

  // Pooled reset = soonest future reset among reporting accounts. Stale
  // captures (reset already passed, waiting for the next request to refresh)
  // don't count — another account's live window is the honest answer.
  const pooledReset = (kind: "primary" | "secondary"): string | null => {
    let best: number | null = null;
    let reporting = false;
    for (const a of accounts) {
      const win = resolveCardWindow(a, histById.get(a.id));
      const w = win?.[kind];
      if (!win || !w || w.resetsInSeconds <= 0) continue;
      reporting = true;
      const at = new Date(win.capturedAt).getTime();
      if (!Number.isFinite(at)) continue;
      const target = at + w.resetsInSeconds * 1000;
      if (target > now && (best === null || target < best)) best = target;
    }
    if (best !== null) return `resets ${relTime(new Date(best).toISOString(), now)}`;
    return reporting ? "window rolled" : null;
  };

  return (
    <Page>
      {/* Header: page purpose + the one quiet control. */}
      <header className="mb-4 flex flex-wrap items-end justify-between gap-x-4 gap-y-3 sm:mb-5">
        <div className="min-w-0">
          <h1 className="text-title leading-8 font-semibold tracking-tight text-hi">Dashboard</h1>
          <p className="mt-1 text-small text-mid">
            The two quota clocks, pooled across the fleet — and which accounts can serve.
          </p>
        </div>
        <IconButton
          label="Refresh panel data"
          className="hit size-11 sm:size-9"
          onClick={refreshNow}
        >
          <RefreshCw size={15} className={cn(spinning && "animate-spin")} />
        </IconButton>
      </header>

      {/* Attention strip, only when the whole pool is cooling. */}
      {allCooling && (
        <div className="mb-4 rounded-lg border border-warn/30 bg-warn/5 px-4 py-2.5 text-small text-warn">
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

      {/* Filter tabs: only worth their row once a glance can't cover the
          fleet — below three accounts the cards already show every state. */}
      {counts.all >= 3 && (
        <div className="mb-4 flex gap-1 overflow-x-auto" aria-label="Filter accounts">
          {(Object.keys(TAB_LABEL) as FleetTab[]).map((t) => (
            <button
              key={t}
              aria-pressed={tab === t}
              onClick={() => setTab(t)}
              className={cn(
                "hit relative min-h-11 shrink-0 cursor-pointer px-3 pb-2.5 pt-2 text-small transition-colors",
                tab === t ? "text-hi" : "text-mid hover:text-hi",
              )}
            >
              {TAB_LABEL[t]}{" "}
              <span className={cn("tnum font-mono text-fine", tab === t ? "text-mid" : "text-low")}>
                {counts[t]}
              </span>
              {tab === t && (
                <span className="absolute inset-x-2 bottom-0 h-[2px] rounded-full bg-accent" />
              )}
            </button>
          ))}
        </div>
      )}

      {/* Hero: both windows, equal weight. The page's one emphasis. */}
      <section className="flex rounded-lg border border-line bg-bg1" aria-label="Pooled quota">
        <WindowBlock
          name="5-hour window"
          remaining={hasPooled ? pooled!.remainingPct : null}
          resetsIn={hasPooled ? pooledReset("primary") : null}
          drain={hasPooled ? drain : undefined}
        />
        <div className="my-3.5 w-px shrink-0 bg-line" aria-hidden />
        <WindowBlock
          name="Weekly window"
          remaining={hasWeekly ? pooledWeekly!.remainingPct : null}
          resetsIn={hasWeekly ? pooledReset("secondary") : null}
        />
      </section>
      {!hasPooled && (
        <p className="mt-2 text-small text-low">
          Windows come from real traffic headers — the next proxied request starts the numbers.
        </p>
      )}

      {/* Drain chart: pooled remaining over the chosen range. */}
      <section className="mt-4 rounded-lg border border-line bg-bg1">
        <header className="flex min-h-12 items-center justify-between gap-x-4 gap-y-2 px-4 py-2 sm:px-5">
          <h2 className="text-small font-medium text-hi">Remaining quota</h2>
          <Segmented<QuotaRange>
            size="sm"
            ariaLabel="Chart time range"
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
          ) : remainingSeries.length > 0 ? (
            <AreaChart
              points={remainingSeries}
              height={216}
              label="Pooled quota remaining over the selected range, in percent"
              formatValue={(n) => `${Math.round(n)}%`}
              renderTip={(p) => (
                <span className="tnum font-mono text-fine text-hi">
                  {fmtDayTime(p.t)} · {Math.round(p.v)}% remaining
                </span>
              )}
            />
          ) : (
            <p className="flex h-36 items-center justify-center px-6 text-center text-small text-low sm:h-52">
              No history in this window yet — the first proxied request starts the line.
            </p>
          )}
        </div>
      </section>

      {/* Account cards: one per account, hero number each. */}
      {accounts.length === 0 ? (
        <p className="mt-4 rounded-lg border border-line bg-bg1 px-4 py-10 text-center text-small text-low">
          No accounts yet — add one on the <span className="text-mid">Accounts</span> page.
        </p>
      ) : visible.length === 0 ? (
        <p className="mt-4 rounded-lg border border-line bg-bg1 px-4 py-10 text-center text-small text-low">
          Nothing is in this state right now — switch to All to see every account.
        </p>
      ) : (
        <div className="mt-4 grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-3">
          {visible.map((a) => (
            <QuotaAccountCard
              key={a.id}
              a={a}
              hist={histById.get(a.id)}
              now={now}
              busy={busyId === a.id}
              onToggle={(acc) => void togglePause(acc)}
            />
          ))}
        </div>
      )}
    </Page>
  );
}

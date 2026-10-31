import { useEffect, useMemo, useState } from "react";
import { ChevronDown, Pause, Play, Plus, RefreshCw } from "lucide-react";
import { Link } from "react-router-dom";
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
import { SegmentedBar } from "../components/LimitBars";
import { StatusPill, ProviderDot } from "../components/Status";
import { IconButton } from "../components/Button";
import { Segmented } from "../components/Segmented";
import { fmtDayTime, fmtRate, fmtStamp, plural, relTime } from "../lib/format";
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

/** "resets in 3h 12m (10/31, 21:58)" / "No reset pending" / honest when stale. */
function resetLine(w: LimitWindow | null, capturedAt: string, now: number): string {
  if (!w || w.resetsInSeconds <= 0) return "No reset pending";
  const at = new Date(capturedAt).getTime() + w.resetsInSeconds * 1000;
  if (!Number.isFinite(at)) return "No reset pending";
  if (at <= now) return "window rolled · updates on next request";
  return `resets ${relTime(new Date(at).toISOString(), now)} · ${fmtStamp(at)}`;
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
          <p className="text-caption text-mid">Not loaded yet</p>
          <p className="mt-1 text-fine leading-relaxed text-low">
            The first request this account serves reports its windows — quota data updates on next
            request, never by probing.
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
  const drain = pooled?.drainPerHour ?? 0;

  const cooling = accounts.filter((a) => a.state === "cooldown");
  const allCooling =
    counts.all > 0 && counts.active === 0 && cooling.length === counts.all;

  return (
    <Page>
      {/* Header: page purpose + the action cluster (refresh top-right, one primary). */}
      <header className="mb-4 flex flex-wrap items-end justify-between gap-x-4 gap-y-3 sm:mb-5">
        <div className="min-w-0">
          <h1 className="text-title leading-8 font-semibold tracking-tight text-hi">Dashboard</h1>
          <p className="mt-1 text-small text-mid">
            See how much of the pooled 5-hour window is left — and which accounts can serve.
          </p>
        </div>
        <div className="flex items-center gap-2">
          <IconButton
            label="Refresh panel data"
            className="hit size-11 sm:size-9"
            onClick={refreshNow}
          >
            <RefreshCw size={15} className={cn(spinning && "animate-spin")} />
          </IconButton>
          <Link
            to="/accounts"
            className="hit inline-flex h-11 items-center gap-1.5 rounded-full border border-transparent bg-accent px-4 text-small font-medium text-[#1d1503] transition-colors hover:bg-accent-hi sm:h-9"
          >
            <Plus size={14} strokeWidth={2.25} />
            Add account
          </Link>
        </div>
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

      {/* Filter tabs directly under the title; static active state. */}
      <div className="mb-4 flex gap-1 overflow-x-auto" role="tablist" aria-label="Filter accounts">
        {(Object.keys(TAB_LABEL) as FleetTab[]).map((t) => (
          <button
            key={t}
            role="tab"
            aria-selected={tab === t}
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

      {/* Hero: the page's one big number. Everything else stays quiet. */}
      <section className="rounded-lg border border-line bg-bg1">
        <button
          type="button"
          onClick={() => setHeroOpen((v) => !v)}
          aria-expanded={heroOpen}
          className="hit flex w-full cursor-pointer items-center justify-between gap-3 px-4 py-3.5 text-left sm:px-5"
        >
          <span className="min-w-0">
            <span className="block text-fine text-low">Pooled remaining · 5h windows</span>
            {heroOpen ? (
              hasPooled ? (
                <span className="mt-1 flex items-baseline gap-2.5">
                  <span className="tnum font-mono text-hero leading-[1.05] font-semibold tracking-tight text-hi">
                    {Math.round(pooled!.remainingPct)}%
                  </span>
                  <span className="text-small text-low">
                    of the pooled window left
                  </span>
                </span>
              ) : (
                <span className="mt-1 block text-small text-low">
                  No window data yet — updates on the next proxied request.
                </span>
              )
            ) : (
              <span className="tnum mt-1 block font-mono text-body text-mid">
                {hasPooled ? `${Math.round(pooled!.remainingPct)}%` : "no data yet"}
              </span>
            )}
          </span>
          <ChevronDown
            size={16}
            className={cn(
              "shrink-0 text-low transition-transform duration-150",
              heroOpen ? "" : "-rotate-90",
            )}
          />
        </button>

        {heroOpen && (
          <div className="border-t border-line px-4 py-3 sm:px-5">
            <p className="text-small text-low">
              {hasPooled && drain > 0.05 && (
                <>
                  Draining ~<span className="tnum font-mono text-mid">{fmtRate(drain)}</span>% per hour
                </>
              )}
              {hasPooled && drain < -0.05 && (
                <>
                  Refilling ~<span className="tnum font-mono text-mid">{fmtRate(Math.abs(drain))}</span>% per hour
                </>
              )}
              {hasPooled && Math.abs(drain) <= 0.05 && <>No drain recorded in this window</>}
              {pooledWeekly && pooledWeekly.accounts > 0 && (
                <>
                  {" · "}
                  weekly pool{" "}
                  <span className="tnum font-mono text-mid">
                    {Math.round(pooledWeekly.remainingPct)}%
                  </span>{" "}
                  left
                </>
              )}
            </p>
            <p className="tnum mt-1 text-fine text-low">
              {hasPooled ? (
                <>
                  {pooled!.accounts} of {plural(counts.all, "account")} reporting · quota windows
                  update on next request
                </>
              ) : (
                <>windows come from real traffic headers — nothing probes upstream</>
              )}
            </p>
          </div>
        )}
      </section>

      {/* Drain chart: pooled remaining over the chosen range. */}
      <section className="mt-4 rounded-lg border border-line bg-bg1">
        <header className="flex min-h-12 items-center justify-between gap-x-4 gap-y-2 px-4 py-2 sm:px-5">
          <h2 className="text-small font-medium text-hi">Remaining quota</h2>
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
          ) : remainingSeries.length > 0 ? (
            <AreaChart
              points={remainingSeries}
              height={216}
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
          No accounts yet — use “Add account” (top right) to park your first one.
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

      {/* Quiet pointers: request-level detail lives on its own pages. */}
      <p className="mt-6 text-caption text-low">
        Per-request detail: <Link to="/feed" className="text-mid underline decoration-line2 underline-offset-2 hover:text-hi">live feed</Link>
        {" · "}
        totals per model: <Link to="/usage" className="text-mid underline decoration-line2 underline-offset-2 hover:text-hi">usage</Link>
      </p>
    </Page>
  );
}

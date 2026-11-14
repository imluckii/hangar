import { useCallback, useEffect, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { api } from "../api/client";
import type {
  Account,
  Provider,
  QuotaHistory,
  QuotaRange,
  Summary,
} from "../api/types";
import { Page, PageLoading, PageError, LoadError } from "../components/Page";
import { PageHeader, Panel } from "../components/Panel";
import { Button } from "../components/Button";
import { Segmented } from "../components/Segmented";
import { AreaChart } from "../components/charts/AreaChart";
import { LimitBars } from "../components/LimitBars";
import { ProviderDot, ProviderTag, StatusPill } from "../components/Status";
import { EmptyState } from "../components/EmptyState";
import { ChartSkeleton, StatStrip, TweenNumber } from "../components/Stats";
import { useToast } from "../components/Toast";
import { useInterval, useNow } from "../lib/hooks";
import { fmtInt, fmtTok, relTime } from "../lib/format";
import {
  accountLimits,
  nextReset,
  quotaPoints,
  quotaProjection,
  quotaTrend,
} from "../lib/quota";
import { preferences } from "../lib/storage";
const pct = (n: number) => `${Math.round(n)}%`;
const rate = (n: number | null) =>
  n === null
    ? "—"
    : Math.abs(n) < 0.05
      ? "Stable"
      : n < 0
        ? `+${Math.abs(n).toFixed(1)}%/h recovered`
        : `~${n.toFixed(1)}%/h`;
export default function DashboardPage() {
  const [summary, setSummary] = useState<Summary | null>(null),
    [accounts, setAccounts] = useState<Account[] | null>(null),
    [quota, setQuota] = useState<QuotaHistory | null>(null);
  const [range, setRange] = useState<QuotaRange>(() => {
    const saved = preferences.getItem("hangar-quota-range");
    return saved === "6h" || saved === "7d" ? saved : "24h";
  });
  const [metric, setMetric] = useState<"remaining" | "drain">("remaining"),
    [provider, setProvider] = useState<Provider | "all">("all");
  const [error, setError] = useState<string | null>(null),
    [quotaError, setQuotaError] = useState<string | null>(null),
    [busy, setBusy] = useState(false),
    [busyId, setBusyId] = useState<string | null>(null),
    [updated, setUpdated] = useState<number | null>(null);
  const quotaSequence = useRef(0),
    coreSequence = useRef(0),
    alive = useRef(false),
    inFlight = useRef(false),
    rangeRef = useRef(range),
    mutation = useRef(false);
  const toast = useToast(),
    now = useNow();
  const loadCore = useCallback(async () => {
    const id = ++coreSequence.current;
    try {
      const [s, a] = await Promise.all([api.summary(), api.accounts.list()]);
      if (alive.current && id === coreSequence.current) {
        setSummary(s);
        setAccounts(a);
        setUpdated(Date.now());
        setError(null);
      }
    } catch (e) {
      if (alive.current && id === coreSequence.current)
        setError(
          e instanceof Error
            ? e.message
            : "Couldn’t refresh the pool; try again.",
        );
    }
  }, []);
  const loadQuota = useCallback(async (r: QuotaRange) => {
    const id = ++quotaSequence.current;
    try {
      const q = await api.quotaHistory(r);
      if (
        alive.current &&
        id === quotaSequence.current &&
        rangeRef.current === r
      ) {
        setQuota(q);
        setQuotaError(null);
      }
    } catch (e) {
      if (alive.current && id === quotaSequence.current)
        setQuotaError(
          e instanceof Error
            ? e.message
            : "Couldn’t load quota history; try again.",
        );
    }
  }, []);
  const refresh = async () => {
    if (inFlight.current) return;
    inFlight.current = true;
    setBusy(true);
    await Promise.all([loadCore(), loadQuota(rangeRef.current)]);
    inFlight.current = false;
    if (alive.current) setBusy(false);
  };
  useEffect(() => {
    alive.current = true;
    void loadCore();
    return () => {
      alive.current = false;
      coreSequence.current++;
      quotaSequence.current++;
    };
  }, [loadCore]);
  useEffect(() => {
    rangeRef.current = range;
    preferences.setItem("hangar-quota-range", range);
    void loadQuota(range);
  }, [range, loadQuota]);
  useInterval(() => {
    if (!inFlight.current) void refresh();
  }, 15000);
  if (!summary || !accounts)
    return error ? (
      <PageError
        title="Dashboard"
        message={error}
        onRetry={() => void refresh()}
      />
    ) : (
      <PageLoading />
    );
  const points = quotaPoints(quota?.series ?? []),
    trend = quotaTrend(points, range),
    limits = accounts.map((a) =>
      accountLimits(
        a,
        quota?.accounts.find((q) => q.accountId === a.id),
      ),
    ),
    reset = nextReset(limits, now);
  const projection = quotaProjection(points, range, now, reset),
    pooled = quota?.pooled,
    weekly = quota?.pooledWeekly;
  const shown = accounts.filter(
      (a) => provider === "all" || a.provider === provider,
    ),
    providers = [...new Set(accounts.map((a) => a.provider))];
  // Drain chart uses fitted segment slopes, never individual noisy header rates.
  const drainSeries = points.flatMap((p, i) => {
    const fit = quotaTrend(points.slice(0, i + 1), range);
    return fit.drain === null ? [] : [{ t: p.t, v: fit.drain }];
  });
  const toggle = async (a: Account) => {
    if (mutation.current) return;
    mutation.current = true;
    setBusyId(a.id);
    try {
      await (a.state === "paused"
        ? api.accounts.resume(a.id)
        : api.accounts.pause(a.id));
      await Promise.all([loadCore(), loadQuota(rangeRef.current)]);
    } catch (e) {
      toast(
        e instanceof Error
          ? e.message
          : "Couldn’t change this account; try again.",
        "err",
      );
    } finally {
      mutation.current = false;
      if (alive.current) setBusyId(null);
    }
  };
  return (
    <Page>
      <PageHeader
        title="Dashboard"
        description="See the pool’s remaining capacity and who’s serving."
        actions={
          <Button
            variant="ghost"
            disabled={busy}
            onClick={() => void refresh()}
          >
            {busy ? "Refreshing" : "Refresh"}
          </Button>
        }
      />
      {error && <LoadError message={error} onRetry={() => void refresh()} />}
      <Panel
        title="Pooled quota remaining"
        right={
          <Segmented
            ariaLabel="Quota history range"
            size="sm"
            value={range}
            onChange={setRange}
            options={[
              { value: "6h", label: "6h" },
              { value: "24h", label: "24h" },
              { value: "7d", label: "7d" },
            ]}
          />
        }
      >
        <div className="flex flex-wrap items-end justify-between gap-4">
          <div>
            <div className="flex flex-wrap items-baseline gap-3">
              <p className="metric text-accent">
                {pooled?.accounts ? (
                  <>
                    <TweenNumber value={pooled.remainingPct} format={pct} />
                  </>
                ) : (
                  "—"
                )}
              </p>
              {!!pooled?.accounts && (
                <span className="text-small text-mid tnum">
                  of {pct(pooled.totalPct)}
                </span>
              )}
            </div>
            <p className="mt-2 max-w-prose text-caption leading-5 text-mid">
              {!quota
                ? "Waiting for quota data."
                : pooled?.accounts
                  ? `Across ${pooled.accounts} of ${accounts.length} accounts; updates as they serve.`
                  : "No accounts have reported quota yet; send a request to capture it."}
            </p>
          </div>
          <div className="text-caption leading-6 text-mid tnum">
            <p>
              {rate(trend.drain)}
              {trend.drain !== null && Math.abs(trend.drain) >= 0.05
                ? " in the recent window"
                : ""}
            </p>
            <p>
              {reset
                ? `Next reset ${relTime(new Date(reset).toISOString(), now)}`
                : "No upcoming reset reported"}
            </p>
          </div>
        </div>
        <div className="mt-4 flex flex-wrap items-center justify-between gap-3">
          <Segmented
            ariaLabel="Quota chart metric"
            size="sm"
            value={metric}
            onChange={setMetric}
            options={[
              { value: "remaining", label: "Remaining" },
              { value: "drain", label: "Drain rate" },
            ]}
          />
          <div className="flex flex-wrap gap-4 text-fine text-mid">
            <span className="flex items-center gap-2">
              <span className="size-2 rounded-full bg-accent" />
              {metric === "remaining" ? "Recorded" : "Fitted drain"}
            </span>
            {metric === "remaining" && (
              <span className="flex items-center gap-2">
                <span className="h-px w-3 bg-line2" />
                Capacity
              </span>
            )}
            {projection && metric === "remaining" && (
              <span className="flex items-center gap-2">
                <span className="w-3 border-t border-dashed border-accent" />
                Projected
              </span>
            )}
          </div>
        </div>
        {quotaError && (
          <LoadError
            message={quotaError}
            onRetry={() => void loadQuota(range)}
          />
        )}
        <div className="mt-3">
          {quota?.range !== range && !quotaError ? (
            <ChartSkeleton />
          ) : points.length &&
            quota?.range === range &&
            (metric === "remaining" || drainSeries.length > 0) ? (
            <AreaChart
              points={
                metric === "remaining"
                  ? points.map((p) => ({ t: p.t, v: p.remainingPct }))
                  : drainSeries
              }
              capacity={
                metric === "remaining"
                  ? points.map((p) => ({ t: p.t, v: p.totalPct }))
                  : undefined
              }
              projection={metric === "remaining" ? projection : undefined}
              maxValue={
                metric === "remaining"
                  ? Math.max(...points.map((p) => p.totalPct))
                  : undefined
              }
              allowNegative={metric === "drain"}
              formatValue={metric === "remaining" ? pct : rate}
              formatAxis={
                metric === "remaining" ? pct : (n) => `${n.toFixed(1)}`
              }
              primaryLabel={
                metric === "remaining" ? "Remaining" : "Fitted drain"
              }
              label={
                metric === "remaining"
                  ? "Pooled remaining quota"
                  : "Fitted quota drain per hour"
              }
              revealKey={`${range}-${metric}`}
              smooth={false}
            />
          ) : (
            <p className="py-6 text-small text-mid">
              {metric === "drain" && points.length > 0
                ? "No stable drain in this range yet; send more requests to capture it."
                : "No quota history in this range yet; send a request to capture it."}
            </p>
          )}
        </div>
        <p className="mt-3 max-w-prose text-fine leading-5 text-low">
          {quotaError
            ? "Updates paused; showing the last recorded quota. "
            : ""}
          {projection && metric === "remaining"
            ? "Projection assumes the recent pace holds and stops at the next reported reset. Resets refill the pool."
            : "Quota is recorded when served requests report it; unreported limits aren’t counted."}
        </p>
      </Panel>
      <div className="mt-3">
        <StatStrip
          items={[
            {
              value: weekly?.accounts ? (
                <>
                  <TweenNumber value={weekly.remainingPct} format={pct} />
                  <span className="ml-2 text-caption font-normal text-mid">
                    of {pct(weekly.totalPct)}
                  </span>
                </>
              ) : (
                "—"
              ),
              label: "Weekly remaining",
              detail: weekly?.accounts
                ? `${weekly.accounts} reporting ${weekly.accounts === 1 ? "account" : "accounts"}`
                : "No weekly limits reported",
            },
            {
              value: rate(trend.drain),
              label:
                trend.drain !== null && trend.drain < 0
                  ? "Quota recovered"
                  : "Recent drain",
              detail:
                trend.drain === null
                  ? "Waiting for more captures"
                  : "Fitted across stable capacity",
            },
            {
              value: (
                <>
                  <TweenNumber value={summary.pool.activeAccounts} />
                  <span className="ml-2 text-caption font-normal text-mid">
                    of {accounts.length}
                  </span>
                </>
              ),
              label: "Accounts serving",
              detail: `${summary.pool.cooldownAccounts} on cooldown`,
            },
            {
              value: <TweenNumber value={summary.today?.requests ?? 0} />,
              label: "Requests today",
              detail: `${fmtInt(summary.today?.errors ?? 0)} ${(summary.today?.errors ?? 0) === 1 ? "error" : "errors"} today`,
            },
          ]}
        />
      </div>
      <section className="mt-6" aria-labelledby="dashboard-accounts">
        <div className="mb-3 flex flex-wrap items-center justify-between gap-3">
          <h2 id="dashboard-accounts" className="text-lead font-medium">
            Accounts
          </h2>
          <Link
            to="/accounts"
            className="quiet-link inline-flex min-h-11 items-center text-small"
          >
            Manage accounts
          </Link>
        </div>
        {accounts.length > 0 && (
          <div
            role="group"
            aria-label="Filter accounts by provider"
            className="mb-3 flex flex-wrap gap-2"
          >
            {["all", ...providers].map((p) => (
              <button
                type="button"
                key={p}
                aria-pressed={provider === p}
                onClick={() => setProvider(p as Provider | "all")}
                className={`flex min-h-11 cursor-pointer items-center gap-2 rounded-md px-3 text-caption ${provider === p ? "bg-bg2 text-hi" : "text-mid hover:bg-bg1"}`}
              >
                {p !== "all" && <ProviderDot provider={p as Provider} />}
                <span>
                  {p === "all" ? (
                    "All"
                  ) : (
                    <ProviderTag provider={p as Provider} />
                  )}
                </span>
                <span className="tnum text-low">
                  {p === "all"
                    ? accounts.length
                    : accounts.filter((a) => a.provider === p).length}
                </span>
              </button>
            ))}
          </div>
        )}
        {accounts.length === 0 ? (
          <EmptyState
            title="No accounts yet"
            body="Add an account to start serving requests."
            action={
              <Link
                className="inline-flex min-h-11 items-center rounded-md bg-accent px-4 text-small font-medium text-bg0"
                to="/accounts"
              >
                Add account
              </Link>
            }
          />
        ) : (
          <div className="work-list">
            {shown.map((a) => {
              const captured = limits[accounts.indexOf(a)];
              return (
                <article key={a.id} className="p-4 md:p-5">
                  <div className="flex items-start justify-between gap-3">
                    <div className="flex min-w-0 items-center gap-2">
                      <ProviderDot provider={a.provider} />
                      <h3
                        className="truncate text-body font-medium"
                        title={a.label}
                      >
                        {a.label}
                      </h3>
                    </div>
                    <StatusPill status={a.state} />
                  </div>
                  <div className="mt-3 flex flex-wrap items-end justify-between gap-3">
                    <div className="min-w-0 flex-1 basis-64">
                      <LimitBars limits={captured} now={now} />
                      <p className="mt-3 text-caption text-low">
                        <ProviderTag provider={a.provider} />
                        {captured
                          ? ` / Recorded ${relTime(captured.capturedAt, now)}`
                          : ""}
                      </p>
                      {a.reason && a.state !== "active" && (
                        <p className="mt-2 break-words text-small text-warn">
                          {a.reason}
                        </p>
                      )}
                    </div>
                    <Button
                      size="sm"
                      disabled={busyId !== null}
                      onClick={() => void toggle(a)}
                    >
                      {busyId === a.id
                        ? "Saving"
                        : a.state === "paused"
                          ? "Resume"
                          : "Pause"}
                    </Button>
                  </div>
                </article>
              );
            })}
          </div>
        )}
      </section>
      <section className="mt-6">
        <div className="mb-3 flex items-center justify-between gap-3">
          <h2 className="text-lead font-medium">Traffic</h2>
          <Link
            to="/usage"
            className="quiet-link inline-flex min-h-11 items-center text-small"
          >
            Open Usage
          </Link>
        </div>
        <Panel
          title="Requests in the last hour"
          right={
            <div className="flex gap-4 text-fine text-mid">
              <span className="flex items-center gap-2">
                <span className="size-2 rounded-full bg-accent" />
                Requests
              </span>
              <span className="flex items-center gap-2">
                <span className="size-2 rounded-full bg-err" />
                Errors
              </span>
            </div>
          }
        >
          <AreaChart
            points={summary.rpmSeries.map((p) => ({ t: p.t, v: p.requests }))}
            secondary={summary.rpmSeries.map((p) => ({ t: p.t, v: p.errors }))}
            secondaryLabel="Errors"
            label="Requests and errors in the last hour"
            formatValue={fmtInt}
            height={248}
            mobileHeight={192}
          />
          <p className="mt-3 text-caption text-mid">
            {fmtTok(
              (summary.today?.tokensIn ?? 0) + (summary.today?.tokensOut ?? 0),
            )}{" "}
            tokens today / {fmtInt(summary.activeSessions)} active{" "}
            {summary.activeSessions === 1 ? "session" : "sessions"}
            {updated
              ? ` / Updated ${relTime(new Date(updated).toISOString(), now)}`
              : ""}
          </p>
        </Panel>
      </section>
    </Page>
  );
}

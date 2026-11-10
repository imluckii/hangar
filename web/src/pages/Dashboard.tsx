import { useEffect, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { api } from "../api/client";
import type { Account, QuotaHistory, QuotaRange, Summary } from "../api/types";
import { Page, PageLoading, PageError, LoadError } from "../components/Page";
import { PageHeader, Panel } from "../components/Panel";
import { Button } from "../components/Button";
import { Segmented } from "../components/Segmented";
import { AreaChart } from "../components/charts/AreaChart";
import { LimitBars } from "../components/LimitBars";
import { StatusPill } from "../components/Status";
import { useToast } from "../components/Toast";
import { useInterval, useNow } from "../lib/hooks";
import { fmtInt, relTime } from "../lib/format";
export default function DashboardPage() {
  const [summary, setSummary] = useState<Summary | null>(null),
    [updatedAt, setUpdatedAt] = useState<number | null>(null),
    [accounts, setAccounts] = useState<Account[] | null>(null),
    [quota, setQuota] = useState<QuotaHistory | null>(null);
  const [range, setRange] = useState<QuotaRange>(() => {
    const saved = localStorage.getItem("hangar-quota-range");
    return saved === "6h" || saved === "24h" || saved === "7d"
      ? saved
      : "24h";
  }),
    [filter, setFilter] = useState("all"),
    [error, setError] = useState<string | null>(null),
    [quotaError, setQuotaError] = useState<string | null>(null),
    [busy, setBusy] = useState(false),
    [busyId, setBusyId] = useState<string | null>(null);
  const rangeRef = useRef(range);
  useEffect(() => {
    rangeRef.current = range;
    localStorage.setItem("hangar-quota-range", range);
  }, [range]);
  const generation = useRef(0);
  const toast = useToast();
  const now = useNow();
  const loadQuota = async (r: QuotaRange) => {
    const id = ++generation.current;
    try {
      const value = await api.quotaHistory(r);
      if (id === generation.current && rangeRef.current === r) {
        setQuota(value);
        setQuotaError(null);
      }
    } catch (e) {
      if (id === generation.current)
        setQuotaError(
          e instanceof Error
            ? e.message
            : "Couldn’t load quota history. Try again.",
        );
    }
  };
  const refresh = async () => {
    setBusy(true);
    try {
      const [s, a] = await Promise.all([api.summary(), api.accounts.list()]);
      setSummary(s);
      setAccounts(a);
      setUpdatedAt(Date.now());
      setError(null);
    } catch (e) {
      setError(
        e instanceof Error
          ? e.message
          : "Couldn’t refresh the pool. Try again.",
      );
    } finally {
      setBusy(false);
    }
    await loadQuota(rangeRef.current);
  };
  useEffect(() => {
    void refresh();
    return () => {
      generation.current++;
    };
  }, []);
  useEffect(() => {
    void loadQuota(range);
  }, [range]);
  useInterval(() => {
    if (!busy) void refresh();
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
  const active = summary.pool.activeAccounts;
  const shown = accounts.filter((a) => filter === "all" || a.state === filter);
  const pooled = quota?.pooled,
    weekly = quota?.pooledWeekly;
  const quotaCoverage = !quota
    ? "Waiting for quota data."
    : !pooled?.accounts && !weekly?.accounts
      ? "No accounts have reported quota yet."
      : pooled?.accounts === weekly?.accounts
        ? `These averages use quota data from ${pooled?.accounts ?? 0} of ${accounts.length} accounts.`
        : `Short window: ${pooled?.accounts ?? 0} ${pooled?.accounts === 1 ? "account" : "accounts"}; weekly window: ${weekly?.accounts ?? 0} ${weekly?.accounts === 1 ? "account" : "accounts"}.`;
  const pct = (p: typeof pooled) =>
    p && p.totalPct > 0
      ? Math.max(0, Math.min(100, (p.remainingPct / p.totalPct) * 100))
      : null;
  const toggle = async (a: Account) => {
    if (busyId) return;
    setBusyId(a.id);
    try {
      await (a.state === "paused"
        ? api.accounts.resume(a.id)
        : api.accounts.pause(a.id));
      await refresh();
    } catch (e) {
      toast(
        e instanceof Error
          ? e.message
          : "Couldn’t change this account. Try again.",
        "err",
      );
    } finally {
      setBusyId(null);
    }
  };
  return (
    <Page>
      <PageHeader
        title="Dashboard"
        description="Check account availability and recorded quota."
      />
      {error && <LoadError message={error} onRetry={() => void refresh()} />}
      <section className="mb-3 py-4" aria-label="Pool readiness">
        <div className="flex items-center gap-3">
          <span
            className={`size-3 rounded-full ${active ? "bg-ok" : "bg-warn"}`}
          />
          <h2 className="text-[clamp(28px,4vw,40px)] leading-tight font-medium tracking-tight">
            {active
              ? `${active} ${active === 1 ? "account can" : "accounts can"} serve`
              : "No accounts can serve"}
          </h2>
        </div>
        <p className="mt-3 text-small text-mid">
          {updatedAt
            ? `Updated ${relTime(new Date(updatedAt).toISOString(), now)}. `
            : ""}
          {accounts.length === 0 ? (
            <>
              {" "}
              <Link className="quiet-link" to="/accounts">
                Add an account
              </Link>{" "}
              to start routing requests.
            </>
          ) : active === 0 ? (
            <>Review paused accounts and errors below.</>
          ) : (
            <>
              {" "}
              {fmtInt(summary.requestsPerMinute)} requests/min{" "}
              <span className="mx-2 text-low">/</span>{" "}
              {summary.window5m?.errors ?? 0} errors in the last 5m
            </>
          )}
        </p>
      </section>
      <Panel
        title="Quota remaining"
        right={
          <Segmented
            size="sm"
            ariaLabel="Quota history range"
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
        <div className="mb-5 grid grid-cols-2 gap-4">
          {[
            {
              name: "Short window",
              value: pct(pooled),
            },
            {
              name: "Weekly window",
              value: pct(weekly),
            },
          ].map((p) => (
            <div key={p.name}>
              <p className="text-caption text-mid">{p.name}</p>
              <p className="mt-2 text-[32px] font-medium leading-none tracking-tight tnum">
                {p.value === null ? "—" : `${Math.round(p.value)}%`}
              </p>
            </div>
          ))}
        </div>
        {quotaError ? (
          <LoadError
            message={quotaError}
            onRetry={() => void loadQuota(range)}
          />
        ) : quota?.range !== range ? (
          <p className="py-6 text-small text-mid" role="status">
            Loading history…
          </p>
        ) : quota.series.length ? (
          <AreaChart
            points={quota.series.map((p) => ({
              t: p.t,
              v: p.totalPct > 0 ? (p.remainingPct / p.totalPct) * 100 : 0,
            }))}
            maxValue={100}
            label="Average recorded quota remaining"
            height={224}
            mobileHeight={144}
            formatValue={(n) => `${Math.round(n)}%`}
          />
        ) : (
          <p className="py-6 text-small text-mid">
            No quota history in this range. Send a request through the proxy to
            capture it.
          </p>
        )}
        <p className="mt-3 max-w-prose text-caption leading-5 text-low">
          {quotaCoverage} Quota updates arrive as accounts serve requests.
        </p>
      </Panel>
      <section className="mt-6">
        <div className="mb-3 flex flex-wrap items-center justify-between gap-3">
          <h2 className="text-lead font-medium">Accounts</h2>
          <Link
            to="/accounts"
            className="quiet-link flex min-h-11 items-center text-small"
          >
            Manage accounts
          </Link>
        </div>
        {accounts.length >= 3 && (
          <div className="mb-3 flex flex-wrap gap-2">
            {["all", "active", "paused", "cooldown", "error"].map((f) => (
              <button
                key={f}
                aria-pressed={f === filter}
                onClick={() => setFilter(f)}
                className={`min-h-11 cursor-pointer rounded-md px-3 text-small ${f === filter ? "bg-bg2 text-hi" : "text-mid"}`}
              >
                {f[0].toUpperCase() + f.slice(1)}
              </button>
            ))}
          </div>
        )}
        <div className="work-list">
          {shown.map((a) => {
            const hist = quota?.accounts.find((q) => q.accountId === a.id);
            const limits =
              a.limits ??
              (hist
                ? {
                    capturedAt: hist.t,
                    primary:
                      hist.primaryUsed < 0
                        ? null
                        : {
                            percentUsed: hist.primaryUsed,
                            windowSeconds: 0,
                            resetsInSeconds: hist.primaryResetsS,
                          },
                    secondary:
                      hist.secondaryUsed < 0
                        ? null
                        : {
                            percentUsed: hist.secondaryUsed,
                            windowSeconds: 0,
                            resetsInSeconds: hist.secondaryResetsS,
                          },
                  }
                : null);
            const capture = limits?.capturedAt;
            return (
              <article key={a.id} className="p-4 md:p-5">
                <div className="flex items-start justify-between gap-3">
                  <div className="min-w-0">
                    <p
                      className="truncate text-body font-medium"
                      title={a.label}
                    >
                      {a.label}
                    </p>
                    <p className="mt-2 text-caption text-low">{a.provider}</p>
                  </div>
                  <StatusPill status={a.state} />
                </div>
                <div className="mt-3 flex flex-wrap items-center justify-between gap-3">
                  <div className="min-w-0 flex-1 max-w-xl">
                    <LimitBars limits={limits} now={now} />
                    <p className="mt-2 text-caption text-low">
                      {capture
                        ? `Recorded ${relTime(capture, now)}`
                        : null}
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
          {shown.length === 0 && (
            <p className="p-5 text-small text-mid">
              {accounts.length
                ? "No accounts match this state. Choose All to see the pool."
                : "Add your first account on the Accounts page."}
            </p>
          )}
        </div>
      </section>
    </Page>
  );
}

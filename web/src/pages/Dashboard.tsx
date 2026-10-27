import { useEffect, useState } from "react";
import { ArrowUpRight } from "lucide-react";
import { Link } from "react-router-dom";
import { api } from "../api/client";
import type { Account, Summary } from "../api/types";
import { Page, PageLoading } from "../components/Page";
import { PageHeader, Panel } from "../components/Panel";
import { Ticker } from "../components/Ticker";
import { Sparkline } from "../components/charts/Sparkline";
import { AreaChart } from "../components/charts/AreaChart";
import { WindowRows } from "../components/WindowRows";
import { fmtInt, fmtTok } from "../lib/format";
import { useInterval } from "../lib/hooks";
import { cn } from "../lib/cn";

function statusColor(status: number): string {
  if (status < 300) return "text-ok";
  if (status === 429) return "text-warn";
  return "text-err";
}

export default function DashboardPage() {
  const [summary, setSummary] = useState<Summary | null>(null);
  const [accounts, setAccounts] = useState<Account[] | null>(null);

  useEffect(() => {
    let alive = true;
    api.summary().then((s) => alive && setSummary(s));
    api.accounts.list().then((a) => alive && setAccounts(a));
    return () => {
      alive = false;
    };
  }, []);
  useInterval(() => {
    api.summary().then(setSummary).catch(() => {});
  }, 10_000);

  if (!summary) return <PageLoading rows={4} />;

  const recent = api.events.recent(7);
  const a = summary.accounts;

  return (
    <Page>
      <PageHeader
        title="Dashboard"
        description="Pool health at a glance — traffic, errors and quota windows."
      />

      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4">
        <div className="rounded-lg border border-line bg-bg1 p-5">
          <p className="text-[12px] text-mid">Requests / minute</p>
          <div className="mt-2 flex items-end justify-between gap-3">
            <p className="text-[26px] leading-8 font-semibold tracking-tight text-hi">
              <Ticker value={summary.requestsPerMinute} />
            </p>
            <Sparkline data={summary.rpmSeries.map((p) => p.rpm)} className="text-accent" />
          </div>
          <p className="tnum mt-2 font-mono text-[11.5px] text-low">
            {fmtInt(summary.requestsToday)} today
          </p>
        </div>

        <div className="rounded-lg border border-line bg-bg1 p-5">
          <p className="text-[12px] text-mid">Fleet</p>
          <div className="mt-2 flex items-baseline gap-2">
            <p className="text-[26px] leading-8 font-semibold tracking-tight text-hi">
              <Ticker value={a.up} />
            </p>
            <p className="text-[13px] text-mid">of {a.total} serving</p>
          </div>
          <div className="mt-2 flex h-1.5 gap-px overflow-hidden rounded-full bg-bg3">
            {(["up", "cooldown", "paused", "error"] as const).map((k) =>
              a[k] > 0 ? (
                <div
                  key={k}
                  title={`${a[k]} ${k}`}
                  style={{ width: `${(a[k] / a.total) * 100}%` }}
                  className={cn(
                    k === "up" && "bg-ok",
                    k === "cooldown" && "bg-warn",
                    k === "paused" && "bg-low",
                    k === "error" && "bg-err",
                  )}
                />
              ) : null,
            )}
          </div>
          <p className="mt-2 text-[11.5px] text-low">{summary.activeSessions} live sessions</p>
        </div>

        <div className="rounded-lg border border-line bg-bg1 p-5">
          <p className="text-[12px] text-mid">Error rate</p>
          <p className="mt-2 text-[26px] leading-8 font-semibold tracking-tight text-hi">
            <Ticker value={summary.errorRatePct} format={(n) => `${n.toFixed(1)}%`} />
          </p>
          <p className="mt-2 text-[11.5px] text-low">HTTP 4xx and 5xx, last hour</p>
        </div>

        <div className="rounded-lg border border-line bg-bg1 p-5">
          <p className="text-[12px] text-mid">Tokens today</p>
          <p className="mt-2 text-[26px] leading-8 font-semibold tracking-tight text-hi">
            <Ticker
              value={summary.tokensToday.in + summary.tokensToday.out}
              format={fmtTok}
            />
          </p>
          <p className="tnum mt-2 font-mono text-[11.5px] text-low">
            {fmtTok(summary.tokensToday.in)} in / {fmtTok(summary.tokensToday.out)} out
          </p>
        </div>
      </div>

      <div className="mt-4 grid grid-cols-1 gap-4 xl:grid-cols-5">
        <Panel
          title="Requests, last hour"
          className="xl:col-span-3"
          right={
            <div className="flex items-center gap-4 text-[11.5px] text-mid">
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
            points={summary.rpmSeries.map((p) => ({ t: p.t, v: p.rpm }))}
            secondary={summary.rpmSeries.map((p) => ({ t: p.t, v: p.errors }))}
            primaryLabel="rpm"
            secondaryLabel="errors"
            formatValue={(n) => fmtInt(n)}
          />
        </Panel>

        <Panel
          title="Latest requests"
          className="xl:col-span-2"
          bodyClassName="p-0"
          right={
            <Link
              to="/feed"
              className="inline-flex items-center gap-1 text-[12px] text-mid transition-colors hover:text-accent"
            >
              Live feed <ArrowUpRight size={12} />
            </Link>
          }
        >
          <ul className="divide-y divide-line font-mono text-[11.5px]">
            {recent.map((e) => (
              <li key={e.id} className="flex items-center gap-3 px-5 py-[9px]">
                <span className={cn("tnum w-7", statusColor(e.status))}>{e.status}</span>
                <span className="min-w-0 flex-1 truncate text-mid">{e.model}</span>
                <span className="w-16 truncate text-low">{e.accountLabel}</span>
                <span className="tnum w-12 text-right text-low">
                  {e.status < 400 ? fmtTok(e.tokensOut) : "—"}
                </span>
              </li>
            ))}
          </ul>
        </Panel>
      </div>

      <Panel title="Quota windows" className="mt-4">
        {accounts ? (
          <WindowRows
            rows={accounts.map((acc) => ({
              id: acc.id,
              label: acc.label,
              status: acc.status,
              fiveHour: acc.fiveHour,
              weekly: acc.weekly,
            }))}
          />
        ) : (
          <div className="h-40 animate-pulse rounded-md bg-bg2/50" />
        )}
      </Panel>
    </Page>
  );
}

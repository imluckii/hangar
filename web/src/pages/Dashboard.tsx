import { useEffect, useState } from "react";
import { ArrowUpRight } from "lucide-react";
import { Link } from "react-router-dom";
import { api } from "../api/client";
import type { Account, RequestEvent, Summary } from "../api/types";
import { Page, PageLoading } from "../components/Page";
import { PageHeader, Panel } from "../components/Panel";
import { Ticker } from "../components/Ticker";
import { Sparkline } from "../components/charts/Sparkline";
import { AreaChart } from "../components/charts/AreaChart";
import { StatusDot, ProviderDot } from "../components/Status";
import { fmtInt, fmtTok, relTime } from "../lib/format";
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
  const [recent, setRecent] = useState<RequestEvent[] | null>(null);

  useEffect(() => {
    let alive = true;
    api.summary().then((s) => alive && setSummary(s));
    api.accounts.list().then((a) => alive && setAccounts(a));
    api.events.recent(7).then((e) => alive && setRecent(e));
    return () => {
      alive = false;
    };
  }, []);
  useInterval(() => {
    api.summary().then(setSummary).catch(() => {});
  }, 10_000);

  if (!summary) return <PageLoading rows={4} />;

  const p = summary.pool;
  const today = summary.today;

  return (
    <Page>
      <PageHeader
        title="Dashboard"
        description="Pool health at a glance — traffic, errors and the fleet."
      />

      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4">
        <div className="rounded-lg border border-line bg-bg1 p-5">
          <p className="text-[12px] text-mid">Requests / minute</p>
          <div className="mt-2 flex items-end justify-between gap-3">
            <p className="text-[26px] leading-8 font-semibold tracking-tight text-hi">
              <Ticker value={summary.requestsPerMinute} />
            </p>
            <Sparkline
              data={summary.rpmSeries.map((pt) => pt.requests)}
              className="text-accent"
            />
          </div>
          <p className="tnum mt-2 font-mono text-[11.5px] text-low">
            {fmtInt(today?.requests ?? 0)} today
          </p>
        </div>

        <div className="rounded-lg border border-line bg-bg1 p-5">
          <p className="text-[12px] text-mid">Fleet</p>
          <div className="mt-2 flex items-baseline gap-2">
            <p className="text-[26px] leading-8 font-semibold tracking-tight text-hi">
              <Ticker value={p.activeAccounts} />
            </p>
            <p className="text-[13px] text-mid">of {p.totalAccounts} serving</p>
          </div>
          <div className="mt-2 flex h-1.5 gap-px overflow-hidden rounded-full bg-bg3">
            {(
              [
                ["active", p.activeAccounts, "bg-ok"],
                ["cooldown", p.cooldownAccounts, "bg-warn"],
                ["paused", p.pausedAccounts, "bg-low"],
                ["error", p.errorAccounts, "bg-err"],
              ] as const
            ).map(([k, n, tone]) =>
              n > 0 ? (
                <div
                  key={k}
                  title={`${n} ${k}`}
                  style={{ width: `${(n / Math.max(p.totalAccounts, 1)) * 100}%` }}
                  className={tone}
                />
              ) : null,
            )}
          </div>
          <p className="mt-2 text-[11.5px] text-low">
            {summary.activeSessions} pinned session{summary.activeSessions === 1 ? "" : "s"}
          </p>
        </div>

        <div className="rounded-lg border border-line bg-bg1 p-5">
          <p className="text-[12px] text-mid">Error rate</p>
          <p className="mt-2 text-[26px] leading-8 font-semibold tracking-tight text-hi">
            <Ticker
              value={(summary.window5m?.errorRate ?? 0) * 100}
              format={(n) => `${n.toFixed(1)}%`}
            />
          </p>
          <p className="mt-2 text-[11.5px] text-low">
            {summary.window5m
              ? `${fmtInt(summary.window5m.errors)} of ${fmtInt(summary.window5m.requests)}, last 5 minutes`
              : "no traffic yet"}
          </p>
        </div>

        <div className="rounded-lg border border-line bg-bg1 p-5">
          <p className="text-[12px] text-mid">Tokens today</p>
          <p className="mt-2 text-[26px] leading-8 font-semibold tracking-tight text-hi">
            <Ticker value={(today?.tokensIn ?? 0) + (today?.tokensOut ?? 0)} format={fmtTok} />
          </p>
          <p className="tnum mt-2 font-mono text-[11.5px] text-low">
            {fmtTok(today?.tokensIn ?? 0)} in / {fmtTok(today?.tokensOut ?? 0)} out
            {today && today.cached > 0 ? ` · ${fmtTok(today.cached)} cached` : ""}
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
            points={summary.rpmSeries.map((pt) => ({ t: pt.t, v: pt.requests }))}
            secondary={summary.rpmSeries.map((pt) => ({ t: pt.t, v: pt.errors }))}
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
          {recent === null ? (
            <div className="p-5">
              <div className="h-32 animate-pulse rounded-md bg-bg2/50" />
            </div>
          ) : recent.length === 0 ? (
            <p className="px-5 py-8 text-center text-[12.5px] text-low">
              No requests yet — the feed lights up on the first proxied call.
            </p>
          ) : (
            <ul className="divide-y divide-line font-mono text-[11.5px]">
              {recent
                .slice(-7)
                .reverse()
                .map((e) => (
                  <li key={e.id} className="flex items-center gap-3 px-5 py-[9px]">
                    <span className={cn("tnum w-7", statusColor(e.status))}>{e.status}</span>
                    <span className="min-w-0 flex-1 truncate text-mid">{e.model}</span>
                    <span className="w-20 truncate text-low" title={e.accountId}>
                      {e.accountId}
                    </span>
                    <span className="tnum w-12 text-right text-low">
                      {e.status < 400 ? fmtTok(e.tokensOut) : "—"}
                    </span>
                  </li>
                ))}
            </ul>
          )}
        </Panel>
      </div>

      <Panel title="Fleet detail" className="mt-4" bodyClassName="p-0">
        {accounts === null ? (
          <div className="p-5">
            <div className="h-24 animate-pulse rounded-md bg-bg2/50" />
          </div>
        ) : accounts.length === 0 ? (
          <p className="px-5 py-8 text-center text-[12.5px] text-low">
            No accounts parked yet — add one from the Accounts page.
          </p>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full text-[13px]">
              <thead>
                <tr className="border-b border-line text-left text-[11px] text-low">
                  <th className="px-5 py-3 font-normal">Account</th>
                  <th className="px-5 py-3 font-normal">State</th>
                  <th className="px-5 py-3 text-right font-normal">Requests 24h</th>
                  <th className="px-5 py-3 text-right font-normal">Tokens 24h</th>
                  <th className="hidden px-5 py-3 text-right font-normal sm:table-cell">
                    Token refresh
                  </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-line">
                {accounts.map((a) => (
                  <tr key={a.id} className="transition-colors hover:bg-bg2/40">
                    <td className="px-5 py-3">
                      <span className="flex items-center gap-2">
                        <ProviderDot provider={a.provider} />
                        <span className="text-hi">{a.label}</span>
                        <span className="truncate font-mono text-[11px] text-low">{a.id}</span>
                      </span>
                    </td>
                    <td className="px-5 py-3">
                      <span className="flex items-center gap-2 text-[12.5px] text-mid">
                        <StatusDot status={a.state} />
                        {a.state === "cooldown" && a.cooldownUntil
                          ? `cooldown · ${relTime(a.cooldownUntil)}`
                          : a.state}
                        {a.reason && (
                          <span className="truncate text-[11.5px] text-low" title={a.reason}>
                            {a.reason}
                          </span>
                        )}
                      </span>
                    </td>
                    <td className="tnum px-5 py-3 text-right font-mono text-[12.5px] text-mid">
                      {fmtInt(a.requests24h)}
                    </td>
                    <td className="tnum px-5 py-3 text-right font-mono text-[12.5px] text-mid">
                      {fmtTok(a.tokensIn24h + a.tokensOut24h)}
                    </td>
                    <td className="tnum hidden px-5 py-3 text-right text-[12.5px] text-mid sm:table-cell">
                      {a.lastRefreshAt ? relTime(a.lastRefreshAt) : "—"}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Panel>
    </Page>
  );
}

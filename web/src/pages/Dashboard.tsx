import { useEffect, useState } from "react";
import { motion } from "framer-motion";
import { ArrowUpRight } from "lucide-react";
import { Link } from "react-router-dom";
import { api } from "../api/client";
import type { Account, RequestEvent, Summary } from "../api/types";
import {
  Page,
  StatsSkeleton,
  RowsSkeleton,
  Skeleton,
  staggerContainer,
  staggerItem,
} from "../components/Page";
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

const statTile =
  "flex flex-col justify-between rounded-lg border border-line bg-bg1 p-4 sm:p-5";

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

  if (!summary) {
    return (
      <div className="flex flex-col gap-4">
        <StatsSkeleton />
        <div className="rounded-lg border border-line bg-bg1 p-4 sm:p-5">
          <Skeleton className="h-48 w-full sm:h-52" />
        </div>
        <RowsSkeleton rows={4} />
      </div>
    );
  }

  const p = summary.pool;
  const today = summary.today;

  return (
    <Page>
      <PageHeader
        title="Dashboard"
        description="Pool health at a glance — traffic, errors and the fleet."
      />

      <motion.div
        variants={staggerContainer}
        initial="hidden"
        animate="show"
        className="grid grid-cols-2 gap-3 sm:gap-4 xl:grid-cols-4"
      >
        <motion.div variants={staggerItem} className={statTile}>
          <p className="text-[12px] text-mid">Requests / minute</p>
          <div className="mt-2">
            <p className="text-[22px] leading-7 font-semibold tracking-tight text-hi sm:text-[26px] sm:leading-8">
              <Ticker value={summary.requestsPerMinute} />
            </p>
          </div>
          <div className="mt-2 flex items-end justify-between gap-3">
            <p className="tnum truncate font-mono text-[11px] text-low sm:text-[11.5px]">
              {fmtInt(today?.requests ?? 0)} today
            </p>
            <Sparkline
              data={summary.rpmSeries.map((pt) => pt.requests)}
              className="hidden shrink-0 text-accent sm:block"
            />
          </div>
        </motion.div>

        <motion.div variants={staggerItem} className={statTile}>
          <p className="text-[12px] text-mid">Fleet</p>
          <div className="mt-2 flex items-baseline gap-2">
            <p className="text-[22px] leading-7 font-semibold tracking-tight text-hi sm:text-[26px] sm:leading-8">
              <Ticker value={p.activeAccounts} />
            </p>
            <p className="text-[12.5px] text-mid sm:text-[13px]">of {p.totalAccounts} serving</p>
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
          <p className="mt-2 truncate text-[11px] text-low sm:text-[11.5px]">
            {summary.activeSessions} pinned session{summary.activeSessions === 1 ? "" : "s"}
          </p>
        </motion.div>

        <motion.div variants={staggerItem} className={statTile}>
          <p className="text-[12px] text-mid">Error rate</p>
          <p className="mt-2 text-[22px] leading-7 font-semibold tracking-tight text-hi sm:text-[26px] sm:leading-8">
            <Ticker
              value={(summary.window5m?.errorRate ?? 0) * 100}
              format={(n) => `${n.toFixed(1)}%`}
            />
          </p>
          <p className="mt-2 line-clamp-2 text-[11px] text-low sm:text-[11.5px]">
            {summary.window5m
              ? `${fmtInt(summary.window5m.errors)} of ${fmtInt(summary.window5m.requests)}, last 5 minutes`
              : "no traffic yet"}
          </p>
        </motion.div>

        <motion.div variants={staggerItem} className={statTile}>
          <p className="text-[12px] text-mid">Tokens today</p>
          <p className="mt-2 text-[22px] leading-7 font-semibold tracking-tight text-hi sm:text-[26px] sm:leading-8">
            <Ticker value={(today?.tokensIn ?? 0) + (today?.tokensOut ?? 0)} format={fmtTok} />
          </p>
          <p className="tnum mt-2 truncate font-mono text-[11px] text-low sm:text-[11.5px]">
            {fmtTok(today?.tokensIn ?? 0)} in / {fmtTok(today?.tokensOut ?? 0)} out
            {today && today.cached > 0 ? ` · ${fmtTok(today.cached)} cached` : ""}
          </p>
        </motion.div>
      </motion.div>

      <div className="mt-4 grid grid-cols-1 gap-4 xl:grid-cols-5">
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
                    <span className="min-w-0 flex-1 truncate text-mid">{e.model}</span>
                    <span
                      className="hidden w-20 shrink-0 truncate text-low sm:inline-block"
                      title={e.accountId}
                    >
                      {e.accountId}
                    </span>
                    <span className="tnum w-12 shrink-0 text-right text-low">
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
          <div className="p-4 sm:p-5">
            <Skeleton className="h-24 w-full" />
          </div>
        ) : accounts.length === 0 ? (
          <p className="px-4 py-8 text-center text-[12.5px] text-low sm:px-5">
            No accounts parked yet — add one from the Accounts page.
          </p>
        ) : (
          <>
            {/* phones: one card per account */}
            <ul className="divide-y divide-line sm:hidden">
              {accounts.map((a) => (
                <li key={a.id} className="px-4 py-3.5">
                  <div className="flex items-center justify-between gap-3">
                    <span className="flex min-w-0 items-center gap-2">
                      <ProviderDot provider={a.provider} />
                      <span className="truncate text-[13.5px] text-hi">{a.label}</span>
                    </span>
                    <span className="flex shrink-0 items-center gap-2 text-[12px] text-mid">
                      <StatusDot status={a.state} />
                      {a.state === "cooldown" && a.cooldownUntil
                        ? `cd ${relTime(a.cooldownUntil)}`
                        : a.state}
                    </span>
                  </div>
                  <div className="mt-2.5 grid grid-cols-3 gap-2 border-t border-line pt-2.5 font-mono text-[11.5px]">
                    <span className="tnum text-mid">
                      <span className="block text-[10px] text-low">req 24h</span>
                      {fmtInt(a.requests24h)}
                    </span>
                    <span className="tnum text-mid">
                      <span className="block text-[10px] text-low">tok 24h</span>
                      {fmtTok(a.tokensIn24h + a.tokensOut24h)}
                    </span>
                    <span className="tnum text-right text-mid">
                      <span className="block text-[10px] text-low">refresh</span>
                      {a.lastRefreshAt ? relTime(a.lastRefreshAt) : "—"}
                    </span>
                  </div>
                </li>
              ))}
            </ul>

            {/* sm and up: the table */}
            <div className="hidden overflow-x-auto sm:block">
              <table className="w-full text-[13px]">
                <thead>
                  <tr className="border-b border-line text-left text-[11px] text-low">
                    <th className="px-5 py-3 font-normal">Account</th>
                    <th className="px-5 py-3 font-normal">State</th>
                    <th className="px-5 py-3 text-right font-normal">Requests 24h</th>
                    <th className="px-5 py-3 text-right font-normal">Tokens 24h</th>
                    <th className="px-5 py-3 text-right font-normal">Token refresh</th>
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
                      <td className="tnum px-5 py-3 text-right text-[12.5px] text-mid">
                        {a.lastRefreshAt ? relTime(a.lastRefreshAt) : "—"}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </>
        )}
      </Panel>
    </Page>
  );
}

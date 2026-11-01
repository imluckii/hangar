import { useEffect, useRef, useState } from "react";
import { RefreshCw } from "lucide-react";
import { api } from "../api/client";
import type { Usage, UsageRange } from "../api/types";
import { Page, Skeleton } from "../components/Page";
import { PageHeader, Panel } from "../components/Panel";
import { Segmented } from "../components/Segmented";
import { Button, IconButton } from "../components/Button";
import { AreaChart } from "../components/charts/AreaChart";
import { HBars } from "../components/charts/HBars";
import { ProviderDot } from "../components/Status";
import { EmptyState } from "../components/EmptyState";
import { fmtInt, fmtPct, fmtTok } from "../lib/format";
import { useInterval } from "../lib/hooks";
import { cn } from "../lib/cn";

const RANGES: Array<{ value: UsageRange; label: string }> = [
  { value: "24h", label: "24 hours" },
  { value: "7d", label: "7 days" },
  { value: "30d", label: "30 days" },
];

export default function UsagePage() {
  const [range, setRange] = useState<UsageRange>("24h");
  const [data, setData] = useState<Usage | null>(null);
  const [failed, setFailed] = useState(false);
  const [spinning, setSpinning] = useState(false);
  const rangeRef = useRef(range);
  rangeRef.current = range;

  const load = (r: UsageRange) =>
    api.usage(r).then(
      (u) => {
        // Ignore late replies for a window the user already left.
        if (rangeRef.current !== r) return;
        setData(u);
        setFailed(false);
      },
      () => {
        if (rangeRef.current === r) setFailed(true);
      },
    );

  const refreshNow = () => {
    setSpinning(true);
    Promise.resolve(load(rangeRef.current)).finally(() => setSpinning(false));
  };

  useEffect(() => {
    void load(range);
  }, [range]);

  // Quiet 60s refresh — numbers drift up without any flicker.
  useInterval(() => {
    void load(range);
  }, 60_000);

  const loading = data === null || data.range !== range;
  if (data === null && loading && !failed)
    return (
      <div className="flex flex-col gap-4">
        <div className="h-8 w-52 rounded-md bg-bg2/60" />
        <Skeleton className="h-24 w-full rounded-lg" />
        <div className="rounded-lg border border-line bg-bg1 p-4 sm:p-5">
          <Skeleton className="h-48 w-full" />
        </div>
      </div>
    );
  if (data === null && failed) {
    return (
      <Page>
        <PageHeader
          title="Usage"
          description="What rode the proxy, per model and per account."
          actions={<Segmented ariaLabel="Time range" options={RANGES} value={range} onChange={setRange} />}
        />
        <Panel bodyClassName="p-2">
          <EmptyState
            title="Could not load usage"
            body="The engine may not have a usage store configured. Check config.yaml, or retry in case it was a blip."
            action={
              <Button variant="primary" onClick={() => void load(rangeRef.current)}>
                Try again
              </Button>
            }
          />
        </Panel>
      </Page>
    );
  }
  if (!data) return null;

  const t = data.totals;
  const maxModelReq = Math.max(...data.byModel.map((m) => m.requests), 1);
  const empty = t.requests === 0;
  const errRate = t.requests > 0 ? (t.errors / t.requests) * 100 : 0;
  const cachedShare = t.tokensIn > 0 ? (t.cached / t.tokensIn) * 100 : 0;

  return (
    <Page>
      <PageHeader
        title="Usage"
        description={`What rode the proxy over the last ${RANGES.find((r) => r.value === range)?.label.toLowerCase()}.`}
        actions={
          <div className="flex items-center gap-2">
            <IconButton
              label="Refresh usage"
              className="hit size-11 sm:size-9"
              onClick={refreshNow}
            >
              <RefreshCw size={15} className={cn(spinning && "animate-spin")} />
            </IconButton>
            <Segmented ariaLabel="Time range" options={RANGES} value={range} onChange={setRange} />
          </div>
        }
      />

      {empty ? (
        <Panel bodyClassName="p-2">
          <EmptyState
            title="No requests in this window"
            body="Once traffic rides the proxy every served request lands here — per model, per account. Point a client at /v1 to start the stream."
          />
        </Panel>
      ) : (
        <>
          {/* One hero number; everything else is a quiet supporting line. */}
          <section
            className={cn(
              "rounded-lg border border-line bg-bg1 px-4 py-4 transition-opacity duration-150 sm:px-5",
              loading ? "opacity-60" : "",
            )}
          >
            <p className="text-caption text-mid">Requests</p>
            <p className="tnum mt-1 font-mono text-display leading-8 font-semibold text-hi">
              {fmtInt(t.requests)}
            </p>
            <p className="tnum mt-1.5 font-mono text-fine text-low">
              {fmtTok(t.tokensIn)} tokens in
              {cachedShare >= 1 ? ` (${fmtPct(cachedShare, 0)} cached)` : ""}
              {" · "}
              {fmtTok(t.tokensOut)} out
              {t.errors > 0 ? (
                <>
                  {" · "}
                  <span className="text-err">{fmtInt(t.errors)} errors</span> (
                  {fmtPct(errRate, 1)})
                </>
              ) : (
                " · no errors"
              )}
            </p>
          </section>

          <Panel title="Requests over time" className="mt-4">
            <AreaChart
              points={data.series.map((b) => ({ t: b.t, v: b.requests }))}
              secondary={data.series.map((b) => ({ t: b.t, v: b.errors }))}
              primaryLabel="requests"
              secondaryLabel="errors"
              label={`Requests served per ${range === "24h" ? "hour" : range === "7d" ? "few hours" : "day"} over the last ${RANGES.find((r) => r.value === range)?.label.toLowerCase()}, with errors`}
              formatValue={fmtInt}
            />
          </Panel>

          {data.byModel.length > 0 && (
            <Panel title="By model" className="mt-4" bodyClassName="p-0">
              {/* phones: compact card per model */}
              <ul className="divide-y divide-line sm:hidden">
                {data.byModel.map((m) => (
                  <li key={m.model} className="px-4 py-3.5">
                    <div className="flex items-baseline justify-between gap-3">
                      <span className="min-w-0 truncate font-mono text-caption text-hi">
                        {m.model}
                      </span>
                      <span className="tnum shrink-0 font-mono text-caption text-mid">
                        {fmtInt(m.requests)}
                      </span>
                    </div>
                    <div className="mt-2 h-1.5 overflow-hidden rounded-full bg-bg3">
                      <div
                        className="h-full rounded-full bg-accent/70"
                        style={{ width: `${(m.requests / maxModelReq) * 100}%` }}
                      />
                    </div>
                    <div className="tnum mt-1.5 flex justify-between font-mono text-fine text-low">
                      <span>
                        {fmtTok(m.tokensIn)} in / {fmtTok(m.tokensOut)} out
                      </span>
                      {m.errors > 0 && (
                        <span className="text-err">{fmtInt(m.errors)} err</span>
                      )}
                    </div>
                  </li>
                ))}
              </ul>

              {/* sm and up: the table. The errors column only exists when
                  there are errors — a column of zeros says nothing. */}
              <div className="hidden overflow-x-auto sm:block">
                <table className="w-full text-small">
                  <thead>
                    <tr className="border-b border-line text-left text-fine text-low">
                      <th className="px-5 py-3 font-normal">Model</th>
                      <th className="px-5 py-3 font-normal">Share</th>
                      <th className="px-5 py-3 text-right font-normal">Requests</th>
                      <th className="px-5 py-3 text-right font-normal">Tokens in</th>
                      <th className="px-5 py-3 text-right font-normal">Tokens out</th>
                      {t.errors > 0 && (
                        <th className="px-5 py-3 text-right font-normal">Errors</th>
                      )}
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-line">
                    {data.byModel.map((m) => (
                      <tr key={m.model} className="transition-colors hover:bg-bg2/40">
                        <td className="px-5 py-3 font-mono text-caption text-hi">{m.model}</td>
                        <td className="w-40 px-5 py-3">
                          <div className="h-1.5 w-full overflow-hidden rounded-full bg-bg3">
                            <div
                              className="h-full rounded-full bg-accent/70"
                              style={{ width: `${(m.requests / maxModelReq) * 100}%` }}
                            />
                          </div>
                        </td>
                        <td className="tnum px-5 py-3 text-right font-mono text-caption text-mid">
                          {fmtInt(m.requests)}
                        </td>
                        <td className="tnum px-5 py-3 text-right font-mono text-caption text-mid">
                          {fmtTok(m.tokensIn)}
                        </td>
                        <td className="tnum px-5 py-3 text-right font-mono text-caption text-mid">
                          {fmtTok(m.tokensOut)}
                        </td>
                        {t.errors > 0 && (
                          <td
                            className={`tnum px-5 py-3 text-right font-mono text-caption ${m.errors > 0 ? "text-err" : "text-mid"}`}
                          >
                            {fmtInt(m.errors)}
                          </td>
                        )}
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </Panel>
          )}

          {/* A single 100% bar says nothing — shares need at least two
              accounts to be a share. */}
          {data.byAccount.length > 1 && (
            <Panel title="Share by account" className="mt-4">
              <HBars
                rows={data.byAccount.map((a) => ({
                  label: (
                    <span className="flex items-center gap-2">
                      <ProviderDot provider={a.provider} />
                      {a.label}
                    </span>
                  ),
                  value: a.requests,
                }))}
                formatValue={fmtInt}
              />
            </Panel>
          )}
        </>
      )}
    </Page>
  );
}

import { useState } from "react";
import type { Account } from "../api/types";
import { Button } from "./Button";
import { DangerConfirm } from "./DangerConfirm";
import { LimitBars } from "./LimitBars";
import { ProviderTag, StatusPill } from "./Status";
import { fmtInt, fmtTok, relTime } from "../lib/format";
import { useNow } from "../lib/hooks";

export function AccountCard({
  account,
  onPauseToggle,
  onRemove,
}: {
  account: Account;
  onPauseToggle: (a: Account) => void | Promise<void>;
  onRemove: (a: Account) => void | Promise<void>;
}) {
  const [busy, setBusy] = useState(false);
  const now = useNow(15_000);
  const a = account;

  const run = async (fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
    } finally {
      setBusy(false);
    }
  };

  return (
    <article className="flex flex-col gap-4 rounded-lg border border-line bg-bg1 p-4 sm:p-5">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
            <h3 className="text-body font-medium text-hi">{a.label}</h3>
            <ProviderTag provider={a.provider} />
            {a.plan && (
              <span className="rounded-md border border-line px-1.5 py-px text-caption text-mid">
                {a.plan}
              </span>
            )}
          </div>
          <p
            className="mt-1 truncate font-mono text-fine text-low"
            title={a.email ? `${a.email} · ${a.authFile}` : a.authFile}
          >
            {a.email || a.id}
          </p>
        </div>
        <StatusPill status={a.state} />
      </div>

      {(a.state === "cooldown" || a.state === "error") && (
        <p
          className={
            "rounded-md border px-3 py-2 text-small break-words " +
            (a.state === "cooldown"
              ? "border-warn/30 bg-warn/5 text-warn"
              : "border-err/30 bg-err/5 text-err")
          }
        >
          {a.state === "cooldown" && a.cooldownUntil
            ? `Cooling down — back ${relTime(a.cooldownUntil, now)}`
            : "Needs attention"}
          {a.reason ? ` · ${a.reason}` : ""}
        </p>
      )}

      {/* Live usage windows, straight from the upstream's response headers. */}
      <LimitBars limits={a.limits} now={now} />

      {/* One quiet line instead of a stat grid; token refresh included. */}
      <p className="tnum truncate font-mono text-fine text-low" title="Last 24 hours">
        {fmtInt(a.requests24h)} requests
        {" · "}
        {fmtTok(a.tokensIn24h)} in / {fmtTok(a.tokensOut24h)} out
        {a.lastRefreshAt ? ` · refreshed ${relTime(a.lastRefreshAt, now)}` : ""}
      </p>

      <footer className="flex items-center justify-between border-t border-line pt-3">
        <Button
          variant="ghost"
          size="sm"
          title={
            a.state === "paused"
              ? "Resume — routes requests to this account again"
              : "Pause — stops routing to this account until you resume"
          }
          disabled={busy}
          onClick={() => run(async () => onPauseToggle(a))}
        >
          {a.state === "paused" ? "Resume" : "Pause"}
        </Button>
        <DangerConfirm
          label="Remove"
          confirmLabel="Remove account?"
          onConfirm={() => run(async () => onRemove(a))}
        />
      </footer>
    </article>
  );
}

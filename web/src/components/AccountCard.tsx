import { useState } from "react";
import type { Account } from "../api/types";
import { Button } from "./Button";
import { DangerConfirm } from "./DangerConfirm";
import { LimitBars } from "./LimitBars";
import { ProviderDot, ProviderTag, StatusPill } from "./Status";
import { fmtInt, fmtTok, relTime } from "../lib/format";
import { useNow } from "../lib/hooks";
export function AccountCard({
  account: a,
  onPauseToggle,
  onRemove,
}: {
  account: Account;
  onPauseToggle: (a: Account) => void | Promise<void>;
  onRemove: (a: Account) => void | Promise<void>;
}) {
  const [busy, setBusy] = useState(false);
  const now = useNow();
  const run = async (fn: () => void | Promise<void>) => {
    if (busy) return;
    setBusy(true);
    try {
      await fn();
    } finally {
      setBusy(false);
    }
  };
  return (
    <article className="p-4 md:p-5">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <div className="flex min-w-0 items-center gap-2">
            <ProviderDot provider={a.provider} />
            <h2 className="truncate text-lead font-medium" title={a.label}>
              {a.label}
            </h2>
          </div>
          <p
            className="mt-2 truncate text-caption text-low"
            title={a.email || a.id}
          >
            {a.email || a.id}
          </p>
        </div>
        <StatusPill status={a.state} />
      </div>
      <div className="mt-3 flex flex-wrap items-center gap-3">
        <ProviderTag provider={a.provider} />
        {a.plan && <span className="text-caption text-low">{a.plan}</span>}
        <span className="text-caption text-low">
          Last request {relTime(a.lastSeenAt, now)}
        </span>
      </div>
      {(a.state === "cooldown" || a.state === "error") && (
        <p className="mt-3 break-words text-small text-warn">
          {a.cooldownUntil
            ? `Back ${relTime(a.cooldownUntil, now)}. `
            : "Check the credentials. "}
          {a.reason}
        </p>
      )}
      <div className="mt-4 max-w-xl lg:max-w-none">
        <LimitBars limits={a.limits} now={now} />
        {a.limits && (
          <p className="mt-3 text-caption text-low">
            Recorded {relTime(a.limits.capturedAt, now)}
          </p>
        )}
      </div>
      <footer className="mt-3 flex flex-wrap items-center justify-between gap-3">
        <p className="text-caption text-low">
          {fmtInt(a.requests24h)} {a.requests24h === 1 ? "request" : "requests"}{" "}
          in 24h <span className="mx-2">/</span>
          {fmtTok(a.tokensIn24h)} tokens in, {fmtTok(a.tokensOut24h)} out
          {a.lastRefreshAt
            ? ` / refreshed ${relTime(a.lastRefreshAt, now)}`
            : ""}
        </p>
        <div className="flex items-center gap-2">
          <Button
            size="sm"
            disabled={busy}
            onClick={() => void run(() => onPauseToggle(a))}
          >
            {a.state === "paused" ? "Resume" : "Pause"}
          </Button>
          <DangerConfirm
            target={a.label}
            label="Remove"
            confirmLabel="Remove account?"
            onConfirm={() => run(() => onRemove(a))}
          />
        </div>
      </footer>
    </article>
  );
}

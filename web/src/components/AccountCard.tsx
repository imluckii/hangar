import { useState } from "react";
import { motion } from "framer-motion";
import { Pause, Play, RefreshCw } from "lucide-react";
import type { Account } from "../api/types";
import { Button } from "./Button";
import { DangerConfirm } from "./DangerConfirm";
import { LimitBars } from "./LimitBars";
import { ProviderTag, StatusPill } from "./Status";
import { fmtInt, fmtTok, relTime } from "../lib/format";
import { useNow } from "../lib/hooks";

export function AccountCard({
  account,
  index = 0,
  onPauseToggle,
  onRemove,
}: {
  account: Account;
  /** Position in the grid; drives the staggered entrance. */
  index?: number;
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
    <motion.article
      layout
      initial={{ opacity: 0, y: 12 }}
      animate={{ opacity: 1, y: 0 }}
      exit={{ opacity: 0, scale: 0.98 }}
      transition={{
        duration: 0.2,
        delay: Math.min(index * 0.045, 0.24),
        ease: [0.22, 1, 0.36, 1],
      }}
      className="flex flex-col gap-4 rounded-lg border border-line bg-bg1 p-4 sm:p-5"
    >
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
        <div className="flex shrink-0 items-center gap-2">
          {busy && <RefreshCw size={13} className="animate-spin text-low" />}
          <StatusPill status={a.state} />
        </div>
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

      <dl className="grid grid-cols-3 gap-x-4 gap-y-3 border-t border-line pt-4 sm:grid-cols-4">
        <div>
          <dt className="text-caption text-low">Requests 24h</dt>
          <dd className="tnum mt-0.5 font-mono text-caption text-mid">{fmtInt(a.requests24h)}</dd>
        </div>
        <div>
          <dt className="text-caption text-low">Tokens in 24h</dt>
          <dd className="tnum mt-0.5 font-mono text-caption text-mid">{fmtTok(a.tokensIn24h)}</dd>
        </div>
        <div>
          <dt className="text-caption text-low">Tokens out 24h</dt>
          <dd className="tnum mt-0.5 font-mono text-caption text-mid">{fmtTok(a.tokensOut24h)}</dd>
        </div>
        <div className="col-span-3 sm:col-span-1">
          <dt className="text-caption text-low">Token refresh</dt>
          <dd className="mt-0.5 text-caption text-mid">
            {a.lastRefreshAt ? relTime(a.lastRefreshAt, now) : "—"}
          </dd>
        </div>
      </dl>

      {/* Live usage windows, straight from the upstream's response headers. */}
      <div className="border-t border-line pt-4">
        <LimitBars limits={a.limits} now={now} />
      </div>

      <footer className="flex items-center justify-between border-t border-line pt-3">
        <Button
          variant="ghost"
          size="sm"
          disabled={busy}
          onClick={() => run(async () => onPauseToggle(a))}
        >
          {a.state === "paused" ? <Play size={13} /> : <Pause size={13} />}
          {a.state === "paused" ? "Enable" : "Pause"}
        </Button>
        <DangerConfirm
          label="Remove"
          confirmLabel="Remove account?"
          onConfirm={() => run(async () => onRemove(a))}
        />
      </footer>
    </motion.article>
  );
}

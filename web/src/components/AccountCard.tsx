import { useState } from "react";
import { motion } from "framer-motion";
import { Pause, Play, RefreshCw } from "lucide-react";
import type { Account } from "../api/types";
import { Button } from "./Button";
import { DangerConfirm } from "./DangerConfirm";
import { ProviderTag, StatusPill } from "./Status";
import { WindowCell } from "./charts/WindowBar";
import { fmtInt, fmtTok, relTime } from "../lib/format";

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
      transition={{ duration: 0.2, ease: [0.22, 1, 0.36, 1] }}
      className="flex flex-col gap-4 rounded-lg border border-line bg-bg1 p-5"
    >
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
            <h3 className="text-[14.5px] font-medium text-hi">{a.label}</h3>
            <ProviderTag provider={a.provider} />
            <span className="rounded border border-line px-1.5 py-px text-[11px] text-mid">
              {a.plan}
            </span>
          </div>
          <p className="mt-1 truncate font-mono text-[11.5px] text-low">{a.email}</p>
        </div>
        <div className="flex shrink-0 items-center gap-2">
          {busy && <RefreshCw size={13} className="animate-spin text-low" />}
          <StatusPill status={a.status} />
        </div>
      </div>

      <div className="grid grid-cols-1 gap-x-6 gap-y-3 sm:grid-cols-2">
        <WindowCell name="5h" window={a.fiveHour} />
        <WindowCell name="weekly" window={a.weekly} />
      </div>

      <dl className="grid grid-cols-2 gap-x-6 gap-y-1.5 border-t border-line pt-4 sm:grid-cols-4">
        <div>
          <dt className="text-[11px] text-low">Tokens today</dt>
          <dd className="tnum mt-0.5 font-mono text-[12px] text-mid">
            {fmtTok(a.tokensToday.in)} in / {fmtTok(a.tokensToday.out)} out
          </dd>
        </div>
        <div>
          <dt className="text-[11px] text-low">Requests 24h</dt>
          <dd className="tnum mt-0.5 font-mono text-[12px] text-mid">{fmtInt(a.requests24h)}</dd>
        </div>
        <div>
          <dt className="text-[11px] text-low">Token refresh</dt>
          <dd className="mt-0.5 text-[12px] text-mid">{relTime(a.lastRefreshAt)}</dd>
        </div>
        <div>
          <dt className="text-[11px] text-low">Last used</dt>
          <dd className="mt-0.5 text-[12px] text-mid">{relTime(a.lastUsedAt)}</dd>
        </div>
      </dl>

      <footer className="flex items-center justify-between border-t border-line pt-3">
        <Button
          variant="ghost"
          size="sm"
          disabled={busy}
          onClick={() => run(async () => onPauseToggle(a))}
        >
          {a.status === "paused" ? <Play size={13} /> : <Pause size={13} />}
          {a.status === "paused" ? "Enable" : "Pause"}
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

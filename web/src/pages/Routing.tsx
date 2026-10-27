import { useEffect, useMemo, useState } from "react";
import { motion } from "framer-motion";
import { Minus, Plus } from "lucide-react";
import { api } from "../api/client";
import type { Account, Routing, RoutingStrategy } from "../api/types";
import { Page, PageLoading } from "../components/Page";
import { PageHeader, Panel } from "../components/Panel";
import { Button, IconButton } from "../components/Button";
import { Segmented } from "../components/Segmented";
import { Toggle } from "../components/Toggle";
import { Input } from "../components/Field";
import { ProviderDot } from "../components/Status";
import { useToast } from "../components/Toast";
import { cn } from "../lib/cn";

const STRATEGY_COPY: Record<RoutingStrategy, string> = {
  "fill-first":
    "Requests go to the first healthy account in priority order. The rest stay warm as backups and take over on failure or quota.",
  "round-robin": "Requests spread evenly across every healthy account, one after another.",
  weighted:
    "Each request picks an account by weight — useful when some plans have more headroom than others.",
};

const RETRY_CODES = ["408", "429", "500", "502", "503", "504", "empty-stream"];

export default function RoutingPage() {
  const [loaded, setLoaded] = useState<Routing | null>(null);
  const [draft, setDraft] = useState<Routing | null>(null);
  const [accounts, setAccounts] = useState<Account[]>([]);
  const [saving, setSaving] = useState(false);
  const toast = useToast();

  useEffect(() => {
    let alive = true;
    Promise.all([api.routing.get(), api.accounts.list()]).then(([r, accs]) => {
      if (!alive) return;
      setLoaded(r);
      setDraft(structuredClone(r));
      setAccounts(accs);
    });
    return () => {
      alive = false;
    };
  }, []);

  const dirty = useMemo(
    () => loaded != null && draft != null && JSON.stringify(loaded) !== JSON.stringify(draft),
    [loaded, draft],
  );

  if (!draft || !loaded) return <PageLoading rows={3} />;

  const patch = (fn: (d: Routing) => void) =>
    setDraft((prev) => {
      const next = structuredClone(prev!);
      fn(next);
      return next;
    });

  const save = async () => {
    setSaving(true);
    try {
      const saved = await api.routing.save(draft);
      setLoaded(saved);
      setDraft(structuredClone(saved));
      toast("Routing saved — config hot-reloaded");
    } finally {
      setSaving(false);
    }
  };

  return (
    <Page>
      <PageHeader
        title="Routing"
        description="How the pool picks an account for each request, and what happens when one fails."
      />

      <div className="grid grid-cols-1 gap-4 xl:grid-cols-2">
        <Panel title="Strategy">
          <Segmented<RoutingStrategy>
            options={[
              { value: "fill-first", label: "Fill first" },
              { value: "round-robin", label: "Round robin" },
              { value: "weighted", label: "Weighted" },
            ]}
            value={draft.strategy}
            onChange={(v) => patch((d) => void (d.strategy = v))}
          />
          <p className="mt-3 min-h-10 text-[13px] leading-5 text-mid">{STRATEGY_COPY[draft.strategy]}</p>
        </Panel>

        <Panel title="Failover">
          <p className="text-[12px] text-mid">Retry a request on another account when it returns</p>
          <div className="mt-2.5 flex flex-wrap gap-1.5">
            {RETRY_CODES.map((code) => {
              const on = draft.failover.retryOn.includes(code);
              return (
                <button
                  key={code}
                  onClick={() =>
                    patch((d) => {
                      d.failover.retryOn = on
                        ? d.failover.retryOn.filter((c) => c !== code)
                        : [...d.failover.retryOn, code];
                    })
                  }
                  className={cn(
                    "cursor-pointer rounded-full border px-2.5 py-1 font-mono text-[11.5px] transition-colors duration-150",
                    on
                      ? "border-accent/50 bg-accent/10 text-accent"
                      : "border-line2 text-mid hover:border-low hover:text-hi",
                  )}
                >
                  {code === "empty-stream" ? "empty stream" : code}
                </button>
              );
            })}
          </div>

          <div className="mt-5 grid grid-cols-2 gap-4">
            <div>
              <p className="mb-1.5 text-[12px] text-mid">Max retries per request</p>
              <div className="flex h-9 items-center rounded-md border border-line2 bg-bg0">
                <IconButton
                  label="Fewer retries"
                  className="size-8"
                  disabled={draft.failover.maxRetries <= 0}
                  onClick={() => patch((d) => void (d.failover.maxRetries--))}
                >
                  <Minus size={13} />
                </IconButton>
                <span className="tnum w-8 text-center font-mono text-[13px] text-hi">
                  {draft.failover.maxRetries}
                </span>
                <IconButton
                  label="More retries"
                  className="size-8"
                  disabled={draft.failover.maxRetries >= 5}
                  onClick={() => patch((d) => void (d.failover.maxRetries++))}
                >
                  <Plus size={13} />
                </IconButton>
              </div>
            </div>
            <div>
              <p className="mb-1.5 text-[12px] text-mid">Cooldown after quota hit</p>
              <div className="flex items-center gap-2">
                <Input
                  type="number"
                  min={1}
                  max={240}
                  value={draft.failover.cooldownMinutes}
                  onChange={(e) =>
                    patch((d) => void (d.failover.cooldownMinutes = Number(e.target.value) || 1))
                  }
                  className="w-24"
                />
                <span className="text-[12.5px] text-low">minutes</span>
              </div>
            </div>
          </div>

          <div className="mt-5 flex items-center justify-between border-t border-line pt-4">
            <div>
              <p className="text-[13px] text-hi">Rebind on quota errors</p>
              <p className="text-[12px] text-low">429 moves the session to another account instead of failing.</p>
            </div>
            <Toggle
              label="Rebind on quota"
              checked={draft.failover.rebindOnQuota}
              onChange={(v) => patch((d) => void (d.failover.rebindOnQuota = v))}
            />
          </div>
        </Panel>

        <Panel title="Weights">
          <p className="mb-4 text-[12px] text-low">
            Used by the weighted strategy; fill-first uses them to order backups.
          </p>
          <div className="flex flex-col gap-4">
            {accounts.map((a) => (
              <div key={a.id} className="grid grid-cols-[130px_1fr_36px] items-center gap-4">
                <span className="flex items-center gap-2 text-[13px] text-hi">
                  <ProviderDot provider={a.provider} />
                  {a.label}
                </span>
                <input
                  type="range"
                  min={0}
                  max={100}
                  value={draft.weights[a.id] ?? 0}
                  onChange={(e) =>
                    patch((d) => void (d.weights[a.id] = Number(e.target.value)))
                  }
                  className="h-1.5 w-full cursor-pointer accent-accent"
                  aria-label={`${a.label} weight`}
                />
                <span className="tnum text-right font-mono text-[12.5px] text-mid">
                  {draft.weights[a.id] ?? 0}
                </span>
              </div>
            ))}
          </div>
        </Panel>

        <Panel title="Session affinity">
          <p className="text-[12px] text-low">
            Pin a conversation to one account so its prompt cache stays warm, even across failover.
          </p>
          <div className="mt-4 flex items-center justify-between">
            <p className="text-[13px] text-hi">Enable affinity</p>
            <Toggle
              label="Enable affinity"
              checked={draft.affinity.enabled}
              onChange={(v) => patch((d) => void (d.affinity.enabled = v))}
            />
          </div>
          <div className={cn("mt-4 grid grid-cols-2 gap-4", !draft.affinity.enabled && "opacity-40 pointer-events-none")}>
            <div>
              <p className="mb-1.5 text-[12px] text-mid">Affinity TTL</p>
              <div className="flex items-center gap-2">
                <Input
                  type="number"
                  min={1}
                  max={1440}
                  value={draft.affinity.ttlMinutes}
                  onChange={(e) =>
                    patch((d) => void (d.affinity.ttlMinutes = Number(e.target.value) || 1))
                  }
                  className="w-24"
                />
                <span className="text-[12.5px] text-low">minutes</span>
              </div>
            </div>
            <div>
              <p className="mb-1.5 text-[12px] text-mid">Sticky key</p>
              <Segmented
                size="sm"
                options={[
                  { value: "auto", label: "Auto" },
                  { value: "session-header", label: "Session header" },
                  { value: "prompt-cache-key", label: "Cache key" },
                ]}
                value={draft.affinity.key}
                onChange={(v) => patch((d) => void (d.affinity.key = v))}
              />
            </div>
          </div>
        </Panel>
      </div>

      <motion.div
        initial={false}
        animate={{ opacity: dirty ? 1 : 0, y: dirty ? 0 : 12, pointerEvents: dirty ? "auto" : "none" }}
        transition={{ duration: 0.2, ease: "easeOut" }}
        className="sticky bottom-6 z-20 mt-4 flex items-center justify-between rounded-lg border border-line2 bg-bg2 px-5 py-3.5 shadow-[0_12px_48px_rgba(0,0,0,0.5)]"
      >
        <p className="text-[13px] text-mid">Unsaved routing changes</p>
        <div className="flex gap-2">
          <Button
            variant="ghost"
            onClick={() => {
              setDraft(structuredClone(loaded));
            }}
          >
            Discard
          </Button>
          <Button variant="primary" onClick={save} disabled={saving}>
            {saving ? "Saving" : "Save changes"}
          </Button>
        </div>
      </motion.div>
    </Page>
  );
}

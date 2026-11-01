import { useEffect, useMemo, useState } from "react";
import { Minus, Plus } from "lucide-react";
import { api } from "../api/client";
import type { Routing } from "../api/types";
import { Page, PageLoading } from "../components/Page";
import { PageHeader, Panel } from "../components/Panel";
import { Button, IconButton } from "../components/Button";
import { ControlRow } from "../components/ControlRow";
import { Input } from "../components/Field";
import { Segmented } from "../components/Segmented";
import { Toggle } from "../components/Toggle";
import { useToast } from "../components/Toast";
import { cn } from "../lib/cn";

const STRATEGY_COPY: Record<Routing["strategy"], string> = {
  "fill-first":
    "Requests go to the first healthy account in config order. The rest stay warm as backups and take over on failure or quota.",
  "round-robin": "Requests spread evenly across every healthy account, one after another.",
};

/** Upstream statuses that can fail over per request (no cooldown). */
const TRANSIENT_CODES = [408, 500, 502, 503, 504];

export default function RoutingPage() {
  const [loaded, setLoaded] = useState<Routing | null>(null);
  const [draft, setDraft] = useState<Routing | null>(null);
  const [saving, setSaving] = useState(false);
  const toast = useToast();

  useEffect(() => {
    let alive = true;
    api.routing
      .get()
      .then((r) => {
        if (!alive) return;
        setLoaded(r);
        setDraft(structuredClone(r));
      })
      .catch((e) => toast(e instanceof Error ? e.message : "Could not load routing", "err"));
    return () => {
      alive = false;
    };
  }, [toast]);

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
      toast("Routing saved. config.yaml was written and applies right away");
    } catch (e) {
      toast(e instanceof Error ? e.message : "Could not save routing. Try again", "err");
    } finally {
      setSaving(false);
    }
  };

  return (
    <Page>
      <PageHeader
        title="Routing"
        description="How requests pick an account, and what happens on failure."
      />

      <div className="grid grid-cols-1 gap-3 xl:grid-cols-2">
        <Panel title="Strategy">
          <Segmented<Routing["strategy"]>
            ariaLabel="Routing strategy"
            options={[
              { value: "fill-first", label: "Fill first" },
              { value: "round-robin", label: "Round robin" },
            ]}
            value={draft.strategy}
            onChange={(v) => patch((d) => void (d.strategy = v))}
          />
          <p className="mt-3 min-h-10 text-small leading-5 text-mid">
            {STRATEGY_COPY[draft.strategy]}
          </p>
        </Panel>

        <Panel title="Session affinity">
          <ControlRow
            control={
              <Toggle
                label="Enable affinity: pin each conversation to one account so its prompt cache stays warm"
                checked={draft.sessionAffinity}
                onChange={(v) => patch((d) => void (d.sessionAffinity = v))}
              />
            }
          >
            <p className="text-caption leading-5 text-low">
              {draft.sessionAffinity
                ? `On: a conversation stays on one account for ${draft.affinityTtlMin} min, so its prompt cache stays warm.`
                : "Off. Every request picks an account fresh."}
            </p>
          </ControlRow>
          <div
            className={cn(
              "mt-3 transition-opacity duration-150",
              !draft.sessionAffinity && "pointer-events-none opacity-40",
            )}
          >
            <p className="mb-1.5 text-caption text-mid">Affinity TTL</p>
            <div className="flex items-center gap-2">
              <div className="w-24">
                <Input
                  type="number"
                  min={1}
                  max={1440}
                  value={draft.affinityTtlMin}
                  onChange={(e) =>
                    patch((d) => void (d.affinityTtlMin = Math.max(1, Number(e.target.value) || 1)))
                  }
                />
              </div>
              <span className="text-caption text-low">minutes</span>
            </div>
          </div>
        </Panel>

        <Panel title="Failover" className="xl:col-span-2">
          <p className="text-caption text-mid">
            Retry a request on another account when the upstream returns
          </p>
          <div className="mt-2 flex flex-wrap gap-2">
            {TRANSIENT_CODES.map((code) => {
              const on = draft.failover.transientStatuses.includes(code);
              return (
                <button
                  key={code}
                  onClick={() =>
                    patch((d) => {
                      d.failover.transientStatuses = on
                        ? d.failover.transientStatuses.filter((c) => c !== code)
                        : [...d.failover.transientStatuses, code].sort((a, b) => a - b);
                    })
                  }
                  className={cn(
                    "hit tnum inline-flex cursor-pointer items-center rounded-md border px-2 py-1 font-mono text-caption leading-4 transition-colors duration-150 active:scale-[0.96]",
                    on
                      ? "border-accent/50 bg-accent/10 text-accent"
                      : "border-line2 text-mid hover:border-low hover:text-hi",
                  )}
                >
                  {code}
                </button>
              );
            })}
          </div>
          <p className="mt-3 text-caption text-low">
            429s always start a cooldown instead. A 200 response that streams nothing
            also retries on another account.
          </p>

          <div className="mt-4 grid grid-cols-1 gap-3 sm:grid-cols-2 sm:gap-6">
            <div className="flex items-center justify-between gap-3">
              <p className="text-caption text-mid">Total attempts per request</p>
              <div className="flex h-11 w-40 shrink-0 items-center justify-between rounded-md border border-line2 bg-bg0 sm:h-9">
                <IconButton
                  label="Fewer attempts"
                  className="hit size-11 sm:size-8"
                  disabled={draft.failover.maxAttempts <= 1}
                  onClick={() => patch((d) => void (d.failover.maxAttempts--))}
                >
                  <Minus size={13} />
                </IconButton>
                <span className="tnum w-8 text-center font-mono text-small text-hi">
                  {draft.failover.maxAttempts}
                </span>
                <IconButton
                  label="More attempts"
                  className="hit size-11 sm:size-8"
                  disabled={draft.failover.maxAttempts >= 5}
                  onClick={() => patch((d) => void (d.failover.maxAttempts++))}
                >
                  <Plus size={13} />
                </IconButton>
              </div>
            </div>
            <div>
              <p className="mb-1.5 text-caption text-mid">Cooldown after quota / auth errors</p>
              <div className="flex items-center gap-2">
                <div className="w-24">
                  <Input
                    type="number"
                    min={1}
                    max={240}
                    value={draft.failover.cooldownMin}
                    onChange={(e) =>
                      patch((d) => void (d.failover.cooldownMin = Math.max(1, Number(e.target.value) || 1)))
                    }
                  />
                </div>
                <span className="text-caption text-low">minutes</span>
              </div>
            </div>
          </div>
        </Panel>
      </div>

      {dirty && (
        <div className="save-dock sticky z-20 mt-3 flex flex-col gap-3 rounded-lg border border-line2 bg-bg2 px-4 py-3 shadow-[0_12px_48px_rgba(0,0,0,0.5)] sm:flex-row sm:items-center sm:justify-between md:px-5">
          <p className="text-small text-mid">Unsaved routing changes</p>
          <div className="flex gap-2">
            <Button
              variant="ghost"
              className="flex-1 sm:flex-none"
              onClick={() => {
                setDraft(structuredClone(loaded));
              }}
            >
              Discard
            </Button>
            <Button variant="primary" className="flex-1 sm:flex-none" onClick={save} disabled={saving}>
              {saving ? "Saving" : "Save changes"}
            </Button>
          </div>
        </div>
      )}
    </Page>
  );
}

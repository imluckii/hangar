import { useEffect, useState } from "react";
import { api } from "../api/client";
import type { Routing } from "../api/types";
import { Page, PageError, PageLoading } from "../components/Page";
import { PageHeader, Panel } from "../components/Panel";
import { Button } from "../components/Button";
import { ControlRow } from "../components/ControlRow";
import { Field, Input, NumField } from "../components/Field";
import { Segmented } from "../components/Segmented";
import { Toggle } from "../components/Toggle";
import { useToast } from "../components/Toast";
export default function RoutingPage() {
  const [loaded, setLoaded] = useState<Routing | null>(null),
    [draft, setDraft] = useState<Routing | null>(null),
    [error, setError] = useState<string | null>(null),
    [saving, setSaving] = useState(false),
    [attempt, setAttempt] = useState(0);
  const [model, setModel] = useState(""),
    [owner, setOwner] = useState("codex");
  const toast = useToast();
  useEffect(() => {
    let alive = true;
    api.routing
      .get()
      .then((r) => {
        if (alive) {
          setLoaded(r);
          setDraft(structuredClone(r));
          setError(null);
        }
      })
      .catch((e) => {
        if (alive) setError(e.message);
      });
    return () => {
      alive = false;
    };
  }, [attempt]);
  if (!loaded || !draft)
    return error ? (
      <PageError
        title="Routing"
        message={error}
        onRetry={() => {
          setError(null);
          setAttempt((n) => n + 1);
        }}
      />
    ) : (
      <PageLoading />
    );
  const patch = (fn: (d: Routing) => void) =>
    setDraft((prev) => {
      const next = structuredClone(prev!);
      fn(next);
      return next;
    });
  const dirty = JSON.stringify(loaded) !== JSON.stringify(draft);
  const save = async () => {
    if (saving) return;
    setSaving(true);
    try {
      const saved = await api.routing.save(draft);
      setLoaded(saved);
      setDraft(structuredClone(saved));
      toast("Routing saved");
    } catch (e) {
      toast(
        e instanceof Error ? e.message : "Couldn’t save routing. Try again.",
        "err",
      );
    } finally {
      setSaving(false);
    }
  };
  const codes = [
    ...new Set([408, 500, 502, 503, 504, ...draft.failover.transientStatuses]),
  ].sort((a, b) => a - b);
  return (
    <Page>
      <PageHeader
        title="Routing"
        description="Choose how requests select accounts and recover from failures."
      />
      <fieldset disabled={saving} className="flex min-w-0 flex-col gap-3">
        <Panel title="Account selection">
          <Segmented
            ariaLabel="Routing strategy"
            value={draft.strategy}
            onChange={(v) =>
              patch((d) => {
                d.strategy = v;
              })
            }
            options={[
              { value: "fill-first", label: "Fill first" },
              { value: "round-robin", label: "Round robin" },
            ]}
          />
          <p className="mt-4 max-w-prose text-small leading-6 text-mid">
            {draft.strategy === "fill-first"
              ? "Use the first healthy account, sorted by label, credential path, then id. Keep the others available for failover."
              : "Spread new selections across healthy accounts. Session affinity can keep later requests on the same account."}
          </p>
        </Panel>
        <Panel title="Session affinity">
          <ControlRow
            title="Keep conversations on one account"
            control={
              <Toggle
                label="Enable session affinity"
                checked={draft.sessionAffinity}
                onChange={(v) =>
                  patch((d) => {
                    d.sessionAffinity = v;
                  })
                }
              />
            }
          >
            <p className="mt-2 text-small leading-6 text-mid">
              Reuse the account’s prompt cache until the affinity expires or the
              account becomes unavailable.
            </p>
          </ControlRow>
          <div className="mt-4 max-w-xs">
            <Field label="Affinity lifetime, minutes">
              <NumField
                aria-label="Affinity lifetime, minutes"
                disabled={!draft.sessionAffinity}
                min={1}
                max={43200}
                value={draft.affinityTtlMin}
                onCommit={(n) =>
                  patch((d) => {
                    d.affinityTtlMin = n;
                    delete d.affinityTtlRaw;
                  })
                }
              />
            </Field>
          </div>
        </Panel>
        <Panel title="Failover">
          <p className="text-small text-mid">
            Retry these statuses on another account.
          </p>
          <div className="mt-3 flex flex-wrap gap-2">
            {codes.map((code) => (
              <button
                type="button"
                key={code}
                aria-pressed={draft.failover.transientStatuses.includes(code)}
                onClick={() =>
                  patch((d) => {
                    d.failover.transientStatuses =
                      d.failover.transientStatuses.includes(code)
                        ? d.failover.transientStatuses.filter((c) => c !== code)
                        : [...d.failover.transientStatuses, code].sort(
                            (a, b) => a - b,
                          );
                  })
                }
                className={`min-h-11 cursor-pointer rounded-md px-4 text-small ${draft.failover.transientStatuses.includes(code) ? "bg-accent text-bg0" : "bg-bg0 text-mid"}`}
              >
                {code}
              </button>
            ))}
          </div>
          <p className="mt-3 max-w-prose text-caption leading-5 text-low">
            Quota and authentication failures put the account on cooldown. An
            empty response or transport failure can also retry before any
            response bytes are sent.
          </p>
          <div className="mt-5 grid max-w-xl grid-cols-1 gap-4 sm:grid-cols-2">
            <Field label="Total attempts per request">
              <NumField
                aria-label="Total attempts per request"
                min={1}
                max={20}
                value={draft.failover.maxAttempts}
                onCommit={(n) =>
                  patch((d) => {
                    d.failover.maxAttempts = n;
                  })
                }
              />
            </Field>
            <Field label="Cooldown, minutes">
              <NumField
                aria-label="Cooldown, minutes"
                min={1}
                max={1440}
                value={draft.failover.cooldownMin}
                onCommit={(n) =>
                  patch((d) => {
                    d.failover.cooldownMin = n;
                    delete d.failover.cooldownRaw;
                  })
                }
              />
            </Field>
          </div>
        </Panel>
        <Panel title="Model overrides">
          <p className="mb-3 text-small leading-6 text-mid">
            Send a specific model’s chat requests to one provider.
          </p>
          <div className="flex flex-col gap-3">
            {Object.entries(draft.modelProviders ?? {}).map(
              ([id, provider]) => (
                <div
                  key={id}
                  className="flex min-w-0 items-center justify-between gap-3"
                >
                  <p
                    className="min-w-0 truncate font-mono text-caption"
                    title={id}
                  >
                    {id}
                    <span className="ml-3 text-low">{provider}</span>
                  </p>
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() =>
                      patch((d) => {
                        delete d.modelProviders?.[id];
                      })
                    }
                  >
                    Remove
                  </Button>
                </div>
              ),
            )}
          </div>
          <div className="mt-3 grid grid-cols-1 items-end gap-3 sm:grid-cols-[1fr_180px_auto]">
            <Field label="Model id">
              <Input
                value={model}
                onChange={(e) => setModel(e.target.value)}
                placeholder="Exact model id"
              />
            </Field>
            <Field label="Provider">
              <select
                value={owner}
                onChange={(e) => setOwner(e.target.value)}
                className="h-11 w-full rounded-md border border-line2 bg-bg0 px-3 text-small"
              >
                {["codex", "claude", "opencode-go"].map((p) => (
                  <option key={p}>{p}</option>
                ))}
              </select>
            </Field>
            <Button
              disabled={!model.trim()}
              onClick={() => {
                patch((d) => {
                  d.modelProviders = {
                    ...d.modelProviders,
                    [model.trim()]: owner,
                  };
                });
                setModel("");
              }}
            >
              Add override
            </Button>
          </div>
        </Panel>
      </fieldset>
      {dirty && (
        <div className="save-dock z-20 mt-3 flex flex-wrap items-center justify-between gap-3 rounded-lg border border-line2 bg-bg2 p-4">
          <p className="text-small text-mid">Unsaved routing changes</p>
          <div className="flex gap-2">
            <Button
              variant="ghost"
              disabled={saving}
              onClick={() => setDraft(structuredClone(loaded))}
            >
              Discard
            </Button>
            <Button
              variant="primary"
              disabled={saving}
              onClick={() => void save()}
            >
              {saving ? "Saving" : "Save changes"}
            </Button>
          </div>
        </div>
      )}
    </Page>
  );
}

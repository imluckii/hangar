import { useEffect, useMemo, useState } from "react";
import { Search, X } from "lucide-react";
import { api } from "../api/client";
import type { ModelRow, ModelsState } from "../api/types";
import { Page, PageError, RowsSkeleton } from "../components/Page";
import { PageHeader, Panel } from "../components/Panel";
import { Button } from "../components/Button";
import { Input } from "../components/Field";
import { ControlRow } from "../components/ControlRow";
import { Toggle } from "../components/Toggle";
import { useToast } from "../components/Toast";
import { cn } from "../lib/cn";

/** The staged hidden set derives from server state: hidden rows become
 * qualified provider/id entries, unknown entries ride along untouched. */
const stagedFromState = (s: ModelsState): string[] => [
  ...s.models.filter((m) => !m.visible).map((m) => `${m.provider}/${m.id}`),
  ...s.unknownHidden,
];

interface Group {
  provider: string;
  rows: ModelRow[];
  visible: number;
}

export default function ModelsPage() {
  const [loadError, setLoadError] = useState<string | null>(null);
  const [attempt, setAttempt] = useState(0);
  const [state, setState] = useState<ModelsState | null>(null);
  const [staged, setStaged] = useState<string[]>([]);
  const [query, setQuery] = useState("");
  const [saving, setSaving] = useState(false);
  const toast = useToast();

  useEffect(() => {
    let alive = true;
    api.models
      .list()
      .then((s) => {
        if (!alive) return;
        setState(s);
        setStaged(stagedFromState(s));
      })
      .catch((e) => {
        if (alive)
          setLoadError(
            e instanceof Error ? e.message : "Couldn’t load models. Try again.",
          );
      });
    return () => {
      alive = false;
    };
  }, [toast, attempt]);

  // ids served by more than one provider get an "also on" note: the rows
  // are separate visibilities even though the merged list shows one.
  const providersOf = useMemo(() => {
    const byId = new Map<string, Set<string>>();
    for (const m of state?.models ?? []) {
      const set = byId.get(m.id) ?? new Set<string>();
      set.add(m.provider);
      byId.set(m.id, set);
    }
    return byId;
  }, [state]);

  const hiddenSet = useMemo(() => new Set(staged), [staged]);

  // Grouping mirrors the engine's merge order (codex, claude, opencode-go);
  // the server already sends rows in that order.
  const groups = useMemo<Group[]>(() => {
    if (!state) return [];
    const q = query.trim().toLowerCase();
    const order: string[] = [];
    const byProvider = new Map<string, ModelRow[]>();
    for (const m of state.models) {
      if (q && !m.id.toLowerCase().includes(q)) continue;
      if (!byProvider.has(m.provider)) {
        byProvider.set(m.provider, []);
        order.push(m.provider);
      }
      byProvider.get(m.provider)!.push(m);
    }
    return order.map((provider) => {
      const rows = byProvider.get(provider)!;
      return {
        provider,
        rows,
        visible: rows.filter((r) => !hiddenSet.has(`${r.provider}/${r.id}`))
          .length,
      };
    });
  }, [state, query, hiddenSet]);

  const unknown = useMemo(
    () =>
      staged.filter(
        (e) => !state?.models.some((m) => e === `${m.provider}/${m.id}`),
      ),
    [staged, state],
  );
  const hiddenRowCount = staged.length - unknown.length;
  const codexStaged = staged.some((e) => e.startsWith("codex/"));
  const dirty = useMemo(() => {
    if (!state) return false;
    const a = [...staged].sort();
    const b = [...stagedFromState(state)].sort();
    return a.join("\n") !== b.join("\n");
  }, [staged, state]);

  if (loadError && !state)
    return (
      <PageError
        title="Models"
        message={loadError}
        onRetry={() => {
          setLoadError(null);
          setAttempt((n) => n + 1);
        }}
      />
    );
  if (!state) return <RowsSkeleton rows={8} />;

  const toggle = (row: ModelRow) => {
    const qualified = `${row.provider}/${row.id}`;
    setStaged((prev) =>
      prev.includes(qualified)
        ? prev.filter((e) => e !== qualified)
        : [...prev, qualified],
    );
  };

  const save = async () => {
    setSaving(true);
    try {
      const next = await api.models.save(staged);
      setState(next);
      setStaged(stagedFromState(next));
      toast("Visibility saved. The model list updates right away");
    } catch (e) {
      toast(
        e instanceof Error ? e.message : "Could not save visibility. Try again",
        "err",
      );
    } finally {
      setSaving(false);
    }
  };

  return (
    <Page>
      <PageHeader
        title="Models"
        description="Choose which provider models clients can see and request."
      />

      <Panel bodyClassName="!p-0">
        <div className="border-b border-line px-4 py-3 md:px-5">
          <div className="relative">
            <Search
              size={14}
              className="pointer-events-none absolute top-1/2 left-3 -translate-y-1/2 text-low"
            />
            <Input
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder="Search models"
              aria-label="Search models by id"
              className="pl-9 pr-11 lg:pl-9 lg:pr-11"
            />
            {query && (
              <button
                type="button"
                aria-label="Clear search"
                onClick={() => setQuery("")}
                className="absolute top-1/2 right-0 flex size-11 items-center justify-center -translate-y-1/2 cursor-pointer text-low hover:text-hi"
              >
                <X size={14} />
              </button>
            )}
          </div>
        </div>

        {unknown.length > 0 && (
          <details className="border-b border-line px-4 py-3 md:px-5">
            <summary className="min-h-11 cursor-pointer content-center text-caption text-mid">
              {unknown.length} hidden{" "}
              {unknown.length === 1 ? "model isn’t" : "models aren’t"} listed
              now
            </summary>
            <p className="mt-2 text-caption text-low">
              If they appear again, they’ll still be hidden. Remove a name to
              allow it again.
            </p>
            <div className="mt-2 flex flex-wrap gap-2">
              {unknown.map((entry) => (
                <span
                  key={entry}
                  className="inline-flex items-center gap-2 max-w-full rounded-md bg-bg2 py-1 pr-1 pl-2 font-mono text-caption text-mid"
                >
                  <span className="min-w-0 truncate" title={entry}>
                    {entry}
                  </span>
                  <button
                    type="button"
                    aria-label={`Stop hiding ${entry}`}
                    onClick={() =>
                      setStaged((prev) => prev.filter((e) => e !== entry))
                    }
                    className="hit flex size-11 cursor-pointer items-center justify-center rounded text-low hover:text-hi"
                  >
                    <X size={11} />
                  </button>
                </span>
              ))}
            </div>
          </details>
        )}

        {groups.length === 0 ? (
          <div className="px-4 py-6 text-center md:px-5">
            {state.models.length === 0 ? (
              <p className="text-small text-mid">
                No models yet. Add an account to see its model list.
              </p>
            ) : (
              <p className="text-small text-mid">No models match the search.</p>
            )}
          </div>
        ) : (
          groups.map((g) => (
            <section key={g.provider}>
              <div className="sticky top-0 z-10 border-b border-line bg-bg1 px-4 py-3 md:px-5">
                <div className="flex flex-wrap items-baseline justify-between gap-3">
                  <h2 className="text-small text-mid">{g.provider}</h2>
                  <p className="tnum text-caption text-low">
                    {g.visible} allowed · {g.rows.length - g.visible} hidden
                  </p>
                </div>
                <ControlRow
                  className="mt-3"
                  control={
                    <span className="w-16 text-center text-caption leading-4 text-mid">
                      Allow requests
                    </span>
                  }
                >
                  <p className="text-caption text-low">Model</p>
                </ControlRow>
              </div>
              <ul className="divide-y divide-line">
                {g.rows.map((row) => {
                  const qualified = `${row.provider}/${row.id}`;
                  const hidden = hiddenSet.has(qualified);
                  const notes: string[] = [];

                  const others = [...(providersOf.get(row.id) ?? [])].filter(
                    (p) => p !== row.provider,
                  );
                  if (others.length > 0)
                    notes.push(`also on ${others.join(", ")}`);
                  return (
                    <li
                      key={qualified}
                      className={cn("px-4 py-3 md:px-5", hidden && "text-mid")}
                    >
                      <ControlRow
                        control={
                          <Toggle
                            label={
                              hidden
                                ? `Show ${row.id}: it returns to the model list and requests work again`
                                : `Hide ${row.id}: it leaves the model list and requests for it are rejected`
                            }
                            disabled={saving}
                            checked={!hidden}
                            onChange={() => toggle(row)}
                          />
                        }
                      >
                        <p
                          className="truncate font-mono text-small text-hi"
                          title={row.id}
                        >
                          {row.id}
                        </p>
                        {notes.length > 0 && (
                          <p className="mt-0.5 truncate text-caption text-low">
                            {notes.join(" · ")}
                          </p>
                        )}
                      </ControlRow>
                    </li>
                  );
                })}
              </ul>
            </section>
          ))
        )}
      </Panel>

      {dirty && (
        <div className="save-dock z-20 mt-3 flex flex-col gap-3 rounded-lg border border-line2 bg-bg2 px-4 py-3 sm:flex-row sm:items-center sm:justify-between md:px-5">
          <div>
            <p className="text-small text-mid">
              {hiddenRowCount} hidden
              {unknown.length > 0 && ` · ${unknown.length} not listed now`}
            </p>
            {codexStaged && (
              <p className="mt-1 text-caption text-warn">
                Hiding codex models affects the codex driver.
              </p>
            )}
          </div>
          <div className="flex gap-2">
            <Button
              variant="ghost"
              className="flex-1 sm:flex-none"
              disabled={saving}
              onClick={() => setStaged(stagedFromState(state))}
            >
              Discard
            </Button>
            <Button
              variant="primary"
              className="flex-1 sm:flex-none"
              onClick={save}
              disabled={saving}
            >
              {saving ? "Saving" : "Save changes"}
            </Button>
          </div>
        </div>
      )}
    </Page>
  );
}

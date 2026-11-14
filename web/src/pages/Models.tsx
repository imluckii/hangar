import { preferences } from "../lib/storage";
import { useEffect, useMemo, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { ChevronDown, Search, X } from "lucide-react";
import { api } from "../api/client";
import type { ModelRow, ModelsState } from "../api/types";
import { Page, PageError, RowsSkeleton, LoadError } from "../components/Page";
import { PageHeader } from "../components/Panel";
import { Button } from "../components/Button";
import { CopyButton } from "../components/CopyButton";
import { Input } from "../components/Field";
import { Modal } from "../components/Modal";
import { Toggle } from "../components/Toggle";
import { useToast } from "../components/Toast";
import { cn } from "../lib/cn";
import { ProviderDot } from "../components/Status";
import type { Provider } from "../api/types";
import { fmtInt, fmtTok, plural } from "../lib/format";
import {
  allowModelRows,
  groupModels,
  hiddenFromState,
  modelKey,
} from "../lib/models";

const COLLAPSED_KEY = "hangar-models-collapsed-groups";
const EXPANDED_KEY = "hangar-models-expanded-rows";

/** Stored view state: tolerate garbage, keep only string lists. */
function loadList(key: string): string[] {
  try {
    const parsed: unknown = JSON.parse(preferences.getItem(key) ?? "[]");
    return Array.isArray(parsed)
      ? parsed.filter((entry): entry is string => typeof entry === "string")
      : [];
  } catch {
    return [];
  }
}

function DetailLine({
  label,
  value,
}: {
  label: string;
  value?: string | null;
}) {
  if (value === undefined || value === null || value === "") return null;
  return (
    <p className="flex min-w-0 gap-2 text-caption text-mid">
      <span className="w-28 shrink-0 text-mid">{label}</span>
      <span className="min-w-0 break-all">{value}</span>
    </p>
  );
}

interface BulkChange {
  provider: string;
  rows: ModelRow[];
  allowed: boolean;
  changed: number;
  outsideSearch: number;
}

export default function ModelsPage() {
  const [state, setState] = useState<ModelsState | null>(null);
  const [hidden, setHidden] = useState<string[]>([]);
  const [query, setQuery] = useState("");
  const [loadError, setLoadError] = useState<string | null>(null);
  const [mutationError, setMutationError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [bulk, setBulk] = useState<BulkChange | null>(null);
  const [attempt, setAttempt] = useState(0);
  const [collapsed, setCollapsed] = useState<string[]>(() =>
    loadList(COLLAPSED_KEY),
  );
  const [expandedRows, setExpandedRows] = useState<string[]>(() =>
    loadList(EXPANDED_KEY),
  );
  const savingRef = useRef(false);
  const alive = useRef(true);
  const toast = useToast();
  const searchRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    alive.current = true;
    let current = true;
    api.models
      .list()
      .then((next) => {
        if (!current) return;
        setState(next);
        setHidden(hiddenFromState(next));
        setLoadError(null);
        setMutationError(null);
      })
      .catch((error) => {
        if (current)
          setLoadError(
            error instanceof Error
              ? error.message
              : "Couldn’t load models. Try again.",
          );
      });
    return () => {
      current = false;
      alive.current = false;
    };
  }, [attempt]);

  const groups = useMemo(
    () => groupModels(state?.models ?? [], hidden, query),
    [state, hidden, query],
  );
  const hiddenSet = useMemo(() => new Set(hidden), [hidden]);
  const unknown =
    state?.unknownHidden.filter((entry) => hiddenSet.has(entry)) ?? [];

  useEffect(() => {
    preferences.setItem(COLLAPSED_KEY, JSON.stringify(collapsed));
  }, [collapsed]);
  useEffect(() => {
    preferences.setItem(EXPANDED_KEY, JSON.stringify(expandedRows));
  }, [expandedRows]);

  // Search overrides collapse: matching rows must be visible.
  const searching = query.trim().length > 0;
  const isCollapsed = (provider: string) =>
    !searching && collapsed.includes(provider);

  // "/" focuses search from anywhere on the page.
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== "/" || event.metaKey || event.ctrlKey || event.altKey)
        return;
      const el = document.activeElement;
      if (
        el instanceof HTMLElement &&
        ["INPUT", "TEXTAREA", "SELECT"].includes(el.tagName)
      )
        return;
      event.preventDefault();
      searchRef.current?.querySelector("input")?.focus();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  const reload = () => {
    setLoadError(null);
    setAttempt((n) => n + 1);
  };
  const clearSearch = () => {
    setQuery("");
    searchRef.current?.querySelector("input")?.focus();
  };

  const persist = async (next: string[]): Promise<boolean> => {
    if (savingRef.current || !state) return false;
    savingRef.current = true;
    const previous = hidden;
    setHidden(next);
    setSaving(true);
    setMutationError(null);
    try {
      const saved = await api.models.save(next);
      if (alive.current) {
        setState(saved);
        setHidden(hiddenFromState(saved));
      }
      return true;
    } catch (error) {
      if (alive.current) {
        setHidden(previous);
        setMutationError(
          error instanceof Error
            ? error.message
            : "Couldn’t save model access. Try again.",
        );
      }
      return false;
    } finally {
      savingRef.current = false;
      if (alive.current) setSaving(false);
    }
  };

  if (!state && loadError)
    return <PageError title="Models" message={loadError} onRetry={reload} />;

  return (
    <Page>
      <PageHeader
        title="Models"
        description="Choose which models clients can request. Changes apply immediately."
      />
      {!state ? (
        <RowsSkeleton rows={8} />
      ) : (
        <>
          <div className="mb-3 flex flex-wrap items-center justify-between gap-3">
            <div
              className="relative min-w-0 max-w-[440px] flex-1 basis-64"
              ref={searchRef}
            >
              <Search
                size={16}
                strokeWidth={1.5}
                className="pointer-events-none absolute top-1/2 left-3 -translate-y-1/2 text-low"
              />
              <Input
                value={query}
                onChange={(event) => setQuery(event.target.value)}
                onKeyDown={(event) => {
                  if (event.key === "Escape" && query) {
                    event.preventDefault();
                    clearSearch();
                  }
                }}
                placeholder="Search models"
                aria-label="Search models by id or name"
                className="pl-9 pr-11 lg:pl-9 lg:pr-11"
              />
              {query && (
                <button
                  type="button"
                  aria-label="Clear search"
                  onClick={clearSearch}
                  className="absolute top-1/2 right-0 flex size-11 -translate-y-1/2 cursor-pointer items-center justify-center rounded-md text-mid hover:text-hi"
                >
                  <X size={16} strokeWidth={1.5} />
                </button>
              )}
            </div>
            <div className="flex shrink-0 gap-2">
              <Button
                variant="ghost"
                size="sm"
                className="px-3"
                disabled={saving || groups.length === 0}
                onClick={() => setCollapsed(groups.map((g) => g.provider))}
              >
                Collapse all
              </Button>
              <Button
                variant="ghost"
                size="sm"
                className="px-3"
                disabled={saving || collapsed.length === 0}
                onClick={() => setCollapsed([])}
              >
                Expand all
              </Button>
            </div>
            {(saving || query.trim()) && (
              <p className="mt-2 text-caption text-mid" role="status">
                {saving
                  ? "Saving model access…"
                  : `${plural(
                      groups.reduce((sum, group) => sum + group.rows.length, 0),
                      "match",
                      "matches",
                    )} · provider counts include every model`}
              </p>
            )}
          </div>

          {mutationError && !bulk && (
            <div className="mb-3">
              <LoadError message={mutationError} onRetry={reload} />
              <p className="mt-2 text-caption text-mid">
                Showing the last saved model access. Reload models before trying
                the change again.
              </p>
            </div>
          )}
          {loadError && <LoadError message={loadError} onRetry={reload} />}

          {groups.map((group) => (
            <section
              key={group.provider}
              className="card mb-3"
              aria-label={`${group.provider} models`}
            >
              <header className="models-group-header sticky top-0 z-10 rounded-t-lg bg-bg1 px-4 pt-3 md:px-5">
                <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2">
                  <button
                    type="button"
                    onClick={() =>
                      setCollapsed((list) =>
                        list.includes(group.provider)
                          ? list.filter((p) => p !== group.provider)
                          : [...list, group.provider],
                      )
                    }
                    aria-expanded={!isCollapsed(group.provider)}
                    aria-controls={`rows-${group.provider}`}
                    className="flex min-h-11 min-w-0 flex-1 cursor-pointer flex-col items-start rounded-md text-left"
                  >
                    <span className="flex items-center gap-2 text-body font-medium text-hi">
                      <ChevronDown
                        size={16}
                        strokeWidth={1.5}
                        className={cn(
                          "shrink-0 text-mid",
                          isCollapsed(group.provider) && "-rotate-90",
                        )}
                      />
                      <ProviderDot provider={group.provider as Provider} />
                      {group.provider}
                    </span>
                    <span className="mt-2 text-caption text-mid">
                      {fmtInt(group.allowed)} allowed of{" "}
                      {fmtInt(group.allRows.length)}
                    </span>
                  </button>
                  <div className="flex shrink-0 gap-2">
                    {([true, false] as const).map((allowed) => (
                      <Button
                        key={String(allowed)}
                        variant="default"
                        size="sm"
                        className="px-3"
                        disabled={
                          saving ||
                          (allowed
                            ? group.allowed === group.allRows.length
                            : group.allowed === 0)
                        }
                        onClick={() => {
                          setMutationError(null);
                          setBulk({
                            provider: group.provider,
                            rows: group.allRows,
                            allowed,
                            changed: allowed
                              ? group.allRows.length - group.allowed
                              : group.allowed,
                            outsideSearch:
                              group.allRows.length - group.rows.length,
                          });
                        }}
                      >
                        {allowed ? "Allow all" : "Deny all"}
                      </Button>
                    ))}
                  </div>
                </div>
                {query.trim() && (
                  <p className="mt-2 text-caption text-mid">
                    Showing {fmtInt(group.rows.length)} of{" "}
                    {fmtInt(group.allRows.length)} models
                  </p>
                )}
                <div
                  className="model-columns mt-3 text-caption text-mid"
                  aria-hidden="true"
                >
                  <span>Model</span>
                  <span className="hidden text-center leading-4 md:block">
                    Allowed
                  </span>
                </div>
              </header>
              <div
                role="table"
                aria-label={`${group.provider} model access`}
                id={`rows-${group.provider}`}
                hidden={isCollapsed(group.provider)}
              >
                <div role="row" className="sr-only">
                  <span role="columnheader">Model id</span>
                  <span role="columnheader">Copy model id</span>
                  <span role="columnheader">Allowed</span>
                </div>
                {group.rows.map((row) => {
                  const key = modelKey(row);
                  const expanded = expandedRows.includes(key);
                  const facts = [
                    row.contextWindow && row.contextWindow > 0
                      ? `${fmtTok(row.contextWindow)} token context`
                      : "",
                    row.reasoningLevels?.length
                      ? `Reasoning: ${row.reasoningLevels.join(", ")}`
                      : "",
                  ].filter(Boolean);
                  const details = [
                    row.displayName && row.displayName !== row.id
                      ? row.displayName
                      : "",
                    ...facts,
                  ]
                    .filter(Boolean)
                    .join(" · ");
                  // Mobile shows at most two short chips so the line can
                  // never clip mid-word; the full list lives in the detail.
                  const chips = [
                    row.contextWindow && row.contextWindow > 0
                      ? `${fmtTok(row.contextWindow)} context`
                      : "",
                    row.reasoningLevels?.length ? "Reasoning" : "",
                  ].filter(Boolean);
                  return (
                    <div
                      key={key}
                      role="row"
                      onClick={() => {
                        if (!saving)
                          void persist(
                            allowModelRows(hidden, [row], hiddenSet.has(key)),
                          );
                      }}
                      className="model-row cursor-pointer border-t border-line px-4 py-3 md:px-5"
                    >
                      <div role="cell" className="min-w-0 self-center">
                        <div className="flex min-w-0 items-center">
                          <button
                            type="button"
                            onClick={(event) => {
                              event.stopPropagation();
                              setExpandedRows((list) =>
                                list.includes(key)
                                  ? list.filter((k) => k !== key)
                                  : [...list, key],
                              );
                            }}
                            aria-expanded={expanded}
                            aria-controls={`detail-${key}`}
                            aria-label={`${expanded ? "Collapse" : "Expand"} details for ${row.id}`}
                            className="flex size-11 shrink-0 cursor-pointer items-center justify-center rounded-md text-mid hover:bg-bg2 hover:text-hi"
                          >
                            <ChevronDown
                              size={16}
                              strokeWidth={1.5}
                              className={cn(!expanded && "-rotate-90")}
                            />
                          </button>
                          <p
                            className="min-w-0 truncate font-mono text-small text-hi"
                            title={row.id}
                          >
                            {row.id}
                          </p>
                          <span
                            className="shrink-0"
                            onClick={(event) => event.stopPropagation()}
                          >
                            <CopyButton
                              text={row.id}
                              label={`Copy ${row.id}`}
                            />
                          </span>
                        </div>
                        {chips.length > 0 && (
                          <p
                            className="mt-2 truncate text-caption text-mid max-md:pl-11"
                            title={details}
                          >
                            <span className="md:hidden">
                              {chips.join(" · ")}
                            </span>
                            <span className="hidden md:inline">{details}</span>
                          </p>
                        )}
                        {expanded && (
                          <div
                            id={`detail-${key}`}
                            className="mt-2 space-y-2 border-t border-line px-0 pt-2 max-md:ml-11"
                            onClick={(event) => event.stopPropagation()}
                          >
                            <DetailLine label="Name" value={row.displayName} />
                            <DetailLine
                              label="Context window"
                              value={
                                row.contextWindow && row.contextWindow > 0
                                  ? `${fmtTok(row.contextWindow)} tokens`
                                  : undefined
                              }
                            />
                            <DetailLine
                              label="Reasoning tiers"
                              value={row.reasoningLevels?.join(", ")}
                            />
                            <div className="flex min-w-0 items-center gap-1 pt-2">
                              <span className="w-28 shrink-0 text-caption text-mid">
                                Model id
                              </span>
                              <code className="min-w-0 flex-1 truncate font-mono text-caption text-hi">
                                {key}
                              </code>
                              <span
                                onClick={(event) => event.stopPropagation()}
                              >
                                <CopyButton text={key} label={`Copy ${key}`} />
                              </span>
                            </div>
                          </div>
                        )}
                      </div>
                      <div
                        role="cell"
                        className="self-center"
                        onClick={(event) => event.stopPropagation()}
                      >
                        <Toggle
                          checked={!hiddenSet.has(key)}
                          disabled={saving}
                          label={`Allow ${row.id} on ${row.provider}`}
                          onChange={(allowed) => {
                            void persist(
                              allowModelRows(hidden, [row], allowed),
                            );
                          }}
                        />
                      </div>
                    </div>
                  );
                })}
              </div>
            </section>
          ))}

          {groups.length === 0 && (
            <div className="rounded-lg bg-bg1 p-4 md:p-5">
              <p className="text-small text-hi">
                {state.models.length ? "No models match" : "No models yet"}
              </p>
              <p className="mt-2 text-small text-mid">
                {state.models.length
                  ? "Try another name or clear the search."
                  : "Add an account to load its model list."}
              </p>
              {state.models.length ? (
                <Button className="mt-3" onClick={clearSearch}>
                  Clear search
                </Button>
              ) : (
                <Link
                  to="/accounts"
                  className="quiet-link mt-3 inline-flex min-h-11 items-center"
                >
                  Add an account
                </Link>
              )}
            </div>
          )}

          {unknown.length > 0 && (
            <details className="mt-3 rounded-lg bg-bg1 p-4 md:p-5">
              <summary className="min-h-11 cursor-pointer content-center text-small text-mid">
                {plural(unknown.length, "hidden model")}{" "}
                {unknown.length === 1 ? "isn’t" : "aren’t"} listed now
              </summary>
              <p className="mt-2 text-caption text-mid">
                They’ll stay hidden if they return. Remove a name to allow it
                again.
              </p>
              <ul className="mt-3 divide-y divide-line">
                {unknown.map((entry) => (
                  <li
                    key={entry}
                    className="flex min-w-0 items-center gap-3 py-2"
                  >
                    <code
                      className="min-w-0 flex-1 truncate font-mono text-caption text-mid"
                      title={entry}
                    >
                      {entry}
                    </code>
                    <CopyButton text={entry} label={`Copy ${entry}`} />
                    <Button
                      variant="ghost"
                      size="sm"
                      disabled={saving}
                      aria-label={`Stop hiding ${entry}`}
                      onClick={() => {
                        void persist(hidden.filter((name) => name !== entry));
                      }}
                    >
                      Remove
                    </Button>
                  </li>
                ))}
              </ul>
            </details>
          )}

          <Modal
            open={bulk !== null}
            title={
              bulk
                ? `${bulk.allowed ? "Allow" : "Deny"} ${plural(bulk.changed, "model")}?`
                : "Change model access"
            }
            dismissible={!saving}
            onClose={() => {
              setBulk(null);
              setMutationError(null);
            }}
            footer={
              <>
                <Button
                  variant="ghost"
                  disabled={saving}
                  onClick={() => {
                    setBulk(null);
                    setMutationError(null);
                  }}
                >
                  Cancel
                </Button>
                <Button
                  variant={bulk?.allowed ? "primary" : "danger"}
                  disabled={saving}
                  onClick={async () => {
                    if (!bulk) return;
                    const change = bulk;
                    if (
                      await persist(
                        allowModelRows(hidden, change.rows, change.allowed),
                      )
                    ) {
                      setBulk(null);
                      toast(
                        `${plural(change.changed, "model")} ${change.allowed ? "allowed" : "denied"} on ${change.provider}`,
                      );
                    }
                  }}
                >
                  {saving
                    ? "Saving"
                    : bulk
                      ? `${bulk.allowed ? "Allow" : "Deny"} ${plural(bulk.changed, "model")}`
                      : "Apply change"}
                </Button>
              </>
            }
          >
            {bulk && (
              <>
                <p className="text-small leading-6 text-mid">
                  {bulk.allowed
                    ? "Clients will be able to request"
                    : "Clients won’t be able to request"}{" "}
                  these models on {bulk.provider}.
                </p>
                {bulk.outsideSearch > 0 && (
                  <p className="mt-3 text-small text-mid">
                    This applies to all {fmtInt(bulk.rows.length)} models from
                    this provider, including {fmtInt(bulk.outsideSearch)}{" "}
                    outside your search.
                  </p>
                )}
                {mutationError && (
                  <p className="mt-3 text-small text-err" role="alert">
                    {mutationError} The change wasn’t saved; try again.
                  </p>
                )}
              </>
            )}
          </Modal>
        </>
      )}
    </Page>
  );
}

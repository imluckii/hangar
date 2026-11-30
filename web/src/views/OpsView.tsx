import { useCallback, useEffect, useMemo, useRef, useState, type PointerEvent as ReactPointerEvent, type ReactNode } from "react";
import { ApiError, api } from "../api/client";
import { displayAccountName, displayAccountScope, displayEnvironmentName, displayKeyName } from "../lib/identity";
import type { Account, ApiKey, Environment, ModelInfo, ModelsReply, Routing, Settings, UsageWindow } from "../api/types";
import { fmtCompact, fmtInt, fmtStamp, resetSpan, shortDuration } from "../lib/format";
import { providerColor, providerLabel } from "../lib/palette";
import { ConfirmSheet, Empty, Glyph, MenuButton, ProviderIcon, QuotaWindowRow, SearchField, Sheet, Skeleton, Switch, statusColor } from "../components/ui";
import { useToast } from "../components/Toast";

/**
 * Settings — accounts, API keys, models, routing, access and environments in
 * one page. Every section owns its load state, so a single failing endpoint
 * says "broken" instead of pretending the fleet is empty.
 */
export default function OpsView() {
  const [uptime, setUptime] = useState<number | null>(null);
  const [signingOut, setSigningOut] = useState(false);

  const accounts = useResource(useCallback(() => api.accounts().then((r) => r.accounts), []));
  const keys = useResource(useCallback(() => api.keys(), []));
  const envs = useResource(useCallback(() => api.environments(), []));
  const models = useResource(useCallback(() => api.modelsState(), []));
  const routing = useResource(useCallback(() => api.routing(), []));
  const settings = useResource(useCallback(() => api.settings(), []));
  const status = useResource(useCallback(() => api.authStatus(), []));

  // The loaders are stable (useCallback inside useResource); pulling them out
  // keeps the poll interval and the mount kick-off dependency-free.
  const loadAccounts = accounts.load;
  const loadKeys = keys.load;
  const loadEnvs = envs.load;
  const loadModels = models.load;
  const loadRouting = routing.load;
  const loadSettings = settings.load;
  const loadStatus = status.load;

  // The 30s refresh holds while a sheet is open: rows that change under a
  // composited overlay (the backdrop, the veil of a sheet under another) can
  // leave stale tiles on the owner's Android, and nothing behind a sheet
  // needs the refresh that second. It runs once as soon as the last sheet
  // has gone, so nothing waits for the next tick.
  const held = useRef(false);
  const poll = useCallback(() => {
    if (document.querySelector(".sheet-panel")) {
      held.current = true;
      return;
    }
    held.current = false;
    void loadAccounts();
    void loadKeys();
    void loadEnvs();
  }, [loadAccounts, loadKeys, loadEnvs]);
  useEffect(() => {
    // sheets are portalled straight under <body>, so its own children changing
    // is one sheet mounting or leaving and nothing else on the page
    const sheets = new MutationObserver(() => {
      if (held.current && !document.querySelector(".sheet-panel")) poll();
    });
    sheets.observe(document.body, { childList: true });
    return () => sheets.disconnect();
  }, [poll]);

  useEffect(() => {
    void loadAccounts();
    void loadKeys();
    void loadEnvs();
    void loadModels();
    void loadRouting();
    void loadSettings();
    void loadStatus();
    api
      .summary()
      .then((s) => {
        // uptime lives on the summary, not on auth/status.
        const up = (s as unknown as { uptime_seconds?: number }).uptime_seconds;
        if (typeof up === "number" && Number.isFinite(up)) setUptime(up);
      })
      .catch(() => {
        /* version still shows; uptime is a nicety */
      });
    const timer = setInterval(poll, 30_000);
    return () => clearInterval(timer);
  }, [loadAccounts, loadKeys, loadEnvs, loadModels, loadRouting, loadSettings, loadStatus, poll]);

  const signOut = async () => {
    setSigningOut(true);
    try {
      await api.logout();
    } catch {
      /* leave anyway */
    }
    window.location.reload();
  };

  // No navigation header: the page is the sections, in reading order.
  return (
    <div className="view view--narrow">
      <h1 className="page-title mb-6">Settings</h1>

      <section className="card-in">
        <AccountsSection res={accounts} reload={loadAccounts} routing={routing} />
      </section>
      <section className="sec card-in" style={{ animationDelay: "40ms" }}>
        <KeysSection res={keys} reload={loadKeys} accounts={accounts} />
      </section>
      <section className="sec card-in" style={{ animationDelay: "80ms" }}>
        <ModelsSection res={models} />
      </section>
      <section className="sec card-in" style={{ animationDelay: "80ms" }}>
        <RoutingSection res={routing} />
      </section>
      <section className="sec card-in" style={{ animationDelay: "120ms" }}>
        <AccessSection res={settings} version={status.data?.version ?? ""} uptime={uptime} />
      </section>
      <section className="sec card-in" style={{ animationDelay: "120ms" }}>
        <ConfigSection res={settings} onSaved={() => void loadRouting()} />
      </section>
      <section className="sec card-in" style={{ animationDelay: "160ms" }}>
        <EnvironmentsSection
          res={envs}
          onRemoved={() => {
            void loadEnvs();
            void loadKeys(); // the machine's consumer key went with it
          }}
        />
      </section>
      <div className="mt-8">
        <button className="btn btn-secondary btn-full" disabled={signingOut} onClick={() => void signOut()}>
          {signingOut ? "Signing out…" : "Sign out"}
        </button>
      </div>
    </div>
  );
}

/* ---------- load state ---------- */

interface Resource<T> {
  data: T | null;
  error: string | null;
  busy: boolean;
  /** Replace the value without a round trip (a reply that already carries it). */
  set: (v: T | null) => void;
  load: () => Promise<void>;
}

/**
 * One remote value with its own error slot. Loads are generation-counted: the
 * 30s poll issues `load()`, and a reply that lands after an action's reload is
 * dropped instead of painting the pre-action world back over the new one.
 */
function useResource<T>(loader: () => Promise<T>): Resource<T> {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const generation = useRef(0);
  const loaderRef = useRef(loader);
  useEffect(() => {
    loaderRef.current = loader;
  });

  const set = useCallback((v: T | null) => {
    setData(v);
    if (v !== null) setError(null);
  }, []);

  const load = useCallback(async () => {
    const mine = ++generation.current;
    setBusy(true);
    try {
      const value = await loaderRef.current();
      if (mine !== generation.current) return; // a newer load is in flight
      setData(value);
      setError(null);
    } catch (e) {
      if (mine !== generation.current) return;
      setError(errText(e, "Could not reach the engine"));
    } finally {
      if (mine === generation.current) setBusy(false);
    }
  }, []);

  return { data, error, busy, set, load };
}

function errText(e: unknown, fallback: string): string {
  if (e instanceof Error && e.message) return e.message;
  return fallback;
}

function count(n: number, one: string, many = `${one}s`): string {
  return `${fmtInt(n)} ${n === 1 ? one : many}`;
}

/** A section whose read failed: the engine's own words and a way back. */
function ErrorStrip({ text, onRetry, busy }: { text: string; onRetry: () => void; busy: boolean }) {
  return (
    <div className="banner banner--bad" role="status">
      <Glyph name="alert" />
      <span className="flex-1 min-w-0">{text}</span>
      <button className="btn btn-secondary btn-sm" onClick={onRetry} disabled={busy}>
        {busy ? "Retrying…" : "Retry"}
      </button>
    </div>
  );
}

/** A section header with its one action on the right. */
function SectionHead({ title, action, sub }: { title: string; action?: ReactNode; sub?: ReactNode }) {
  return (
    <div className="sec-head">
      <h2 className="sec-title">{title}</h2>
      {sub && <span className="sec-note">{sub}</span>}
      {action}
    </div>
  );
}

/* ---------- accounts ---------- */

function AccountsSection({
  res,
  reload,
  routing,
}: {
  res: Resource<Account[]>;
  reload: () => void;
  /** The routing, for the one thing the list order means under fill-first
   *  and for saving a new drag order. */
  routing: Resource<Routing>;
}) {
  const toast = useToast();
  const [busyId, setBusyId] = useState<string | null>(null);
  const [confirm, setConfirm] = useState<Account | null>(null);
  const [detail, setDetail] = useState<Account | null>(null);
  // Under fill-first the list is the order the pool tries accounts in. The
  // engine reports that order; a drag keeps its own until the save lands and
  // drops back to the engine's if the save is refused.
  const fillFirst = routing.data?.strategy === "fill-first";
  const dragOrder = routing.data?.account_order ?? [];
  const [localOrder, setLocalOrder] = useState<string[] | null>(null);
  const rows = useMemo(() => {
    const list = res.data ?? [];
    if (!localOrder) return list;
    const byId = new Map(list.map((a) => [a.id, a] as const));
    const placed = new Set<string>();
    const out: Account[] = [];
    for (const id of localOrder) {
      const a = byId.get(id);
      if (a) {
        out.push(a);
        placed.add(id);
      }
    }
    for (const a of list) if (!placed.has(a.id)) out.push(a);
    return out;
  }, [res.data, localOrder]);
  const listRef = useRef<HTMLDivElement>(null);
  const [drag, setDrag] = useState<{ from: number; to: number; dy: number; startY: number; h: number } | null>(null);
  const rowRects = useRef<{ top: number; height: number }[]>([]);

  /** Saves a new fill-first order: all account ids, the moved one in its
   *  place. The list shows it at once; a refusal puts the engine's back. */
  const saveOrder = async (ids: string[]) => {
    const base = routing.data;
    if (!base) return;
    setLocalOrder(ids);
    try {
      const reply = await api.updateRouting({ ...base, account_order: ids });
      routing.set(reply);
      reload();
      toast("ok", "Order saved");
    } catch (e) {
      setLocalOrder(null);
      toast("err", errText(e, "Could not save the order"));
    }
  };
  const move = (from: number, to: number) => {
    const ids = rows.map((a) => a.id);
    const [moved] = ids.splice(from, 1);
    ids.splice(to, 0, moved);
    void saveOrder(ids);
  };
  const onHandleDown = (e: ReactPointerEvent<HTMLButtonElement>, index: number) => {
    e.preventDefault();
    const els = listRef.current?.querySelectorAll<HTMLElement>("[data-row-id]");
    if (!els?.length) return;
    rowRects.current = [...els].map((el) => {
      const r = el.getBoundingClientRect();
      return { top: r.top, height: r.height };
    });
    try {
      e.currentTarget.setPointerCapture(e.pointerId);
    } catch {
      /* pointer already gone */
    }
    setDrag({ from: index, to: index, dy: 0, startY: e.clientY, h: rowRects.current[index]?.height ?? 0 });
  };
  const onHandleMove = (e: ReactPointerEvent<HTMLButtonElement>) => {
    if (!drag) return;
    const origin = rowRects.current[drag.from];
    if (!origin) return;
    const dy = e.clientY - drag.startY;
    // the dragged row's centre picks the row it is nearest to
    const center = origin.top + origin.height / 2 + dy;
    let to = drag.from;
    let best = Infinity;
    rowRects.current.forEach((r, i) => {
      if (i === drag.from) return;
      const d = Math.abs(r.top + r.height / 2 - center);
      if (d < best) {
        best = d;
        to = i;
      }
    });
    setDrag({ ...drag, dy, to });
  };
  const onHandleUp = () => {
    if (!drag) return;
    const { from, to } = drag;
    setDrag(null);
    if (to !== from) move(from, to);
  };
  /** Where a resting row sits while another one is dragged: in its place,
   *  or stepped aside for the dragged row's slot. */
  const restShift = (i: number): string | undefined => {
    if (!drag || drag.to === drag.from || i === drag.from) return undefined;
    if (drag.from < drag.to && i > drag.from && i <= drag.to) return `translateY(-${drag.h}px)`;
    if (drag.from > drag.to && i >= drag.to && i < drag.from) return `translateY(${drag.h}px)`;
    return undefined;
  };
  const [renaming, setRenaming] = useState(false);
  const [name, setName] = useState("");
  const [renameBusy, setRenameBusy] = useState(false);
  const [renameError, setRenameError] = useState<string | null>(null);
  /** Bumped to send the rename sheet out through its own exit once the
   *  name saved (see Sheet's `closeRequest`). */
  const [renameClose, setRenameClose] = useState(0);

  const openRename = () => {
    setName(detail?.label ?? "");
    setRenameError(null);
    setRenaming(true);
  };

  /** Saves the new name. On success the open detail sheet takes the name
   *  at once (its title is a snapshot, not the reloaded list) and the list
   *  refreshes behind it; a refusal stays here with the engine's reason. */
  const saveRename = async () => {
    if (!detail) return;
    const next = name.trim();
    if (!next) {
      setRenameError("Give it a name");
      return;
    }
    setRenameBusy(true);
    try {
      await api.renameAccount(detail.id, next);
      setDetail({ ...detail, label: next });
      toast("ok", "Account renamed");
      reload();
      setRenameClose((n) => n + 1);
    } catch (e) {
      setRenameError(errText(e, "That did not go through"));
    } finally {
      setRenameBusy(false);
    }
  };

  /** One account action. Resolves false when it did not go through (the
   *  toast has said why), so a confirm that asked with it stays open. */
  const act = async (id: string, done: string, fn: () => Promise<unknown>): Promise<boolean> => {
    setBusyId(id);
    try {
      await fn();
      toast("ok", done);
      reload();
      return true;
    } catch (e) {
      toast("err", errText(e, "That did not go through"));
      return false;
    } finally {
      setBusyId(null);
    }
  };

  return (
    <>
      <SectionHead
        title="Accounts"
        action={<AddAccount onDone={reload} />}
        sub={fillFirst && rows.length > 1 ? "Drag to set the fill-first order" : undefined}
      />
      {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
      {res.data === null ? (
        !res.error && <Skeleton h={160} />
      ) : res.data.length === 0 ? (
        <div className="card">
          <Empty note="No accounts yet" />
        </div>
      ) : (
        <div className="card" ref={listRef}>
          {rows.map((a, i) => {
            const tok24 = fmtCompact((a.tokens_in_24h ?? 0) + (a.tokens_out_24h ?? 0));
            const name = displayAccountName(a.label, a.provider);
            const content = (
              <>
                <span className="w-4 flex-none flex">
                  <i className="dot" style={{ background: statusColor(a.state) }} title={a.state} />
                </span>
                <span className="row-main">
                  <span className="row-title">{name}</span>
                  <span className="row-sub tnum">
                    {providerLabel(a.provider)}
                    {a.plan ? ` · ${a.plan}` : ""} · {fmtInt(a.requests_24h ?? 0)} req · {tok24} tok
                  </span>
                </span>
                <span className="chev flex flex-none" aria-hidden>
                  <Glyph name="chevron" />
                </span>
              </>
            );
            if (!fillFirst) {
              return (
                <button
                  key={a.id}
                  type="button"
                  className="row row-btn"
                  onClick={() => setDetail(a)}
                  aria-label={`Account ${name}`}
                >
                  {content}
                </button>
              );
            }
            const dragging = drag !== null && drag.from === i;
            return (
              <div
                key={a.id}
                data-row-id={a.id}
                className={`row row-account${dragging ? " row--dragging" : ""}`}
                style={{ transform: dragging ? `translateY(${drag.dy}px)` : restShift(i) }}
              >
                <button
                  type="button"
                  className="drag-handle"
                  aria-label={`Reorder ${name}: fill-first tries accounts in this order`}
                  onPointerDown={(e) => onHandleDown(e, i)}
                  onPointerMove={onHandleMove}
                  onPointerUp={onHandleUp}
                  onPointerCancel={onHandleUp}
                  onKeyDown={(e) => {
                    if (e.key === "ArrowUp" && i > 0) {
                      e.preventDefault();
                      move(i, i - 1);
                    } else if (e.key === "ArrowDown" && i < rows.length - 1) {
                      e.preventDefault();
                      move(i, i + 1);
                    }
                  }}
                >
                  <Glyph name="grip" />
                </button>
                <button type="button" className="row-btn row-link" onClick={() => setDetail(a)} aria-label={`Account ${name}`}>
                  {content}
                </button>
              </div>
            );
          })}
        </div>
      )}

      {detail && (
        <Sheet
          title={displayAccountName(detail.label, detail.provider)}
          sub={stateWord(detail.state)}
          onClose={() => setDetail(null)}
          label={`Account ${displayAccountName(detail.label, detail.provider)}`}
          footer={
            <>
              <button
                type="button"
                className="btn btn-secondary btn-full"
                disabled={busyId !== null}
                onClick={() =>
                  act(detail.id, detail.state === "paused" ? "Resumed" : "Paused", () =>
                    detail.state === "paused" ? api.resumeAccount(detail.id) : api.pauseAccount(detail.id),
                  )
                }
              >
                {detail.state === "paused" ? "Resume" : "Pause"}
              </button>
              <button
                type="button"
                className="btn btn-quiet-danger btn-full"
                disabled={busyId !== null}
                onClick={() => setConfirm(detail)}
              >
                Remove
              </button>
            </>
          }
        >
          <div className="list">
            <button
              type="button"
              className="row row-btn"
              disabled={busyId !== null}
              onClick={openRename}
              aria-label={`Rename ${displayAccountName(detail.label, detail.provider)}`}
            >
              <span className="row-sub flex-1">Name</span>
              <span className="text-footnote text-ink truncate">
                {displayAccountName(detail.label, detail.provider)}
              </span>
              <span className="chev flex flex-none" aria-hidden>
                <Glyph name="chevron" />
              </span>
            </button>
            <div className="row">
              <span className="row-sub flex-1">Provider</span>
              <span className="text-footnote text-ink">{providerLabel(detail.provider)}</span>
            </div>
            {detail.plan && (
              <div className="row">
                <span className="row-sub flex-1">Plan</span>
                <span className="text-footnote text-ink">{detail.plan}</span>
              </div>
            )}
            <div className="row">
              <span className="row-sub flex-1">Requests, 24h</span>
              <span className="text-footnote text-ink tnum">{fmtInt(detail.requests_24h ?? 0)}</span>
            </div>
            <div className="row">
              <span className="row-sub flex-1">Tokens, 24h</span>
              <span className="text-footnote text-ink tnum">{fmtCompact((detail.tokens_in_24h ?? 0) + (detail.tokens_out_24h ?? 0))}</span>
            </div>
            {accountWindows(detail).length > 0 && (
              <div className="row row--top">
                <span className="row-main">
                  <span className="row-sub">Quota</span>
                  {/* the meters take the sheet's whole width: a label column
                      beside them would squeeze the bar on a phone */}
                  <span className="block mt-1">
                    {accountWindows(detail).map((w) => (
                      <QuotaWindowRow key={w.key} label={w.label} pct={w.percent_used} reset={windowReset(w)} />
                    ))}
                  </span>
                  {detail.quota?.stale && (
                    <span className="block text-caption text-warn mt-1">Stale: {detail.quota.error || "the last usage check failed"}</span>
                  )}
                </span>
              </div>
            )}
          </div>
        </Sheet>
      )}

      {renaming && detail && (
        <Sheet
          title="Rename account"
          sub={providerLabel(detail.provider)}
          onClose={() => setRenaming(false)}
          closeRequest={renameClose}
          dismissible={!renameBusy}
          label="Rename account"
          action={{
            label: renameBusy ? "Saving…" : "Save",
            onClick: () => void saveRename(),
            disabled: renameBusy || name.trim() === "" || name.trim() === detail.label,
          }}
        >
          <div className="flex flex-col gap-2">
            <input
              autoFocus
              value={name}
              onChange={(e) => {
                setName(e.target.value);
                if (renameError) setRenameError(null);
              }}
              placeholder="Name, like Codex 2"
              aria-label="Account name"
              autoComplete="off"
              spellCheck={false}
              maxLength={64}
              disabled={renameBusy}
              onKeyDown={(e) => {
                if (e.key === "Enter") void saveRename();
              }}
              className={`field w-full${renameError ? " field--bad" : ""}`}
            />
            {renameError && (
              <p className="text-footnote text-bad-ink" role="alert" tabIndex={-1}>
                {renameError}
              </p>
            )}
            {/* only where the name still decides something: an account the
                drag order does not place yet falls among its provider's
                accounts by name */}
            {fillFirst && !dragOrder.includes(detail.id) && (res.data ?? []).filter((a) => a.provider === detail.provider).length > 1 && (
              <p className="text-footnote text-ink-3">
                Not in the drag order yet: fill-first places it among {providerLabel(detail.provider)} accounts by name.
              </p>
            )}
          </div>
        </Sheet>
      )}

      {confirm && (
        <ConfirmSheet
          title={`Remove ${displayAccountName(confirm.label, confirm.provider)}?`}
          message="Its traffic stops now. Requests already routed to it finish; nothing new is sent."
          confirmLabel="Remove"
          busyLabel="Removing…"
          busy={busyId === confirm.id}
          onClose={() => setConfirm(null)}
          // the confirm leaves through its own exit once this resolves
          onConfirm={() => act(confirm.id, "Account removed", () => api.deleteAccount(confirm.id))}
        />
      )}
    </>
  );
}

/** An account's state as a word beside its name. */
function stateWord(state: string): string {
  return state.charAt(0).toUpperCase() + state.slice(1);
}

/** Every quota window an account reports, in the normalized shape: the
 *  polled list (OpenCode Go reports three), else Codex's header pair. */
function accountWindows(a: Account): UsageWindow[] {
  if (a.limits?.windows?.length) return a.limits.windows;
  const out: UsageWindow[] = [];
  if (a.limits?.primary) {
    out.push({
      key: "primary",
      label: shortDuration(a.limits.primary.window_seconds),
      percent_used: a.limits.primary.percent_used,
      window_seconds: a.limits.primary.window_seconds,
      resets_in_seconds: a.limits.primary.resets_in_seconds,
    });
  }
  if (a.limits?.secondary) {
    out.push({
      key: "secondary",
      label: shortDuration(a.limits.secondary.window_seconds),
      percent_used: a.limits.secondary.percent_used,
      window_seconds: a.limits.secondary.window_seconds,
      resets_in_seconds: a.limits.secondary.resets_in_seconds,
    });
  }
  return out;
}

/** How long until a window resets, as a short span; empty when unknown. */
function windowReset(w: UsageWindow): string {
  if (w.resets_at) {
    const at = Date.parse(w.resets_at);
    if (Number.isFinite(at)) return resetSpan((at - Date.now()) / 1000);
  }
  if (typeof w.resets_in_seconds === "number" && Number.isFinite(w.resets_in_seconds)) {
    return resetSpan(w.resets_in_seconds);
  }
  return "";
}

/** How an account is added, per provider. Codex and Grok walk the browser
 *  device flow: the engine starts it, the panel shows the code and polls.
 *  The rest take a pasted API key, validated by the engine's
 *  POST /api/admin/accounts/key (it re-probes before persisting). Names
 *  come from the one provider vocabulary the rest of the panel reads. */
const LOGIN_PROVIDERS: { value: string; mode: "device" | "key" }[] = [
  { value: "codex", mode: "device" },
  { value: "grok", mode: "device" },
  { value: "zai", mode: "key" },
  { value: "opencode-go", mode: "key" },
  { value: "tinygrad", mode: "key" },
];

function loginMode(provider: string): "device" | "key" {
  return LOGIN_PROVIDERS.find((p) => p.value === provider)?.mode ?? "key";
}

/** Milliseconds until an ISO timestamp; 0 when it is absent or unparsable. */
function msUntil(iso: string | undefined): number {
  return iso ? Date.parse(iso) - Date.now() : 0;
}

function AddAccount({ onDone }: { onDone: () => void }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <button type="button" className="btn btn-secondary btn-sm btn-icon" aria-label="Add account" title="Add account" onClick={() => setOpen(true)}>
        <Glyph name="plus" size={16} />
      </button>
      {open && (
        <AddAccountSheet
          onClose={() => setOpen(false)}
          onDone={() => {
            setOpen(false);
            onDone();
          }}
        />
      )}
    </>
  );
}

/** The add-account sheet in two steps: the providers the pool runs, then the
 *  chosen provider's sign-in. A browser sign-in starts the moment its
 *  provider is picked and shows its code, large, with copy beside it; a key
 *  provider opens on the field. Leaving the step or the sheet at any point
 *  aborts a sign-in that is still running, one the engine is still starting
 *  included. */
function AddAccountSheet({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const toast = useToast();
  const [provider, setProvider] = useState<string | null>(null);
  const [phase, setPhase] = useState<"idle" | "starting" | "waiting">("idle");
  const [key, setKey] = useState("");
  const [keyBusy, setKeyBusy] = useState(false);
  const [prompt, setPrompt] = useState<{ url: string; code: string } | null>(null);
  const [progress, setProgress] = useState("");
  const [failure, setFailure] = useState("");
  const [copied, setCopied] = useState(false);
  const copyTimer = useRef<ReturnType<typeof setTimeout> | null>(null);

  const codeRef = useRef<string | null>(null);
  const pollRef = useRef<ReturnType<typeof setInterval> | null>(null);
  const deadlineRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  // Bumped whenever this sheet stops waiting for a sign-in, so a reply that
  // lands after that is recognised as orphaned.
  const runRef = useRef(0);

  const stop = useCallback(() => {
    if (pollRef.current) {
      clearInterval(pollRef.current);
      pollRef.current = null;
    }
    if (deadlineRef.current) {
      clearTimeout(deadlineRef.current);
      deadlineRef.current = null;
    }
  }, []);

  const finish = useCallback(
    (text: string) => {
      stop();
      runRef.current += 1;
      codeRef.current = null;
      setPrompt(null);
      setProgress("");
      setFailure(text);
      setPhase("idle");
    },
    [stop],
  );

  const cancel = useCallback(async () => {
    stop();
    runRef.current += 1;
    const deviceCode = codeRef.current;
    codeRef.current = null;
    if (deviceCode) {
      try {
        await api.deviceLoginCancel(deviceCode);
      } catch {
        /* the session may already be gone */
      }
    }
    setPrompt(null);
    setProgress("");
    setFailure("");
    setPhase("idle");
  }, [stop]);

  // Unmount: abort the server-side login. Without this the provider keeps
  // polling from the engine until the 15-minute TTL runs out.
  useEffect(() => {
    return () => {
      stop();
      runRef.current += 1;
      if (copyTimer.current) clearTimeout(copyTimer.current);
      const deviceCode = codeRef.current;
      codeRef.current = null;
      if (deviceCode) void api.deviceLoginCancel(deviceCode).catch(() => undefined);
    };
  }, [stop]);

  const poll = async (deviceCode: string) => {
    try {
      const p = await api.deviceLoginPoll(deviceCode);
      if (codeRef.current !== deviceCode) return; // cancelled or superseded
      if (p.status === "complete") {
        stop();
        runRef.current += 1;
        codeRef.current = null;
        setPrompt(null);
        setProgress("");
        setFailure("");
        setPhase("idle");
        toast("ok", p.message || "Account added");
        onDone();
        return;
      }
      if (p.status === "expired") {
        finish(p.error || p.message || "The sign-in did not finish. Start again");
        return;
      }
      setProgress(p.message ?? "");
    } catch (e) {
      // A hiccup mid-flow is not a verdict; the next tick retries. The
      // deadline timer and the expired status are the real end states.
      setProgress(errText(e, "Still waiting for the provider…"));
    }
  };

  const start = async (which: string) => {
    stop();
    const run = ++runRef.current;
    setFailure("");
    setProgress("");
    setPrompt(null);
    setPhase("starting");
    try {
      const d = await api.deviceLoginStart(which);
      if (runRef.current !== run) {
        // left while the engine was still starting it: the login exists on
        // the engine's side, so it is cancelled rather than left to time out
        void api.deviceLoginCancel(d.device_code).catch(() => undefined);
        return;
      }
      codeRef.current = d.device_code;
      setPrompt({ url: d.verification_url ?? "", code: d.user_code ?? "" });
      setPhase("waiting");
      pollRef.current = setInterval(() => void poll(d.device_code), (d.interval_sec ?? 5) * 1000);
      const window = msUntil(d.expires_at);
      if (window > 0) {
        deadlineRef.current = setTimeout(
          () => finish("The sign-in window closed. Start again"),
          Math.min(window + 2000, 15 * 60_000),
        );
      }
    } catch (e) {
      if (runRef.current !== run) return;
      setPhase("idle");
      setFailure(errText(e, "Could not start the sign-in"));
    }
  };

  const pick = (which: string) => {
    setFailure("");
    setKey("");
    setProvider(which);
    if (loginMode(which) === "device") void start(which);
  };

  const back = async () => {
    await cancel();
    setProvider(null);
    setKey("");
  };

  // paste-key providers: the engine validates the key and registers the
  // account in one synchronous call
  const connectKey = async () => {
    const trimmed = key.trim();
    if (!trimmed || keyBusy) return;
    setKeyBusy(true);
    setFailure("");
    try {
      const p = await api.accountKey(provider ?? "", "", trimmed);
      toast("ok", p.message || "Account added");
      setKey("");
      onDone();
    } catch (e) {
      setFailure(errText(e, "The provider rejected that key"));
    } finally {
      setKeyBusy(false);
    }
  };

  const copy = async () => {
    if (!prompt?.code) return;
    try {
      await navigator.clipboard.writeText(prompt.code);
      setCopied(true);
      if (copyTimer.current) clearTimeout(copyTimer.current);
      copyTimer.current = setTimeout(() => setCopied(false), 1500);
    } catch {
      toast("err", "Clipboard blocked. Select the code and copy it by hand");
    }
  };

  const mode = provider ? loginMode(provider) : null;
  const host = prompt?.url ? prompt.url.replace(/^https?:\/\//, "").replace(/\/$/, "") : "";

  // The focus follows the step. A step swap unmounts whatever had the focus
  // (the provider row that was picked, the copy button), and a focus dropped
  // to <body> left a keyboard or screen-reader user nowhere: the next Tab
  // re-entered the sheet at its first stop. A failure's alert is where the
  // focus goes (it says what happened); any other step is its own wrapper. A
  // step with a field keeps the focus the field takes itself.
  const step = provider ? `${provider}:${phase}` : "pick";
  const stepRef = useRef<HTMLDivElement>(null);
  const shown = useRef(false);
  useEffect(() => {
    if (!shown.current) {
      shown.current = true; // the sheet's own focus on open
      return;
    }
    const el = stepRef.current;
    if (!el || el.querySelector("input")) return;
    (el.querySelector<HTMLElement>('[role="alert"]') ?? el).focus({ preventScroll: true });
  }, [step, failure]);

  // The footer keeps its shape while a sign-in starts: the primary slot is a
  // placeholder until the engine has said where to open, so the sheet does
  // not jump when the code arrives.
  let footer: ReactNode = null;
  if (mode === "key") {
    footer = (
      <button type="button" className="btn btn-primary btn-full" onClick={() => void connectKey()} disabled={!key.trim() || keyBusy}>
        {keyBusy ? "Connecting…" : "Connect"}
      </button>
    );
  } else if (mode === "device" && provider) {
    footer = (
      <>
        {phase === "waiting" && prompt?.url ? (
          <a className="btn btn-primary btn-full" href={prompt.url} target="_blank" rel="noreferrer">
            Open {host}
            <Glyph name="external" />
          </a>
        ) : phase === "starting" ? (
          <div className="btn btn-full skeleton" aria-hidden="true" />
        ) : failure ? (
          <button type="button" className="btn btn-primary btn-full" onClick={() => void start(provider)}>
            Try again
          </button>
        ) : null}
        <button type="button" className="btn btn-secondary btn-full" onClick={() => void back()}>
          Start over
        </button>
      </>
    );
  }

  return (
    <Sheet
      title="Add account"
      onClose={onClose}
      action={provider ? { label: "Change", onClick: () => void back() } : undefined}
      footer={footer}
    >
      {provider ? (
        <div key={provider} ref={stepRef} tabIndex={-1} className="flex flex-col gap-4">
          <div className="row">
            <span className="w-4 flex-none flex">
              <ProviderIcon provider={provider} size={16} />
            </span>
            <span className="row-main">
              <span className="row-title">{providerLabel(provider)}</span>
              <span className="row-sub">{mode === "device" ? "Browser sign-in" : "API key"}</span>
            </span>
          </div>
          {mode === "device" ? (
            // Keyed by phase, so each state fades in on its own final text:
            // keyed by provider alone, the start reply rewrote the body ~18ms
            // into a 200ms opacity animation (old and new text doubled, the
            // owner's Android; audit 2026-11-29). The provider row above
            // never changes and is left out of it, so it does not blink.
            <div key={phase} className={`step-in sign-in${failure ? " sign-in--failed" : ""}`}>
              {/* the tile stands while a code is on its way or on screen; a
                  sign-in that has failed shows its reason instead, never a
                  placeholder that says something is still happening. The
                  block keeps its height either way (see .sign-in), so the
                  sheet does not move again while this step runs */}
              {!(phase === "idle" && failure) && (
                <div className="code-tile">
                  {prompt?.code ? (
                    <>
                      <code aria-label="Sign-in code">{prompt.code}</code>
                      <button type="button" className="btn btn-secondary btn-sm" onClick={() => void copy()}>
                        <Glyph name={copied ? "check" : "copy"} />
                        {copied ? "Copied" : "Copy"}
                      </button>
                    </>
                  ) : (
                    <div className="w-1/2" aria-hidden>
                      <Skeleton h={28} />
                    </div>
                  )}
                </div>
              )}
              {failure ? (
                <p className="text-footnote text-bad-ink" role="alert" tabIndex={-1}>
                  {failure}
                </p>
              ) : progress ? (
                <p className="text-footnote text-ink-3">{progress}</p>
              ) : null}
            </div>
          ) : (
            <div className="step-in flex flex-col gap-2">
              <input
                type="password"
                autoFocus
                value={key}
                onChange={(e) => {
                  setKey(e.target.value);
                  if (failure) setFailure("");
                }}
                placeholder="API key"
                aria-label="API key"
                autoComplete="off"
                spellCheck={false}
                disabled={keyBusy}
                onKeyDown={(e) => {
                  if (e.key === "Enter") void connectKey();
                }}
                className={`field w-full${failure ? " field--bad" : ""}`}
              />
              {failure && (
                <p className="text-footnote text-bad-ink" role="alert" tabIndex={-1}>
                  {failure}
                </p>
              )}
            </div>
          )}
        </div>
      ) : (
        <div key="pick" ref={stepRef} tabIndex={-1} className="step-in">
          {LOGIN_PROVIDERS.map((p) => (
            <button key={p.value} type="button" className="row row-btn" onClick={() => pick(p.value)}>
              <span className="w-4 flex-none flex">
                <ProviderIcon provider={p.value} size={16} />
              </span>
              <span className="row-main">
                <span className="row-title">{providerLabel(p.value)}</span>
              </span>
              <span className="chev flex flex-none" aria-hidden>
                <Glyph name="chevron" />
              </span>
            </button>
          ))}
        </div>
      )}
    </Sheet>
  );
}

/* ---------- api keys ---------- */

function KeysSection(
  { res, reload, accounts }: { res: Resource<ApiKey[]>; reload: () => void; accounts: Resource<Account[]> },
) {
  // Scopes read as account labels; an id only shows for an account that
  // is no longer configured.
  const accountLabel = (id: string) => accounts.data?.find((a) => a.id === id)?.label;
  const toast = useToast();
  const [creating, setCreating] = useState(false);
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [confirmRevoke, setConfirmRevoke] = useState<ApiKey | null>(null);
  const [detail, setDetail] = useState<ApiKey | null>(null);
  const [minted, setMinted] = useState<{ raw: string; name: string } | null>(null);
  const [copied, setCopied] = useState(false);
  const [overwrite, setOverwrite] = useState(false);
  /** Request counts joined from the usage store (last 7 days, by key). */
  const [reqCounts, setReqCounts] = useState<Map<string, number>>(new Map());

  useEffect(() => {
    let dead = false;
    api
      .usage({ window: "7d", bucket: "day", group_by: "key" } as never)
      .then((r) => {
        if (dead) return;
        const m = new Map<string, number>();
        for (const row of (r as { rows?: { group?: string; requests: number }[] }).rows ?? []) {
          if (!row.group) continue;
          m.set(row.group, (m.get(row.group) ?? 0) + row.requests);
        }
        setReqCounts(m);
      })
      .catch(() => {
        /* counts are a nicety — the sheet works without them */
      });
    return () => {
      dead = true;
    };
  }, [reload]);

  const dismissKey = () => {
    setMinted(null);
    setCopied(false);
  };

  // The raw key is a live credential sitting in the DOM; drop it after two
  // minutes even if nobody pressed Done.
  useEffect(() => {
    if (!minted) return;
    const timer = setTimeout(() => {
      setMinted(null);
      setCopied(false);
    }, 120_000);
    return () => clearTimeout(timer);
  }, [minted]);

  /** Mints a key. Resolves false when none was made (the toast has said
   *  why), so the "create another key?" confirm that asked stays open. */
  const create = async (force = false): Promise<boolean> => {
    const wanted = name.trim();
    if (!wanted) {
      toast("err", "Give the key a name first");
      return false;
    }
    if (res.data?.some((k) => k.name === wanted)) {
      toast("err", `A key named ${wanted} already exists. Pick another name`);
      return false;
    }
    if (minted && !force) {
      setOverwrite(true);
      return false;
    }
    setBusy(true);
    try {
      const r = await api.mintKey(wanted);
      setMinted({ raw: r.raw, name: wanted });
      setCopied(false);
      setName("");
      setCreating(false);
      toast("ok", `Key ${wanted} created`);
      reload();
      return true;
    } catch (e) {
      const raw = errText(e, "Could not create the key");
      toast("err", /duplicate name/i.test(raw) ? `A key named ${wanted} already exists. Pick another name` : raw);
      return false;
    } finally {
      setBusy(false);
    }
  };

  const copy = async () => {
    if (!minted) return;
    try {
      await navigator.clipboard.writeText(minted.raw);
      setCopied(true);
    } catch {
      toast("err", "Clipboard blocked. Select the key and copy it by hand");
    }
  };

  /** One key action. Resolves false when it did not go through (the toast
   *  has said why), so a confirm that asked with it stays open. */
  const act = async (keyName: string, done: string, fn: () => Promise<unknown>): Promise<boolean> => {
    setBusyKey(keyName);
    try {
      await fn();
      toast("ok", done);
      reload();
      return true;
    } catch (e) {
      toast("err", errText(e, "That did not go through"));
      return false;
    } finally {
      setBusyKey(null);
    }
  };

  return (
    <>
      <SectionHead
        title="API keys"
        action={
          <button className="btn btn-secondary btn-sm" onClick={() => setCreating((v) => !v)} disabled={busy}>
            <Glyph name={creating ? "close" : "plus"} />
            {creating ? "Cancel" : "Create key"}
          </button>
        }
      />
      {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
      {res.data === null ? (
        !res.error && <Skeleton h={140} />
      ) : res.data.length === 0 ? (
        <div className="card">
          <Empty note="No API keys yet. A machine needs one before it can send requests" />
        </div>
      ) : (
        <div className="card">
          {creating && (
            <div className="row">
              <input
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="Key name, like box-or-client"
                disabled={busy}
                className="field w-64 max-w-full"
                aria-label="Key name"
                onKeyDown={(e) => {
                  if (e.key === "Enter" && !busy) void create();
                }}
              />
              <button className="btn btn-primary btn-sm" onClick={() => void create()} disabled={busy}>
                {busy ? "Creating…" : "Create"}
              </button>
            </div>
          )}
          {res.data.map((k) => (
            <button
              key={k.name}
              type="button"
              className="row row-btn"
              onClick={() => setDetail(k)}
              aria-label={`API key ${displayKeyName(k.name)}`}
            >
              <span className="w-4 flex-none flex">
                <i className="dot" style={{ background: k.disabled ? "var(--color-ink-3)" : "var(--color-ok)" }} />
              </span>
              <span className="row-main">
                <span className="row-title">{displayKeyName(k.name)}</span>
                <span className="row-sub">
                  {k.disabled ? "Disabled" : "Enabled"}
                  {" · used "}
                  {k.last_used ? fmtStamp(new Date(k.last_used)) : "never"}
                </span>
              </span>
              <span className="chev flex flex-none" aria-hidden>
                <Glyph name="chevron" />
              </span>
            </button>
          ))}
        </div>
      )}

      {detail && (
        <Sheet
          title={displayKeyName(detail.name)}
          sub={detail.disabled ? "Disabled" : "Enabled"}
          onClose={() => setDetail(null)}
          label={`API key ${displayKeyName(detail.name)}`}
          footer={
            <>
              <button
                type="button"
                className="btn btn-secondary btn-full"
                disabled={busyKey !== null}
                onClick={() =>
                  act(detail.name, detail.disabled ? "Enabled" : "Disabled", () => api.setKeyDisabled(detail.name, !detail.disabled))
                }
              >
                {detail.disabled ? "Enable" : "Disable"}
              </button>
              <button
                type="button"
                className="btn btn-quiet-danger btn-full"
                disabled={busyKey !== null}
                onClick={() => setConfirmRevoke(detail)}
              >
                Revoke
              </button>
            </>
          }
        >
          <div className="list">
            <div className="row">
              <span className="row-sub flex-1">Key</span>
              <span className="mono text-footnote text-ink truncate" title={`sha256:${detail.key_hash}`}>
                {detail.key_hash ? `${detail.key_hash.slice(0, 10)}…${detail.key_hash.slice(-4)}` : "—"}
              </span>
            </div>
            <div className="row">
              <span className="row-sub flex-1">Scope</span>
              <span className="text-footnote text-ink text-right min-w-0 truncate" title={scopeText(detail, accountLabel)}>
                {scopeText(detail, accountLabel)}
              </span>
            </div>
            <div className="row">
              <span className="row-sub flex-1">Requests, 7d</span>
              <span className="text-footnote text-ink tnum">{fmtInt(reqCounts.get(detail.name) ?? 0)}</span>
            </div>
            <div className="row">
              <span className="row-sub flex-1">Last used</span>
              <span className="text-footnote text-ink tnum">{detail.last_used ? fmtStamp(new Date(detail.last_used)) : "Never"}</span>
            </div>
            {detail.created && (
              <div className="row">
                <span className="row-sub flex-1">Created</span>
                <span className="text-footnote text-ink tnum">{fmtStamp(new Date(detail.created))}</span>
              </div>
            )}
          </div>
        </Sheet>
      )}

      {overwrite && (
        <ConfirmSheet
          title="Create another key?"
          message={
            minted
              ? `Key ${displayKeyName(minted.name)} is still on screen; creating another replaces it.`
              : "Creating another key replaces the one on screen."
          }
          confirmLabel="Create anyway"
          busyLabel="Creating…"
          destructive={false}
          busy={busy}
          onClose={() => setOverwrite(false)}
          // the confirm leaves through its own exit once this resolves
          onConfirm={() => create(true)}
        />
      )}

      {minted && (
        <Sheet
          title="Copy your API key"
          sub="Shown once. It clears in two minutes"
          onClose={dismissKey}
          closeLabel="Done"
          label="Copy your API key"
          action={{ label: copied ? "Copied" : "Copy key", onClick: () => void copy() }}
        >
          <code className="code">{minted.raw}</code>
        </Sheet>
      )}

      {confirmRevoke && (
        <ConfirmSheet
          title={`Revoke ${displayKeyName(confirmRevoke.name)}?`}
          message="Anything using it starts failing. This cannot be undone."
          confirmLabel="Revoke"
          busyLabel="Revoking…"
          busy={busyKey === confirmRevoke.name}
          onClose={() => setConfirmRevoke(null)}
          // the confirm leaves through its own exit once this resolves
          onConfirm={() => act(confirmRevoke.name, "Key revoked", () => api.revokeKey(confirmRevoke.name))}
        />
      )}
    </>
  );
}

/** A key's scope in words — "all clients" or "only these accounts" — naming
 *  accounts by label. An id only shows for an account that is no longer
 *  configured; a label that looks like an email is a login, not a name. */
function scopeText(k: ApiKey, labelOf?: (id: string) => string | undefined): string {
  if (!k.accounts || k.accounts.length === 0) return "all clients";
  return `only ${k.accounts.map((id) => displayAccountScope(id, labelOf?.(id))).join(", ")}`;
}

/* ---------- environments ---------- */

function EnvironmentsSection({ res, onRemoved }: { res: Resource<Environment[]>; onRemoved: () => void }) {
  const toast = useToast();
  const [busyId, setBusyId] = useState<number | null>(null);
  const [confirm, setConfirm] = useState<Environment | null>(null);
  const [detail, setDetail] = useState<Environment | null>(null);

  /** Resolves false when the environment stayed (the toast has said why), so
   *  the confirm that asked stays open. */
  const remove = async (env: Environment): Promise<boolean> => {
    setBusyId(env.id);
    try {
      const reply = (await api.deleteEnvironment(env.id)) as { key_revoked?: boolean } | undefined;
      toast("ok", reply?.key_revoked ? "Environment removed, its consumer key was revoked" : "Environment removed");
      onRemoved();
      return true;
    } catch (e) {
      toast("err", errText(e, "Could not remove the environment"));
      return false;
    } finally {
      setBusyId(null);
    }
  };

  return (
    <>
      <SectionHead title="Environments" />
      {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
      {res.data === null ? (
        !res.error && <Skeleton h={100} />
      ) : res.data.length === 0 ? (
        <div className="card">
          <Empty note="No environments yet. Run the connect one-liner on a machine" />
        </div>
      ) : (
        <div className="card">
          {res.data.map((e) => (
            <button
              key={e.id}
              type="button"
              className="row row-btn"
              onClick={() => setDetail(e)}
              aria-label={`Environment ${displayEnvironmentName(e.name)}`}
            >
              <span className="w-4 flex-none flex">
                <i className="dot" style={{ background: e.key_disabled ? "var(--color-ink-3)" : "var(--color-ok)" }} />
              </span>
              <span className="row-main">
                <span className="row-title">{displayEnvironmentName(e.name)}</span>
                <span className="row-sub tnum">
                  {e.platform} · v{e.client_version} · {fmtInt(e.requests)} req
                </span>
              </span>
              <span className="chev flex flex-none" aria-hidden>
                <Glyph name="chevron" />
              </span>
            </button>
          ))}
        </div>
      )}

      {detail && (
        <Sheet
          title={displayEnvironmentName(detail.name)}
          sub={detail.key_disabled ? "Consumer key disabled" : "Reporting"}
          onClose={() => setDetail(null)}
          label={`Environment ${displayEnvironmentName(detail.name)}`}
          footer={
            <button
              type="button"
              className="btn btn-quiet-danger btn-full"
              disabled={busyId !== null}
              onClick={() => setConfirm(detail)}
            >
              Remove
            </button>
          }
        >
          <div className="list">
            <div className="row">
              <span className="row-sub flex-1">Client key</span>
              <span className="text-footnote text-ink truncate">{displayKeyName(detail.key_name)}</span>
            </div>
            <div className="row">
              <span className="row-sub flex-1">Platform</span>
              <span className="text-footnote text-ink">{detail.platform} · v{detail.client_version}</span>
            </div>
            <div className="row">
              <span className="row-sub flex-1">Requests</span>
              <span className="text-footnote text-ink tnum">{fmtInt(detail.requests)}</span>
            </div>
            <div className="row">
              <span className="row-sub flex-1">Last seen</span>
              <span className="text-footnote text-ink tnum">{detail.last_seen_at ? fmtStamp(new Date(detail.last_seen_at)) : "Never"}</span>
            </div>
          </div>
        </Sheet>
      )}

      {confirm && (
        <ConfirmSheet
          title={`Remove ${displayEnvironmentName(confirm.name)}?`}
          message="Its consumer key is revoked and the machine stops reporting."
          confirmLabel="Remove"
          busyLabel="Removing…"
          busy={busyId === confirm.id}
          onClose={() => setConfirm(null)}
          // the confirm leaves through its own exit once this resolves
          onConfirm={() => remove(confirm)}
        />
      )}
    </>
  );
}

/* ---------- models ---------- */

const NO_MODELS: ModelInfo[] = [];
const NO_IDS: string[] = [];

function ModelsSection({ res }: { res: Resource<ModelsReply> }) {
  const toast = useToast();
  const [drawer, setDrawer] = useState(false);
  const [draft, setDraft] = useState<Map<string, boolean>>(new Map());
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<string | null>(null);
  const [query, setQuery] = useState("");
  const [tab, setTab] = useState<string>("all");
  const [confirmDiscard, setConfirmDiscard] = useState(false);
  /** Bumped to send the drawer out through its own exit (see Sheet's
   *  `closeRequest`): after a save went through, and after the discard
   *  confirm has finished leaving. */
  const [drawerClose, setDrawerClose] = useState(0);
  /** Set by Discard; read when the confirm has left, so only that close (not
   *  Cancel, Escape or the backdrop) takes the drawer with it. */
  const discardChosen = useRef(false);

  const catalog = res.data?.models ?? NO_MODELS;
  const unknownHidden = res.data?.unknown_hidden ?? NO_IDS;
  const visibleOf = (m: ModelInfo) => draft.get(qualified(m)) ?? m.visible;
  // Counts the draft, so a toggle moves the count before anything is saved.
  const visibleCount = catalog.filter(visibleOf).length;

  const providers = useMemo(() => {
    const seen: string[] = [];
    for (const m of catalog) if (!seen.includes(m.provider)) seen.push(m.provider);
    return seen;
  }, [catalog]);

  const byProvider = useMemo(() => {
    const groups = new Map<string, ModelInfo[]>();
    for (const m of catalog) {
      const list = groups.get(m.provider) ?? [];
      list.push(m);
      groups.set(m.provider, list);
    }
    return groups;
  }, [catalog]);

  const q = query.trim().toLowerCase();
  const shownProviders = tab === "all" ? providers : providers.filter((p) => p === tab);
  const matches = (m: ModelInfo) => !q || qualified(m).toLowerCase().includes(q);

  const toggle = (id: string, current: boolean) => {
    setDraft((prev) => {
      const next = new Map(prev);
      next.set(id, !current);
      return next;
    });
  };

  const requestClose = () => setDrawer(false);
  // Every close gesture (X, backdrop, Escape, drag, a route change) asks the
  // sheet first: with unsaved toggles the drawer stays exactly as it is and
  // the discard confirm rises over it. Passing this as `onClose` let the
  // sheet's exit run BEFORE the app decided, and the filled, inert panel
  // then trapped the screen behind the confirm (audit 2026-11-29).
  const beforeClose = () => {
    if (draft.size > 0) {
      setConfirmDiscard(true);
      return false;
    }
    return true;
  };

  // Only the delta goes out: hide/show merge server-side, so a model the
  // browser never loaded can never be un-hidden by this page.
  const save = async () => {
    const hide = catalog.filter((m) => m.visible && visibleOf(m) === false).map(qualified);
    const show = catalog.filter((m) => !m.visible && visibleOf(m) === true).map(qualified);
    if (hide.length + show.length === 0) {
      setDraft(new Map());
      toast("ok", "No visibility changes");
      return;
    }
    setSaving(true);
    setSaveError(null);
    try {
      res.set(await api.setModelsVisibility({ hide, show }));
      setDraft(new Map());
      toast("ok", `${count(hide.length + show.length, "model")} updated`);
      void res.load(); // refresh the catalog itself
      // the draft is gone, so `beforeClose` lets the drawer leave - through
      // its exit, not in a pop behind the toast
      setDrawerClose((n) => n + 1);
    } catch (e) {
      setSaveError(errText(e, "Could not save visibility"));
    } finally {
      setSaving(false);
    }
  };

  const unhide = async (id: string) => {
    setSaving(true);
    setSaveError(null);
    try {
      res.set(await api.setModelsVisibility({ hide: [], show: [id] }));
      toast("ok", `${id} can be served again`);
      void res.load();
    } catch (e) {
      setSaveError(errText(e, "Could not save visibility"));
    } finally {
      setSaving(false);
    }
  };

  // Every close gesture is routed through the Sheet, which asks `beforeClose`
  // first: with a draft the drawer stays put and the discard confirm opens.

  return (
    <>
      <SectionHead
        title="Models"
        action={
          <button
            className="btn btn-secondary btn-sm"
            onClick={() => {
              setSaveError(null);
              setConfirmDiscard(false);
              setDrawer(true);
            }}
            disabled={saving}
          >
            Edit visibility
          </button>
        }
      />
      {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
      {res.data === null ? (
        !res.error && <Skeleton h={100} />
      ) : catalog.length === 0 ? (
        <div className="card">
          <Empty
            note="No models listed. The provider catalogs returned nothing"
            action={
              <button className="btn btn-secondary btn-sm" onClick={() => void res.load()}>
                Retry
              </button>
            }
          />
        </div>
      ) : (
        <div className="card">
          <div className="row">
            <span className="row-title flex-1">
              {visibleCount} of {fmtInt(catalog.length)} enabled
            </span>
          </div>
          <div className="row row--top">
            <span className="row-main">
              <span className="row-sub block whitespace-normal">
                {fmtInt(catalog.length - visibleCount)} models hidden. Hidden models return errors if requested
                {unknownHidden.length > 0 && `. ${fmtInt(unknownHidden.length)} enabled ids are not in any catalog`}
              </span>
              {unknownHidden.length > 0 && (
                <span className="block mt-3">
                  {unknownHidden.map((id) => (
                    <span key={id} className="flex items-center justify-between gap-4 py-1">
                      <span className="mono text-footnote text-ink-2 truncate min-w-0">{id}</span>
                      <button className="btn btn-secondary btn-sm shrink-0" onClick={() => void unhide(id)} disabled={saving}>
                        Show
                      </button>
                    </span>
                  ))}
                </span>
              )}
            </span>
          </div>
        </div>
      )}

      {/* visibility sheet — search, provider chips, one switch per model */}
      {drawer && (
        <Sheet
          wide
          title="Model visibility"
          sub={`${visibleCount} of ${catalog.length} enabled${draft.size > 0 ? ` · ${draft.size} unsaved` : ""}`}
          onClose={requestClose}
          beforeClose={beforeClose}
          closeRequest={drawerClose}
          label="Model visibility"
          action={{
            label: saving ? "Saving…" : draft.size > 0 ? `Save (${draft.size})` : "Save",
            onClick: () => void save(),
            disabled: saving || draft.size === 0,
          }}
        >
          <div className="sheet-sticky">
            <SearchField value={query} onChange={setQuery} placeholder="Search models" ariaLabel="Search models" />
            <div className="flex flex-wrap gap-2">
              <button className={`chip${tab === "all" ? " on" : ""}`} aria-pressed={tab === "all"} onClick={() => setTab("all")}>
                All
              </button>
              {providers.map((p) => (
                <button key={p} className={`chip${tab === p ? " on" : ""}`} aria-pressed={tab === p} onClick={() => setTab(p)}>
                  {providerLabel(p)}
                </button>
              ))}
            </div>
            {saveError && (
              <p className="text-footnote text-bad-ink" role="alert">
                {saveError}
              </p>
            )}
          </div>
          <div className="stack">
            {shownProviders.map((prov) => {
              const list = (byProvider.get(prov) ?? []).filter(matches);
              if (list.length === 0) return null;
              return (
                <div key={prov}>
                  <div className="flex items-center gap-2 h-8 text-footnote text-ink-3">
                    <ProviderIcon provider={prov} size={12} color={providerColor(prov)} />
                    {providerLabel(prov)}
                  </div>
                  <div>
                    {list.map((m) => (
                      <label key={qualified(m)} className="row cursor-pointer">
                        <span className="row-main">
                          <span className="mono text-footnote text-ink truncate block" title={qualified(m)}>{qualified(m)}</span>
                        </span>
                        <Switch label={`Enable ${qualified(m)}`} checked={visibleOf(m)} onChange={() => toggle(qualified(m), visibleOf(m))} />
                      </label>
                    ))}
                  </div>
                </div>
              );
            })}
          </div>
        </Sheet>
      )}

      {confirmDiscard && (
        <ConfirmSheet
          title="Discard unsaved changes?"
          message={`${draft.size} unsaved ${draft.size === 1 ? "change" : "changes"} will be lost.`}
          confirmLabel="Discard"
          busy={saving}
          onClose={() => {
            setConfirmDiscard(false);
            // the confirm has left; now the drawer does, the same way
            if (discardChosen.current) {
              discardChosen.current = false;
              setDrawerClose((n) => n + 1);
            }
          }}
          onConfirm={() => {
            // cleared first, so the drawer's `beforeClose` lets the close
            // through once the confirm has gone
            discardChosen.current = true;
            setDraft(new Map());
          }}
        />
      )}
    </>
  );
}

const qualified = (m: ModelInfo) => `${m.provider}/${m.id}`;

/* ---------- routing ---------- */

function RoutingSection({ res }: { res: Resource<Routing> }) {
  const toast = useToast();
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<string | null>(null);
  const [cooldownEdit, setCooldownEdit] = useState<string | null>(null);

  const routing = res.data;
  // The engine's own spelling ("5m0s", "1h") is what goes back on save; a
  // field nobody touched is never re-serialized. The local override only
  // exists while the operator is typing.
  const cooldown = cooldownEdit ?? routing?.failover.cooldown ?? "";

  const save = async () => {
    if (!routing) return;
    if (!isDuration(cooldown)) {
      setSaveError("Skip duration should look like 5m, 90s or 1h, not a bare number");
      return;
    }
    setSaving(true);
    setSaveError(null);
    try {
      const next = await api.updateRouting({ ...routing, failover: { ...routing.failover, cooldown } });
      res.set(next);
      setCooldownEdit(null); // show the engine's normalized spelling
      toast("ok", "Routing saved");
    } catch (e) {
      setSaveError(errText(e, "Could not save routing"));
    } finally {
      setSaving(false);
    }
  };

  if (!routing) {
    return (
      <>
        <SectionHead title="Routing" />
        {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
        {!res.error && <Skeleton h={80} />}
      </>
    );
  }

  return (
    <>
      <SectionHead
        title="Routing"
        action={
          <button className="btn btn-secondary btn-sm" onClick={() => void save()} disabled={saving}>
            {saving ? "Saving…" : "Save"}
          </button>
        }
      />
      {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
      <div className="card">
        {saveError && (
          <p className="row text-footnote text-bad-ink" role="alert">
            {saveError}
          </p>
        )}
        <div className="row row--top setting">
          <SettingLabel title="Strategy" sub="Fill-first drains one account before using the next. Round-robin spreads every request" />
          <MenuButton
            ariaLabel="Strategy"
            align="right"
            items={[
              { value: "fill-first", label: "Use one account until it's full" },
              { value: "round-robin", label: "Spread requests across accounts" },
            ]}
            value={routing.strategy}
            onChange={(v) => res.set({ ...routing, strategy: v })}
          />
        </div>
        <div className="row row--top setting">
          <SettingLabel title="Keep sessions on one account" sub="The same session stays on one account, so a conversation never jumps mid-thread" />
          <Switch
            label="Keep sessions on one account"
            checked={routing.session_affinity}
            onChange={(v) => res.set({ ...routing, session_affinity: v })}
          />
        </div>
        <div className="row row--top setting">
          <SettingLabel title="Failover attempts" sub="How many tries one request gets before its error is returned" />
          <NumField
            value={routing.failover.max_attempts}
            min={1}
            onChange={(v) => res.set({ ...routing, failover: { ...routing.failover, max_attempts: v } })}
          />
        </div>
        <div className="row row--top setting">
          <SettingLabel
            title="Wait out short rate limits"
            sub="When a provider says too many requests for this minute, hold the request and retry instead of failing your turn"
          />
          <Switch
            label="Wait out short rate limits"
            checked={routing.failover.hold_throttle?.enabled ?? false}
            onChange={(v) =>
              res.set({
                ...routing,
                failover: {
                  ...routing.failover,
                  hold_throttle: { enabled: v, max_wait: routing.failover.hold_throttle?.max_wait ?? "30s" },
                },
              })
            }
          />
        </div>
        <div className="row row--top setting">
          <SettingLabel
            title="Cooldown"
            htmlFor="fo-cooldown"
            sub={
              isDuration(cooldown)
                ? "How long a quota- or auth-failed account is skipped before it is tried again"
                : "Use a duration like 5m, 90s or 1h"
            }
          />
          <input
            id="fo-cooldown"
            value={cooldownEdit ?? shortCooldown(routing?.failover.cooldown ?? "")}
            onFocus={() => setCooldownEdit(routing?.failover.cooldown ?? "")}
            onBlur={() => setCooldownEdit(null)}
            onChange={(e) => {
              const text = e.target.value;
              setCooldownEdit(text);
              if (routing && isDuration(text)) res.set({ ...routing, failover: { ...routing.failover, cooldown: text } });
            }}
            placeholder="5m"
            className={`field w-24 mono text-right ${isDuration(cooldown) ? "" : "field--bad"}`}
          />
        </div>
      </div>
    </>
  );
}

/** A setting's name and what it does, beside its control. */
function SettingLabel({ title, sub, htmlFor }: { title: string; sub: string; htmlFor?: string }) {
  return (
    <span className="row-main">
      {htmlFor ? (
        <label className="row-title" htmlFor={htmlFor}>
          {title}
        </label>
      ) : (
        <span className="row-title">{title}</span>
      )}
      <span className="row-sub block whitespace-normal">{sub}</span>
    </span>
  );
}

const DURATION_RE = /^(\d+(?:\.\d+)?(?:ms|h|m|s))+$/;

function isDuration(v: string): boolean {
  return DURATION_RE.test(v.trim());
}

/** The engine's spelling ("5m0s") rendered as one clean unit ("5 min"). */
function shortCooldown(v: string): string {
  if (!isDuration(v)) return v;
  let total = 0;
  for (const part of v.matchAll(/(\d+(?:\.\d+)?)(ms|h|m|s)/g)) {
    const n = Number(part[1]);
    total += part[2] === "h" ? n * 3600 : part[2] === "m" ? n * 60 : part[2] === "s" ? n : n / 1000;
  }
  if (total <= 0) return v;
  if (total >= 3600 && total % 3600 === 0) return `${total / 3600} hr`;
  if (total >= 60) return `${Math.round(total / 60)} min`;
  return `${Math.round(total)} s`;
}

/** Integer field that never turns a cleared box into a zero: an empty input
 *  keeps the previous value (max_attempts 0 would silently kill failover). */
function NumField({
  label,
  value,
  min,
  onChange,
}: {
  label?: string;
  value: number;
  min: number;
  onChange: (v: number) => void;
}) {
  // The visible text is only overridden while typing, so a cleared box keeps
  // showing empty without ever writing 0 into the config.
  const [edit, setEdit] = useState<string | null>(null);

  return (
    <input
      type="number"
      inputMode="numeric"
      aria-label={label ?? "Failover attempts"}
      min={min}
      value={edit ?? String(value)}
      onChange={(e) => {
        const raw = e.target.value;
        setEdit(raw);
        if (raw.trim() === "") return; // cleared: hold the previous value
        const n = Number(raw);
        if (Number.isFinite(n) && n >= min) onChange(Math.floor(n));
      }}
      onBlur={() => setEdit(null)} // snap back to the value that will be saved
      className="field w-20 mono text-right"
    />
  );
}

/* ---------- access ---------- */

function AccessSection({
  res,
  version,
  uptime,
}: {
  res: Resource<Settings>;
  version: string;
  uptime: number | null;
}) {
  const settings = res.data;

  return (
    <>
      <SectionHead title="Access" />
      {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
      {settings === null ? (
        !res.error && <Skeleton h={80} />
      ) : (
        <div className="card">
          {[
            ["Gateway trust", settings.auth.auth_mode === "gateway" ? "Gateway trust" : "Password"],
            ["Address", `${settings.bind.host}:${settings.bind.port}`],
            ...(version !== "" ? [["Version", version] as [string, string]] : []),
            ...(uptime !== null ? [["Uptime", fmtUptime(uptime)] as [string, string]] : []),
          ].map(([label, value]) => (
            <div key={label} className="row">
              <span className="row-sub flex-1">{label}</span>
              <span className="text-footnote text-ink tnum truncate" title={value}>
                {value}
              </span>
            </div>
          ))}
          {settings.first_run && (
            <p className="list-foot list-foot--line text-warn">No config.yaml yet, defaults are in use</p>
          )}
        </div>
      )}
    </>
  );
}

/* ---------- raw config ---------- */

function ConfigSection({ res, onSaved }: { res: Resource<Settings>; onSaved: () => void }) {
  const toast = useToast();
  const [draft, setDraft] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<{ text: string; restart: boolean } | null>(null);
  // The config document is masked by default: a shoulder-surfer sees blurred
  // text, and copy/selection is off. The mask lifts on its own while the
  // pointer is over the editor or the caret is in it; the eye button pins it
  // open, or lets it mask again wherever the pointer is.
  const [pinned, setPinned] = useState(false);
  const [hovering, setHovering] = useState(false);
  const [focused, setFocused] = useState(false);
  const editorRef = useRef<HTMLTextAreaElement>(null);
  const revealed = pinned || hovering || focused;

  const loaded = res.data?.config_yaml ?? "";
  // A save writes the normalized reply back into draft; until then the
  // textarea follows the loaded document without an effect.
  const text = draft ?? loaded;

  const save = async () => {
    if (!text.trim()) {
      setError("The config is empty, nothing was saved");
      return;
    }
    setSaving(true);
    setError(null);
    setNotice(null);
    try {
      const reply = await api.saveConfig(text, res.data?.config_rev);
      res.set(reply);
      setDraft(reply.config_yaml ?? text);
      const reasons = reply.restart_reasons ?? [];
      if (reply.restart_required) {
        setNotice({
          text: `Saved. Restart hangar to apply ${reasons.length > 0 ? reasons.join(", ") : "the new settings"}`,
          restart: true,
        });
        toast("ok", "Config saved, restart to apply");
      } else {
        setNotice({ text: "Saved. The new config is live", restart: false });
        toast("ok", "Config saved");
      }
      onSaved();
    } catch (e) {
      // The draft was read before the config last changed (an account logged
      // in, a key was minted): its save was refused. The box now shows the
      // live file and the reason stays until the next edit.
      if (e instanceof ApiError && e.status === 409) {
        setDraft(null);
        await res.load();
      }
      setError(errText(e, "Could not save the config"));
    } finally {
      setSaving(false);
    }
  };

  return (
    <>
      <SectionHead
        title="Config file"
        action={
          <button className="btn btn-secondary btn-sm" onClick={() => void save()} disabled={saving || res.data === null}>
            {saving ? "Saving…" : "Save"}
          </button>
        }
      />
      {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
      {res.data === null ? (
        !res.error && <Skeleton h={160} />
      ) : (
        <>
          <div
            className={`card config-card${revealed ? "" : " config-card--masked"}`}
            onMouseEnter={() => setHovering(true)}
            onMouseLeave={() => setHovering(false)}
          >
            <textarea
              ref={editorRef}
              aria-label="config.yaml"
              spellCheck={false}
              value={text}
              onFocus={() => {
                setFocused(true);
                // the moment editing begins: take the live file, unless a
                // draft is already in progress (its rev must stay its own)
                if (draft === null) void res.load();
              }}
              onBlur={() => setFocused(false)}
              onChange={(e) => {
                setDraft(e.target.value);
                setNotice(null);
              }}
              className="field w-full mono"
              style={{ minHeight: 320, resize: "vertical", fontSize: 13, lineHeight: 1.6, whiteSpace: "pre", overflowX: "auto" }}
            />
            <button
              type="button"
              className="btn btn-secondary btn-sm btn-icon config-eye"
              aria-label={pinned ? "Mask the config file" : "Keep the config file shown"}
              aria-pressed={pinned}
              title={pinned ? "Mask" : "Keep shown"}
              onClick={() => {
                // Unpinning masks at once, even under the pointer: the next
                // entry lifts it again like any other
                if (pinned) {
                  setHovering(false);
                  editorRef.current?.blur();
                }
                setPinned((v) => !v);
              }}
            >
              <Glyph name={pinned ? "eyeOff" : "eye"} />
            </button>
          </div>
          <p className="text-caption text-ink-3 mt-3">
            Everything the panel does not expose lives here. The gateway secret and key hashes stay masked; saving keeps the stored
            values
          </p>
          {error && (
            <p className="notice text-bad-ink mt-2" role="alert">
              <Glyph name="alert" />
              {error}
            </p>
          )}
          {notice && (
            <p className={`notice mt-2 ${notice.restart ? "text-warn" : "text-ok"}`} role="status">
              <Glyph name={notice.restart ? "alert" : "check"} />
              {notice.text}
            </p>
          )}
        </>
      )}
    </>
  );
}

function fmtUptime(seconds: number): string {
  const days = Math.floor(seconds / 86400);
  const hours = Math.floor((seconds % 86400) / 3600);
  const minutes = Math.floor((seconds % 3600) / 60);
  if (days > 0) return `${days}d ${hours}h`;
  if (hours > 0) return `${hours}h ${minutes}m`;
  return `${Math.max(minutes, 1)}m`;
}

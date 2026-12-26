import { memo, startTransition, useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore, type PointerEvent as ReactPointerEvent, type ReactNode } from "react";
import { afterPaint } from "../lib/frame";
import { ApiError, api } from "../api/client";
import { checkLine } from "../lib/update";
import { refreshUpdateStatus, useUpdateStatus } from "../lib/useUpdate";
import { canReauthAccount, formatAuthCompletion, isAuthStale, staleAuthDetail, staleAuthHint, type ReauthMode } from "../lib/accounts";
import { displayAccountName, displayAccountScope, displayEnvironmentName, displayKeyName } from "../lib/identity";
import type {
  Account,
  ApiKey,
  CustomProviderCreated,
  Environment,
  ModelInfo,
  ModelsReply,
  ProviderLogin,
  Routing,
  Settings,
  UsageWindow,
} from "../api/types";
import { fmtCompact, fmtDay, fmtDayTime, fmtInt, localDayKey, resetSpan, shortDuration } from "../lib/format";
import {
  BUILTIN_PROVIDERS,
  isCustomProvider,
  providerColor,
  providerDirectory,
  providerLabel,
  providerLoginKind,
  subscribeProviders,
  type ProviderMeta,
} from "../lib/palette";
import { ConfirmSheet, Empty, Glyph, Mark, MenuButton, QuotaWindowRow, SearchField, Sheet, Skeleton, Switch, statusColor } from "../components/ui";
import { useToast } from "../components/Toast";
import { CustomProviderStep, CustomProviderSubmit, type CustomProviderSent } from "./CustomProviderSheet";

/**
 * Settings — accounts, API keys, models, routing, access and environments in
 * one page. Every section owns its load state, so a single failing endpoint
 * says "broken" instead of pretending the fleet is empty.
 */
const OpsView = memo(function OpsView() {
  const [uptime, setUptime] = useState<number | null>(null);
  const [signingOut, setSigningOut] = useState(false);

  const accounts = useResource(useCallback(() => api.accounts().then((r) => r.accounts), []));
  const keys = useResource(useCallback(() => api.keys(), []));
  const envs = useResource(useCallback(() => api.environments(), []));
  const models = useResource(useCallback(() => api.modelsState(), []));
  const routing = useResource(useCallback(() => api.routing(), []));
  const settings = useResource(useCallback(() => api.settings(), []));
  const status = useResource(useCallback(() => api.authStatus(), []));
  // The provider directory's own load state, so the picker can say when the
  // engine did not list its providers and it is showing the built-ins.
  const directoryLoad = useResource(useCallback(() => api.providers().then(() => providerDirectory()), []));

  // The loaders are stable (useCallback inside useResource); pulling them out
  // keeps the poll interval and the mount kick-off dependency-free.
  const loadAccounts = accounts.load;
  const loadKeys = keys.load;
  const loadEnvs = envs.load;
  const loadModels = models.load;
  const loadRouting = routing.load;
  const loadSettings = settings.load;
  const loadStatus = status.load;
  const loadDirectory = directoryLoad.load;

  // The directory itself, as any read last refreshed it: a section that
  // prints a provider's name re-renders when the engine's name arrives.
  const directory = useSyncExternalStore(subscribeProviders, providerDirectory, providerDirectory);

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
    void loadDirectory();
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
  }, [loadAccounts, loadKeys, loadEnvs, loadModels, loadRouting, loadSettings, loadStatus, loadDirectory, poll]);

  const signOut = async () => {
    setSigningOut(true);
    try {
      await api.logout();
    } catch {
      /* leave anyway */
    }
    window.location.reload();
  };

  // The page is its panels: two columns on a desk, each row a pair that
  // belongs together (the fleet and how it is routed; who may call, and the
  // machines that do; the panel's own door, and the file under it), and the
  // catalog on a row of its own. One column, in this order, on a phone.
  return (
    <div className="view view--settings">
      <h1 className="sr-only">Settings</h1>
      <div className="duo settings-grid">
        <section className="sec span-7">
          <MemoAccountsSection
            res={accounts}
            reload={loadAccounts}
            directory={directory}
            directoryError={directoryLoad.error}
            directoryBusy={directoryLoad.busy}
            reloadDirectory={() => void loadDirectory()}
          />
        </section>
        <section className="sec span-5">
          <MemoRoutingSection res={routing} accounts={accounts} reloadAccounts={loadAccounts} directory={directory} />
        </section>
        <section className="sec span-6">
          <MemoKeysSection res={keys} reload={loadKeys} accounts={accounts} />
        </section>
        <section className="sec span-6">
          <MemoEnvironmentsSection
            res={envs}
            reloadKeys={loadKeys}
            onRemoved={() => {
              void loadEnvs();
              void loadKeys(); // the machine's consumer key went with it
            }}
          />
        </section>
        <section className="sec span-12">
          <MemoModelsSection res={models} directory={directory} />
        </section>
        <section className="sec span-5 access-col">
          <MemoAccessSection res={settings} version={status.data?.version ?? ""} uptime={uptime} />
          <MemoUpdateCheck />
          {/* the session's way out stands with the panel that says how it was
              opened, one gap under it: never at the foot of the whole page */}
          <div className="signout">
            <button className="btn btn-secondary" disabled={signingOut} onClick={() => void signOut()}>
              {signingOut ? "Signing out…" : "Sign out"}
            </button>
          </div>
        </section>
        <section className="sec span-7">
          <MemoConfigSection res={settings} onSaved={() => void loadRouting()} />
        </section>
      </div>
    </div>
  );
});

export default OpsView;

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
const resourceCommits: (() => void)[] = [];
let commitScheduled = false;

function queueResourceCommit(commit: () => void): Promise<void> {
  return new Promise((resolve) => {
    resourceCommits.push(() => {
      startTransition(commit);
      resolve();
    });
    if (commitScheduled) return;
    commitScheduled = true;
    const next = () => {
      resourceCommits.shift()?.();
      if (resourceCommits.length) afterPaint(next);
      else commitScheduled = false;
    };
    afterPaint(next);
  });
}

function useResource<T>(loader: () => Promise<T>): Resource<T> {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const generation = useRef(0);
  const loadedOnce = useRef(false);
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
    const apply = async (change: () => void) => {
      const commit = () => {
        if (mine !== generation.current) return;
        loadedOnce.current = true;
        change();
        setBusy(false);
      };
      if (loadedOnce.current) commit();
      else await queueResourceCommit(commit);
    };
    try {
      const value = await loaderRef.current();
      await apply(() => {
        setData(value);
        setError(null);
      });
    } catch (e) {
      await apply(() => setError(errText(e, "Engine unreachable")));
    }
  }, []);

  return useMemo(() => ({ data, error, busy, set, load }), [data, error, busy, set, load]);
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

/** An account's state as one word and one lamp. A provider that is recorded
 *  but not serving yet reads "Restart required" whatever the pool says about
 *  it: before a restart the pool only knows that it is not registered. */
function accountState(a: Account): { word: string; color: string; reason?: string; authStale: boolean } {
  if (a.activation === "restart_required") return { word: "Restart required", color: "var(--color-warn)", authStale: false };
  const authStale = isAuthStale(a);
  if (a.state === "cooldown") {
    return {
      word: authStale ? "Auth expired" : "Cooling down",
      color: authStale ? "var(--color-bad)" : statusColor(a.state),
      reason: a.reason,
      authStale,
    };
  }
  return {
    word: stateWord(a.state),
    color: statusColor(a.state),
    reason: a.state === "error" ? a.reason : undefined,
    authStale,
  };
}

/** A custom provider's account: the engine says so on the row, or the
 *  directory does for its provider. */
function isCustomAccount(a: Account): boolean {
  return a.provider_kind === "custom" || isCustomProvider(a.provider);
}

/** What a custom account says about quota. Null once there is a meter to
 *  show instead: none is reported, or headers are being captured and the
 *  first has not arrived yet. */
function quotaNote(a: Account): string | null {
  if (!isCustomAccount(a)) return null;
  if (a.quota_mode === "openai-headers") return accountWindows(a).length > 0 ? null : "Waiting for quota headers";
  return "No quota reported";
}

/** The line under an account's name: its provider's one name, then what kind
 *  of account it is. The provider's name is left out when it is the account's
 *  own name, so nothing is said twice. */
function accountLine(a: Account): string {
  const name = displayAccountName(a.label, a.provider);
  const provider = providerLabel(a.provider);
  const parts: string[] = [];
  if (provider !== name) parts.push(provider);
  if (isCustomAccount(a)) {
    parts.push("Custom");
    if (a.base_host) parts.push(a.base_host);
  } else if (a.plan) {
    parts.push(a.plan);
  }
  if (a.activation === "restart_required") parts.push("Restart required");
  return parts.join(" · ");
}

/** The account's last day. The period is named, so it is never read as a
 *  lifetime figure. */
function activityLine(a: Account): string {
  const requests = a.requests_24h ?? 0;
  const use =
    requests > 0
      ? `Last 24 hours: ${count(requests, "request")} · ${fmtCompact((a.tokens_in_24h ?? 0) + (a.tokens_out_24h ?? 0))} tokens`
      : "Last 24 hours: no requests";
  const note = quotaNote(a);
  return note ? `${use} · ${note}` : use;
}

/** A recorded provider serves nothing until the engine restarts: said once,
 *  with both ways to do it (a service, or a process started by hand). */
function RestartNote({ names = [] }: { names?: string[] }) {
  const listed = names.length > 2 ? `${names.length} providers (${names.join(", ")})` : names.join(" and ");
  return (
    <div className="banner banner--warn items-start">
      <Glyph name="alert" />
      <span className="flex-1 min-w-0">
        {listed && <span className="block">Restart required</span>}
        <span className="block text-ink-2">
          {listed ? `${listed} saved. ` : "Saved. "}Restart to serve requests
        </span>
        <code className="mono block break-words mt-1 text-ink">sudo systemctl restart hangar</code>
        <span className="block text-ink-2">Started by hand? Stop and start Hangar</span>
      </span>
    </div>
  );
}

/** One or more accounts whose stored credentials failed auth or went missing:
 *  one quiet banner above the list, with a direct way in when only one account
 *  needs attention. */
function AuthStaleNote({ accounts, onReauth }: { accounts: Account[]; onReauth: (a: Account) => void }) {
  if (accounts.length === 0) return null;
  const single = accounts.length === 1 ? accounts[0] : null;
  const singleName = single ? displayAccountName(single.label, single.provider) : "";
  return (
    <div className="banner banner--bad items-center flex-wrap">
      <Glyph name="alert" />
      <span className="flex-1 min-w-0">
        <span className="block">
          {single ? `${singleName} needs re-authentication` : `${count(accounts.length, "account")} need re-authentication`}
        </span>
        <span className="block text-ink-2">
          {single ? "Credentials expired or were rejected by the provider" : "Open an account below to refresh its credentials"}
        </span>
      </span>
      {single && (
        <button type="button" className="btn btn-secondary btn-sm shrink-0" onClick={() => onReauth(single)}>
          Re-authenticate
        </button>
      )}
    </div>
  );
}

/** The row the list holds for a provider that was just added, until the
 *  engine's own account row arrives with the reload. It carries no key. */
function provisionalAccount(reply: CustomProviderCreated, sent: CustomProviderSent): Account {
  return {
    id: reply.account_id || sent.id,
    provider: reply.id || sent.id,
    label: sent.label,
    state: "active",
    provider_label: sent.label,
    provider_kind: "custom",
    activation: reply.activation,
    base_host: sent.host,
    quota_mode: "none",
    requests_24h: 0,
    tokens_in_24h: 0,
    tokens_out_24h: 0,
  };
}

function AccountsSection({
  res,
  reload,
  directory,
  directoryError,
  directoryBusy,
  reloadDirectory,
}: {
  res: Resource<Account[]>;
  reload: () => void;
  /** Every provider the engine lists, with its login kind. */
  directory: ProviderMeta[];
  /** The engine did not list its providers: the picker is showing the built-ins. */
  directoryError: string | null;
  directoryBusy: boolean;
  reloadDirectory: () => void;
}) {
  const toast = useToast();
  const [busyId, setBusyId] = useState<string | null>(null);
  const [confirm, setConfirm] = useState<Account | null>(null);
  const [detailId, setDetailId] = useState<string | null>(null);
  const [reauthing, setReauthing] = useState<Account | null>(null);
  const [renaming, setRenaming] = useState(false);
  const [name, setName] = useState("");
  const [renameBusy, setRenameBusy] = useState(false);
  const [renameError, setRenameError] = useState<string | null>(null);
  /** Bumped to send the rename sheet out through its own exit once the
   *  name saved (see Sheet's `closeRequest`). */
  const [renameClose, setRenameClose] = useState(0);

  const list = res.data ?? [];
  const detail = detailId ? (list.find((a) => a.id === detailId) ?? null) : null;

  const openRename = () => {
    setName(detail?.label ?? "");
    setRenameError(null);
    setRenaming(true);
  };

  /** Saves the new name. On success the open detail sheet and list take the
   *  name at once and the list refreshes behind them; a refusal stays here
   *  with the engine's reason. */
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
      res.set(list.map((a) => (a.id === detail.id ? { ...a, label: next } : a)));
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

  /** A custom provider was saved: its row is on screen at once, so the
   *  restart it needs is said in the same moment, and the reload brings the
   *  engine's own row. */
  const added = (reply: CustomProviderCreated, sent: CustomProviderSent) => {
    res.set([...(res.data ?? []), provisionalAccount(reply, sent)]);
    reload();
    // the directory is read again now, not a minute from now: the new
    // provider belongs in the picker and in the name table at once
    void api.providers({ fresh: true }).catch(() => undefined);
    toast("ok", reply.activation === "restart_required" ? `${sent.label} added. Restart required` : `${sent.label} added`);
  };

  const pending = list.filter((a) => a.activation === "restart_required").map((a) => displayAccountName(a.label, a.provider));
  const staleAuth = list.filter((a) => isAuthStale(a) && canReauthAccount(a, directory) !== null);
  const reauthMode = reauthing ? canReauthAccount(reauthing, directory) : null;

  return (
    <>
      <SectionHead
        title="Accounts"
        action={
          <AddAccount
            onDone={reload}
            onAdded={added}
            directory={directory}
            directoryError={directoryError}
            directoryBusy={directoryBusy}
            reloadDirectory={reloadDirectory}
          />
        }
      />
      {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
      {res.data === null ? (
        !res.error && <Skeleton h={160} />
      ) : list.length === 0 ? (
        <div className="card">
          <Empty note="No accounts yet" />
        </div>
      ) : (
        <>
          {pending.length > 0 && (
            <div className="mb-2">
              <RestartNote names={pending} />
            </div>
          )}
          {staleAuth.length > 0 && (
            <div className="mb-2">
              <AuthStaleNote accounts={staleAuth} onReauth={(a) => setReauthing(a)} />
            </div>
          )}
          <div className="card">
            {list.map((a) => {
              const name = displayAccountName(a.label, a.provider);
              const state = accountState(a);
              const line = accountLine(a);
              const mode = canReauthAccount(a, directory);
              const staleHint = staleAuthHint(a, mode);
              return (
                <button
                  key={a.id}
                  type="button"
                  className="row row-btn"
                  onClick={() => setDetailId(a.id)}
                  aria-label={`Account ${name}`}
                >
                  <span className="w-4 flex-none flex">
                    <i className="dot" style={{ background: state.color }} title={state.word} />
                  </span>
                  <span className="row-main">
                    <span className="row-title">{name}</span>
                    {line && <span className="row-sub">{line}</span>}
                    <span className="row-sub tnum">{activityLine(a)}</span>
                    {staleHint && <span className="row-sub text-bad-ink">{staleHint}</span>}
                  </span>
                  <span className="chev flex flex-none" aria-hidden>
                    <Glyph name="chevron" />
                  </span>
                </button>
              );
            })}
          </div>
        </>
      )}

      {detail && (
        <AccountSheet
          account={detail}
          reauthMode={canReauthAccount(detail, directory)}
          busy={busyId !== null}
          onReauth={() => setReauthing(detail)}
          onRename={openRename}
          onPause={() =>
            act(detail.id, detail.state === "paused" ? "Resumed" : "Paused", () =>
              detail.state === "paused" ? api.resumeAccount(detail.id) : api.pauseAccount(detail.id),
            )
          }
          onRemove={() => setConfirm(detail)}
          onClose={() => setDetailId(null)}
        />
      )}

      {reauthing && reauthMode && (
        <ReauthAccountSheet
          account={reauthing}
          mode={reauthMode}
          onDone={reload}
          onClose={() => setReauthing(null)}
        />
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
              placeholder="Name"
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
          </div>
        </Sheet>
      )}

      {confirm && (
        <ConfirmSheet
          title={`Remove ${displayAccountName(confirm.label, confirm.provider)}?`}
          message="In-flight requests finish. New requests stop"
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

/** One account: its name (editable), its provider's name and stable ID, its
 *  activity over a named period, and its quota or why there is none. */
function AccountSheet({
  account,
  reauthMode,
  busy,
  onReauth,
  onRename,
  onPause,
  onRemove,
  onClose,
}: {
  account: Account;
  reauthMode: ReauthMode;
  busy: boolean;
  onReauth: () => void;
  onRename: () => void;
  onPause: () => void;
  onRemove: () => void;
  onClose: () => void;
}) {
  const name = displayAccountName(account.label, account.provider);
  const state = accountState(account);
  const custom = isCustomAccount(account);
  const windows = accountWindows(account);
  const note = quotaNote(account);
  const reauthVerb = reauthMode === "key" ? "Update API key" : "Re-authenticate";

  return (
    <Sheet
      title={name}
      sub={state.word}
      onClose={onClose}
      label={`Account ${name}`}
      footer={
        <>
          <button
            type="button"
            className="btn btn-secondary btn-full"
            disabled={busy}
            onClick={onPause}
          >
            {account.state === "paused" ? "Resume" : "Pause"}
          </button>
          <button type="button" className="btn btn-quiet-danger btn-full" disabled={busy} onClick={onRemove}>
            Remove
          </button>
        </>
      }
    >
      {account.activation === "restart_required" && (
        <div className="mb-3">
          <RestartNote />
        </div>
      )}
      {state.authStale && (
        <div className="mb-3">
          <div className="banner banner--bad items-start">
            <Glyph name="alert" />
            <span className="flex-1 min-w-0">
              <span className="block">Authentication expired</span>
              <span className="block text-ink-2">{staleAuthDetail(account, reauthMode)}</span>
            </span>
          </div>
        </div>
      )}
      <div className="list">
        {reauthMode && (
          <button
            type="button"
            className="row row-btn"
            disabled={busy}
            onClick={onReauth}
            aria-label={`${reauthVerb} ${name}`}
          >
            <span className="row-main">
              <span className={state.authStale ? "row-title" : "row-sub"}>{reauthVerb}</span>
              {state.authStale && (
                <span className="row-sub">
                  {reauthMode === "key" ? "Replace the rejected API key" : "Sign in again to refresh credentials"}
                </span>
              )}
            </span>
            <span className="chev flex flex-none" aria-hidden>
              <Glyph name="chevron" />
            </span>
          </button>
        )}
        <button
          type="button"
          className="row row-btn"
          disabled={busy}
          onClick={onRename}
          aria-label={`Rename ${name}`}
        >
          <span className="row-sub flex-1">Rename</span>
          <span className="chev flex flex-none" aria-hidden>
            <Glyph name="chevron" />
          </span>
        </button>
        <div className="row">
          <span className="row-sub flex-1">Provider</span>
          <span className="text-footnote text-ink text-right min-w-0">{providerLabel(account.provider)}</span>
        </div>
        <div className="row">
          <span className="row-sub flex-1">Provider ID</span>
          <span className="mono text-footnote text-ink text-right min-w-0 break-all">{account.provider}</span>
        </div>
        {custom && (
          <div className="row">
            <span className="row-sub flex-1">Kind</span>
            <span className="text-footnote text-ink">Custom</span>
          </div>
        )}
        {custom && account.base_host && (
          <div className="row">
            <span className="row-sub flex-1">Address</span>
            <span className="mono text-footnote text-ink text-right min-w-0 break-all">{account.base_host}</span>
          </div>
        )}
        {!custom && account.plan && (
          <div className="row">
            <span className="row-sub flex-1">Plan</span>
            <span className="text-footnote text-ink">{account.plan}</span>
          </div>
        )}
        <div className="row">
          <span className="row-sub flex-1">Last request</span>
          <span className="text-footnote text-ink">
            <Stamp iso={account.last_seen} fallback="No requests yet" />
          </span>
        </div>
        <div className="row">
          <span className="row-sub flex-1">Requests, last 24 hours</span>
          <span className="text-footnote text-ink tnum">{fmtInt(account.requests_24h ?? 0)}</span>
        </div>
        <div className="row">
          <span className="row-sub flex-1">Tokens, last 24 hours</span>
          <span className="text-footnote text-ink tnum">{fmtCompact((account.tokens_in_24h ?? 0) + (account.tokens_out_24h ?? 0))}</span>
        </div>
        {windows.length > 0 ? (
          <div className="row row--top">
            <span className="row-main">
              <span className="row-sub">Quota</span>
              {/* the meters take the sheet's whole width: a label column
                  beside them would squeeze the bar on a phone */}
              <span className="block mt-1">
                {windows.map((w) => (
                  <QuotaWindowRow key={w.key} label={w.label} pct={w.percent_used} reset={windowReset(w)} />
                ))}
              </span>
              {account.quota?.stale && (
                <span className="block text-caption text-warn mt-1">Stale: {account.quota.error || "the last usage check failed"}</span>
              )}
            </span>
          </div>
        ) : note ? (
          <div className="row">
            <span className="row-sub flex-1">Quota</span>
            <span className="text-footnote text-ink">{note}</span>
          </div>
        ) : null}
      </div>
      {!state.authStale && state.reason && <p className="text-footnote text-ink-2 mt-2 break-words">{state.reason}</p>}
    </Sheet>
  );
}

/** Re-authenticates one existing account in place: opens directly on its
 *  browser sign-in code/link or masked API key field. Leaving or closing the
 *  sheet aborts any in-flight sign-in and clears any typed key. */
function ReauthAccountSheet({
  account,
  mode,
  onDone,
  onClose,
}: {
  account: Account;
  mode: "device" | "key";
  onDone: () => void;
  onClose: () => void;
}) {
  const toast = useToast();
  const name = displayAccountName(account.label, account.provider);
  const [phase, setPhase] = useState<"idle" | "starting" | "waiting">(mode === "device" ? "starting" : "idle");
  const [key, setKey] = useState("");
  const [keyBusy, setKeyBusy] = useState(false);
  const [prompt, setPrompt] = useState<{ url: string; code: string } | null>(null);
  const [progress, setProgress] = useState("");
  const [failure, setFailure] = useState("");
  const [copied, setCopied] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const [done, setDone] = useState(0);

  const copyTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const codeRef = useRef<string | null>(null);
  const pollRef = useRef<ReturnType<typeof setInterval> | null>(null);
  const deadlineRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const runRef = useRef(0);
  const stepRef = useRef<HTMLDivElement>(null);
  const keyInputRef = useRef<HTMLInputElement>(null);
  const shown = useRef(false);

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

  const poll = useCallback(
    async (deviceCode: string) => {
      try {
        const p = await api.deviceLoginPoll(deviceCode);
        if (codeRef.current !== deviceCode) return;
        if (p.status === "complete") {
          stop();
          runRef.current += 1;
          codeRef.current = null;
          setPrompt(null);
          setProgress("");
          setFailure("");
          setPhase("idle");
          toast("ok", formatAuthCompletion(p.message, p.reauthenticated ?? true));
          onDone();
          setDone((n) => n + 1);
          return;
        }
        if (p.status === "expired") {
          finish(p.error || p.message || "Re-authentication did not finish");
          return;
        }
        setProgress(p.message ?? "");
      } catch (e) {
        setProgress(errText(e, "Still waiting for the provider…"));
      }
    },
    [finish, onDone, stop, toast],
  );

  const retry = () => {
    setFailure("");
    setProgress("");
    setPrompt(null);
    setPhase("starting");
    setAttempt((n) => n + 1);
  };

  useEffect(() => {
    if (mode !== "device") return;
    stop();
    const run = ++runRef.current;
    let active = true;
    api
      .reauthDeviceStart(account.id)
      .then((d) => {
        if (!active || runRef.current !== run) {
          void api.deviceLoginCancel(d.device_code).catch(() => undefined);
          return;
        }
        codeRef.current = d.device_code;
        setPrompt({ url: d.verification_url ?? "", code: d.user_code ?? "" });
        setPhase("waiting");
        pollRef.current = setInterval(() => void poll(d.device_code), (d.interval_sec ?? 5) * 1000);
        const win = msUntil(d.expires_at);
        if (win > 0) {
          deadlineRef.current = setTimeout(
            () => finish("The sign-in window closed"),
            Math.min(win + 2000, 15 * 60_000),
          );
        }
      })
      .catch((e: unknown) => {
        if (!active || runRef.current !== run) return;
        setPhase("idle");
        setFailure(errText(e, "Could not start re-authentication"));
      });
    return () => {
      active = false;
      stop();
      runRef.current += 1;
      if (copyTimer.current) clearTimeout(copyTimer.current);
      const deviceCode = codeRef.current;
      codeRef.current = null;
      if (deviceCode) void api.deviceLoginCancel(deviceCode).catch(() => undefined);
    };
  }, [account.id, attempt, finish, mode, poll, stop]);

  useEffect(() => {
    if (mode === "key") {
      keyInputRef.current?.focus({ preventScroll: true });
    }
  }, [mode]);

  useEffect(() => {
    if (!shown.current) {
      shown.current = true;
      return;
    }
    const el = stepRef.current;
    if (!el || el.querySelector("input")) return;
    (el.querySelector<HTMLElement>('[role="alert"]') ?? el).focus({ preventScroll: true });
  }, [phase, failure]);

  const submitKey = async () => {
    const trimmed = key.trim();
    if (!trimmed || keyBusy) return;
    setKeyBusy(true);
    setFailure("");
    try {
      const p = await api.reauthAccountKey(account.id, trimmed);
      toast("ok", formatAuthCompletion(p.message, p.reauthenticated ?? true));
      setKey("");
      onDone();
      setDone((n) => n + 1);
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

  const host = prompt?.url ? prompt.url.replace(/^https?:\/\//, "").replace(/\/$/, "") : "";
  const title = mode === "key" ? "Update API key" : "Re-authenticate";
  let footer: ReactNode = null;
  if (mode === "key") {
    footer = (
      <button type="button" className="btn btn-primary btn-full" onClick={() => void submitKey()} disabled={!key.trim() || keyBusy}>
        {keyBusy ? "Updating…" : "Update key"}
      </button>
    );
  } else {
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
          <button type="button" className="btn btn-primary btn-full" onClick={retry}>
            Try again
          </button>
        ) : null}
      </>
    );
  }

  return (
    <Sheet
      title={title}
      sub={name}
      onClose={onClose}
      closeRequest={done}
      dismissible={!keyBusy}
      label={`${title} ${name}`}
      footer={footer}
    >
      <div ref={stepRef} tabIndex={-1} className="flex flex-col gap-4">
        <div className="row">
          <span className="w-4 flex-none flex">
            <Mark color={providerColor(account.provider)} />
          </span>
          <span className="row-main">
            <span className="row-title">{name}</span>
            <span className="row-sub">
              {providerLabel(account.provider)} · {mode === "key" ? "API key" : "Browser sign-in"}
            </span>
          </span>
        </div>
        {mode === "device" ? (
          <div key={phase} className={`step-in sign-in${failure ? " sign-in--failed" : ""}`}>
            {!(phase === "idle" && failure) && (
              phase === "waiting" && !prompt?.code ? (
                <p className="text-footnote text-ink-2">
                  Open the link below and sign in with the same account to refresh its credentials
                </p>
              ) : (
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
              )
            )}
            {failure ? (
              <p className="text-footnote text-bad-ink" role="alert" tabIndex={-1}>
                {failure}
              </p>
            ) : (
              <p className="text-footnote text-ink-3">
                {progress || (phase === "waiting" && prompt?.code ? "Sign in with the same account in your browser" : "")}
              </p>
            )}
          </div>
        ) : (
          <div className="step-in flex flex-col gap-2">
            <input
              ref={keyInputRef}
              type="password"
              autoFocus
              value={key}
              onChange={(e) => {
                setKey(e.target.value);
                if (failure) setFailure("");
              }}
              placeholder="New API key"
              aria-label="API key"
              autoComplete="off"
              spellCheck={false}
              disabled={keyBusy}
              onKeyDown={(e) => {
                if (e.key === "Enter") void submitKey();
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
    </Sheet>
  );
}

/** An account's state as a word beside its name. */
function stateWord(state: string): string {
  return state.charAt(0).toUpperCase() + state.slice(1);
}

/** A past instant as a person reads it: "Today 09:18", "Yesterday 23:52",
 *  "Dec 1 09:18", "Dec 1 2025, 16:40". Null when there is none or it does
 *  not parse. */
function humanDate(iso: string | undefined, now: Date = new Date()): string | null {
  if (!iso) return null;
  const t = Date.parse(iso);
  if (!Number.isFinite(t)) return null;
  const d = new Date(t);
  const clock = `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
  const day = localDayKey(d);
  if (day === localDayKey(now)) return `Today ${clock}`;
  if (day === localDayKey(new Date(now.getTime() - 86_400_000))) return `Yesterday ${clock}`;
  if (d.getFullYear() === now.getFullYear()) return `${fmtDayTime(d)}`;
  return `${fmtDay(d)} ${d.getFullYear()}, ${clock}`;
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

/** The Add account sheet's steps. A provider's own id names its step;
 *  `custom` is a word the engine reserves, so it can name the one step that
 *  is not a provider: the custom-provider form. */
const CUSTOM_STEP = "custom";

type StepMode = ProviderLogin | "custom";

/** How a provider's sign-in reads under its name in the picker: the login
 *  kind the engine reports, never a list of the panel's own. */
function loginLine(p: ProviderMeta): string {
  // the engine's own words for a login it refuses: "Provider unavailable in
  // this configuration"
  const kind = p.login === "device" ? "Browser sign-in" : p.login === "key" ? "API key" : "Unavailable in this configuration";
  const parts = [kind];
  if (p.kind === "custom") parts.push("Custom");
  if (p.activation === "restart_required") parts.push("Restart required");
  return parts.join(" · ");
}

/** Milliseconds until an ISO timestamp; 0 when it is absent or unparsable. */
function msUntil(iso: string | undefined): number {
  return iso ? Date.parse(iso) - Date.now() : 0;
}

function AddAccount({
  onDone,
  onAdded,
  directory,
  directoryError,
  directoryBusy,
  reloadDirectory,
}: {
  /** A step finished or the sheet closed: the list behind it is read again. */
  onDone: () => void;
  /** A custom provider was saved. */
  onAdded: (reply: CustomProviderCreated, sent: CustomProviderSent) => void;
  directory: ProviderMeta[];
  directoryError: string | null;
  directoryBusy: boolean;
  reloadDirectory: () => void;
}) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <button type="button" className="btn btn-secondary btn-sm btn-icon" aria-label="Add account" title="Add account" onClick={() => setOpen(true)}>
        <Glyph name="plus" size={16} />
      </button>
      {open && (
        <AddAccountSheet
          onClose={() => {
            setOpen(false);
            onDone();
          }}
          onAdded={onAdded}
          directory={directory}
          directoryError={directoryError}
          directoryBusy={directoryBusy}
          reloadDirectory={reloadDirectory}
        />
      )}
    </>
  );
}

/** The add-account sheet in steps: the providers the engine lists, then the
 *  chosen one's sign-in, then (for a custom provider) its form. A browser
 *  sign-in starts the moment its provider is picked and shows its code,
 *  large, with copy beside it; a key provider opens on the field. Leaving
 *  the step or the sheet at any point aborts a sign-in that is still
 *  running, one the engine is still starting included, and drops a key that
 *  was typed. */
function AddAccountSheet({
  onClose,
  onAdded,
  directory,
  directoryError,
  directoryBusy,
  reloadDirectory,
}: {
  onClose: () => void;
  onAdded: (reply: CustomProviderCreated, sent: CustomProviderSent) => void;
  directory: ProviderMeta[];
  directoryError: string | null;
  directoryBusy: boolean;
  reloadDirectory: () => void;
}) {
  const toast = useToast();
  const [provider, setProvider] = useState<string | null>(null);
  const [phase, setPhase] = useState<"idle" | "starting" | "waiting">("idle");
  const [key, setKey] = useState("");
  const [keyBusy, setKeyBusy] = useState(false);
  const [prompt, setPrompt] = useState<{ url: string; code: string } | null>(null);
  const [progress, setProgress] = useState("");
  const [failure, setFailure] = useState("");
  const [copied, setCopied] = useState(false);
  /** The custom-provider form is saving: the sheet stays put. */
  const [customBusy, setCustomBusy] = useState(false);
  /** Bumped when a step finished, so the sheet leaves through its own exit. */
  const [done, setDone] = useState(0);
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
        toast("ok", formatAuthCompletion(p.message, p.reauthenticated));
        setDone((n) => n + 1);
        return;
      }
      if (p.status === "expired") {
        finish(p.error || p.message || "The sign-in did not finish");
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
        // engine's side, so it is cancelled rather than left to time out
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
          () => finish("The sign-in window closed"),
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
    if (which !== CUSTOM_STEP && modeOf(which, directory) === "device") void start(which);
  };

  const back = async () => {
    await cancel();
    setCustomBusy(false);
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
      toast("ok", formatAuthCompletion(p.message, p.reauthenticated));
      setKey("");
      setDone((n) => n + 1);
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

  const mode: StepMode | null = provider ? (provider === CUSTOM_STEP ? "custom" : modeOf(provider, directory)) : null;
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
  if (mode === "custom") {
    footer = <CustomProviderSubmit busy={customBusy} />;
  } else if (mode === "key") {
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

  // The picker lists what the engine lists, in its order. Before the
  // directory has arrived (or when the engine is older and has none) the
  // built-ins stand in, each with the login kind the panel knows for it.
  const listed = directory.length > 0 ? directory : BUILTIN_PROVIDERS;

  return (
    <Sheet
      title={provider === CUSTOM_STEP ? "Custom provider" : "Add account"}
      onClose={onClose}
      closeRequest={done}
      dismissible={!customBusy && !keyBusy}
      action={
        provider
          ? { label: provider === CUSTOM_STEP ? "Back" : "Change", onClick: () => void back(), disabled: customBusy || keyBusy }
          : undefined
      }
      footer={footer}
    >
      {provider === CUSTOM_STEP ? (
        <div key={CUSTOM_STEP} className="step-in">
          <CustomProviderStep
            takenIds={directory.map((p) => p.id)}
            onAdded={(reply, sent) => {
              onAdded(reply, sent);
              setDone((n) => n + 1);
            }}
            onBusy={setCustomBusy}
          />
        </div>
      ) : provider ? (
        <div key={provider} ref={stepRef} tabIndex={-1} className="flex flex-col gap-4">
          <div className="row">
            <span className="w-4 flex-none flex">
              <Mark color={providerColor(provider)} />
            </span>
            <span className="row-main">
              <span className="row-title">{providerLabel(provider)}</span>
              {mode === "device" && <span className="row-sub">Browser sign-in</span>}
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
                phase === "waiting" && !prompt?.code ? (
                  <p className="text-footnote text-ink-2">
                    Open the link below to authorize this account in your browser
                  </p>
                ) : (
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
                )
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
          {listed.map((p) => {
            // a provider that is off in this configuration is listed (its
            // history stays) but has no way to start a login. It stays in
            // the focus order on purpose, so its state is heard, not skipped
            const off = p.login === "disabled";
            return (
              <button
                key={p.id}
                type="button"
                className={`row row-btn${off ? " cursor-not-allowed" : ""}`}
                aria-disabled={off || undefined}
                onClick={() => {
                  if (!off) pick(p.id);
                }}
              >
                <span className="w-4 flex-none flex">
                  <Mark color={providerColor(p.id)} />
                </span>
                <span className="row-main">
                  <span className="row-title">{p.label}</span>
                  <span className="row-sub">{loginLine(p)}</span>
                </span>
                {off ? (
                  <span className="w-4 flex-none" aria-hidden />
                ) : (
                  <span className="chev flex flex-none" aria-hidden>
                    <Glyph name="chevron" />
                  </span>
                )}
              </button>
            );
          })}
          <button type="button" className="row row-btn" onClick={() => pick(CUSTOM_STEP)}>
            <span className="w-4 flex-none flex">
              <Glyph name="plus" size={16} />
            </span>
            <span className="row-main">
              <span className="row-title">Custom provider…</span>
              <span className="row-sub">OpenAI-compatible API</span>
            </span>
            <span className="chev flex flex-none" aria-hidden>
              <Glyph name="chevron" />
            </span>
          </button>
          {directory.length === 0 &&
            (directoryBusy ? (
              <div aria-busy="true" aria-label="Reading the provider list">
                <Skeleton h={20} />
              </div>
            ) : (
              directoryError && (
                <div className="row row--top">
                  <span className="row-main">
                    <span className="row-sub block whitespace-normal">
                      Hangar did not list its providers. Showing built-ins; a custom one may be missing
                    </span>
                    <button type="button" className="btn btn-secondary btn-sm mt-2" onClick={reloadDirectory}>
                      Try again
                    </button>
                  </span>
                </div>
              )
            ))}
        </div>
      )}
    </Sheet>
  );
}

/** How a picked provider's account is added: the directory's answer, or the
 *  panel's own for a built-in when the directory has not arrived. A provider
 *  with no login cannot be picked; should one be, the engine refuses it. */
function modeOf(id: string, directory: ProviderMeta[]): StepMode {
  const login = directory.find((p) => p.id === id)?.login ?? providerLoginKind(id);
  return login === "disabled" ? "key" : login;
}

/* ---------- api keys ---------- */

function KeysSection(
  { res, reload, accounts }: { res: Resource<ApiKey[]>; reload: () => void; accounts: Resource<Account[]> },
) {
  // Scopes read as account labels; an id only shows for an account that
  // is no longer configured.
  const accountLabel = (id: string) => accounts.data?.find((a) => a.id === id)?.label;
  /** A key an environment owns lives with that environment; this list is
   *  every other key, plus an orphan whose environment is gone. */
  const clientKeys = (res.data ?? []).filter((k) => k.environment === undefined);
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
      toast("err", "Give the key a name");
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
      <p className="sec-intro">
        Machine keys live under Environments; other keys live here
      </p>
      {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
      {res.data === null ? (
        !res.error && <Skeleton h={140} />
      ) : (
        <div className="card">
          {creating && (
            <div className="row">
              <input
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="Key name"
                disabled={busy}
                className="field w-64 max-w-full"
                aria-label="Key name"
                onKeyDown={(e) => {
                  if (e.key === "Enter" && !busy) void create();
                }}
              />
              <button className="btn btn-primary" onClick={() => void create()} disabled={busy}>
                {busy ? "Creating…" : "Create"}
              </button>
            </div>
          )}
          {clientKeys.length === 0
            ? !creating && <Empty note="No keys yet" />
            : clientKeys.map((k) => (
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
                      {k.last_used ? (
                        <>
                          {" · last used "}
                          <Stamp iso={k.last_used} fallback="never" />
                        </>
                      ) : (
                        " · never used"
                      )}
                    </span>
                    {k.name.startsWith("env-") && (
                      <span className="row-sub text-warn">No environment owns this key</span>
                    )}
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
          <div className="flex flex-col gap-2">
            {detail.name.startsWith("env-") && (
              <p className="text-footnote text-warn">
                No environment owns this key. Reconnect the machine or revoke it
              </p>
            )}
            <div className="list">
              <div className="row">
                <span className="row-sub flex-1">Key</span>
                <span className="mono text-footnote text-ink min-w-0 text-right break-all" title={`sha256:${detail.key_hash}`}>
                  {detail.key_hash ? `${detail.key_hash.slice(0, 10)}…${detail.key_hash.slice(-4)}` : "—"}
                </span>
              </div>
              <div className="row">
                <span className="row-sub flex-1">Scope</span>
                <span className="text-footnote text-ink text-right min-w-0" title={scopeText(detail, accountLabel)}>
                  {scopeText(detail, accountLabel)}
                </span>
              </div>
              <div className="row">
                <span className="row-sub flex-1">Requests, last 7 days</span>
                <span className="text-footnote text-ink tnum">{fmtInt(reqCounts.get(detail.name) ?? 0)}</span>
              </div>
              <div className="row">
                <span className="row-sub flex-1">Last used</span>
                <span className="text-footnote text-ink">
                  <Stamp iso={detail.last_used} fallback="Never" />
                </span>
              </div>
              {detail.created && (
                <div className="row">
                  <span className="row-sub flex-1">Created</span>
                  <span className="text-footnote text-ink">
                    <Stamp iso={detail.created} fallback="" />
                  </span>
                </div>
              )}
            </div>
          </div>
        </Sheet>
      )}

      {overwrite && (
        <ConfirmSheet
          title="Create another key?"
          message={
            minted
              ? `Replaces ${displayKeyName(minted.name)} on screen`
              : "Replaces the key on screen"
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
          title="New API key"
          sub="Shown once for 2 minutes"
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
          message="Requests using it start failing. This cannot be undone"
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

/** A machine's client version as it reports it: "v" only before a number,
 *  because clients send strings like "codex-driver" too. */
function versionText(v: string | undefined): string {
  if (!v) return "unknown";
  return /^\d/.test(v) ? `v${v}` : v;
}

function EnvironmentsSection({
  res,
  onRemoved,
  reloadKeys,
}: {
  res: Resource<Environment[]>;
  onRemoved: () => void;
  /** A re-pair or a key toggle changes the key list too. */
  reloadKeys: () => void;
}) {
  const toast = useToast();
  const [busyId, setBusyId] = useState<number | null>(null);
  const [keyBusy, setKeyBusy] = useState(false);
  const [confirm, setConfirm] = useState<Environment | null>(null);
  const [detail, setDetail] = useState<Environment | null>(null);
  const [connect, setConnect] = useState<{ lock?: string } | null>(null);

  /** Resolves false when the environment stayed (the toast has said why), so
   *  the confirm that asked stays open. */
  const remove = async (env: Environment): Promise<boolean> => {
    setBusyId(env.id);
    try {
      const reply = (await api.deleteEnvironment(env.id)) as { key_revoked?: boolean } | undefined;
      toast("ok", reply?.key_revoked ? "Environment removed, its key revoked" : "Environment removed");
      // The detail sheet described the row that just went away; leaving it
      // open would offer Re-pair and Remove for a machine that is gone.
      setDetail(null);
      onRemoved();
      return true;
    } catch (e) {
      toast("err", errText(e, "Could not remove the environment"));
      return false;
    } finally {
      setBusyId(null);
    }
  };

  /** Turns the machine's own key off (or back on). The sheet shows the new
   *  state at once and the list's dot follows the reloaded environment. */
  const toggleKey = async (env: Environment) => {
    const next = !env.key_disabled;
    setKeyBusy(true);
    try {
      await api.setKeyDisabled(env.key_name, next);
      setDetail((d) => (d && d.id === env.id ? { ...d, key_disabled: next } : d));
      toast("ok", next ? "Key disabled" : "Key enabled");
      reloadKeys();
      void res.load();
    } catch (e) {
      toast("err", errText(e, "Could not change the key"));
    } finally {
      setKeyBusy(false);
    }
  };

  /** A re-pair is minted for the environment whose row opened it, so its name
   *  is fixed; a fresh connect takes any name. */
  const lockName = connect?.lock;

  return (
    <>
      <SectionHead
        title="Environments"
        action={
          <button className="btn btn-secondary btn-sm" onClick={() => setConnect({})}>
            <Glyph name="plus" />
            Connect machine
          </button>
        }
      />
      {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
      {res.data === null ? (
        !res.error && <Skeleton h={100} />
      ) : res.data.length === 0 ? (
        <div className="card">
          <Empty note="No environments yet" />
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
                <span className="row-sub">{e.platform} · {versionText(e.client_version)}</span>
                {/* a machine's total is every request it ever made, not a
                    day's: the period is its own */}
                <span className="row-sub tnum">{count(e.requests, "request")} in total</span>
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
          sub={detail.key_disabled ? "Key disabled" : "Enrolled"}
          onClose={() => setDetail(null)}
          closeLabel="Done"
          label={`Environment ${displayEnvironmentName(detail.name)}`}
          footer={
            <button
              type="button"
              className="btn btn-quiet-danger btn-full"
              disabled={keyBusy || busyId !== null}
              onClick={() => setConfirm(detail)}
            >
              Remove
            </button>
          }
        >
          <div className="list">
            <div className="row">
              <span className="row-sub flex-1">Key</span>
              <span className="mono text-footnote text-ink min-w-0 text-right break-all">{detail.key_name}</span>
            </div>
            <div className="row">
              <span className="row-sub flex-1">Platform</span>
              <span className="text-footnote text-ink">{detail.platform} · {versionText(detail.client_version)}</span>
            </div>
            <div className="row">
              <span className="row-sub flex-1">Requests, all time</span>
              <span className="text-footnote text-ink tnum">{fmtInt(detail.requests)}</span>
            </div>
            <div className="row">
              <span className="row-sub flex-1">Last request</span>
              <span className="text-footnote text-ink">
                <Stamp iso={detail.last_request_at} fallback="No requests yet" />
              </span>
            </div>
            <div className="row">
              <span className="row-sub flex-1">Enrolled</span>
              <span className="text-footnote text-ink">
                <Stamp iso={detail.created_at} fallback="" />
              </span>
            </div>
            <div className="setting">
              <div className="setting-head">
                <span className="row-title">Key enabled</span>
                <div className="setting-ctrl">
                  <Switch
                    label={`Enable key for ${displayEnvironmentName(detail.name)}`}
                    checked={!detail.key_disabled}
                    disabled={keyBusy || busyId !== null}
                    onChange={() => void toggleKey(detail)}
                  />
                </div>
              </div>
            </div>
            <button
              type="button"
              className="row row-btn"
              disabled={keyBusy || busyId !== null}
              onClick={() => {
                // one sheet at a time: the connect sheet is the whole re-pair
                // flow, and two stacked sheets read as two live screens
                setDetail(null);
                setConnect({ lock: detail.name });
              }}
            >
              <span className="row-main">
                <span className="row-title">Re-pair</span>
                <span className="row-sub">New key for this machine</span>
              </span>
              <span className="chev flex flex-none" aria-hidden>
                <Glyph name="chevron" />
              </span>
            </button>
          </div>
        </Sheet>
      )}

      {connect && (
        <ConnectMachineSheet lockName={lockName} existing={(res.data ?? []).map((e) => e.name)} onClose={() => setConnect(null)} />
      )}

      {confirm && (
        <ConfirmSheet
          title={`Remove ${displayEnvironmentName(confirm.name)}?`}
          message="Its key is revoked and the machine can no longer connect"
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

/** A machine name as enroll will store it: lowercase slug, a-z 0-9 and
 *  dashes, the engine's own sanitize rule. */
function envSlug(raw: string): string {
  return raw
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 40)
    .replace(/-+$/g, "");
}

/** The connect flow: a name, a token, and the one command to run on the
 *  machine. A re-pair locks the name (the machine already has it) and says
 *  the old key stops working. */
function ConnectMachineSheet({
  lockName,
  existing,
  onClose,
}: {
  lockName?: string;
  /** Names already connected: a fresh connect reuses one on purpose. */
  existing: string[];
  onClose: () => void;
}) {
  const toast = useToast();
  const [name, setName] = useState(lockName ?? "");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [minted, setMinted] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);
  const copyTimer = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    return () => {
      if (copyTimer.current) clearTimeout(copyTimer.current);
    };
  }, []);

  const slug = envSlug(lockName ?? name);
  const wantsSlugNote = Boolean(!lockName && slug && slug !== name.trim().toLowerCase());
  // A machine that already has a config needs FORCE=1 to replace it: the
  // re-pair case, and a fresh connect onto a name that is already enrolled
  // (the sheet has just warned that the old key stops working).
  const replaces = Boolean(lockName) || (Boolean(slug) && existing.includes(slug));
  const force = replaces;
  // Re-pair is its own action, so the sheet says so; a fresh connect keeps
  // the generic title.
  const sheetTitle = lockName ? `Re-pair ${displayEnvironmentName(lockName)}` : "Connect machine";
  const origin = window.location.origin;
  const command = minted
    ? `curl -fsSL ${origin}/connect.sh | HANGAR_URL=${origin} HANGAR_ENROLL_TOKEN=${minted}${force ? " FORCE=1" : ""} sh`
    : "";

  const create = async () => {
    if (!slug || busy) return;
    setBusy(true);
    setError(null);
    try {
      const reply = await api.mintEnrollToken(slug);
      setMinted(reply.token);
    } catch (e) {
      setError(errText(e, "Could not create the token"));
    } finally {
      setBusy(false);
    }
  };

  const copy = async () => {
    if (!command) return;
    try {
      await navigator.clipboard.writeText(command);
      setCopied(true);
      if (copyTimer.current) clearTimeout(copyTimer.current);
      copyTimer.current = setTimeout(() => setCopied(false), 1500);
    } catch {
      toast("err", "Clipboard blocked. Select the command and copy it by hand");
    }
  };

  if (minted) {
    return (
      <Sheet
        title={sheetTitle}
        sub={lockName ? undefined : slug}
        onClose={onClose}
        closeLabel="Done"
        label={sheetTitle}
      >
        <div className="stack">
          <div>
            <p className="text-footnote text-ink-2">Enroll token</p>
            <code className="code">{minted}</code>
          </div>
          <div>
            <p className="text-footnote text-ink-2">Run on the machine</p>
            <code className="command">{command}</code>
          </div>
          <button type="button" className="btn btn-secondary btn-full" onClick={() => void copy()}>
            <Glyph name={copied ? "check" : "copy"} />
            {copied ? "Copied" : "Copy command"}
          </button>
          <p className="text-footnote text-ink-3">Shown once. Valid for 30 minutes</p>
        </div>
      </Sheet>
    );
  }

  return (
    <Sheet
      title={sheetTitle}
      onClose={onClose}
      label={sheetTitle}
      dismissible={!busy}
      footer={
        <button
          type="button"
          className="btn btn-primary btn-full"
          onClick={() => void create()}
          disabled={!slug || busy}
        >
          {busy ? (replaces ? "Issuing…" : "Creating…") : replaces ? "Issue new key" : "Create token"}
        </button>
      }
    >
      <div className="flex flex-col gap-2">
        {lockName && (
          <div className="row">
            <span className="row-sub flex-1">Machine</span>
            <span className="text-footnote text-ink">{lockName}</span>
          </div>
        )}
        {replaces && (
          <p className="text-footnote text-warn">
            Issuing a new key disables the current one
          </p>
        )}
        {!lockName && (
          <>
            <input
              autoFocus
              value={name}
              onChange={(e) => {
                setName(e.target.value);
                if (error) setError(null);
              }}
              placeholder="Machine name"
              aria-label="Machine name"
              autoComplete="off"
              spellCheck={false}
              maxLength={40}
              disabled={busy}
              onKeyDown={(e) => {
                if (e.key === "Enter") void create();
              }}
              className={`field w-full${error ? " field--bad" : ""}`}
            />
            <p className="text-footnote text-ink-3">
              {wantsSlugNote ? `Enrolls as ${slug}. ` : ""}Lowercase letters, digits and dashes
            </p>
          </>
        )}
        {error && (
          <p className="text-footnote text-bad-ink" role="alert" tabIndex={-1}>
            {error}
          </p>
        )}
      </div>
    </Sheet>
  );
}

/* ---------- models ---------- */

const NO_MODELS: ModelInfo[] = [];
const NO_IDS: string[] = [];

function ModelsSection({ res, directory }: { res: Resource<ModelsReply>; /** Read only to re-render when the engine renames a provider. */ directory: ProviderMeta[] }) {
  void directory;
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
  const hiddenCount = catalog.length - visibleCount;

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
            note="No models listed. Provider catalogs returned nothing"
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
          {/* what is hidden and what it costs, said only while something is:
              a fully enabled catalog has nothing to explain */}
          {(hiddenCount > 0 || unknownHidden.length > 0) && (
            <div className="row row--top">
              <span className="row-main">
                <span className="row-sub block whitespace-normal">
                  {hiddenCount > 0 &&
                    `${fmtInt(hiddenCount)} ${hiddenCount === 1 ? "model" : "models"} hidden; ${hiddenCount === 1 ? "it errors" : "they error"} if requested`}
                  {hiddenCount > 0 && unknownHidden.length > 0 && " · "}
                  {unknownHidden.length > 0 && `${fmtInt(unknownHidden.length)} enabled ${unknownHidden.length === 1 ? "ID" : "IDs"} not in any catalog`}
                </span>
                {unknownHidden.length > 0 && (
                  <span className="block mt-3">
                    {unknownHidden.map((id) => (
                      <span key={id} className="flex items-center justify-between gap-4 py-1">
                        <span className="mono text-footnote text-ink-2 min-w-0 break-all">{id}</span>
                        <button className="btn btn-secondary btn-sm shrink-0" onClick={() => void unhide(id)} disabled={saving}>
                          Show
                        </button>
                      </span>
                    ))}
                  </span>
                )}
              </span>
            </div>
          )}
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
                  <div className="flex items-center gap-2 min-h-8 text-footnote text-ink-3">
                    <Mark color={providerColor(prov)} />
                    {providerLabel(prov)}
                  </div>
                  <div>
                    {list.map((m) => (
                      <label key={qualified(m)} className="row cursor-pointer">
                        <span className="row-main">
                          <span className="mono text-footnote text-ink break-all block" title={qualified(m)}>{qualified(m)}</span>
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
          title="Discard changes?"
          message={`${draft.size} unsaved ${draft.size === 1 ? "change" : "changes"}`}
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

function RoutingSection({
  res,
  accounts,
  reloadAccounts,
  directory,
}: {
  res: Resource<Routing>;
  /** The pool's accounts, for the fill order sheet. */
  accounts: Resource<Account[]>;
  reloadAccounts: () => void;
  /** Read only to re-render when the engine renames a provider. */
  directory: ProviderMeta[];
}) {
  void directory;
  const toast = useToast();
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<string | null>(null);
  const [cooldownEdit, setCooldownEdit] = useState<string | null>(null);
  const [orderOpen, setOrderOpen] = useState(false);

  const routing = res.data;
  const accountList = accounts.data ?? [];
  // The engine's own spelling ("5m0s", "1h") is what goes back on save; a
  // field nobody touched is never re-serialized. The local override only
  // exists while the operator is typing.
  const cooldown = cooldownEdit ?? routing?.failover.cooldown ?? "";

  /** Saves a fill-first order: every account id, flattened group by group,
   *  as the sheet shows it. Resolves false when the engine refused it, so
   *  the sheet puts the engine's order back.
   *
   *  The base is the engine's saved routing, not the local draft: editing the
   *  strategy or a switch and then moving an account must not save those
   *  edits behind the operator's back. Only the order goes out, and the draft
   *  stays on screen for the next Save. */
  const saveOrder = async (ids: string[]): Promise<boolean> => {
    try {
      const engine = await api.routing();
      const reply = await api.updateRouting({ ...engine, account_order: ids });
      res.set({ ...(res.data ?? reply), account_order: reply.account_order ?? ids });
      reloadAccounts();
      toast("ok", "Order saved");
      return true;
    } catch (e) {
      toast("err", errText(e, "Could not save the order"));
      return false;
    }
  };

  const save = async () => {
    if (!routing) return;
    if (!isDuration(cooldown)) {
      setSaveError("Add a unit to the cooldown (5m, 90s or 1h)");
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
      // A refused save (409: routing changed since it was loaded) means this
      // form's base is stale: refresh it so the next save carries the live rev.
      void res.load();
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
        {/* each strategy names what it does in its own option */}
        <Setting
          title="Strategy"
          control={
            <>
              <MenuButton
                ariaLabel="Strategy"
                align="right"
                items={[
                  { value: "fill-first", label: "Fill one account first" },
                  { value: "round-robin", label: "Rotate accounts" },
                ]}
                value={routing.strategy}
                onChange={(v) => res.set({ ...routing, strategy: v })}
              />
              {/* the order only means something while one account fills
                  first, and only with more than one to order */}
              {routing.strategy === "fill-first" && accountList.length >= 2 && (
                <button
                  type="button"
                  className="btn btn-secondary btn-sm btn-icon"
                  aria-label="Change fill order"
                  title="Change fill order"
                  onClick={() => setOrderOpen(true)}
                >
                  <Glyph name="grip" size={16} />
                </button>
              )}
            </>
          }
        />
        <Setting
          title="One account per session"
          control={
            <Switch
              label="One account per session"
              checked={routing.session_affinity}
              onChange={(v) => res.set({ ...routing, session_affinity: v })}
            />
          }
        />
        <Setting
          title="Failover attempts"
          sub="Per request before returning an error"
          control={
            <NumField
              value={routing.failover.max_attempts}
              min={1}
              onChange={(v) => res.set({ ...routing, failover: { ...routing.failover, max_attempts: v } })}
            />
          }
        />
        <Setting
          title="Retry short rate limits"
          sub="On a 429"
          control={
            <Switch
              label="Retry short rate limits"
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
          }
        />
        <Setting
          title="Report the earliest reset"
          sub="On a usage limit"
          control={
            <Switch
              label="Report the earliest reset"
              checked={routing.earliest_limit_reset ?? true}
              onChange={(v) => res.set({ ...routing, earliest_limit_reset: v })}
            />
          }
        />
        <Setting
          title="Cooldown"
          htmlFor="fo-cooldown"
          sub={
            isDuration(cooldown)
              ? "Skip accounts after quota or sign-in errors"
              : "Use a duration such as 5m, 90s or 1h"
          }
          control={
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
          }
        />
      </div>

      {orderOpen && (
        <FillOrderSheet
          accounts={accountList}
          engineOrder={routing.account_order ?? []}
          onSave={saveOrder}
          onClose={() => setOrderOpen(false)}
        />
      )}
    </>
  );
}

/* ---------- fill order ---------- */

interface AccountGroup {
  provider: string;
  accounts: Account[];
}

/** The accounts by provider: the ones the engine order names first, in that
 *  order, then the rest by name. Group order is the order providers first
 *  appear in the accounts list. */
function groupAccounts(accounts: Account[], order: string[]): AccountGroup[] {
  const rank = new Map<string, number>();
  order.forEach((id, i) => rank.set(id, i));
  const groups: AccountGroup[] = [];
  const byProvider = new Map<string, AccountGroup>();
  for (const a of accounts) {
    let g = byProvider.get(a.provider);
    if (!g) {
      g = { provider: a.provider, accounts: [] };
      byProvider.set(a.provider, g);
      groups.push(g);
    }
    g.accounts.push(a);
  }
  const nameOf = (a: Account) => displayAccountName(a.label, a.provider);
  for (const g of groups) {
    g.accounts.sort((a, b) => {
      const ra = rank.get(a.id);
      const rb = rank.get(b.id);
      if (ra !== undefined && rb !== undefined) return ra - rb;
      if (ra !== undefined) return -1;
      if (rb !== undefined) return 1;
      return nameOf(a).localeCompare(nameOf(b));
    });
  }
  return groups;
}

/** The fill order sheet: every provider's accounts, draggable within their
 *  own group. A drop saves the whole flattened order; a refusal puts the
 *  engine's order back. */
function FillOrderSheet({
  accounts,
  engineOrder,
  onSave,
  onClose,
}: {
  accounts: Account[];
  engineOrder: string[];
  /** Resolves false when the engine refused the order. */
  onSave: (ids: string[]) => Promise<boolean>;
  onClose: () => void;
}) {
  const [groups, setGroups] = useState<AccountGroup[]>(() => groupAccounts(accounts, engineOrder));
  // What the next save must send. State alone lags a render, and a second
  // arrow key can land before the first save comes back, so the ref is the
  // source of truth and saves run one at a time: the last one sent wins and
  // matches what is on screen.
  const groupsRef = useRef(groups);
  const runningRef = useRef(false);
  const againRef = useRef(false);

  const commit = async (next: AccountGroup[]) => {
    groupsRef.current = next;
    setGroups(next);
    if (runningRef.current) {
      againRef.current = true;
      return;
    }
    runningRef.current = true;
    let ok = true;
    try {
      do {
        againRef.current = false;
        ok = await onSave(groupsRef.current.flatMap((g) => g.accounts.map((a) => a.id)));
      } while (ok && againRef.current);
    } finally {
      runningRef.current = false;
    }
    if (!ok) {
      const restored = groupAccounts(accounts, engineOrder);
      groupsRef.current = restored;
      setGroups(restored);
    }
  };

  const moveIn = (provider: string, from: number, to: number) => {
    const next = groupsRef.current.map((g) => {
      if (g.provider !== provider) return g;
      const list = g.accounts.slice();
      const [moved] = list.splice(from, 1);
      list.splice(to, 0, moved);
      return { provider: g.provider, accounts: list };
    });
    void commit(next);
  };

  return (
    <Sheet title="Fill order" onClose={onClose} closeLabel="Done" label="Fill order">
      <div className="stack">
        <p className="text-footnote text-ink-3">Each move saves</p>
        {groups.map((g) => {
          if (g.accounts.length === 1) {
            // nothing to order here: one provider, one line, no caption
            // repeating the row under it
            return (
              <div key={g.provider} className="order-single">
                <span>{providerLabel(g.provider)}</span>
                <span className="order-single-count">1 account</span>
              </div>
            );
          }
          return (
            <FillOrderGroup
              key={g.provider}
              provider={g.provider}
              accounts={g.accounts}
              onMove={(from, to) => moveIn(g.provider, from, to)}
            />
          );
        })}
      </div>
    </Sheet>
  );
}

/** One provider's accounts in the fill order sheet, dragged among themselves. */
function FillOrderGroup({
  provider,
  accounts,
  onMove,
}: {
  provider: string;
  accounts: Account[];
  onMove: (from: number, to: number) => void;
}) {
  const listRef = useRef<HTMLDivElement>(null);
  const [drag, setDrag] = useState<{ from: number; to: number; dy: number; startY: number; h: number } | null>(null);
  const rowRects = useRef<{ top: number; height: number }[]>([]);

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
    if (to !== from) onMove(from, to);
  };
  /** Where a resting row sits while another one is dragged: in its place,
   *  or stepped aside for the dragged row's slot. */
  const restShift = (i: number): string | undefined => {
    if (!drag || drag.to === drag.from || i === drag.from) return undefined;
    if (drag.from < drag.to && i > drag.from && i <= drag.to) return `translateY(-${drag.h}px)`;
    if (drag.from > drag.to && i >= drag.to && i < drag.from) return `translateY(${drag.h}px)`;
    return undefined;
  };

  return (
    <div>
      <div className="order-group">{providerLabel(provider)}</div>
      <div className="list" ref={listRef}>
        {accounts.map((a, i) => {
          const name = displayAccountName(a.label, a.provider);
          const dragging = drag !== null && drag.from === i;
          const orderable = accounts.length > 1;
          return (
            <div
              key={a.id}
              data-row-id={a.id}
              className={`row row-account${dragging ? " row--dragging" : ""}`}
              style={{ transform: dragging ? `translateY(${drag.dy}px)` : restShift(i) }}
            >
              {orderable ? (
                <button
                  type="button"
                  className="drag-handle"
                  aria-label={`Reorder ${name}`}
                  onPointerDown={(e) => onHandleDown(e, i)}
                  onPointerMove={onHandleMove}
                  onPointerUp={onHandleUp}
                  onPointerCancel={onHandleUp}
                  onKeyDown={(e) => {
                    if (e.key === "ArrowUp" && i > 0) {
                      e.preventDefault();
                      onMove(i, i - 1);
                    } else if (e.key === "ArrowDown" && i < accounts.length - 1) {
                      e.preventDefault();
                      onMove(i, i + 1);
                    }
                  }}
                >
                  <Glyph name="grip" strokeWidth={2.5} />
                </button>
              ) : (
                // no handle here, but the name keeps the same column
                <span className="drag-space" aria-hidden />
              )}
              <span className="row-main">
                <span className="row-title">{name}</span>
              </span>
              {orderable && i === 0 && <span className="fill-first-mark">First</span>}
            </div>
          );
        })}
      </div>
    </div>
  );
}

/** A setting as one block: its name and its control on one row (the control
 *  at the right edge), what it does under the name. */
function Setting({
  title,
  sub,
  htmlFor,
  control,
}: {
  title: string;
  /** Only where the name alone leaves a reading open, and then as short as it can be. */
  sub?: string;
  /** The id of the setting's own input, so its name is that input's label. */
  htmlFor?: string;
  control: ReactNode;
}) {
  return (
    <div className="setting">
      <div className="setting-head">
        {htmlFor ? (
          <label className="row-title" htmlFor={htmlFor}>
            {title}
          </label>
        ) : (
          <span className="row-title">{title}</span>
        )}
        <div className="setting-ctrl">{control}</div>
      </div>
      {sub && <p className="setting-desc">{sub}</p>}
    </div>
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
      className="field w-20 text-right"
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
            // gateway mode can put any sign-in in front, so the row says the
            // mode and not a product's name
            ["Sign-in", settings.auth.auth_mode === "gateway" ? "Gateway" : "Password"],
            ["Address", `${settings.bind.host}:${settings.bind.port}`],
            ...(version !== "" ? [["Version", version] as [string, string]] : []),
            ...(uptime !== null ? [["Uptime", fmtUptime(uptime)] as [string, string]] : []),
          ].map(([label, value]) => (
            <div key={label} className="row">
              <span className="row-sub flex-1">{label}</span>
              <span className="text-footnote text-ink tnum min-w-0 text-right" title={value}>
                {value}
              </span>
            </div>
          ))}
          {settings.first_run && (
            <p className="list-foot list-foot--line text-warn">No config.yaml. Using defaults</p>
          )}
        </div>
      )}
    </>
  );
}

/* ---------- the release check ---------- */

/**
 * The switch for updates.check, under the panel that names the version: the
 * one place the check is configured from the panel, with one line saying
 * how its last read went. The strip above the views says when a release is
 * available; this says only whether the asking is on.
 */
function UpdateCheck() {
  const toast = useToast();
  // the shell's own read of the status: the strip and this line never disagree
  const status = useUpdateStatus();
  const [busy, setBusy] = useState(false);
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 60_000);
    return () => window.clearInterval(timer);
  }, []);

  const flip = async (on: boolean) => {
    setBusy(true);
    try {
      await api.setUpdateCheck(on);
    } catch (e) {
      toast("err", e instanceof ApiError ? e.message : "Could not change the update check");
    } finally {
      setBusy(false);
    }
    // the shell reads the engine's answer; the strip follows it
    refreshUpdateStatus();
  };

  const line = checkLine(status, now);
  return (
    <div className="card update-check">
      <div className="setting">
        <div className="setting-head">
          <span className="row-title">Check for updates</span>
          <div className="setting-ctrl">
            <Switch checked={status?.check_enabled ?? true} onChange={(on) => void flip(on)} disabled={busy || status === null} label="Check for updates" />
          </div>
        </div>
        <p className={`setting-desc${line.warn ? " text-warn" : ""}`} role="status">
          {line.text}
        </p>
        <p className="setting-desc">Asks GitHub whether a newer release exists. Nothing about this install goes with it.</p>
      </div>
    </div>
  );
}

/* ---------- raw config ---------- */

function ConfigSection({ res, onSaved }: { res: Resource<Settings>; onSaved: () => void }) {
  const toast = useToast();
  const [draft, setDraft] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<{ text: string; restart: boolean } | null>(null);

  const loaded = res.data?.config_yaml ?? "";
  // A save writes the normalized reply back into draft; until then the
  // textarea follows the loaded document without an effect.
  const text = draft ?? loaded;

  const save = async () => {
    if (!text.trim()) {
      setError("Config is empty. Save skipped");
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
        setNotice({ text: "Saved and applied", restart: false });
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
      setError(e instanceof ApiError && e.status === 409 && e.message.startsWith("config.yaml changed since it was loaded")
        ? "config.yaml changed since it was loaded. Reapply edits to the live file"
        : errText(e, "Could not save the config"));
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
          {/* The engine sends this file with its credentials already replaced
              by masks, so it is readable the moment it arrives: there is
              nothing to reveal and no reveal control. */}
          <textarea
            aria-label="config.yaml"
            spellCheck={false}
            value={text}
            onFocus={() => {
              // the moment editing begins: take the live file, unless a
              // draft is already in progress (its rev must stay its own)
              if (draft === null) void res.load();
            }}
            onChange={(e) => {
              setDraft(e.target.value);
              setNotice(null);
            }}
            className="config-field w-full"
            style={{ minHeight: 320, resize: "vertical", whiteSpace: "pre", overflowX: "auto" }}
          />
          <p className="text-caption text-ink-3 mt-3">
            Saving preserves masked credentials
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

/** A past instant in a person's words, as a <time> that also carries the
 *  exact value. The fallback stands in when there is none. */
function Stamp({ iso, fallback }: { iso?: string; fallback: string }) {
  const text = humanDate(iso);
  if (!text || !iso) return <span>{fallback}</span>;
  return (
    <time dateTime={iso} title={new Date(iso).toLocaleString()}>
      {text}
    </time>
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

const MemoAccountsSection = memo(AccountsSection);
const MemoKeysSection = memo(KeysSection);
const MemoModelsSection = memo(ModelsSection);
const MemoRoutingSection = memo(RoutingSection);
const MemoAccessSection = memo(AccessSection);
const MemoUpdateCheck = memo(UpdateCheck);
const MemoConfigSection = memo(ConfigSection);
const MemoEnvironmentsSection = memo(EnvironmentsSection);

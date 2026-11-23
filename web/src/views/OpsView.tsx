import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { api } from "../api/client";
import type { Account, ApiKey, Environment, ModelInfo, ModelsReply, Routing, Settings, UsageWindow } from "../api/types";
import { fmtCompact, fmtInt, fmtStamp, shortDuration } from "../lib/format";
import { providerColor, providerLabel } from "../lib/palette";
import { displayAccountName, displayAccountScope, displayEnvironmentName, displayKeyName } from "../lib/identity";
import { ConfirmSheet, Empty, Glyph, MenuButton, SearchField, Sheet, Skeleton, Switch, statusColor } from "../components/ui";
import { FROST24 } from "../charts/theme";
import { useToast } from "../components/Toast";

/**
 * Settings — accounts, API keys, models, routing, access and environments in
 * one page. Every section owns its load state, so a single failing endpoint
 * says "broken" instead of pretending the fleet is empty.
 */
export default function OpsView() {
  const [uptime, setUptime] = useState<number | null>(null);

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

  const poll = useCallback(() => {
    void loadAccounts();
    void loadKeys();
    void loadEnvs();
  }, [loadAccounts, loadKeys, loadEnvs]);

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

  // No navigation header: the page is the sections, in reading order.
  return (
    <div className="rise mx-auto w-full max-w-[880px] px-4 md:px-8 pt-[max(10px,env(safe-area-inset-top,0px))] md:pt-5 pb-[calc(112px+env(safe-area-inset-bottom,0px))] md:pb-14">
      <h1 className="large-title mb-4">Settings</h1>
      <div className="min-w-0 space-y-6">
        <div id="sec-accounts" className="card-in">
          <AccountsSection res={accounts} reload={loadAccounts} />
        </div>
        <div id="sec-keys" className="card-in" style={{ animationDelay: "40ms" }}>
          <KeysSection res={keys} reload={loadKeys} accounts={accounts} />
        </div>
        <div id="sec-models" className="card-in" style={{ animationDelay: "80ms" }}>
          <ModelsSection res={models} />
        </div>
        <div id="sec-routing" className="card-in" style={{ animationDelay: "120ms" }}>
          <RoutingSection res={routing} />
        </div>
        <div id="sec-access" className="card-in" style={{ animationDelay: "160ms" }}>
          <AccessSection res={settings} version={status.data?.version ?? ""} uptime={uptime} />
        </div>
        <div id="sec-environments" className="card-in" style={{ animationDelay: "200ms" }}>
          <EnvironmentsSection
            res={envs}
            onRemoved={() => {
              void loadEnvs();
              void loadKeys(); // the machine's consumer key went with it
            }}
          />
        </div>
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

/* ---------- accounts ---------- */

function AccountsSection({ res, reload }: { res: Resource<Account[]>; reload: () => void }) {
  const toast = useToast();
  const [busyId, setBusyId] = useState<string | null>(null);
  const [confirm, setConfirm] = useState<Account | null>(null);
  const [detail, setDetail] = useState<Account | null>(null);

  const act = async (id: string, done: string, fn: () => Promise<unknown>) => {
    setBusyId(id);
    try {
      await fn();
      toast("ok", done);
      reload();
    } catch (e) {
      toast("err", errText(e, "That did not go through"));
    } finally {
      setBusyId(null);
    }
  };

  return (
    <section>
      <h2 className="sec-h">Accounts</h2>
      {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
      {res.data === null ? (
        !res.error && <Skeleton h={140} />
      ) : res.data.length === 0 ? (
        <div className="card"><Empty note="No accounts yet — sign in below to add one" /></div>
      ) : (
        <div className="card">
          {res.data.map((a) => {
            const tok24 = fmtCompact((a.tokens_in_24h ?? 0) + (a.tokens_out_24h ?? 0));
            const name = displayAccountName(a.label, a.provider);
            return (
              <button
                key={a.id}
                type="button"
                className="row w-full text-left"
                onClick={() => setDetail(a)}
                aria-label={`Account ${name}`}
              >
                <span className="w-4 flex-none flex">
                  <i className="dot" style={{ background: statusColor(a.state) }} title={a.state} />
                </span>
                <span className="min-w-0 flex-1">
                  <span className="block text-callout text-label truncate" title={name}>{name}</span>
                  <span className="block text-caption text-label2 truncate mt-0.5 tnum">
                    {providerLabel(a.provider)}
                    {a.plan ? ` · ${a.plan}` : ""} · {fmtInt(a.requests_24h ?? 0)} req · {tok24} tok
                  </span>
                </span>
                <span className="text-label2 flex flex-none" aria-hidden>
                  <Glyph name="chevron" size={14} strokeWidth={2.2} />
                </span>
              </button>
            );
          })}
          <AddAccount onDone={reload} />
        </div>
      )}

      {detail && (
        <Sheet
          title={displayAccountName(detail.label, detail.provider)}
          sub={detail.state}
          onClose={() => setDetail(null)}
          label={`Account ${displayAccountName(detail.label, detail.provider)}`}
          footer={
            <>
              <button
                type="button"
                className="btn btn-secondary btn-full md:!w-44"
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
                className="btn btn-quiet-danger btn-full md:!w-44"
                disabled={busyId !== null}
                onClick={() => setConfirm(detail)}
              >
                Remove
              </button>
            </>
          }
        >
          <div className="card mt-1">
            <div className="row !py-3">
              <span className="text-callout text-label2">Provider</span>
              <span className="ml-auto text-footnote text-label">{providerLabel(detail.provider)}</span>
            </div>
            {detail.plan && (
              <div className="row !py-3">
                <span className="text-callout text-label2">Plan</span>
                <span className="ml-auto text-footnote text-label">{detail.plan}</span>
              </div>
            )}
            <div className="row !py-3">
              <span className="text-callout text-label2">Requests · 24h</span>
              <span className="ml-auto text-footnote text-label tnum">{fmtInt(detail.requests_24h ?? 0)}</span>
            </div>
            <div className="row !py-3">
              <span className="text-callout text-label2">Tokens · 24h</span>
              <span className="ml-auto text-footnote text-label tnum">
                {fmtCompact((detail.tokens_in_24h ?? 0) + (detail.tokens_out_24h ?? 0))}
              </span>
            </div>
            {Boolean(detail.limits?.windows?.length || detail.limits?.primary || detail.limits?.secondary) && (
              <div className="row !block !py-3.5">
                <span className="block text-callout text-label2 mb-2.5">Quota</span>
                <div className="flex flex-wrap gap-x-5 gap-y-2">
                  {detail.limits?.windows?.length
                    ? detail.limits.windows.map((w) => <UsageWindowBar key={w.key} window={w} />)
                    : (
                      <>
                        {detail.limits?.primary && <WindowBar limit={detail.limits.primary} />}
                        {detail.limits?.secondary && <WindowBar limit={detail.limits.secondary} />}
                      </>
                    )}
                  {detail.quota?.stale && <span className="text-caption" style={{ color: "var(--color-orange)" }}>stale</span>}
                </div>
              </div>
            )}
          </div>
        </Sheet>
      )}

      {confirm && (
        <ConfirmSheet
          title={`Remove ${displayAccountName(confirm.label, confirm.provider)}?`}
          message="Its traffic stops now. Requests already routed to it finish; nothing new is sent."
          confirmLabel={busyId === confirm.id ? "Removing…" : "Remove"}
          busy={busyId === confirm.id}
          onClose={() => setConfirm(null)}
          onConfirm={() => {
            const a = confirm;
            setConfirm(null);
            void act(a.id, "Account removed", () => api.deleteAccount(a.id));
          }}
        />
      )}
    </section>
  );
}

/** One quota window as a progress bar — same shape as the Usage gauges. */
function WindowBar({ limit }: { limit: NonNullable<Account["limits"]>["primary"] }) {
  if (!limit) return null;
  const pct = Math.max(0, Math.min(100, limit.percent_used));
  const lamp = pct >= 90 ? "var(--color-red)" : pct >= 50 ? "var(--color-orange)" : "var(--color-green)";
  return (
    <span
      className="flex items-center gap-2 text-caption text-label2"
      title={`${shortDuration(limit.window_seconds)} window · resets ${shortDuration(limit.resets_in_seconds)}`}
    >
      <span className="w-7 tnum">{shortDuration(limit.window_seconds)}</span>
      <span className="pctbar !h-[3px] w-16">
        <i style={{ transform: `scaleX(${pct / 100})`, background: lamp }} />
      </span>
      <span className="tnum" style={{ color: lamp }}>{Math.round(pct)}%</span>
    </span>
  );
}

/** One normalized usage window as a progress bar — the multi-window shape
 *  used by polled reporters (OpenCode Go reports three). */
function UsageWindowBar({ window: w }: { window: UsageWindow }) {
  const pct = Math.max(0, Math.min(100, w.percent_used));
  const lamp = pct >= 90 ? "var(--color-red)" : pct >= 50 ? "var(--color-orange)" : "var(--color-green)";
  const reset = w.resets_at
    ? shortDuration(Math.max(0, (Date.parse(w.resets_at) - Date.now()) / 1000))
    : w.resets_in_seconds != null
      ? shortDuration(w.resets_in_seconds)
      : null;
  return (
    <span
      className="flex items-center gap-2 text-caption text-label2"
      title={`${w.label}${reset ? ` · resets ${reset}` : ""}`}
    >
      <span className="w-16 tnum">{w.label}</span>
      <span className="pctbar !h-[3px] w-16">
        <i style={{ transform: `scaleX(${pct / 100})`, background: lamp }} />
      </span>
      <span className="tnum" style={{ color: lamp }}>{Math.round(pct)}%</span>
    </span>
  );
}

/** Login modes per provider: codex/grok walk the browser device flow; zai
 *  and opencode-go take a pasted API key, validated by the engine's
 *  POST /api/admin/accounts/key. */
const LOGIN_PROVIDERS: { value: string; label: string; mode: "device" | "key"; note: string }[] = [
  { value: "codex", label: "Codex", mode: "device", note: "browser login" },
  { value: "grok", label: "Grok", mode: "device", note: "browser login" },
  { value: "zai", label: "Zai", mode: "key", note: "paste key" },
  { value: "opencode-go", label: "OpenCode", mode: "key", note: "paste key" },
];

function AddAccount({ onDone }: { onDone: () => void }) {
  const toast = useToast();
  const [provider, setProvider] = useState("codex");
  const [phase, setPhase] = useState<"idle" | "starting" | "waiting">("idle");
  const [key, setKey] = useState("");
  const [keyBusy, setKeyBusy] = useState(false);
  const [prompt, setPrompt] = useState<{ url: string; code: string } | null>(null);
  const [progress, setProgress] = useState("");
  const [failure, setFailure] = useState("");

  const mode = LOGIN_PROVIDERS.find((p) => p.value === provider)?.mode ?? "device";

  const codeRef = useRef<string | null>(null);
  const pollRef = useRef<ReturnType<typeof setInterval> | null>(null);
  const deadlineRef = useRef<ReturnType<typeof setTimeout> | null>(null);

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
      if (pollRef.current) clearInterval(pollRef.current);
      if (deadlineRef.current) clearTimeout(deadlineRef.current);
      const deviceCode = codeRef.current;
      codeRef.current = null;
      if (deviceCode) void api.deviceLoginCancel(deviceCode).catch(() => undefined);
    };
  }, []);

  const poll = async (deviceCode: string) => {
    try {
      const p = await api.deviceLoginPoll(deviceCode);
      if (codeRef.current !== deviceCode) return; // cancelled or superseded
      if (p.status === "complete") {
        stop();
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
        finish(p.error || p.message || "The sign-in did not finish — start again.");
        return;
      }
      setProgress(p.message ?? "");
    } catch (e) {
      // A hiccup mid-flow is not a verdict; the next tick retries. The
      // deadline timer and the expired status are the real end states.
      setProgress(errText(e, "Still waiting for the provider…"));
    }
  };

  const start = async () => {
    setFailure("");
    setProgress("");
    setPhase("starting");
    stop();
    try {
      const d = await api.deviceLoginStart(provider);
      codeRef.current = d.device_code;
      setPrompt({ url: d.verification_url ?? "", code: d.user_code ?? "" });
      setPhase("waiting");
      pollRef.current = setInterval(() => void poll(d.device_code), (d.interval_sec ?? 5) * 1000);
      const window = d.expires_at ? Date.parse(d.expires_at) - Date.now() : 0;
      if (window > 0) {
        deadlineRef.current = setTimeout(
          () => finish("The sign-in window closed — start again."),
          Math.min(window + 2000, 15 * 60_000),
        );
      }
    } catch (e) {
      setPhase("idle");
      setFailure(errText(e, "Could not start the sign-in"));
    }
  };

  // paste-key providers: the engine validates the key and registers the
  // account in one synchronous call
  const connectKey = async () => {
    const trimmed = key.trim();
    if (!trimmed) {
      toast("err", "Paste the API key first");
      return;
    }
    setKeyBusy(true);
    setFailure("");
    try {
      const p = await api.accountKey(provider, "", trimmed);
      toast("ok", p.message || "Account added");
      setKey("");
      onDone();
    } catch (e) {
      setFailure(errText(e, "The provider rejected that key"));
    } finally {
      setKeyBusy(false);
    }
  };

  return (
    <div className="row !block md:!flex md:items-center !py-3.5">
      <div className="flex flex-wrap items-center gap-2 min-w-0">
        <span className="text-footnote text-label2">Add account</span>
        <MenuButton
          ariaLabel="Provider"
          items={LOGIN_PROVIDERS.map(({ value, label, note }) => ({ value, label, note }))}
          value={provider}
          onChange={(v) => {
            setProvider(v);
            setFailure("");
            setKey("");
          }}
          disabled={phase !== "idle"}
        />
        {mode === "device" ? (
          <>
            {phase === "idle" ? (
              <button className="btn btn-primary btn-sm" onClick={() => void start()}>
                Sign in
              </button>
            ) : (
              <button className="btn btn-secondary btn-sm" onClick={() => void cancel()}>
                Cancel
              </button>
            )}
          </>
        ) : (
          <>
            <input
              type="password"
              value={key}
              onChange={(e) => setKey(e.target.value)}
              placeholder="paste the API key"
              autoComplete="off"
              spellCheck={false}
              disabled={keyBusy}
              onKeyDown={(e) => {
                if (e.key === "Enter" && !keyBusy) void connectKey();
              }}
              className="field w-56"
              aria-label="API key"
            />
            <button className="btn btn-primary btn-sm" onClick={() => void connectKey()} disabled={keyBusy}>
              {keyBusy ? "Connecting…" : "Connect"}
            </button>
          </>
        )}
      </div>
      {(prompt && (prompt.url !== "" || prompt.code !== "")) || progress || failure ? (
        <div className="flex flex-col gap-1 mt-2 md:ml-6 md:mt-0 min-w-0">
          {prompt && (prompt.url !== "" || prompt.code !== "") && (
            <span className="text-caption text-label2">
              {prompt.url && (
                <a
                  href={prompt.url}
                  target="_blank"
                  rel="noreferrer"
                  className="text-accent font-medium hover:underline underline-offset-2"
                >
                  open {prompt.url.replace(/^https?:\/\//, "")}
                </a>
              )}
              {prompt.code && <> · code {prompt.code}</>}
            </span>
          )}
          {progress && <span className="text-caption text-label2 truncate">{progress}</span>}
          {failure && (
            <span className="text-caption" style={{ color: "var(--color-red)" }}>
              {failure}
            </span>
          )}
        </div>
      ) : null}
    </div>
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

  const create = async (force = false) => {
    const wanted = name.trim();
    if (!wanted) {
      toast("err", "Give the key a name first");
      return;
    }
    if (res.data?.some((k) => k.name === wanted)) {
      toast("err", `A key named ${wanted} already exists — pick another name`);
      return;
    }
    if (minted && !force) {
      setOverwrite(true);
      return;
    }
    setBusy(true);
    try {
      const r = await api.mintKey(wanted);
      setMinted({ raw: r.raw, name: wanted });
      setCopied(false);
      setOverwrite(false);
      setName("");
      setCreating(false);
      toast("ok", `Key ${wanted} created`);
      reload();
    } catch (e) {
      const raw = errText(e, "Could not create the key");
      toast("err", /duplicate name/i.test(raw) ? `A key named ${wanted} already exists — pick another name` : raw);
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
      toast("err", "Clipboard blocked — select the key and copy it by hand");
    }
  };

  const act = async (keyName: string, done: string, fn: () => Promise<unknown>) => {
    setBusyKey(keyName);
    try {
      await fn();
      toast("ok", done);
      reload();
    } catch (e) {
      toast("err", errText(e, "That did not go through"));
    } finally {
      setBusyKey(null);
      setConfirmRevoke(null);
    }
  };

  return (
    <section>
      <div className="flex items-center justify-between gap-3 mb-2">
        <h2 className="sec-h !mb-0">API keys</h2>
        <button className="btn btn-secondary btn-sm" onClick={() => setCreating((v) => !v)} disabled={busy}>
          <Glyph name="plus" size={13} strokeWidth={2.4} />
          {creating ? "Cancel" : "Create key"}
        </button>
      </div>
      {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
      {res.data === null ? (
        !res.error && <Skeleton h={120} />
      ) : res.data.length === 0 ? (
        <div className="card"><Empty note="No API keys yet — a machine needs one before it can send requests" /></div>
      ) : (
        <div className="card">
          {creating && (
            <div className="row !block md:!flex md:items-center gap-y-2">
              <input
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="box-or-client"
                disabled={busy}
                className="field w-48"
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
              className="row w-full text-left"
              onClick={() => setDetail(k)}
              aria-label={`API key ${displayKeyName(k.name)}`}
            >
              <span className="w-4 flex-none flex">
                <i className="dot" style={{ background: k.disabled ? "var(--color-label2)" : "var(--color-green)" }} />
              </span>
              <span className="min-w-0 flex-1">
                <span className="block text-callout text-label truncate" title={displayKeyName(k.name)}>{displayKeyName(k.name)}</span>
                <span className="block text-caption text-label2 truncate mt-0.5 tnum">
                  {k.disabled ? "disabled" : "enabled"} · used {k.last_used ? fmtStamp(new Date(k.last_used)) : "never"}
                </span>
              </span>
              <span className="text-label2 flex flex-none" aria-hidden>
                <Glyph name="chevron" size={14} strokeWidth={2.2} />
              </span>
            </button>
          ))}
        </div>
      )}

      {detail && (
        <Sheet
          title={displayKeyName(detail.name)}
          sub={detail.disabled ? "disabled" : "enabled"}
          onClose={() => setDetail(null)}
          label={`API key ${displayKeyName(detail.name)}`}
          footer={
            <>
              <button
                type="button"
                className="btn btn-secondary btn-full md:!w-44"
                disabled={busyKey !== null}
                onClick={() =>
                  act(detail.name, detail.disabled ? "Enabled" : "Disabled", () => api.setKeyDisabled(detail.name, !detail.disabled))
                }
              >
                {detail.disabled ? "Enable" : "Disable"}
              </button>
              <button
                type="button"
                className="btn btn-quiet-danger btn-full md:!w-44"
                disabled={busyKey !== null}
                onClick={() => setConfirmRevoke(detail)}
              >
                Revoke
              </button>
            </>
          }
        >
          <div className="card mt-1">
            <div className="row !py-3">
              <span className="text-callout text-label2">Key</span>
              <span className="ml-auto text-footnote text-label tnum truncate" title={`sha256:${detail.key_hash}`}>
                {detail.key_hash ? `${detail.key_hash.slice(0, 10)}…${detail.key_hash.slice(-4)}` : "—"}
              </span>
            </div>
            <div className="row !py-3">
              <span className="text-callout text-label2">Scope</span>
              <span className="ml-auto text-footnote text-label text-right min-w-0 truncate" title={scopeText(detail, accountLabel)}>
                {scopeText(detail, accountLabel)}
              </span>
            </div>
            <div className="row !py-3">
              <span className="text-callout text-label2">Requests · 7d</span>
              <span className="ml-auto text-footnote text-label tnum">{fmtInt(reqCounts.get(detail.name) ?? 0)}</span>
            </div>
            <div className="row !py-3">
              <span className="text-callout text-label2">Last used</span>
              <span className="ml-auto text-footnote text-label tnum">
                {detail.last_used ? fmtStamp(new Date(detail.last_used)) : "never"}
              </span>
            </div>
            {detail.created && (
              <div className="row !py-3">
                <span className="text-callout text-label2">Created</span>
                <span className="ml-auto text-footnote text-label tnum">{fmtStamp(new Date(detail.created))}</span>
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
              ? `Key ${displayKeyName(minted.name)} is still on screen — creating another replaces it.`
              : "Creating another key replaces the one on screen."
          }
          confirmLabel="Create anyway"
          destructive={false}
          busy={busy}
          onClose={() => setOverwrite(false)}
          onConfirm={() => {
            setOverwrite(false);
            void create(true);
          }}
        />
      )}

      {minted && (
        <Sheet
          title="Copy your API key"
          sub="Shown once — clears in two minutes"
          onClose={dismissKey}
          closeLabel="Done"
          label="Copy your API key"
          action={{ label: copied ? "Copied" : "Copy key", onClick: () => void copy() }}
        >
          <code className="block text-footnote text-green break-all select-all rounded-[10px] px-3.5 py-3" style={{ background: "var(--color-fill)" }}>
            {minted.raw}
          </code>
        </Sheet>
      )}

      {confirmRevoke && (
        <ConfirmSheet
          title={`Revoke ${displayKeyName(confirmRevoke.name)}?`}
          message="Anything using it starts failing. This cannot be undone."
          confirmLabel={busyKey === confirmRevoke.name ? "Revoking…" : "Revoke"}
          busy={busyKey === confirmRevoke.name}
          onClose={() => setConfirmRevoke(null)}
          onConfirm={() => void act(confirmRevoke.name, "Key revoked", () => api.revokeKey(confirmRevoke.name))}
        />
      )}
    </section>
  );
}

/* ---------- environments ---------- */

function EnvironmentsSection({ res, onRemoved }: { res: Resource<Environment[]>; onRemoved: () => void }) {
  const toast = useToast();
  const [busyId, setBusyId] = useState<number | null>(null);
  const [confirm, setConfirm] = useState<Environment | null>(null);
  const [detail, setDetail] = useState<Environment | null>(null);

  const remove = async (env: Environment) => {
    setBusyId(env.id);
    try {
      const reply = (await api.deleteEnvironment(env.id)) as { key_revoked?: boolean } | undefined;
      toast("ok", reply?.key_revoked ? "Environment removed · its consumer key was revoked" : "Environment removed");
      onRemoved();
    } catch (e) {
      toast("err", errText(e, "Could not remove the environment"));
    } finally {
      setBusyId(null);
      setConfirm(null);
    }
  };

  return (
    <section>
      <h2 className="sec-h">Environments</h2>
      {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
      {res.data === null ? (
        !res.error && <Skeleton h={80} />
      ) : res.data.length === 0 ? (
        <div className="card"><Empty note="No environments yet — run the connect one-liner on a machine" /></div>
      ) : (
        <div className="card">
          {res.data.map((e) => (
            <button
              key={e.id}
              type="button"
              className="row w-full text-left"
              onClick={() => setDetail(e)}
              aria-label={`Environment ${displayEnvironmentName(e.name)}`}
            >
              <span className="w-4 flex-none flex">
                <i className="dot" style={{ background: e.key_disabled ? "var(--color-label2)" : "var(--color-green)" }} />
              </span>
              <span className="min-w-0 flex-1">
                <span className="block text-callout text-label truncate">{displayEnvironmentName(e.name)}</span>
                <span className="block text-caption text-label2 truncate mt-0.5 tnum">
                  {e.platform} · v{e.client_version} · {fmtInt(e.requests)} req
                </span>
              </span>
              <span className="text-label2 flex flex-none" aria-hidden>
                <Glyph name="chevron" size={14} strokeWidth={2.2} />
              </span>
            </button>
          ))}
        </div>
      )}

      {detail && (
        <Sheet
          title={displayEnvironmentName(detail.name)}
          sub={detail.key_disabled ? "consumer key disabled" : "reporting"}
          onClose={() => setDetail(null)}
          label={`Environment ${displayEnvironmentName(detail.name)}`}
          footer={
            <button
              type="button"
              className="btn btn-quiet-danger btn-full md:!w-44"
              disabled={busyId !== null}
              onClick={() => setConfirm(detail)}
            >
              Remove
            </button>
          }
        >
          <div className="card mt-1">
            <div className="row !py-3">
              <span className="text-callout text-label2">Client key</span>
              <span className="ml-auto text-footnote text-label truncate">{displayKeyName(detail.key_name)}</span>
            </div>
            <div className="row !py-3">
              <span className="text-callout text-label2">Platform</span>
              <span className="ml-auto text-footnote text-label">{detail.platform} · v{detail.client_version}</span>
            </div>
            <div className="row !py-3">
              <span className="text-callout text-label2">Requests</span>
              <span className="ml-auto text-footnote text-label tnum">{fmtInt(detail.requests)}</span>
            </div>
            <div className="row !py-3">
              <span className="text-callout text-label2">Last seen</span>
              <span className="ml-auto text-footnote text-label tnum">
                {detail.last_seen_at ? fmtStamp(new Date(detail.last_seen_at)) : "never"}
              </span>
            </div>
          </div>
        </Sheet>
      )}

      {confirm && (
        <ConfirmSheet
          title={`Remove ${displayEnvironmentName(confirm.name)}?`}
          message="Its consumer key is revoked — the machine stops reporting."
          confirmLabel={busyId === confirm.id ? "Removing…" : "Remove"}
          busy={busyId === confirm.id}
          onClose={() => setConfirm(null)}
          onConfirm={() => void remove(confirm)}
        />
      )}
    </section>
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

  const requestClose = () => {
    if (draft.size > 0) setConfirmDiscard(true);
    else setDrawer(false);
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
      setDrawer(false);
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

  // Escape is routed through the Sheet itself (onEscapeKey asks first when
  // there is a draft to discard).

  return (
    <section>
      <div className="flex items-center justify-between gap-3 mb-2">
        <h2 className="sec-h !mb-0">Models</h2>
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
      </div>
      {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
      {res.data === null ? (
        !res.error && <Skeleton h={80} />
      ) : catalog.length === 0 ? (
        <div className="card">
          <Empty
            note="No models listed — the provider catalogs returned nothing"
            action={
              <button className="btn btn-secondary btn-sm" onClick={() => void res.load()}>
                Retry
              </button>
            }
          />
        </div>
      ) : (
        <div className="card">
          <div className="row !py-3">
            <span className="text-callout text-label">
              {visibleCount} of {fmtInt(catalog.length)} enabled
            </span>
          </div>
          <div className="row !block !py-3">
            <p className="text-caption text-label2 leading-relaxed">
              {fmtInt(catalog.length - visibleCount)} models hidden. Hidden models return errors if requested.
              {unknownHidden.length > 0 && ` ${fmtInt(unknownHidden.length)} enabled ids are not in any catalog.`}
            </p>
            {unknownHidden.length > 0 && (
              <div className="mt-3 space-y-2">
                {unknownHidden.map((id) => (
                  <div key={id} className="flex items-center justify-between gap-2 text-footnote">
                    <span className="text-label2 truncate min-w-0">{id}</span>
                    <button className="btn btn-secondary btn-sm shrink-0" onClick={() => void unhide(id)} disabled={saving}>
                      Show
                    </button>
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>
      )}

      {/* visibility sheet — search + provider chips + switches */}
      {drawer && (
        <Sheet
          wide
          title="Model visibility"
          sub={`${visibleCount} of ${catalog.length} enabled${draft.size > 0 ? ` · ${draft.size} unsaved` : ""}`}
          onClose={requestClose}
          onEscapeKey={requestClose}
          label="Model visibility"
          action={{
            label: saving ? "Saving…" : draft.size > 0 ? `Save (${draft.size})` : "Save",
            onClick: () => void save(),
            disabled: saving || draft.size === 0,
          }}
        >
          <div className="sticky top-0 -mx-4 md:-mx-5 px-4 md:px-5 pt-2 pb-3 z-10 space-y-2.5" style={{ background: "rgb(28 28 30 / 0.98)", ...FROST24 }}>
            <SearchField value={query} onChange={setQuery} placeholder="Search models" ariaLabel="Search models" />
            <div className="flex flex-wrap gap-2">
              <button className={`chip${tab === "all" ? " on" : ""}`} aria-pressed={tab === "all"} onClick={() => setTab("all")}>
                All
              </button>
              {providers.map((p) => (
                <button
                  key={p}
                  className={`chip${tab === p ? " on" : ""}`}
                  aria-pressed={tab === p}
                  onClick={() => setTab(p)}
                >
                  {providerLabel(p)}
                </button>
              ))}
            </div>
            {saveError && (
              <p className="text-footnote" style={{ color: "var(--color-red)" }}>
                {saveError}
              </p>
            )}
          </div>
          <div className="space-y-4">
            {shownProviders.map((prov) => {
              const list = (byProvider.get(prov) ?? []).filter(matches);
              if (list.length === 0) return null;
              return (
                <div key={prov}>
                  <div className="flex items-center gap-2 px-1 mb-1">
                    <i className="dot !w-2 !h-2" style={{ background: providerColor(prov) }} />
                    <span className="text-footnote text-label2">{providerLabel(prov)}</span>
                  </div>
                  <div className="card">
                    {list.map((m) => (
                      <label key={qualified(m)} className="row cursor-pointer">
                        <span className="text-footnote text-label truncate min-w-0 flex-1">{qualified(m)}</span>
                        <Switch
                          label={`Enable ${qualified(m)}`}
                          checked={visibleOf(m)}
                          onChange={() => toggle(qualified(m), visibleOf(m))}
                        />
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
          onClose={() => setConfirmDiscard(false)}
          onConfirm={() => {
            setDraft(new Map());
            setConfirmDiscard(false);
            setDrawer(false);
          }}
        />
      )}
    </section>
  );
}

const qualified = (m: ModelInfo) => `${m.provider}/${m.id}`;

/** A key's scope in words — "all clients" or "only these accounts" — naming
 *  accounts by label. An id only shows for an account that is no longer
 *  configured; a label that looks like an email is a login, not a name. */
function scopeText(k: ApiKey, labelOf?: (id: string) => string | undefined): string {
  if (!k.accounts || k.accounts.length === 0) return "all clients";
  return `only ${k.accounts.map((id) => displayAccountScope(id, labelOf?.(id))).join(", ")}`;
}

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
      setSaveError("Skip duration should look like 5m, 90s or 1h — not a bare number.");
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
      <section>
        <h2 className="sec-h">Routing</h2>
        {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
        {!res.error && <Skeleton h={60} />}
      </section>
    );
  }

  const pins = Object.entries(routing.model_providers ?? {});

  return (
    <section>
      <div className="flex items-center justify-between gap-3 mb-2">
        <h2 className="sec-h !mb-0">Routing</h2>
        <button className="btn btn-primary btn-sm" onClick={() => void save()} disabled={saving}>
          {saving ? "Saving…" : "Save"}
        </button>
      </div>
      {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
      <div className="card">
        {saveError && (
          <p className="row !min-h-0 !py-2.5 text-footnote" style={{ color: "var(--color-red)" }}>
            {saveError}
          </p>
        )}
        <div className="row !py-3">
          <span className="text-callout text-label">Accounts</span>
          <span className="ml-auto">
            <MenuButton
              ariaLabel="Accounts"
              align="right"
              items={[
                { value: "fill-first", label: "Use one account until it's full" },
                { value: "round-robin", label: "Spread requests across accounts" },
              ]}
              value={routing.strategy}
              onChange={(v) => res.set({ ...routing, strategy: v })}
            />
          </span>
        </div>
        <div className="row !py-3">
          <span className="text-callout text-label flex-1 min-w-0">Keep sessions on one account</span>
          <Switch
            label="Keep sessions on one account"
            checked={routing.session_affinity}
            onChange={(v) => res.set({ ...routing, session_affinity: v })}
          />
        </div>
        <div className="row !py-3">
          <span className="text-callout text-label flex-1 min-w-0">Failover attempts</span>
          <NumField
            value={routing.failover.max_attempts}
            min={1}
            onChange={(v) => res.set({ ...routing, failover: { ...routing.failover, max_attempts: v } })}
          />
        </div>
        <div className="row !py-3">
          <label className="text-callout text-label flex-1 min-w-0" htmlFor="fo-cooldown">
            Cooldown
          </label>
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
            className="field w-24 tnum text-right"
            style={isDuration(cooldown) ? undefined : { boxShadow: "0 0 0 1.5px rgb(255 69 58 / 0.55)" }}
          />
        </div>
        {!isDuration(cooldown) && (
          <p className="row !min-h-0 !py-2 text-caption text-label2">5m, 90s or 1h</p>
        )}
        {pins.length > 0 && (
          <div className="row !block !py-3">
            <span className="block text-footnote text-label2 mb-2">Pinned routes</span>
            <div className="space-y-1.5">
              {pins.map(([m, p]) => (
                <div key={m} className="flex items-baseline gap-2 text-footnote min-w-0">
                  <span className="text-label truncate min-w-0">{m}</span>
                  <span className="text-label2 shrink-0">→</span>
                  <span className="text-label2 shrink-0">{providerLabel(p)}</span>
                </div>
              ))}
            </div>
          </div>
        )}
      </div>
    </section>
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
      className="field w-20 tnum text-right"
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
  const toast = useToast();
  const [hasSecret, setHasSecret] = useState<boolean | null>(null);
  const [secret, setSecret] = useState("");
  const [copied, setCopied] = useState(false);
  const [confirmRotate, setConfirmRotate] = useState(false);
  const [rotating, setRotating] = useState(false);
  const [rotated, setRotated] = useState(false);
  const [pwOpen, setPwOpen] = useState(false);
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const [pwBusy, setPwBusy] = useState(false);
  const [confirmSignOut, setConfirmSignOut] = useState(false);
  const [signingOut, setSigningOut] = useState(false);

  const settings = res.data;
  const secretSet = hasSecret ?? settings?.auth.has_secret ?? false;

  const rotate = async () => {
    setRotating(true);
    try {
      const reply = await api.updateAuth("gateway", true);
      // The only moment the secret reaches a browser. Keep it in local state:
      // asking settings() again would 401 in gateway mode and leave the page
      // inert with the new secret already live on disk.
      const minted = reply.auth.gateway_secret ?? "";
      setSecret(minted);
      setHasSecret(true);
      setRotated(true);
      setCopied(false);
      setConfirmRotate(false);
      toast(
        minted ? "ok" : "err",
        minted
          ? "New gateway secret — paste it into the gateway now"
          : "The engine rotated the secret but sent no value — read it from the config on the host",
      );
    } catch (e) {
      toast("err", errText(e, "Could not rotate the secret"));
      setConfirmRotate(false);
    } finally {
      setRotating(false);
    }
  };

  const copySecret = async () => {
    try {
      await navigator.clipboard.writeText(secret);
      setCopied(true);
    } catch {
      toast("err", "Clipboard blocked — select the secret and copy it by hand");
    }
  };

  const savePassword = async () => {
    if (!current || !next) {
      toast("err", "Type the current and the new password");
      return;
    }
    setPwBusy(true);
    try {
      await api.setPassword(current, next);
      toast("ok", "Password changed");
      setPwOpen(false);
      setCurrent("");
      setNext("");
    } catch (e) {
      toast("err", errText(e, "Could not change the password"));
    } finally {
      setPwBusy(false);
    }
  };

  const signOut = async () => {
    setSigningOut(true);
    try {
      await api.logout();
    } catch {
      /* leave anyway */
    }
    window.location.reload();
  };

  return (
    <section>
      <h2 className="sec-h">Access</h2>
      {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
      {settings === null ? (
        !res.error && <Skeleton h={60} />
      ) : (
        <>
          <div className="card">
            {[
              ["Gateway trust", settings.auth.auth_mode === "gateway" ? "gateway trust" : "password"],
              ["Address", `${settings.bind.host}:${settings.bind.port}`],
              ...(version !== "" ? [["Version", version] as [string, string]] : []),
              ...(uptime !== null ? [["Uptime", fmtUptime(uptime)] as [string, string]] : []),
            ].map(([label, value]) => (
              <div key={label} className="row !py-3">
                <span className="text-callout text-label2">{label}</span>
                <span className="ml-auto text-footnote text-label tnum truncate" title={value}>{value}</span>
              </div>
            ))}
            {settings.first_run && (
              <p className="row !min-h-0 !py-2.5 text-footnote" style={{ color: "var(--color-orange)" }}>
                no config.yaml yet — defaults are in use
              </p>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-2 mt-3">
            <button className="btn btn-secondary" onClick={() => setPwOpen((v) => !v)} disabled={pwBusy}>
              Change password
            </button>
            <button className="btn btn-secondary" disabled={signingOut} onClick={() => setConfirmSignOut(true)}>
              {signingOut ? "Signing out…" : "Sign out"}
            </button>
          </div>

          {settings.auth.auth_mode === "gateway" && (
            <div className="card mt-3">
              <div className="row !py-3">
                <span className="text-callout text-label2">Gateway secret</span>
                <span className="ml-auto text-footnote text-label">{secretSet ? "set" : "not set"}</span>
              </div>
              <div className="row !py-3">
                <button
                  className="btn btn-quiet-danger btn-full"
                  onClick={() => setConfirmRotate(true)}
                  disabled={rotating}
                >
                  Regenerate secret
                </button>
              </div>
              {rotated && !secret && (
                <p className="row !min-h-0 !py-2.5 text-caption text-label2">
                  Rotated — the gateway keeps the old value until you update it.
                </p>
              )}
            </div>
          )}

          {pwOpen && (
            <div className="card mt-3">
              <div className="row !block !py-3.5">
                <div className="flex flex-col gap-2.5">
                  <input
                    type="password"
                    value={current}
                    onChange={(e) => setCurrent(e.target.value)}
                    placeholder="Current password"
                    aria-label="Current password"
                    disabled={pwBusy}
                    className="field w-full sm:w-56"
                  />
                  <input
                    type="password"
                    value={next}
                    onChange={(e) => setNext(e.target.value)}
                    placeholder="New password"
                    aria-label="New password"
                    disabled={pwBusy}
                    className="field w-full sm:w-56"
                    onKeyDown={(e) => {
                      if (e.key === "Enter" && !pwBusy) void savePassword();
                    }}
                  />
                </div>
              </div>
              <div className="row !py-3">
                <button className="btn btn-primary btn-full" onClick={() => void savePassword()} disabled={pwBusy}>
                  {pwBusy ? "Saving…" : "Save password"}
                </button>
              </div>
            </div>
          )}
        </>
      )}

      {confirmRotate && (
        <ConfirmSheet
          title="Rotate the gateway secret?"
          message="The new value is shown once and the old one stops working at the gateway — until you paste the new one in, this panel and every machine behind it are locked out of admin."
          confirmLabel={rotating ? "Rotating…" : "Yes, rotate"}
          busy={rotating}
          onClose={() => setConfirmRotate(false)}
          onConfirm={() => void rotate()}
        />
      )}

      {secret && (
        <Sheet
          title="Gateway secret"
          sub="Copy this now — the engine will not show it again"
          onClose={() => {
            setSecret("");
            setCopied(false);
          }}
          closeLabel="Done"
          label="Gateway secret"
          action={{ label: copied ? "Copied" : "Copy secret", onClick: () => void copySecret() }}
        >
          <p className="text-footnote text-label2 leading-relaxed mb-3">
            Paste it into the gateway before leaving this page.
          </p>
          <code className="block text-footnote text-green break-all select-all rounded-[10px] px-3.5 py-3" style={{ background: "var(--color-fill)" }}>
            {secret}
          </code>
        </Sheet>
      )}

      {confirmSignOut && (
        <ConfirmSheet
          title="Sign out?"
          message="You will need the admin password (or the gateway login) to get back in."
          confirmLabel={signingOut ? "Signing out…" : "Sign out"}
          busy={signingOut}
          onClose={() => setConfirmSignOut(false)}
          onConfirm={() => void signOut()}
        />
      )}
    </section>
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

/* ---------- primitives ---------- */

function ErrorStrip({ text, onRetry, busy }: { text: string; onRetry: () => void; busy: boolean }) {
  return (
    <div className="flex flex-wrap items-center gap-3 py-2.5">
      <span className="text-footnote" style={{ color: "var(--color-red)" }}>
        {text}
      </span>
      <button className="btn btn-secondary btn-sm" onClick={onRetry} disabled={busy}>
        {busy ? "Retrying…" : "Retry"}
      </button>
    </div>
  );
}

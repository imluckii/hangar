import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { api } from "../api/client";
import type { Account, ApiKey, Environment, ModelInfo, ModelsReply, Routing, Settings } from "../api/types";
import { fmtCompact, fmtInt, fmtStamp, shortDuration } from "../lib/format";
import { providerColor, providerLabel } from "../lib/palette";
import { Empty, OpButton, Section, Skeleton, statusColor } from "../components/ui";
import { Dropdown } from "../components/Dropdown";
import { useToast } from "../components/Toast";

/**
 * Settings — accounts, API keys, environments, models, routing and settings in
 * one page. Every section owns its load state, so a single failing endpoint
 * says "broken" instead of pretending the fleet is empty.
 */
export default function OpsView() {
  const [uptime, setUptime] = useState<number | null>(null);

  const accounts = useResource(useCallback(() => api.accounts(), []));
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

  const [activeSec, setActiveSec] = useState<string>("accounts");
  useEffect(() => {
    const onScroll = () => {
      let cur: string = "accounts";
      for (const s of SECTIONS) {
        const el = document.getElementById(`sec-${s.id}`);
        if (el && el.getBoundingClientRect().top <= 130) cur = s.id;
      }
      setActiveSec(cur);
    };
    onScroll();
    window.addEventListener("scroll", onScroll, { passive: true });
    return () => window.removeEventListener("scroll", onScroll);
  }, []);

  return (
    <div className="px-4 md:px-7 pt-5 md:pt-7 pb-24 md:pb-12 max-w-[1400px] mx-auto rise">
      <h1 className="text-lead font-medium tracking-normal leading-none mb-4">Settings</h1>
      {/* phones: the section anchors become a sticky, wrapping chip row */}
      <div className="lg:hidden sticky top-12 z-20 -mx-4 px-4 bg-bg0/95 backdrop-blur border-b border-line">
        <div className="flex flex-wrap gap-2 py-2">
          {SECTIONS.map((s) => (
            <button
              key={s.id}
              className={`chip-btn${activeSec === s.id ? " on" : ""}`}
              aria-current={activeSec === s.id ? "true" : undefined}
              onClick={() => scrollToSection(s.id)}
            >
              {s.label}
            </button>
          ))}
        </div>
      </div>
      <div className="lg:flex lg:gap-12 lg:pt-2">
        <div className="min-w-0 flex-1 space-y-12">
          <div id="sec-accounts" className="scroll-mt-24 lg:scroll-mt-4">
            <AccountsSection res={accounts} reload={loadAccounts} />
          </div>
          <div id="sec-keys" className="scroll-mt-24 lg:scroll-mt-4">
            <KeysSection res={keys} reload={loadKeys} />
          </div>
          <div id="sec-models" className="scroll-mt-24 lg:scroll-mt-4">
            <ModelsSection res={models} />
          </div>
          <div id="sec-routing" className="scroll-mt-24 lg:scroll-mt-4">
            <RoutingSection res={routing} />
          </div>
          <div id="sec-access" className="scroll-mt-24 lg:scroll-mt-4">
            <AccessSection res={settings} version={status.data?.version ?? ""} uptime={uptime} />
          </div>
          <div id="sec-environments" className="scroll-mt-24 lg:scroll-mt-4">
            <EnvironmentsSection
              res={envs}
              onRemoved={() => {
                void loadEnvs();
                void loadKeys(); // the machine's consumer key went with it
              }}
            />
          </div>
          {/* tail spacer: gives every section enough runway to pin at the
              viewport top — without it the last sections clamp short */}
          <div className="min-h-[calc(100vh-220px)]" aria-hidden="true" />
        </div>
        {/* in-page anchors — the section list follows the page on desktop */}
        <nav className="hidden lg:block w-36 shrink-0" aria-label="Settings sections">
          <div className="sticky top-6 flex flex-col items-stretch gap-0.5">
            {SECTIONS.map((s) => (
              <button
                key={s.id}
                className={`anchor-btn${activeSec === s.id ? " on" : ""}`}
                aria-current={activeSec === s.id ? "true" : undefined}
                onClick={() => scrollToSection(s.id)}
              >
                {s.label}
              </button>
            ))}
          </div>
        </nav>
      </div>
    </div>
  );
}

/** The section list, in reading order. */
const SECTIONS = [
  { id: "accounts", label: "accounts" },
  { id: "keys", label: "keys" },
  { id: "models", label: "models" },
  { id: "routing", label: "routing" },
  { id: "access", label: "access" },
  { id: "environments", label: "environments" },
] as const;

function scrollToSection(id: string) {
  document.getElementById(`sec-${id}`)?.scrollIntoView({ behavior: "smooth", block: "start" });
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
  const [confirmId, setConfirmId] = useState<string | null>(null);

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
    <Section icon="boxes" title="Accounts" sub="last 24h per account">
      {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
      {res.data === null ? (
        !res.error && <Skeleton h={140} />
      ) : res.data.length === 0 ? (
        <Empty note="No accounts yet — sign in below to add one" />
      ) : (
        <div className="ledger">
          {res.data.map((a) => {
            const tok24 = fmtCompact((a.tokens_in_24h ?? 0) + (a.tokens_out_24h ?? 0));
            return (
              <div key={a.id} className="flex flex-wrap md:flex-nowrap md:items-center gap-x-5 gap-y-2 py-3 border-b border-line">
                <i className="w-[7px] h-[7px] rounded-full shrink-0 md:mt-0 mt-1.5" style={{ background: statusColor(a.state) }} />
                <div className="min-w-0 flex-1 md:flex-none md:w-44">
                  <span className="block text-small text-hi break-words" title={a.id}>
                    {a.label}
                  </span>
                  {/* phone: one meta line instead of scattered cells */}
                  <span className="md:hidden block font-mono text-tiny text-low truncate mt-0.5">
                    {providerLabel(a.provider)}
                    {a.plan ? ` · ${a.plan}` : ""} · {fmtInt(a.requests_24h ?? 0)} req · {tok24} tok
                  </span>
                </div>
                <span className="hidden md:block w-24 font-mono text-tiny text-mid">{providerLabel(a.provider)}</span>
                {a.plan && <span className="hidden md:block font-mono text-tiny text-low">{a.plan}</span>}
                <span className="hidden md:block font-mono text-tiny text-mid tabular w-20">{fmtInt(a.requests_24h ?? 0)} req</span>
                <span className="hidden md:block font-mono text-tiny text-mid tabular w-24">{tok24} tok</span>
                <span className="flex flex-wrap items-center gap-x-3 gap-y-1 font-mono text-tiny w-full md:w-auto">
                  {a.limits?.primary && <WindowBar limit={a.limits.primary} />}
                  {a.limits?.secondary && <WindowBar limit={a.limits.secondary} />}
                </span>
                <span className="hidden md:block flex-1" />
                {confirmId === a.id ? (
                  <span className="flex flex-wrap items-center gap-1.5 md:ml-auto">
                    <span className="text-tiny text-mid">Remove {a.label}? Its traffic stops now.</span>
                    <OpButton onClick={() => setConfirmId(null)} disabled={busyId !== null}>
                      Keep
                    </OpButton>
                    <OpButton
                      danger
                      disabled={busyId !== null}
                      onClick={() => {
                        setConfirmId(null);
                        void act(a.id, "Account removed", () => api.deleteAccount(a.id));
                      }}
                    >
                      {busyId === a.id ? "Removing…" : "Remove"}
                    </OpButton>
                  </span>
                ) : (
                  <span className="flex gap-1.5 shrink-0 md:ml-auto">
                    <OpButton
                      disabled={busyId !== null}
                      onClick={() =>
                        act(a.id, a.state === "paused" ? "Resumed" : "Paused", () =>
                          a.state === "paused" ? api.resumeAccount(a.id) : api.pauseAccount(a.id),
                        )
                      }
                    >
                      {a.state === "paused" ? "Resume" : "Pause"}
                    </OpButton>
                    <OpButton className="ghost-danger" disabled={busyId !== null} onClick={() => setConfirmId(a.id)}>
                      Remove
                    </OpButton>
                  </span>
                )}
              </div>
            );
          })}
        </div>
      )}
      <AddAccount onDone={reload} />
    </Section>
  );
}

/** One quota window as a bar, not a clause — same shape as the Usage gauges. */
function WindowBar({ limit }: { limit: NonNullable<Account["limits"]>["primary"] }) {
  if (!limit) return null;
  const pct = Math.max(0, Math.min(100, limit.percent_used));
  const lamp = pct >= 90 ? "var(--color-err)" : pct >= 50 ? "var(--color-warn)" : "var(--color-ok)";
  return (
    <span
      className="flex items-center gap-2 font-mono text-tiny text-low"
      title={`${shortDuration(limit.window_seconds)} window · resets ${shortDuration(limit.resets_in_seconds)}`}
    >
      <span className="tabular">{shortDuration(limit.window_seconds)}</span>
      <span className="w-16 h-1 rounded-full bg-line overflow-hidden">
        <i className="block h-full rounded-full" style={{ width: `${pct}%`, background: lamp }} />
      </span>
      <span className="tabular" style={{ color: lamp }}>
        {Math.round(pct)}% used
      </span>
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
    <div className="flex flex-wrap items-center gap-2 pt-4">
      <span className="font-mono text-tiny text-low">Add account</span>
      <Dropdown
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
          <OpButton onClick={() => void start()} disabled={phase !== "idle"}>
            {phase === "idle" ? "Sign in" : phase === "starting" ? "Starting…" : "Waiting…"}
          </OpButton>
          {phase === "waiting" && <OpButton onClick={() => void cancel()}>Cancel</OpButton>}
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
            className="bg-bg1 border border-line rounded-ctrl px-2.5 py-1.5 font-mono text-[12px] text-hi min-h-11 md:min-h-[34px] w-56"
            aria-label="API key"
          />
          <OpButton onClick={() => void connectKey()} disabled={keyBusy}>
            {keyBusy ? "Connecting…" : "Connect"}
          </OpButton>
        </>
      )}
      {prompt && (prompt.url !== "" || prompt.code !== "") && (
        <span className="font-mono text-tiny text-mid">
          {prompt.url && (
            <a
              href={prompt.url}
              target="_blank"
              rel="noreferrer"
              className="underline underline-offset-2"
              style={{ color: "var(--color-ok)" }}
            >
              open {prompt.url.replace(/^https?:\/\//, "")}
            </a>
          )}
          {prompt.code && <> · code {prompt.code}</>}
        </span>
      )}
      {progress && <span className="font-mono text-tiny text-low">{progress}</span>}
      {failure && (
        <span className="font-mono text-tiny" style={{ color: "var(--color-err)" }}>
          {failure}
        </span>
      )}
    </div>
  );
}

/* ---------- api keys ---------- */

function KeysSection({ res, reload }: { res: Resource<ApiKey[]>; reload: () => void }) {
  const toast = useToast();
  const [creating, setCreating] = useState(false);
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [confirmRevoke, setConfirmRevoke] = useState<string | null>(null);
  const [minted, setMinted] = useState<{ raw: string; name: string } | null>(null);
  const [copied, setCopied] = useState(false);
  const [overwrite, setOverwrite] = useState(false);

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
    <Section
      icon="wrench"
      title="API keys"
      right={
        <OpButton onClick={() => setCreating((v) => !v)} disabled={busy}>
          {creating ? "Cancel" : "Create key"}
        </OpButton>
      }
    >
      {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
      {creating && (
        <div className="flex flex-wrap items-center gap-2 pb-3">
          <input
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="box-or-client"
            disabled={busy}
            className={`${FIELD} w-48`}
            onKeyDown={(e) => {
              if (e.key === "Enter" && !busy) void create();
            }}
          />
          <OpButton onClick={() => void create()} disabled={busy}>
            {busy ? "Creating…" : "Create"}
          </OpButton>
        </div>
      )}
      {overwrite && (
        <div className="mb-3 flex flex-wrap items-center gap-2">
          <span className="text-caption" style={{ color: "var(--color-warn)" }}>
            {minted ? `Key ${minted.name} is still on screen — creating another replaces it.` : "Creating another key replaces the one on screen."}
          </span>
          <OpButton danger onClick={() => void create(true)} disabled={busy}>
            Create anyway
          </OpButton>
          <OpButton onClick={() => setOverwrite(false)} disabled={busy}>
            Cancel
          </OpButton>
        </div>
      )}
      {minted && (
        <div className="mb-3 bg-bg2 border border-line2 rounded-panel p-3">
          <p className="font-mono text-tiny text-low mb-1">
            Copy this key now — it is shown once and clears in two minutes.
          </p>
          <code className="block font-mono text-[12px] break-all select-all" style={{ color: "var(--color-ok)" }}>
            {minted.raw}
          </code>
          <div className="flex gap-1.5 mt-2.5">
            <OpButton onClick={() => void copy()}>{copied ? "Copied" : "Copy key"}</OpButton>
            <OpButton onClick={dismissKey}>Done</OpButton>
          </div>
        </div>
      )}
      {res.data === null ? (
        !res.error && <Skeleton h={120} />
      ) : res.data.length === 0 ? (
        <Empty note="No API keys yet — a machine needs one before it can send requests" />
      ) : (
        <div className="ledger">
          {res.data.map((k) => (
            <div key={k.name} className="flex flex-wrap md:flex-nowrap items-center gap-x-5 gap-y-1 py-3 border-b border-line">
              <i
                className="w-[7px] h-[7px] rounded-full shrink-0"
                style={{ background: k.disabled ? "var(--color-low)" : "var(--color-ok)" }}
              />
              <span className="min-w-0 max-w-full md:w-48 md:truncate font-mono text-[13px] text-hi" title={k.name}>{k.name}</span>
              <span className="font-mono text-tiny text-mid md:w-56">
                used {k.last_used ? fmtStamp(new Date(k.last_used)) : "never"}
              </span>
              {k.accounts && k.accounts.length > 0 && (
                <span className="font-mono text-tiny text-low truncate md:max-w-52">
                  only {k.accounts.join(", ")}
                </span>
              )}
              <span className="flex-1" />
              {confirmRevoke === k.name ? (
                <span className="flex flex-wrap items-center gap-1.5">
                  <span className="text-tiny text-mid">Revoke {k.name}? Anything using it starts failing.</span>
                  <OpButton onClick={() => setConfirmRevoke(null)} disabled={busyKey !== null}>
                    Keep
                  </OpButton>
                  <OpButton
                    danger
                    disabled={busyKey !== null}
                    onClick={() => void act(k.name, "Key revoked", () => api.revokeKey(k.name))}
                  >
                    {busyKey === k.name ? "Revoking…" : "Revoke"}
                  </OpButton>
                </span>
              ) : (
                <span className="flex gap-1.5">
                  <OpButton
                    disabled={busyKey !== null}
                    onClick={() =>
                      act(k.name, k.disabled ? "Enabled" : "Disabled", () => api.setKeyDisabled(k.name, !k.disabled))
                    }
                  >
                    {k.disabled ? "Enable" : "Disable"}
                  </OpButton>
                  <OpButton className="ghost-danger" disabled={busyKey !== null} onClick={() => setConfirmRevoke(k.name)}>
                    Revoke
                  </OpButton>
                </span>
              )}
            </div>
          ))}
        </div>
      )}
    </Section>
  );
}

/* ---------- environments ---------- */

function EnvironmentsSection({ res, onRemoved }: { res: Resource<Environment[]>; onRemoved: () => void }) {
  const toast = useToast();
  const [busyId, setBusyId] = useState<number | null>(null);
  const [confirmId, setConfirmId] = useState<number | null>(null);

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
      setConfirmId(null);
    }
  };

  return (
    <Section icon="tower" title="Environments">
      {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
      {res.data === null ? (
        !res.error && <Skeleton h={80} />
      ) : res.data.length === 0 ? (
        <Empty note="No environments yet — run the connect one-liner on a machine" />
      ) : (
        <div className="ledger">
          {res.data.map((e) => (
            <div key={e.id} className="flex flex-wrap md:flex-nowrap items-center gap-x-5 gap-y-1 py-3 border-b border-line">
              <i
                className="w-[7px] h-[7px] rounded-full shrink-0"
                style={{ background: e.key_disabled ? "var(--color-low)" : "var(--color-ok)" }}
              />
              <span className="w-36 text-small text-hi">{e.name}</span>
              <span className="font-mono text-[12px] text-mid md:w-40">
                {e.platform} · {e.client_version}
              </span>
              <span className="font-mono text-tiny text-mid tabular md:w-40">{fmtInt(e.requests)} req</span>
              <span className="font-mono text-tiny text-low">
                seen {e.last_seen_at ? fmtStamp(new Date(e.last_seen_at)) : "never"}
              </span>
              <span className="flex-1" />
              {confirmId === e.id ? (
                <span className="flex flex-wrap items-center gap-1.5">
                  <span className="text-tiny text-mid">
                    Remove {e.name}? Its consumer key is revoked — the machine stops reporting.
                  </span>
                  <OpButton onClick={() => setConfirmId(null)} disabled={busyId !== null}>
                    Keep
                  </OpButton>
                  <OpButton danger disabled={busyId !== null} onClick={() => void remove(e)}>
                    {busyId === e.id ? "Removing…" : "Remove"}
                  </OpButton>
                </span>
              ) : (
                <OpButton className="ghost-danger" disabled={busyId !== null} onClick={() => setConfirmId(e.id)}>
                  Remove
                </OpButton>
              )}
            </div>
          ))}
        </div>
      )}
    </Section>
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

  // Escape closes the drawer; with a draft it asks first.
  useEffect(() => {
    if (!drawer) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") requestClose();
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [drawer, draft]);

  return (
    <Section
      icon="layers"
      title="Models"
      sub={res.data === null ? undefined : `${visibleCount} of ${catalog.length} models enabled`}
      right={
        <OpButton
          onClick={() => {
            setSaveError(null);
            setConfirmDiscard(false);
            setDrawer(true);
          }}
          disabled={saving}
        >
          Edit visibility
        </OpButton>
      }
    >
      {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
      {res.data === null ? (
        !res.error && <Skeleton h={80} />
      ) : catalog.length === 0 ? (
        <Empty
          note="No models listed — the provider catalogs returned nothing"
          action={<OpButton onClick={() => void res.load()}>Retry</OpButton>}
        />
      ) : (
        <>
          <p className="font-mono text-tiny text-low">
            {fmtInt(catalog.length - visibleCount)} models hidden. Hidden models return errors if requested.
            {unknownHidden.length > 0 && ` ${fmtInt(unknownHidden.length)} enabled ids are not in any catalog.`}
          </p>
          {unknownHidden.length > 0 && (
            <div className="ledger mt-3">
              {unknownHidden.map((id) => (
                <div key={id} className="flex items-center justify-between gap-2 py-1.5 border-b border-line">
                  <span className="font-mono text-tiny text-mid truncate">{id}</span>
                  <OpButton onClick={() => void unhide(id)} disabled={saving}>
                    Show
                  </OpButton>
                </div>
              ))}
            </div>
          )}
        </>
      )}

      {/* visibility drawer */}
      {drawer && (
        <div className="fixed inset-0 z-50" role="dialog" aria-modal="true" aria-label="Model visibility">
          <div
            className="absolute inset-0 bg-black/60"
            onClick={() => requestClose()}
            aria-hidden="true"
          />
          <div className="absolute right-0 inset-y-0 w-full max-w-md bg-bg1 border-l border-line flex flex-col">
            <div className="flex items-center justify-between gap-3 px-4 h-14 border-b border-line">
              <div className="min-w-0">
                <p className="text-[15px] font-medium text-hi leading-tight">Model visibility</p>
                <p className="font-mono text-tiny text-low mt-0.5">
                  {visibleCount} of {catalog.length} enabled
                  {draft.size > 0 ? ` · ${draft.size} unsaved` : ""}
                </p>
              </div>
              <OpButton onClick={() => requestClose()}>Close</OpButton>
            </div>
            <div className="px-4 py-3 border-b border-line space-y-2">
              <input
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="search models"
                aria-label="Search models"
                className="w-full bg-bg1 border border-line rounded-ctrl px-2.5 py-1.5 font-mono text-[12px] text-hi min-h-[34px]"
              />
              <div className="flex flex-wrap gap-1.5">
                <button
                  className={`chip-btn${tab === "all" ? " on" : ""}`}
                  aria-pressed={tab === "all"}
                  onClick={() => setTab("all")}
                >
                  all
                </button>
                {providers.map((p) => (
                  <button
                    key={p}
                    className={`chip-btn${tab === p ? " on" : ""}`}
                    aria-pressed={tab === p}
                    onClick={() => setTab(p)}
                  >
                    {providerLabel(p)}
                  </button>
                ))}
              </div>
            </div>
            <div className="flex-1 overflow-y-auto px-4 py-2">
              {shownProviders.map((prov) => {
                const list = (byProvider.get(prov) ?? []).filter(matches);
                if (list.length === 0) return null;
                return (
                  <div key={prov} className="mb-4">
                    <div className="flex items-center gap-2 mb-1">
                      <i className="w-[7px] h-[7px] rounded-full" style={{ background: providerColor(prov) }} />
                      <span className="font-mono text-tiny text-mid">{providerLabel(prov)}</span>
                    </div>
                    <div className="ledger">
                      {list.map((m) => (
                        <label
                          key={qualified(m)}
                          className="flex items-center gap-3 py-1.5 border-b border-line cursor-pointer min-h-11"
                        >
                          <input
                            type="checkbox"
                            checked={visibleOf(m)}
                            onChange={() => toggle(qualified(m), visibleOf(m))}
                            className="accent-ok chk"
                          />
                          <span className="font-mono text-[13px] text-mid truncate">{qualified(m)}</span>
                        </label>
                      ))}
                    </div>
                  </div>
                );
              })}
            </div>
            <div className="border-t border-line px-4 py-3 space-y-2">
              {saveError && (
                <p className="font-mono text-tiny" style={{ color: "var(--color-err)" }}>
                  {saveError}
                </p>
              )}
              {confirmDiscard && (
                <div className="flex items-center justify-between gap-2 bg-bg2 border border-line2 rounded-ctrl px-3 py-2">
                  <span className="text-caption text-mid">Discard {draft.size} unsaved changes?</span>
                  <span className="flex gap-1.5">
                    <OpButton onClick={() => setConfirmDiscard(false)}>Keep editing</OpButton>
                    <OpButton
                      onClick={() => {
                        setDraft(new Map());
                        setConfirmDiscard(false);
                        setDrawer(false);
                      }}
                    >
                      Discard
                    </OpButton>
                  </span>
                </div>
              )}
              <div className="flex gap-1.5 justify-end">
                <OpButton
                  onClick={() => {
                    setDraft(new Map());
                    setConfirmDiscard(false);
                    setDrawer(false);
                  }}
                  disabled={saving}
                >
                  Cancel
                </OpButton>
                <OpButton onClick={() => void save()} disabled={saving || draft.size === 0}>
                  {saving ? "Saving…" : `Save ${draft.size} change${draft.size === 1 ? "" : "s"}`}
                </OpButton>
              </div>
            </div>
          </div>
        </div>
      )}
    </Section>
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
      <Section icon="trend" title="Routing">
        {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
        {!res.error && <Skeleton h={60} />}
      </Section>
    );
  }

  const pins = Object.entries(routing.model_providers ?? {});

  return (
    <Section
      icon="trend"
      title="Routing"
      right={
        <OpButton onClick={() => void save()} disabled={saving}>
          {saving ? "Saving…" : "Save"}
        </OpButton>
      }
    >
      {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
      {saveError && (
        <p className="font-mono text-tiny pb-2" style={{ color: "var(--color-err)" }}>
          {saveError}
        </p>
      )}
      <div className="flex flex-wrap items-end gap-x-8 gap-y-4 py-2">
        <label className="block">
          <span className="block font-mono text-tiny text-low mb-1.5">Accounts</span>
          <Dropdown
            ariaLabel="Accounts"
            items={[
              { value: "fill-first", label: "Use one account until it's full" },
              { value: "round-robin", label: "Spread requests across accounts" },
            ]}
            value={routing.strategy}
            onChange={(v) => res.set({ ...routing, strategy: v })}
          />
        </label>
        <label className="flex items-center gap-2 pb-1.5 min-h-11 md:min-h-0">
          <input
            type="checkbox"
            checked={routing.session_affinity}
            onChange={(e) => res.set({ ...routing, session_affinity: e.target.checked })}
            className="accent-ok chk"
          />
          <span className="text-small text-mid">Keep sessions on one account</span>
        </label>
        <NumField
          label="Failover attempts"
          value={routing.failover.max_attempts}
          min={1}
          onChange={(v) => res.set({ ...routing, failover: { ...routing.failover, max_attempts: v } })}
        />
        <label className="block">
          <span className="block font-mono text-tiny text-low mb-1.5">Cooldown</span>
          <input
            value={cooldownEdit ?? shortCooldown(routing?.failover.cooldown ?? "")}
            onFocus={() => setCooldownEdit(routing?.failover.cooldown ?? "")}
            onBlur={() => setCooldownEdit(null)}
            onChange={(e) => {
              const text = e.target.value;
              setCooldownEdit(text);
              if (routing && isDuration(text)) res.set({ ...routing, failover: { ...routing.failover, cooldown: text } });
            }}
            placeholder="5m"
            className={`${FIELD} w-24 tabular`}
            style={isDuration(cooldown) ? undefined : { borderColor: "rgb(238 106 96 / 0.5)" }}
          />
          <span className="block font-mono text-tiny text-low mt-1">{!isDuration(cooldown) && "5m, 90s or 1h"}</span>
        </label>
        {pins.length > 0 && (
          <label className="block">
            <span className="block font-mono text-tiny text-low mb-1.5">Pinned routes</span>
            <div className="font-mono text-tiny text-mid space-y-0.5">
              {pins.map(([m, p]) => (
                <div key={m}>
                  {m} → {p}
                </div>
              ))}
            </div>
          </label>
        )}
      </div>
    </Section>
  );
}

const DURATION_RE = /^(\d+(?:\.\d+)?(?:ms|h|m|s))+$/;

function isDuration(v: string): boolean {
  return DURATION_RE.test(v.trim());
}

/** The engine's spelling ("5m0s") rendered as one clean unit ("5m"). */
function shortCooldown(v: string): string {
  if (!isDuration(v)) return v;
  let total = 0;
  for (const part of v.matchAll(/(\d+(?:\.\d+)?)(ms|h|m|s)/g)) {
    const n = Number(part[1]);
    total += part[2] === "h" ? n * 3600 : part[2] === "m" ? n * 60 : part[2] === "s" ? n : n / 1000;
  }
  if (total <= 0) return v;
  if (total >= 3600 && total % 3600 === 0) return `${total / 3600}h`;
  if (total >= 60) return `${Math.round(total / 60)}m`;
  return `${Math.round(total)}s`;
}

/** Integer field that never turns a cleared box into a zero: an empty input
 *  keeps the previous value (max_attempts 0 would silently kill failover). */
function NumField({
  label,
  value,
  min,
  onChange,
}: {
  label: string;
  value: number;
  min: number;
  onChange: (v: number) => void;
}) {
  // The visible text is only overridden while typing, so a cleared box keeps
  // showing empty without ever writing 0 into the config.
  const [edit, setEdit] = useState<string | null>(null);

  return (
    <label className="block">
      <span className="block font-mono text-tiny text-low mb-1.5">{label}</span>
      <input
        type="number"
        inputMode="numeric"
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
        className={`${FIELD} w-24 tabular`}
      />
    </label>
  );
}

/* ---------- settings ---------- */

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
    <Section icon="sliders" title="Access">
      {res.error && <ErrorStrip text={res.error} busy={res.busy} onRetry={() => void res.load()} />}
      {settings === null ? (
        !res.error && <Skeleton h={60} />
      ) : (
        <>
          <div className="ledger max-w-[860px]">
            {[
              ["Gateway trust", settings.auth.auth_mode === "gateway" ? "gateway trust" : "password"],
              ["Address", `${settings.bind.host}:${settings.bind.port}`],
              ...(version !== "" ? [["Version", version] as [string, string]] : []),
              ...(uptime !== null ? [["Uptime", fmtUptime(uptime)] as [string, string]] : []),
            ].map(([label, value]) => (
              <div key={label} className="flex items-baseline justify-between gap-4 py-2 border-b border-line last:border-0">
                <span className="font-mono text-tiny text-mid">{label}</span>
                <span className="font-mono text-tiny text-hi tabular truncate" title={value}>{value}</span>
              </div>
            ))}
          </div>
          {settings.first_run && (
            <p className="font-mono text-tiny mt-2" style={{ color: "var(--color-warn)" }}>
              no config.yaml yet — defaults are in use
            </p>
          )}
          <div className="flex flex-wrap items-center gap-1.5 mt-3">
            <OpButton onClick={() => setPwOpen((v) => !v)} disabled={pwBusy}>
              {pwOpen ? "Cancel" : "Change password"}
            </OpButton>
            <OpButton disabled={signingOut} onClick={() => void signOut()}>
              {signingOut ? "Signing out…" : "Sign out"}
            </OpButton>
          </div>

          {settings.auth.auth_mode === "gateway" && (
            <div className="py-2 space-y-2">
              <div className="flex flex-wrap items-center gap-2">
                <span className="font-mono text-tiny text-mid">
                  Gateway secret <span className="text-hi">{secretSet ? "set" : "not set"}</span>
                </span>
                {!confirmRotate && (
                  <OpButton onClick={() => setConfirmRotate(true)} disabled={rotating}>
                    Regenerate secret
                  </OpButton>
                )}
              </div>

              {confirmRotate && (
                <div className="flex flex-wrap items-center gap-2 bg-bg2 border border-line2 rounded-panel px-3 py-2.5">
                  <span className="text-caption text-mid max-w-xl">
                    Rotate the gateway secret? The new value is shown once and the old one stops working at the
                    gateway — until you paste the new one in, this panel and every machine behind it are locked
                    out of admin.
                  </span>
                  <OpButton danger onClick={() => void rotate()} disabled={rotating}>
                    {rotating ? "Rotating…" : "Yes, rotate"}
                  </OpButton>
                  <OpButton onClick={() => setConfirmRotate(false)} disabled={rotating}>
                    Cancel
                  </OpButton>
                </div>
              )}

              {secret && (
                <div className="bg-bg2 border border-line2 rounded-panel p-3">
                  <p className="font-mono text-tiny text-low mb-1">
                    Copy this now — the engine will not show it again. Paste it into the gateway before leaving this
                    page.
                  </p>
                  <code className="block font-mono text-[12px] break-all select-all" style={{ color: "var(--color-ok)" }}>
                    {secret}
                  </code>
                  <div className="flex gap-1.5 mt-2.5">
                    <OpButton onClick={() => void copySecret()}>{copied ? "Copied" : "Copy secret"}</OpButton>
                    <OpButton
                      onClick={() => {
                        setSecret("");
                        setCopied(false);
                      }}
                    >
                      Done
                    </OpButton>
                  </div>
                </div>
              )}
              {rotated && !secret && (
                <p className="font-mono text-tiny text-low">
                  Rotated — the gateway keeps the old value until you update it.
                </p>
              )}
            </div>
          )}

          {pwOpen && (
            <div className="flex flex-wrap items-center gap-2 pb-2">
              <input
                type="password"
                value={current}
                onChange={(e) => setCurrent(e.target.value)}
                placeholder="current"
                disabled={pwBusy}
                className={`${FIELD} w-44`}
              />
              <input
                type="password"
                value={next}
                onChange={(e) => setNext(e.target.value)}
                placeholder="new"
                disabled={pwBusy}
                className={`${FIELD} w-44`}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && !pwBusy) void savePassword();
                }}
              />
              <OpButton onClick={() => void savePassword()} disabled={pwBusy}>
                {pwBusy ? "Saving…" : "Save"}
              </OpButton>
            </div>
          )}
        </>
      )}
    </Section>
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

/** Field chrome. 44px tall on phones (the CSS layer already floors the font
 *  at 16px there, which is what stops Safari zooming). */
const FIELD =
  "bg-bg1 border border-line rounded-ctrl px-2.5 py-1.5 font-mono text-[12px] text-hi min-h-11 md:min-h-[34px] disabled:opacity-40";

function ErrorStrip({ text, onRetry, busy }: { text: string; onRetry: () => void; busy: boolean }) {
  return (
    <div className="flex flex-wrap items-center gap-3 py-2.5">
      <span className="text-caption" style={{ color: "var(--color-err)" }}>
        {text}
      </span>
      <OpButton onClick={onRetry} disabled={busy}>
        {busy ? "Retrying…" : "Retry"}
      </OpButton>
    </div>
  );
}

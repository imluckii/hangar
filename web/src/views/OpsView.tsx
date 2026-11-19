import { useCallback, useEffect, useRef, useState } from "react";
import { api } from "../api/client";
import type { Account, ApiKey, Environment, ModelInfo, Routing, Settings } from "../api/types";
import { fmtCompact, fmtInt, shortDuration } from "../lib/format";
import { providerColor, providerLabel } from "../lib/palette";
import { Empty, Section, Skeleton, statusColor } from "../components/ui";
import { useToast } from "../components/Toast";

/** Ops — pool, keys, environments, models, routing, settings in one place. */
export default function OpsView() {
  const toast = useToast();
  const [accounts, setAccounts] = useState<Account[] | null>(null);
  const [keys, setKeys] = useState<ApiKey[] | null>(null);
  const [envs, setEnvs] = useState<Environment[] | null>(null);
  const [models, setModels] = useState<ModelInfo[] | null>(null);
  const [routing, setRouting] = useState<Routing | null>(null);
  const [settings, setSettings] = useState<Settings | null>(null);

  const reloadPool = useCallback(() => {
    api.accounts().then(setAccounts).catch(() => setAccounts([]));
    api.keys().then(setKeys).catch(() => setKeys([]));
    api.environments().then(setEnvs).catch(() => setEnvs([]));
  }, []);

  useEffect(() => {
    reloadPool();
    api.models().then(setModels).catch(() => setModels([]));
    api.routing().then(setRouting).catch(() => null);
    api.settings().then(setSettings).catch(() => setSettings(null));
    const poll = setInterval(reloadPool, 30_000);
    return () => clearInterval(poll);
  }, [reloadPool]);

  return (
    <div className="px-4 md:px-7 pt-5 md:pt-7 pb-24 md:pb-12 max-w-[1400px] mx-auto rise space-y-10">
      <h1 className="text-lead font-semibold tracking-tight leading-none">Ops</h1>

      <PoolSection accounts={accounts} reload={reloadPool} />
      <KeysSection keys={keys} reload={reloadPool} />
      <EnvironmentsSection envs={envs} reload={reloadPool} />
      <ModelsSection models={models} reload={() => api.models().then(setModels)} />
      <RoutingSection routing={routing} setRouting={setRouting} />
      <SettingsSection settings={settings} reload={() => api.settings().then(setSettings)} toast={toast} />
    </div>
  );
}

/* ---------- pool ---------- */

function PoolSection({ accounts, reload }: { accounts: Account[] | null; reload: () => void }) {
  const toast = useToast();
  const act = async (label: string, fn: () => Promise<unknown>) => {
    try {
      await fn();
      toast("ok", label);
      reload();
    } catch (e) {
      toast("err", e instanceof Error ? e.message : "Failed");
    }
  };

  return (
    <Section icon="boxes" title="Pool" desc="Accounts serving the pool right now">
      {accounts === null ? (
        <Skeleton h={140} />
      ) : accounts.length === 0 ? (
        <Empty note="No accounts — add one below" />
      ) : (
        <div className="ledger">
          {accounts.map((a) => (
            <div key={a.id} className="flex flex-wrap md:flex-nowrap items-center gap-x-5 gap-y-1 py-3 border-b border-line">
              <i className="w-[7px] h-[7px] rounded-full shrink-0" style={{ background: statusColor(a.state) }} />
              <span className="w-40 truncate text-small text-hi" title={a.id}>
                {a.label}
              </span>
              <span className="w-28 font-mono text-tiny text-mid">{providerLabel(a.provider)}</span>
              {a.plan && <span className="font-mono text-tiny text-low">{a.plan}</span>}
              <span className="font-mono text-tiny text-mid tabular md:w-28">
                {fmtInt(a.requests_24h ?? 0)} req 24h
              </span>
              <span className="font-mono text-tiny text-mid tabular md:w-32">
                {fmtCompact((a.tokens_in_24h ?? 0) + (a.tokens_out_24h ?? 0))} tok 24h
              </span>
              {a.limits?.primary && (
                <span className="font-mono text-tiny text-low tabular">
                  5h {Math.round(a.limits.primary.percent_used)}% · resets {shortDuration(a.limits.primary.resets_in_seconds)}
                </span>
              )}
              {a.limits?.secondary && (
                <span className="font-mono text-tiny text-low tabular">
                  wk {Math.round(a.limits.secondary.percent_used)}%
                </span>
              )}
              <span className="flex-1" />
              <span className="flex gap-1.5">
                <OpButton
                  onClick={() =>
                    act(a.state === "paused" ? "Resumed" : "Paused", () =>
                      a.state === "paused" ? api.resumeAccount(a.id) : api.pauseAccount(a.id),
                    )
                  }
                >
                  {a.state === "paused" ? "Resume" : "Pause"}
                </OpButton>
                <OpButton danger onClick={() => act("Account removed", () => api.deleteAccount(a.id))}>
                  Remove
                </OpButton>
              </span>
            </div>
          ))}
        </div>
      )}
      <AddAccount onDone={reload} />
    </Section>
  );
}

function AddAccount({ onDone }: { onDone: () => void }) {
  const toast = useToast();
  const [provider, setProvider] = useState("codex");
  const [busy, setBusy] = useState(false);
  const [code, setCode] = useState<{ url: string; userCode: string } | null>(null);
  const pollRef = useRef<ReturnType<typeof setInterval> | null>(null);

  useEffect(() => () => {
    if (pollRef.current) clearInterval(pollRef.current);
  }, []);

  const start = async () => {
    setBusy(true);
    try {
      const d = await api.deviceLoginStart(provider);
      setCode({ url: d.verification_url ?? "", userCode: d.user_code ?? "" });
      pollRef.current = setInterval(async () => {
        try {
          const p = await api.deviceLoginPoll(d.device_code);
          if (p.status === "completed") {
            if (pollRef.current) clearInterval(pollRef.current);
            setCode(null);
            setBusy(false);
            toast("ok", "Account added");
            onDone();
          } else if (p.status === "expired" || p.status === "failed") {
            if (pollRef.current) clearInterval(pollRef.current);
            setCode(null);
            setBusy(false);
            toast("err", "Login didn't finish");
          }
        } catch {
          /* keep polling */
        }
      }, (d.interval_sec ?? 5) * 1000);
    } catch (e) {
      toast("err", e instanceof Error ? e.message : "Login failed to start");
      setBusy(false);
    }
  };

  return (
    <div className="flex flex-wrap items-center gap-2 pt-4">
      <span className="font-mono text-tiny text-low">Add account</span>
      <select
        value={provider}
        onChange={(e) => setProvider(e.target.value)}
        className="bg-bg1 border border-line rounded-ctrl px-2.5 py-1.5 font-mono text-[12px] text-hi"
      >
        <option value="codex">codex</option>
        <option value="grok">grok</option>
        <option value="opencode-go">opencode-go</option>
        <option value="zai">zai</option>
      </select>
      <OpButton onClick={start} disabled={busy}>
        {busy ? "Waiting…" : "Sign in"}
      </OpButton>
      {code && (
        <span className="font-mono text-tiny text-mid">
          {code.url && (
            <a href={code.url} target="_blank" rel="noreferrer" className="underline underline-offset-2" style={{ color: "var(--color-ok)" }}>
              open {code.url.replace(/^https?:\/\//, "")}
            </a>
          )}
          {code.userCode && <> · code {code.userCode}</>}
        </span>
      )}
    </div>
  );
}

/* ---------- keys ---------- */

function KeysSection({ keys, reload }: { keys: ApiKey[] | null; reload: () => void }) {
  const toast = useToast();
  const [minting, setMinting] = useState(false);
  const [name, setName] = useState("");
  const [minted, setMinted] = useState("");

  const mint = async () => {
    if (!name.trim()) return;
    try {
      const r = await api.mintKey(name.trim());
      setMinted(r.raw);
      setName("");
      setMinting(false);
      toast("ok", `Key ${name.trim()} minted`);
      reload();
    } catch (e) {
      toast("err", e instanceof Error ? e.message : "Mint failed");
    }
  };

  return (
    <Section icon="wrench" title="API keys" desc="Consumer keys and their last use"
      right={
        <OpButton onClick={() => setMinting((v) => !v)}>
          {minting ? "Cancel" : "Mint key"}
        </OpButton>
      }>
      {minting && (
        <div className="flex flex-wrap items-center gap-2 pb-3">
          <input
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="box-or-client"
            className="bg-bg1 border border-line rounded-ctrl px-2.5 py-1.5 font-mono text-[12px] text-hi w-48"
            onKeyDown={(e) => e.key === "Enter" && mint()}
          />
          <OpButton onClick={mint}>Create</OpButton>
        </div>
      )}
      {minted && (
        <div className="mb-3 bg-bg2 border border-line2 rounded-panel p-3">
          <p className="font-mono text-tiny text-low mb-1">Copy now — shown once</p>
          <code className="font-mono text-[12px] break-all select-all" style={{ color: "var(--color-ok)" }}>
            {minted}
          </code>
        </div>
      )}
      {keys === null ? (
        <Skeleton h={120} />
      ) : (
        <div className="ledger">
          {keys.map((k) => (
            <div key={k.name} className="flex flex-wrap md:flex-nowrap items-center gap-x-5 gap-y-1 py-3 border-b border-line">
              <i className="w-[7px] h-[7px] rounded-full shrink-0" style={{ background: k.disabled ? "var(--color-low)" : "var(--color-ok)" }} />
              <span className="w-44 truncate font-mono text-[13px] text-hi">{k.name}</span>
              <span className="font-mono text-tiny text-mid md:w-56">
                last used {k.last_used ? k.last_used.slice(5, 16).replace("T", " ") : "never"}
              </span>
              {k.accounts && k.accounts.length > 0 && (
                <span className="font-mono text-tiny text-low truncate md:max-w-52">
                  scope {k.accounts.join(", ")}
                </span>
              )}
              <span className="flex-1" />
              <span className="flex gap-1.5">
                <OpButton
                  onClick={async () => {
                    try {
                      await api.setKeyDisabled(k.name, !k.disabled);
                      toast("ok", k.disabled ? "Enabled" : "Disabled");
                      reload();
                    } catch (e) {
                      toast("err", e instanceof Error ? e.message : "Failed");
                    }
                  }}
                >
                  {k.disabled ? "Enable" : "Disable"}
                </OpButton>
                <OpButton
                  danger
                  onClick={async () => {
                    try {
                      await api.revokeKey(k.name);
                      toast("ok", "Key revoked");
                      reload();
                    } catch (e) {
                      toast("err", e instanceof Error ? e.message : "Failed");
                    }
                  }}
                >
                  Revoke
                </OpButton>
              </span>
            </div>
          ))}
        </div>
      )}
    </Section>
  );
}

/* ---------- environments ---------- */

function EnvironmentsSection({ envs, reload }: { envs: Environment[] | null; reload: () => void }) {
  const toast = useToast();
  return (
    <Section icon="tower" title="Environments" desc="Machines enrolled on the connect flow">
      {envs === null ? (
        <Skeleton h={80} />
      ) : envs.length === 0 ? (
        <Empty note="No machines enrolled — hand a box the connect one-liner" />
      ) : (
        <div className="ledger">
          {envs.map((e) => (
            <div key={e.id} className="flex flex-wrap md:flex-nowrap items-center gap-x-5 gap-y-1 py-3 border-b border-line">
              <i className="w-[7px] h-[7px] rounded-full shrink-0" style={{ background: e.key_disabled ? "var(--color-low)" : "var(--color-ok)" }} />
              <span className="w-36 text-small text-hi">{e.name}</span>
              <span className="font-mono text-tiny text-mid md:w-40">{e.platform} · {e.client_version}</span>
              <span className="font-mono text-tiny text-mid tabular md:w-40">{fmtInt(e.requests)} requests</span>
              <span className="font-mono text-tiny text-low">seen {e.last_seen_at.slice(5, 16).replace("T", " ")}</span>
              <span className="flex-1" />
              <OpButton
                danger
                onClick={async () => {
                  try {
                    await api.deleteEnvironment(e.id);
                    toast("ok", "Environment removed");
                    reload();
                  } catch (err) {
                    toast("err", err instanceof Error ? err.message : "Failed");
                  }
                }}
              >
                Remove
              </OpButton>
            </div>
          ))}
        </div>
      )}
    </Section>
  );
}

/* ---------- models ---------- */

function ModelsSection({ models, reload }: { models: ModelInfo[] | null; reload: () => void }) {
  const toast = useToast();
  const [open, setOpen] = useState(false);
  const [draft, setDraft] = useState<Map<string, boolean>>(new Map());

  if (models === null) {
    return (
      <Section icon="layers" title="Models" desc="What every picker is allowed to show">
        <Skeleton h={80} />
      </Section>
    );
  }

  const visibleCount = models.filter((m) => m.visible).length;

  const toggle = (id: string) => {
    setDraft((prev) => {
      const next = new Map(prev);
      const cur = next.has(id) ? next.get(id)! : models.find((m) => qualified(m) === id)?.visible ?? false;
      next.set(id, !cur);
      return next;
    });
  };
  const visibleOf = (m: ModelInfo) => (draft.has(qualified(m)) ? draft.get(qualified(m))! : m.visible);

  const save = async () => {
    if (draft.size === 0) return;
    const hidden = models
      .filter((m) => (draft.has(qualified(m)) ? draft.get(qualified(m))! : m.visible) === false)
      .map(qualified);
    try {
      await api.setModelsHidden(hidden);
      toast("ok", "Visibility saved");
      setDraft(new Map());
      reload();
    } catch (e) {
      toast("err", e instanceof Error ? e.message : "Save failed");
    }
  };

  const byProvider = new Map<string, ModelInfo[]>();
  for (const m of models) {
    if (!byProvider.has(m.provider)) byProvider.set(m.provider, []);
    byProvider.get(m.provider)!.push(m);
  }

  return (
    <Section icon="layers" title={`Models · ${visibleCount}/${models.length} visible`} desc="What every picker is allowed to show"
      right={
        <span className="flex gap-1.5">
          <OpButton onClick={() => setOpen((v) => !v)}>{open ? "Close" : "Manage"}</OpButton>
          {open && draft.size > 0 && <OpButton onClick={save}>Save</OpButton>}
        </span>
      }>
      {!open ? (
        <p className="font-mono text-tiny text-low">Hidden ids 404 on use and drop from every picker — manage with care</p>
      ) : (
        <div className="grid md:grid-cols-2 gap-x-10">
          {[...byProvider.entries()].map(([prov, list]) => (
            <div key={prov} className="mb-4">
              <div className="flex items-center gap-2 mb-1.5">
                <i className="w-[7px] h-[7px] rounded-full" style={{ background: providerColor(prov) }} />
                <span className="font-mono text-tiny text-mid">{prov}</span>
              </div>
              <div className="ledger">
                {list.map((m) => (
                  <label key={qualified(m)} className="flex items-center gap-2.5 py-1.5 border-b border-line cursor-pointer">
                    <input
                      type="checkbox"
                      checked={visibleOf(m)}
                      onChange={() => toggle(qualified(m))}
                      className="accent-[#3fcf8e]"
                    />
                    <span className="font-mono text-[12px] text-mid truncate">{qualified(m)}</span>
                  </label>
                ))}
              </div>
            </div>
          ))}
        </div>
      )}
    </Section>
  );
}

const qualified = (m: ModelInfo) => `${m.provider}/${m.id}`;

/* ---------- routing ---------- */

function RoutingSection({ routing, setRouting }: { routing: Routing | null; setRouting: (r: Routing) => void }) {
  const toast = useToast();
  if (!routing) {
    return (
      <Section icon="trend" title="Routing" desc="How a request picks an account">
        <Skeleton h={60} />
      </Section>
    );
  }
  const save = async () => {
    try {
      const next = await api.updateRouting(routing);
      setRouting(next);
      toast("ok", "Routing saved");
    } catch (e) {
      toast("err", e instanceof Error ? e.message : "Save failed");
    }
  };
  return (
    <Section icon="trend" title="Routing" desc="How a request picks an account"
      right={<OpButton onClick={save}>Save</OpButton>}>
      <div className="flex flex-wrap items-end gap-x-8 gap-y-4 py-2">
        <label className="block">
          <span className="block font-mono text-tiny text-low mb-1.5">Strategy</span>
          <select
            value={routing.strategy}
            onChange={(e) => setRouting({ ...routing, strategy: e.target.value })}
            className="bg-bg1 border border-line rounded-ctrl px-2.5 py-1.5 font-mono text-[12px] text-hi"
          >
            <option value="fill-first">fill-first</option>
            <option value="round-robin">round-robin</option>
            <option value="least-used">least-used</option>
          </select>
        </label>
        <label className="flex items-center gap-2 pb-1.5">
          <input
            type="checkbox"
            checked={routing.session_affinity}
            onChange={(e) => setRouting({ ...routing, session_affinity: e.target.checked })}
            className="accent-[#3fcf8e]"
          />
          <span className="text-small text-mid">Session affinity</span>
        </label>
        <NumField
          label="Failover attempts"
          value={routing.failover.max_attempts}
          onChange={(v) => setRouting({ ...routing, failover: { ...routing.failover, max_attempts: v } })}
        />
        <NumField
          label="Cooldown (s)"
          value={durToSeconds(routing.failover.cooldown)}
          onChange={(v) => setRouting({ ...routing, failover: { ...routing.failover, cooldown: `${v}s` } })}
        />
        {Object.keys(routing.model_providers).length > 0 && (
          <span className="font-mono text-tiny text-low pb-1.5">
            pinned {Object.entries(routing.model_providers).map(([m, p]) => `${m}→${p}`).join(" · ")}
          </span>
        )}
      </div>
    </Section>
  );
}

function durToSeconds(d: string): number {
  const m = d.match(/^(\d+)m(\d+)?s?$/);
  if (m) return Number(m[1]) * 60 + Number(m[2] ?? 0);
  const s = d.match(/^(\d+)s$/);
  if (s) return Number(s[1]);
  return 300;
}

function NumField({ label, value, onChange }: { label: string; value: number; onChange: (v: number) => void }) {
  return (
    <label className="block">
      <span className="block font-mono text-tiny text-low mb-1.5">{label}</span>
      <input
        type="number"
        value={value}
        min={0}
        onChange={(e) => onChange(Number(e.target.value))}
        className="bg-bg1 border border-line rounded-ctrl px-2.5 py-1.5 font-mono text-[12px] text-hi w-24 tabular"
      />
    </label>
  );
}

/* ---------- settings ---------- */

function SettingsSection({
  settings,
  reload,
  toast,
}: {
  settings: Settings | null;
  reload: () => void;
  toast: (kind: "ok" | "err", text: string) => void;
}) {
  const [secret, setSecret] = useState("");
  const [pwOpen, setPwOpen] = useState(false);
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");

  if (!settings) {
    return (
      <Section icon="gauge" title="Settings" desc="Auth, bind and secrets">
        <Skeleton h={60} />
      </Section>
    );
  }

  return (
    <Section icon="gauge" title="Settings" desc="Auth, bind and secrets">
      <div className="flex flex-wrap items-center gap-x-8 gap-y-3 py-2">
        <span className="font-mono text-tiny text-mid">
          auth <span className="text-hi">{settings.auth.auth_mode}</span>
        </span>
        <span className="font-mono text-tiny text-mid">
          bind <span className="text-hi">{settings.bind.host}:{settings.bind.port}</span>
        </span>
        {settings.auth.auth_mode === "gateway" && (
          <span className="flex items-center gap-2">
            <OpButton
              onClick={() => {
                if (secret) {
                  setSecret("");
                  return;
                }
                api.settings().then((s) => setSecret(s.auth.gateway_secret ?? ""));
              }}
            >
              {secret ? "Hide secret" : "Show secret"}
            </OpButton>
            <OpButton
              onClick={async () => {
                try {
                  await api.updateAuth("gateway", true);
                  const s = await api.settings();
                  setSecret(s.auth.gateway_secret ?? "");
                  toast("ok", "Secret regenerated — update the gateway .env");
                  reload();
                } catch (e) {
                  toast("err", e instanceof Error ? e.message : "Failed");
                }
              }}
            >
              Regenerate
            </OpButton>
            {secret && (
              <code className="font-mono text-[11px] text-mid break-all select-all max-w-72">{secret}</code>
            )}
          </span>
        )}
        <span className="flex-1" />
        <OpButton onClick={() => setPwOpen((v) => !v)}>{pwOpen ? "Cancel" : "Change password"}</OpButton>
        <OpButton
          danger
          onClick={async () => {
            try {
              await api.logout();
              window.location.reload();
            } catch {
              window.location.reload();
            }
          }}
        >
          Sign out
        </OpButton>
      </div>
      {pwOpen && (
        <div className="flex flex-wrap items-center gap-2 pb-2">
          <input
            type="password"
            value={current}
            onChange={(e) => setCurrent(e.target.value)}
            placeholder="current"
            className="bg-bg1 border border-line rounded-ctrl px-2.5 py-1.5 font-mono text-[12px] text-hi w-44"
          />
          <input
            type="password"
            value={next}
            onChange={(e) => setNext(e.target.value)}
            placeholder="new"
            className="bg-bg1 border border-line rounded-ctrl px-2.5 py-1.5 font-mono text-[12px] text-hi w-44"
          />
          <OpButton
            onClick={async () => {
              try {
                await api.setPassword(current, next);
                toast("ok", "Password changed");
                setPwOpen(false);
                setCurrent("");
                setNext("");
              } catch (e) {
                toast("err", e instanceof Error ? e.message : "Change failed");
              }
            }}
          >
            Save
          </OpButton>
        </div>
      )}
    </Section>
  );
}

function OpButton({
  children,
  onClick,
  danger,
  disabled,
}: {
  children: React.ReactNode;
  onClick?: () => void;
  danger?: boolean;
  disabled?: boolean;
}) {
  return (
    <button
      onClick={onClick}
      disabled={disabled}
      className="px-2.5 py-1 rounded-ctrl border text-[12px] font-medium transition-colors duration-150 disabled:opacity-40"
      style={{
        borderColor: danger ? "rgb(238 106 96 / 0.35)" : "var(--color-line2)",
        color: danger ? "var(--color-err)" : "var(--color-mid)",
        background: "transparent",
      }}
    >
      {children}
    </button>
  );
}

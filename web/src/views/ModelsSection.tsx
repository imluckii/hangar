import { useMemo, useRef, useState } from "react";
import { api } from "../api/client";
import type { ModelInfo, ModelsReply, VisibilityUpdate } from "../api/types";
import { ConfirmSheet, Empty, Glyph, Mark, SearchField, Sheet, Switch } from "../components/ui";
import { useToast } from "../components/useToast";
import { fmtDayTime, fmtInt } from "../lib/format";
import { providerColor, providerLabel } from "../lib/palette";

const qualified = (m: ModelInfo) => `${m.provider}/${m.id}`;
// Older engines only listed chat models.
const isChat = (m: ModelInfo) => !m.kind || m.kind === "chat";
const status = (date: string | null) => date ? fmtDayTime(new Date(date)) : "No record";

interface Props {
  data: ModelsReply;
  set: (data: ModelsReply) => void;
  busy: boolean;
  refresh: () => void;
}

export default function ModelsSection({ data, set, busy, refresh }: Props) {
  const toast = useToast();
  const [editing, setEditing] = useState<string | null>(null);
  const edit = (provider = "") => {
    setError("");
    setEditing(provider);
  };
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [prune, setPrune] = useState<[string, string[]] | null>(null);
  const catalog = useMemo(() => data.models ?? [], [data.models]);
  const chats = catalog.filter(isChat);
  const groups = useMemo(() => {
    const groups = new Map<string, ModelInfo[]>();
    for (const m of catalog) {
      if (!groups.has(m.provider)) groups.set(m.provider, []);
      groups.get(m.provider)!.push(m);
    }
    return [...groups];
  }, [catalog]);
  const unknown = data.unknown_hidden ?? [];
  const unverified = data.unverified_hidden ?? [];
  const issues = data.providers?.filter((p) => p.state === "error" || p.state === "stale") ?? [];
  const sync = data.sync?.t3;
  const pickers = data.pickers;
  const strays = Object.entries(data.relay_strays ?? {}).filter(([, ids]) => ids.length);

  const update = async (change: VisibilityUpdate) => {
    setSaving(true);
    setError("");
    try {
      set(await api.setModelsVisibility(change));
      toast("ok", "Model visibility saved");
      return true;
    } catch (e) {
      setError(e instanceof Error ? e.message : "Could not save visibility");
      return false;
    } finally {
      setSaving(false);
    }
  };

  return (
    <>
      <div className="sec-head flex-wrap">
        <h2 className="sec-title">Models</h2>
        <div className="flex items-center gap-2">
          <button className="btn btn-icon btn-sm" aria-label="Refresh catalog" title="Refresh catalog"
            disabled={busy || saving} onClick={refresh}><Glyph name="retry" /></button>
          <button className="btn btn-secondary btn-sm" disabled={saving || busy || !catalog.length}
            onClick={() => edit()}>Edit visibility</button>
        </div>
      </div>
      {error && editing === null && <p className="notice text-bad-ink" role="alert">{error}</p>}
      <div className="card">
        {catalog.length ? (
          <div className="row">
            <span className="row-title">{fmtInt(chats.filter((m) => m.visible).length)} of {fmtInt(chats.length)} chat models enabled</span>
          </div>
        ) : <Empty note="No models listed" />}
        {groups.map(([id, entries]) => {
          const chat = entries.filter(isChat);
          if (!chat.length) return null;
          return (
            <button type="button" className="row row-btn" key={id} onClick={() => edit(id)}
              disabled={busy || saving} aria-label={`Edit ${providerLabel(id)} models`}>
              <Mark color={providerColor(id)} />
              <span className="row-title flex-1">{providerLabel(id)}</span>
              <span className="row-sub tnum">{fmtInt(chat.filter((m) => m.visible).length)} of {fmtInt(chat.length)}</span>
              <span className="chev flex flex-none" aria-hidden><Glyph name="chevron" /></span>
            </button>
          );
        })}
        {issues.map((p) => (
          <div key={p.provider} className="row row--top">
            <span className="row-main">
              <span className="text-warn">{providerLabel(p.provider)} · {p.state === "stale" ? "Using saved catalog" : "Catalog unavailable"}</span>
              {p.error && <span className="row-sub">{p.error}</span>}
            </span>
          </div>
        ))}
        {(unknown.length > 0 || unverified.length > 0) && (
          <details className="model-details">
            <summary>Hidden IDs outside the catalog ({unknown.length + unverified.length})</summary>
            {unknown.map((id) => (
              <div key={id} className="row">
                <code className="row-main break-all">{id}</code>
                <button className="btn btn-secondary btn-sm" disabled={saving || busy}
                  onClick={() => void update({ hide: [], show: [id] })}>Show</button>
              </div>
            ))}
            {unverified.map((id) => (
              <div key={id} className="row">
                <code className="row-main break-all">{id}</code>
                <span className="text-warn">Unverified</span>
              </div>
            ))}
          </details>
        )}
        {(sync || pickers || strays.length > 0) && (
          <details className="model-details">
            <summary>OpenCode and T3 sync{strays.length ? " · Review outdated entries" : ""}</summary>
            {sync && <>
              <div className="row justify-between">Preferences written <span>{status(sync.prefs_written_at)}</span></div>
              <div className="row justify-between">Cache checked <span>{status(sync.cache_checked_at)}</span></div>
            </>}
            {pickers && <>
              <div className="row justify-between">Managed <span className="row-sub text-right">{pickers.managed_blocks?.join(", ") || "None"}</span></div>
              <div className="row justify-between">Passthrough <span className="row-sub text-right">{pickers.passthrough?.join(", ") || "None"}</span></div>
            </>}
            {Object.entries(data.sync?.blocks ?? {}).map(([block, info]) => (
              <div key={block} className="row justify-between">
                <span className="row-title">{block}</span>
                <span className="row-sub text-right">{info.status}{info.cause && ` · ${info.cause}`}</span>
              </div>
            ))}
            {strays.map(([block, ids]) => (
              <div key={block} className="row">
                <span className="row-main break-all">{block} · {ids.length} outdated</span>
                <button className="btn btn-secondary btn-sm" disabled={saving || busy}
                  onClick={() => setPrune([block, ids])}>Review</button>
              </div>
            ))}
          </details>
        )}
      </div>
      {prune && (
        <ConfirmSheet title={`Prune ${prune[0]}?`} confirmLabel="Prune" onClose={() => setPrune(null)}
          message={<>These entries will be removed or marked deprecated in OpenCode.
            <code className="block break-all mt-3">{prune[1].join(", ")}</code></>}
          onConfirm={async () => {
            try {
              set(await api.pruneRelay(...prune));
              toast("ok", "Relay updated");
            } catch (e) {
              toast("err", e instanceof Error ? e.message : "Could not prune entries");
              return false;
            }
          }}
        />
      )}
      {editing !== null && <VisibilityEditor initialProvider={editing} groups={groups} catalog={catalog} update={update} saving={saving} error={error}
        onClose={() => { setEditing(null); setError(""); }} />}
    </>
  );
}

function VisibilityEditor({ catalog, groups, initialProvider, update, saving, error, onClose }: {
  catalog: ModelInfo[];
  groups: [string, ModelInfo[]][];
  initialProvider: string;
  update: (change: VisibilityUpdate) => Promise<boolean>;
  saving: boolean;
  error: string;
  onClose: () => void;
}) {
  const [query, setQuery] = useState("");
  const [provider, setProvider] = useState(initialProvider);
  const [draft, setDraft] = useState(new Map<string, boolean>());
  const [confirm, setConfirm] = useState(false);
  const [close, setClose] = useState(0);
  const discarded = useRef(false);
  const visible = (m: ModelInfo) => draft.get(qualified(m)) ?? m.visible;
  const chats = catalog.filter(isChat);
  const text = query.trim().toLowerCase();
  const matches = (m: ModelInfo) => (!provider || provider === m.provider)
    && (!text || qualified(m).toLowerCase().includes(text) || m.display_name?.toLowerCase().includes(text));
  const other = catalog.filter((m) => !isChat(m) && matches(m));
  const toggle = (m: ModelInfo, show: boolean) => {
    const next = new Map(draft);
    if (show === m.visible) next.delete(qualified(m));
    else next.set(qualified(m), show);
    setDraft(next);
  };
  // Only merge explicit edits. A partial catalog can never clear an unseen entry.
  const save = async () => {
    const delta: VisibilityUpdate = { hide: [], show: [] };
    for (const [id, show] of draft) delta[show ? "show" : "hide"].push(id);
    if (await update(delta)) {
      setDraft(new Map());
      setClose((n) => n + 1);
    }
  };
  const row = (m: ModelInfo) => (
    <label key={qualified(m)} className="row cursor-pointer">
      <span className="row-main">
        <span className="row-title">{m.display_name || m.id}</span>
        {(!isChat(m) || (m.display_name && m.display_name !== m.id)) && (
          <span className="row-sub mono text-caption">{qualified(m)}{!isChat(m) && ` · ${m.kind}`}</span>
        )}
        {m.catalog_stale && <span className="text-warn">Saved catalog</span>}
        {m.relay === "missing_from_block" && m.visible && <span className="text-warn">Missing from OpenCode</span>}
      </span>
      <Switch label={`Enable ${qualified(m)}`} checked={visible(m)} onChange={(v) => toggle(m, v)} />
    </label>
  );
  return (
    <>
      <Sheet wide title="Model visibility" label="Model visibility" dismissible={!saving}
        sub={`${chats.filter(visible).length} of ${chats.length} chat models enabled`}
        beforeClose={() => {
          if (!draft.size) return true;
          setConfirm(true);
          return false;
        }}
        closeRequest={close} onClose={onClose}
        action={{ label: saving ? "Saving…" : draft.size ? `Save (${draft.size})` : "Save",
          onClick: () => void save(), disabled: saving || !draft.size }}>
        <div className="sheet-sticky" inert={saving}>
          <SearchField value={query} onChange={setQuery} placeholder="Search by name or ID" ariaLabel="Search models" />
          <select className="field w-full" aria-label="Provider" value={provider} onChange={(e) => setProvider(e.target.value)}>
            <option value="">All providers ({chats.length})</option>
            {groups.map(([id, entries]) => (
              <option key={id} value={id}>{providerLabel(id)} ({entries.filter(isChat).length})</option>
            ))}
          </select>
          {error && <p className="text-footnote text-bad-ink" role="alert">{error}</p>}
        </div>
        <div className="stack" inert={saving}>
          {groups.map(([id, entries]) => {
            const found = entries.filter((m) => isChat(m) && matches(m));
            return found.length > 0 && (
              <div key={id}>
                {!provider && (
                  <h3 className="flex items-center gap-2 min-h-9 text-ui">
                    <Mark color={providerColor(id)} />{providerLabel(id)}
                  </h3>
                )}
                {found.map(row)}
              </div>
            );
          })}
          {other.length > 0 && <div>
            <h3 className="text-ui py-2">Not offered to pickers</h3>
            {other.map(row)}
          </div>}
          {!catalog.some(matches) && <Empty note="No matching models" />}
        </div>
      </Sheet>
      {confirm && <ConfirmSheet title="Discard changes?" message="Your visibility edits will be lost." confirmLabel="Discard"
        onConfirm={() => { discarded.current = true; setDraft(new Map()); }}
        onClose={() => { setConfirm(false); if (discarded.current) setClose((n) => n + 1); }} />}
    </>
  );
}

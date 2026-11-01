import { useCallback, useEffect, useState } from "react";
import { Plus } from "lucide-react";
import { api } from "../api/client";
import type { ApiKey } from "../api/types";
import { Page, RowsSkeleton } from "../components/Page";
import { PageHeader, Panel } from "../components/Panel";
import { Button } from "../components/Button";
import { Modal } from "../components/Modal";
import { Field, Input } from "../components/Field";
import { CopyButton } from "../components/CopyButton";
import { DangerConfirm } from "../components/DangerConfirm";
import { EmptyState } from "../components/EmptyState";
import { ControlRow } from "../components/ControlRow";
import { Toggle } from "../components/Toggle";
import { useToast } from "../components/Toast";
import { relTime } from "../lib/format";
import { cn } from "../lib/cn";

export default function KeysPage() {
  const [keys, setKeys] = useState<ApiKey[] | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [created, setCreated] = useState<{ key: ApiKey; raw: string } | null>(null);
  const [name, setName] = useState("");
  const [rpm, setRpm] = useState("");
  const [busy, setBusy] = useState(false);
  const toast = useToast();

  const load = useCallback(
    () =>
      api.keys
        .list()
        .then(setKeys)
        .catch((e) => toast(e instanceof Error ? e.message : "Could not load keys", "err")),
    [toast],
  );
  useEffect(() => {
    void load();
  }, [load]);

  if (!keys) return <RowsSkeleton rows={2} />;

  const create = async () => {
    setBusy(true);
    try {
      const out = await api.keys.create({
        name,
        rpm: rpm ? Number(rpm) : null,
      });
      setCreated(out);
      void load();
    } catch (e) {
      toast(e instanceof Error ? e.message : "Could not create the key. Try again", "err");
    } finally {
      setBusy(false);
    }
  };

  const closeCreate = () => {
    setCreateOpen(false);
    setCreated(null);
    setName("");
    setRpm("");
  };

  const setDisabled = async (k: ApiKey, disabled: boolean) => {
    try {
      await api.keys.setDisabled(k.name, disabled);
      toast(disabled ? `${k.name} disabled` : `${k.name} enabled`);
    } catch (e) {
      toast(e instanceof Error ? e.message : "Could not update the key. Try again", "err");
    }
    void load();
  };

  const remove = async (k: ApiKey) => {
    try {
      await api.keys.delete(k.name);
      toast(`${k.name} deleted`);
    } catch (e) {
      toast(e instanceof Error ? e.message : "Could not delete the key. Try again", "err");
    }
    void load();
  };

  return (
    <Page>
      <PageHeader
        title="API keys"
        description="Keys your tools use to reach the proxy. One per tool or machine, revocable any time."
        actions={
          <Button variant="primary" onClick={() => setCreateOpen(true)}>
            <Plus size={14} /> Create key
          </Button>
        }
      />

      <Panel bodyClassName="p-0">
        {keys.length === 0 ? (
          <div className="p-6">
            <EmptyState
              title="No keys yet"
              body="Until a key exists, /v1 accepts every request. Create one so only your tools get through."
              action={
                <Button variant="primary" onClick={() => setCreateOpen(true)}>
                  <Plus size={14} /> Create key
                </Button>
              }
            />
          </div>
        ) : (
          <>
            {/* phones: one card per key */}
            <ul className="divide-y divide-line sm:hidden">
              {keys.map((k) => (
                <li key={k.name} className={cn("px-4 py-3", k.disabled && "opacity-45")}>
                  <ControlRow
                    control={
                      <span className="flex items-center gap-2">
                        <span className="text-caption text-low">{k.disabled ? "Off" : "On"}</span>
                        <Toggle
                          label={
                            k.disabled
                              ? `Enable ${k.name}: requests with it are accepted again`
                              : `Disable ${k.name}: requests with it are rejected`
                          }
                          checked={!k.disabled}
                          onChange={(v) => void setDisabled(k, !v)}
                        />
                      </span>
                    }
                  >
                    <p className="truncate text-body font-medium text-hi">{k.name}</p>
                    <p className="tnum mt-0.5 truncate text-caption text-low">
                      {k.rpm > 0 ? `${k.rpm} rpm` : "No limits"}
                    </p>
                  </ControlRow>
                  <div className="mt-3 flex items-center justify-between">
                    <p className="text-caption text-low">last used {relTime(k.lastUsedAt)}</p>
                    <DangerConfirm
                      label="Delete"
                      confirmLabel="Delete key?"
                      onConfirm={() => remove(k)}
                    />
                  </div>
                </li>
              ))}
            </ul>

            {/* sm and up: the table */}
            <div className="hidden overflow-x-auto sm:block">
              <table className="w-full text-small">
                <thead>
                  <tr className="border-b border-line text-left text-fine text-low">
                    <th className="px-5 py-3 font-normal">Name</th>
                    <th className="px-5 py-3 font-normal">Limits</th>
                    <th className="px-5 py-3 font-normal">Last used</th>
                    <th className="px-5 py-3 font-normal">Enabled</th>
                    <th className="px-5 py-3" />
                  </tr>
                </thead>
                <tbody className="divide-y divide-line">
                  {keys.map((k) => (
                    <tr
                      key={k.name}
                      className={cn(
                        "transition-colors hover:bg-bg2/40",
                        k.disabled && "opacity-45 hover:opacity-45",
                      )}
                    >
                      <td className="max-w-52 truncate px-5 py-3 font-medium text-hi" title={k.name}>
                        {k.name}
                      </td>
                      <td className="px-5 py-3">
                        {k.rpm > 0 ? (
                          <span className="tnum text-caption text-mid">{k.rpm} rpm</span>
                        ) : (
                          <span className="text-caption text-low">No limits</span>
                        )}
                      </td>
                      <td className="px-5 py-3 text-caption text-mid">{relTime(k.lastUsedAt)}</td>
                      <td className="px-5 py-3">
                        <span className="flex items-center gap-2">
                          <span className="text-caption text-low">
                            {k.disabled ? "Off" : "On"}
                          </span>
                          <Toggle
                            label={
                              k.disabled
                                ? `Enable ${k.name}: requests with it are accepted again`
                                : `Disable ${k.name}: requests with it are rejected`
                            }
                            checked={!k.disabled}
                            onChange={(v) => void setDisabled(k, !v)}
                          />
                        </span>
                      </td>
                      <td className="px-5 py-3 text-right">
                        <DangerConfirm
                          label="Delete"
                          confirmLabel="Delete key?"
                          onConfirm={() => remove(k)}
                        />
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </>
        )}
      </Panel>

      <Modal
        open={createOpen}
        onClose={closeCreate}
        title={created ? "Key created" : "Create API key"}
      >
        {created ? (
          <div>
            <p className="text-small text-mid">
              This is the only time the full key is shown. Copy it into your client now.
            </p>
            <div className="mt-3 flex items-start gap-1.5 rounded-lg border border-line2 bg-bg0 p-3">
              <code className="min-w-0 flex-1 break-all font-mono text-caption leading-5 text-hi">
                {created.raw}
              </code>
              <CopyButton text={created.raw} label="Copy key" />
            </div>
            <p className="mt-3 text-caption text-low">
              In your client, set the <span className="font-mono text-mid">Authorization: Bearer</span> header
              to this value and point the base URL at the proxy.
            </p>
            <Button variant="primary" className="mt-5 w-full" onClick={closeCreate}>
              Done
            </Button>
          </div>
        ) : (
          <div className="flex flex-col gap-4">
            <Field label="Name" hint="Who or what uses this key, e.g. opencode on my laptop.">
              <Input
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="opencode-fleet"
                autoFocus
              />
            </Field>
            <Field label="Requests / minute" hint="Blank or 0 for unlimited">
              <Input
                type="number"
                min={1}
                value={rpm}
                onChange={(e) => setRpm(e.target.value)}
                placeholder="unlimited"
              />
            </Field>
            <Button
              variant="primary"
              className="mt-1"
              disabled={!name.trim() || busy}
              onClick={create}
            >
              {busy ? "Creating" : "Create key"}
            </Button>
          </div>
        )}
      </Modal>
    </Page>
  );
}

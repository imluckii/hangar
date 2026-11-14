import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import type { ApiKey } from "../api/types";
import { Page, PageError, PageLoading, LoadError } from "../components/Page";
import { PageHeader, Panel } from "../components/Panel";
import { Button } from "../components/Button";
import { Modal } from "../components/Modal";
import { Field, Input, NumField } from "../components/Field";
import { CopyButton } from "../components/CopyButton";
import { Toggle } from "../components/Toggle";
import { ControlRow } from "../components/ControlRow";
import { DangerConfirm } from "../components/DangerConfirm";
import { EmptyState } from "../components/EmptyState";
import { useToast } from "../components/Toast";
import { relTime } from "../lib/format";
import { useNow, useLeaveWarning } from "../lib/hooks";
export default function KeysPage() {
  const [keys, setKeys] = useState<ApiKey[] | null>(null),
    [error, setError] = useState<string | null>(null),
    [open, setOpen] = useState(false),
    [createError, setCreateError] = useState<string | null>(null),
    [created, setCreated] = useState<{ raw: string } | null>(null),
    [name, setName] = useState(""),
    [rpm, setRpm] = useState(0),
    [busy, setBusy] = useState(false),
    [pending, setPending] = useState<string | null>(null);
  const toast = useToast();
  const now = useNow();
  useLeaveWarning(busy || created !== null);
  const load = useCallback(async () => {
    try {
      setKeys(await api.keys.list());
      setError(null);
    } catch (e) {
      setError(
        e instanceof Error ? e.message : "Couldn’t load keys. Try again.",
      );
    }
  }, []);
  useEffect(() => {
    void load();
  }, [load]);
  if (!keys)
    return error ? (
      <PageError title="API keys" message={error} onRetry={() => void load()} />
    ) : (
      <PageLoading />
    );
  const close = () => {
    setOpen(false);
    setCreated(null);
    setCreateError(null);
    setName("");
    setRpm(0);
  };
  const create = async () => {
    if (busy) return;
    setBusy(true);
    setCreateError(null);
    try {
      setCreated(await api.keys.create({ name: name.trim(), rpm }));
      await load();
    } catch (e) {
      setCreateError(
        e instanceof Error && /duplicate name/i.test(e.message)
          ? "That key name is already in use. Choose another name."
          : "Couldn’t create the key. Check the connection and try again.",
      );
    } finally {
      setBusy(false);
    }
  };
  const mutate = async (k: ApiKey, fn: () => Promise<void>) => {
    if (pending) return;
    setPending(k.name);
    try {
      await fn();
      await load();
    } catch (e) {
      toast(
        e instanceof Error ? e.message : "Couldn’t update this key. Try again.",
        "err",
      );
    } finally {
      setPending(null);
    }
  };
  return (
    <Page>
      <PageHeader
        title="API keys"
        description="Give each client a key and control its access to the pool."
        actions={
          keys.length > 0 && (
            <Button variant="primary" onClick={() => setOpen(true)}>
              Create key
            </Button>
          )
        }
      />
      {error && <LoadError message={error} onRetry={() => void load()} />}
      <Panel
        title={
          keys.length
            ? `${keys.filter((k) => !k.disabled).length} of ${keys.length} keys enabled`
            : undefined
        }
        bodyClassName="!p-0"
      >
        <div className="work-list">
          {keys.map((k) => (
            <article key={k.name} className="p-4 md:p-5">
              <ControlRow
                control={
                  <Toggle
                    label={`Enable ${k.name}`}
                    checked={!k.disabled}
                    disabled={pending !== null}
                    onChange={(v) =>
                      void mutate(k, () => api.keys.setDisabled(k.name, !v))
                    }
                  />
                }
              >
                <h2 className="truncate text-body font-medium" title={k.name}>
                  {k.name}
                </h2>
                <p className="mt-2 text-caption text-mid">
                  {k.disabled
                    ? "Disabled"
                    : k.rpm
                      ? `${k.rpm} requests/min`
                      : "No rate limit"}
                  {k.accounts.length
                    ? ` / ${k.accounts.length} ${k.accounts.length === 1 ? "account" : "accounts"}`
                    : " / all accounts"}
                </p>
              </ControlRow>
              <p
                className="mt-3 truncate font-mono text-caption text-low"
                title="Stored key fingerprint"
              >
                {k.keyHash.slice(0, 6)}…{k.keyHash.slice(-6)}
              </p>
              <div className="mt-3 flex items-center justify-between gap-3">
                <p className="text-caption text-low">
                  Last used {relTime(k.lastUsedAt, now)}
                </p>
                <DangerConfirm
                  target={k.name}
                  label="Revoke"
                  confirmLabel="Revoke key?"
                  onConfirm={() => mutate(k, () => api.keys.delete(k.name))}
                />
              </div>
            </article>
          ))}
        </div>
        {keys.length === 0 && (
          <EmptyState
            title="No API keys yet"
            body="The API accepts requests without a key until you create one. Create a key to restrict access."
            action={
              <Button variant="primary" onClick={() => setOpen(true)}>
                Create key
              </Button>
            }
          />
        )}
      </Panel>
      <Modal
        open={open}
        onClose={close}
        dismissible={!busy && !created}
        title={created ? "Copy your API key" : "Create API key"}
      >
        {created ? (
          <>
            <p className="text-small leading-6 text-mid">
              This key is shown once. Copy it before closing, reloading or
              leaving this page.
            </p>
            <div className="mt-4 flex items-center gap-2 rounded-md bg-bg0 px-3">
              <code className="min-w-0 flex-1 truncate select-all font-mono text-small">
                {created.raw}
              </code>
              <CopyButton text={created.raw} label="Copy key" />
            </div>
            <p className="mt-3 text-caption leading-5 text-low">
              Use this value in your client’s Authorization: Bearer header.
            </p>
            <Button variant="primary" className="mt-5 w-full" onClick={close}>
              Done
            </Button>
          </>
        ) : (
          <form
            className="flex flex-col gap-4"
            onSubmit={(e) => {
              e.preventDefault();
              if (name.trim()) void create();
            }}
          >
            <Field
              label="Key name"
              hint="Choose a name that identifies the client."
            >
              <Input
                autoFocus
                value={name}
                onChange={(e) => {
                  setName(e.target.value);
                  setCreateError(null);
                }}
                placeholder="laptop"
                disabled={busy}
              />
            </Field>
            <Field
              label="Requests per minute"
              hint="0 means unlimited; the maximum is 1,000,000 requests/min."
            >
              <NumField
                min={0}
                max={1000000}
                aria-label="Requests per minute"
                value={rpm}
                onCommit={setRpm}
                disabled={busy}
              />
            </Field>
            {createError && (
              <p className="text-small text-err" role="alert">
                {createError}
              </p>
            )}
            <Button
              type="submit"
              variant="primary"
              disabled={busy || !name.trim()}
            >
              {busy ? "Creating" : "Create key"}
            </Button>
          </form>
        )}
      </Modal>
    </Page>
  );
}

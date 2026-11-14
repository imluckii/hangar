import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import type { Environment, MintedEnrollToken } from "../api/types";
import { Page, PageError, PageLoading, LoadError } from "../components/Page";
import { PageHeader, Panel } from "../components/Panel";
import { Button } from "../components/Button";
import { Modal } from "../components/Modal";
import { Field, Input } from "../components/Field";
import { CopyButton } from "../components/CopyButton";
import { DangerConfirm } from "../components/DangerConfirm";
import { EmptyState } from "../components/EmptyState";
import { ControlRow } from "../components/ControlRow";
import { useToast } from "../components/Toast";
import { fmtInt, relTime } from "../lib/format";
import { useInterval, useNow, useLeaveWarning } from "../lib/hooks";
export default function EnvironmentsPage() {
  const [envs, setEnvs] = useState<Environment[] | null>(null),
    [error, setError] = useState<string | null>(null),
    [open, setOpen] = useState(false),
    [createError, setCreateError] = useState<string | null>(null),
    [minted, setMinted] = useState<MintedEnrollToken | null>(null),
    [name, setName] = useState(""),
    [busy, setBusy] = useState(false);
  const now = useNow();
  useLeaveWarning(busy || minted !== null);
  const toast = useToast();
  const load = useCallback(async () => {
    try {
      setEnvs(await api.environments.list());
      setError(null);
    } catch (e) {
      setError(
        e instanceof Error
          ? e.message
          : "Couldn’t load environments. Try again.",
      );
    }
  }, []);
  useEffect(() => {
    void load();
  }, [load]);
  useInterval(() => void load(), 30000);
  if (!envs)
    return error ? (
      <PageError
        title="Environments"
        message={error}
        onRetry={() => void load()}
      />
    ) : (
      <PageLoading />
    );
  const close = () => {
    setOpen(false);
    setMinted(null);
    setName("");
    setCreateError(null);
  };
  const create = async () => {
    if (busy) return;
    setBusy(true);
    setCreateError(null);
    try {
      setMinted(await api.environments.createToken(name.trim().toLowerCase()));
    } catch {
      setCreateError(
        "Couldn’t create the connect command. Check the machine name and try again.",
      );
    } finally {
      setBusy(false);
    }
  };
  const revoke = async (env: Environment) => {
    try {
      await api.environments.revoke(env.id);
      await load();
      toast(`${env.name} revoked`);
    } catch (e) {
      toast(
        e instanceof Error
          ? e.message
          : "Couldn’t revoke this environment. Try again.",
        "err",
      );
    }
  };
  const base = window.location.origin;
  const command = minted
    ? `curl -fsSL ${base}/connect.sh | HANGAR_URL=${base} HANGAR_ENROLL_TOKEN=${minted.token} sh`
    : "";
  return (
    <Page>
      <PageHeader
        title="Environments"
        description="Connect machines and manage their access to the pool."
        actions={
          envs.length > 0 && (
            <Button variant="primary" onClick={() => setOpen(true)}>
              Connect machine
            </Button>
          )
        }
      />
      {error && <LoadError message={error} onRetry={() => void load()} />}
      <Panel
        title={
          envs.length
            ? `${envs.length} registered ${envs.length === 1 ? "machine" : "machines"}`
            : undefined
        }
        bodyClassName="!p-0"
      >
        <div className="work-list">
          {envs.map((env) => (
            <article key={env.id} className="p-4 md:p-5">
              <ControlRow
                control={
                  <span className="text-caption text-mid">
                    {env.keyDisabled
                      ? "Access off"
                      : env.lastSeenAt &&
                          now - new Date(env.lastSeenAt).getTime() < 600000
                        ? "Online"
                        : "Offline"}
                  </span>
                }
              >
                <h2 className="truncate text-body font-medium" title={env.name}>
                  {env.name}
                </h2>
                <p
                  className="mt-2 truncate font-mono text-caption text-low"
                  title={env.keyName}
                >
                  {env.keyName}
                </p>
                <p className="mt-2 text-caption text-low">
                  Last seen {relTime(env.lastSeenAt, now)}
                </p>
              </ControlRow>
              <div className="mt-3 flex flex-wrap items-center justify-between gap-3">
                <div className="min-w-0">
                  <p className="text-small text-mid">
                    {fmtInt(env.requests)}{" "}
                    {env.requests === 1 ? "request" : "requests"}{" "}
                    <span className="mx-2">/</span>
                    {env.mode === "direct"
                      ? "Direct connection"
                      : env.mode === "relay"
                        ? "Relayed connection"
                        : env.mode}
                  </p>
                  <p
                    className="mt-2 truncate text-caption text-low"
                    title={env.clientVersion}
                  >
                    {env.platform || "Unknown platform"}
                    {env.clientVersion ? ` / ${env.clientVersion}` : ""}
                  </p>
                </div>
                <div className="flex items-center gap-2">
                  <Button
                    size="sm"
                    disabled={busy}
                    onClick={async () => {
                      setBusy(true);
                      try {
                        await api.keys.setDisabled(
                          env.keyName,
                          !env.keyDisabled,
                        );
                        await load();
                      } catch (e) {
                        toast(
                          e instanceof Error
                            ? e.message
                            : "Couldn’t update access; try again.",
                          "err",
                        );
                      } finally {
                        setBusy(false);
                      }
                    }}
                  >
                    {env.keyDisabled ? "Enable key" : "Disable key"}
                  </Button>
                  <DangerConfirm
                    target={env.name}
                    label="Revoke"
                    confirmLabel="Revoke access?"
                    onConfirm={() => revoke(env)}
                  />
                </div>
              </div>
            </article>
          ))}
        </div>
        {envs.length === 0 && (
          <EmptyState
            title="No machines connected"
            body="Add an environment to get a command you can run on the machine."
            action={
              <Button variant="primary" onClick={() => setOpen(true)}>
                Connect machine
              </Button>
            }
          />
        )}
      </Panel>
      <Modal
        open={open}
        onClose={close}
        dismissible={!busy && !minted}
        title={minted ? "Connect the machine" : "Connect machine"}
      >
        {minted ? (
          <>
            <p className="text-small leading-6 text-mid">
              Run this command on{" "}
              <span className="font-medium text-hi">{minted.name}</span>. The
              single-use token expires {relTime(minted.expiresAt, now)}.
            </p>
            <div className="mt-4 flex items-center gap-2 rounded-md bg-bg0 px-3">
              <code className="min-w-0 flex-1 break-all whitespace-pre-wrap select-all font-mono text-caption">
                {command}
              </code>
              <CopyButton text={command} label="Copy connect command" />
            </div>
            <p className="mt-3 text-caption leading-5 text-low">
              This installs the client config. The machine appears here after it
              connects. Copy the command before reloading or leaving this page.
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
              label="Machine name"
              hint="Use up to 40 lowercase letters, digits or dashes. Other characters become dashes; longer names are shortened."
            >
              <Input
                autoFocus
                value={name}
                onChange={(e) => {
                  setName(e.target.value);
                  setCreateError(null);
                }}
                disabled={busy}
                placeholder="laptop"
              />
            </Field>
            {createError && (
              <p role="alert" className="text-small text-err">
                {createError}
              </p>
            )}
            <Button
              variant="primary"
              type="submit"
              disabled={busy || !name.trim()}
            >
              {busy ? "Creating" : "Create connect command"}
            </Button>
          </form>
        )}
      </Modal>
    </Page>
  );
}

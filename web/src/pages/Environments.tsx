import { useCallback, useEffect, useState } from "react";
import { Plus } from "lucide-react";
import { api } from "../api/client";
import type { Environment } from "../api/types";
import { Page, RowsSkeleton } from "../components/Page";
import { PageHeader, Panel } from "../components/Panel";
import { Button } from "../components/Button";
import { Modal } from "../components/Modal";
import { Field, Input } from "../components/Field";
import { CopyButton } from "../components/CopyButton";
import { DangerConfirm } from "../components/DangerConfirm";
import { EmptyState } from "../components/EmptyState";
import { useToast } from "../components/Toast";
import { fmtInt, relTime } from "../lib/format";
import { useNow } from "../lib/hooks";
import { cn } from "../lib/cn";

/** A heartbeat inside the last 10 minutes counts as live. */
const LIVE_WINDOW_MS = 10 * 60_000;

function EnvStatus({ env, now }: { env: Environment; now: number }) {
  if (env.keyDisabled) {
    return (
      <span className="inline-flex items-center gap-1.5 text-caption text-mid">
        <span className="inline-block size-1.5 shrink-0 rounded-full bg-warn" />
        Key off
      </span>
    );
  }
  const live =
    env.lastSeenAt !== null && now - new Date(env.lastSeenAt).getTime() < LIVE_WINDOW_MS;
  return (
    <span className="inline-flex items-center gap-1.5 text-caption text-mid">
      <span
        className={cn(
          "inline-block size-1.5 shrink-0 rounded-full",
          live ? "bg-ok" : "bg-low",
        )}
      />
      {live ? "Live" : "Seen"}
    </span>
  );
}

function modeChip(mode: string) {
  return (
    <span className="rounded-md border border-line px-1.5 py-px font-mono text-fine text-mid">
      {mode}
    </span>
  );
}

export default function EnvironmentsPage() {
  const [envs, setEnvs] = useState<Environment[] | null>(null);
  const [addOpen, setAddOpen] = useState(false);
  const [minted, setMinted] = useState<{ token: string; name: string } | null>(null);
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const toast = useToast();
  const now = useNow();

  const load = useCallback(
    () =>
      api.environments
        .list()
        .then(setEnvs)
        .catch((e) => toast(e instanceof Error ? e.message : "Could not load environments", "err")),
    [toast],
  );
  useEffect(() => {
    void load();
  }, [load]);

  if (!envs) return <RowsSkeleton rows={2} />;

  const create = async () => {
    setBusy(true);
    try {
      const t = await api.environments.createToken(name.trim().toLowerCase());
      setMinted({ token: t.token, name: t.name });
      void load();
    } catch (e) {
      toast(e instanceof Error ? e.message : "Could not mint token", "err");
    } finally {
      setBusy(false);
    }
  };

  const closeAdd = () => {
    setAddOpen(false);
    setMinted(null);
    setName("");
  };

  const revoke = async (env: Environment) => {
    try {
      await api.environments.revoke(env.id);
      toast(`${env.name} revoked — its key stops working immediately`);
    } catch (e) {
      toast(e instanceof Error ? e.message : "Revoke failed", "err");
    }
    void load();
  };

  // The one-liner the owner pastes on the new box. The panel's origin IS the
  // hangar base URL (it is served by the engine itself).
  const base = window.location.origin;
  const oneLiner = (token: string) =>
    `curl -fsSL ${base}/connect.sh | HANGAR_URL=${base} HANGAR_ENROLL_TOKEN=${token} sh`;

  return (
    <Page>
      <PageHeader
        title="Environments"
        description="Machines that pull from the proxy. One command onboards a new box — key, config and all."
        actions={
          <Button variant="primary" onClick={() => setAddOpen(true)}>
            <Plus size={14} /> Add environment
          </Button>
        }
      />

      <Panel bodyClassName="p-0">
        {envs.length === 0 ? (
          <div className="p-6">
            <EmptyState
              title="No environments yet"
              body="Add one to get a single command that connects a machine: it enrolls, writes the codex config and prints the restart step."
              action={
                <Button variant="primary" onClick={() => setAddOpen(true)}>
                  <Plus size={14} /> Add environment
                </Button>
              }
            />
          </div>
        ) : (
          <>
            {/* phones: one card per environment */}
            <ul className="divide-y divide-line sm:hidden">
              {envs.map((env) => (
                <li key={env.id}>
                  <div className="flex items-start justify-between gap-3 px-4 py-4">
                    <div className="min-w-0">
                      <p className="truncate text-body font-medium text-hi">{env.name}</p>
                      <p className="mt-0.5 truncate font-mono text-fine text-low">
                        {env.clientVersion || "unknown version"}
                        {env.platform ? ` · ${env.platform}` : ""}
                      </p>
                    </div>
                    <EnvStatus env={env} now={now} />
                  </div>
                  <div className="mt-3 flex items-center justify-between border-t border-line px-4 pt-3">
                    <p className="tnum text-caption text-low">
                      {modeChip(env.mode)} {fmtInt(env.requests)} requests
                    </p>
                    <DangerConfirm
                      label="Revoke"
                      confirmLabel={`Revoke ${env.name}? Its key stops working immediately.`}
                      onConfirm={() => revoke(env)}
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
                    <th className="px-5 py-3 font-normal">Mode</th>
                    <th className="px-5 py-3 font-normal">Status</th>
                    <th className="px-5 py-3 font-normal">Last seen</th>
                    <th className="px-5 py-3 font-normal">Client</th>
                    <th className="px-5 py-3 font-normal">Requests</th>
                    <th className="px-5 py-3" />
                  </tr>
                </thead>
                <tbody className="divide-y divide-line">
                  {envs.map((env) => (
                    <tr
                      key={env.id}
                      className="transition-colors hover:bg-bg2/40"
                      title={`key ${env.keyName}${env.lastRequestAt ? ` · last request ${relTime(env.lastRequestAt, now)}` : ""}`}
                    >
                      <td className="max-w-52 truncate px-5 py-3.5 font-medium text-hi">
                        {env.name}
                      </td>
                      <td className="px-5 py-3.5">{modeChip(env.mode)}</td>
                      <td className="px-5 py-3.5">
                        <EnvStatus env={env} now={now} />
                      </td>
                      <td className="px-5 py-3.5 text-caption text-mid">
                        {env.lastSeenAt ? relTime(env.lastSeenAt, now) : "never"}
                      </td>
                      <td className="max-w-44 truncate px-5 py-3.5 text-caption text-mid">
                        {env.clientVersion || "—"}
                      </td>
                      <td className="tnum px-5 py-3.5 text-caption text-mid">
                        {fmtInt(env.requests)}
                      </td>
                      <td className="px-5 py-3.5 text-right">
                        <DangerConfirm
                          label="Revoke"
                          confirmLabel={`Revoke ${env.name}? Its key stops working immediately.`}
                          onConfirm={() => revoke(env)}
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
        open={addOpen}
        onClose={closeAdd}
        title={minted ? "Environment ready to connect" : "Add environment"}
      >
        {minted ? (
          <div>
            <p className="text-small text-mid">
              Paste this one command on the new machine. It enrolls <span className="font-medium text-hi">{minted.name}</span>,
              writes the codex config, and prints the restart step. The token is
              single-use and expires in 30 minutes.
            </p>
            <div className="mt-4 flex items-start gap-1.5 rounded-lg border border-line2 bg-bg0 p-3.5">
              <code className="min-w-0 flex-1 break-all font-mono text-caption leading-5 text-hi">
                {oneLiner(minted.token)}
              </code>
              <CopyButton text={oneLiner(minted.token)} label="Copy command" />
            </div>
            <p className="mt-3 text-caption text-low">
              The machine appears below once the command runs; it heartbeats every
              few minutes. Revoking deletes its key — the box loses access
              immediately.
            </p>
            <Button variant="primary" className="mt-5 w-full" onClick={closeAdd}>
              Done
            </Button>
          </div>
        ) : (
          <div className="flex flex-col gap-4">
            <Field label="Name" hint="Slug for the machine — e.g. server, desk, nas.">
              <Input
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="server"
                autoFocus
              />
            </Field>
            <Button
              variant="primary"
              className="mt-1"
              disabled={!name.trim() || busy}
              onClick={create}
            >
              {busy ? "Creating" : "Mint connect token"}
            </Button>
          </div>
        )}
      </Modal>
    </Page>
  );
}

import { useEffect, useState } from "react";
import { Plus } from "lucide-react";
import { api } from "../api/client";
import type { ApiKey, CreatedKey } from "../api/types";
import { Page, PageLoading } from "../components/Page";
import { PageHeader, Panel } from "../components/Panel";
import { Button } from "../components/Button";
import { Modal } from "../components/Modal";
import { Field, Input } from "../components/Field";
import { CopyButton } from "../components/CopyButton";
import { DangerConfirm } from "../components/DangerConfirm";
import { useToast } from "../components/Toast";
import { relTime } from "../lib/format";
import { cn } from "../lib/cn";

export default function KeysPage() {
  const [keys, setKeys] = useState<ApiKey[] | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [created, setCreated] = useState<CreatedKey | null>(null);
  const [name, setName] = useState("");
  const [rpm, setRpm] = useState("");
  const [rpd, setRpd] = useState("");
  const [busy, setBusy] = useState(false);
  const toast = useToast();

  const load = () => api.keys.list().then(setKeys);
  useEffect(() => {
    void load();
  }, []);

  if (!keys) return <PageLoading rows={2} />;

  const create = async () => {
    setBusy(true);
    try {
      const k = await api.keys.create({
        name,
        rpm: rpm ? Number(rpm) : null,
        requestsPerDay: rpd ? Number(rpd) : null,
      });
      setCreated(k);
      void load();
    } finally {
      setBusy(false);
    }
  };

  const closeCreate = () => {
    setCreateOpen(false);
    setCreated(null);
    setName("");
    setRpm("");
    setRpd("");
  };

  return (
    <Page>
      <PageHeader
        title="API keys"
        description="Keys your tools use against the proxy. One each per consumer, revocable any time."
        actions={
          <Button variant="primary" onClick={() => setCreateOpen(true)}>
            <Plus size={14} /> Create key
          </Button>
        }
      />

      <Panel bodyClassName="p-0">
        <div className="overflow-x-auto">
        <table className="w-full text-[13px]">
          <thead>
            <tr className="border-b border-line text-left text-[11px] text-low">
              <th className="px-5 py-3 font-normal">Name</th>
              <th className="px-5 py-3 font-normal">Key</th>
              <th className="px-5 py-3 font-normal">Limits</th>
              <th className="px-5 py-3 font-normal">Last used</th>
              <th className="px-5 py-3 font-normal">Status</th>
              <th className="px-5 py-3" />
            </tr>
          </thead>
          <tbody className="divide-y divide-line">
            {keys.map((k) => (
              <tr
                key={k.id}
                className={cn(
                  "transition-colors hover:bg-bg2/40",
                  k.status === "revoked" && "opacity-45 hover:opacity-45",
                )}
              >
                <td className="px-5 py-3.5 font-medium text-hi">{k.name}</td>
                <td className="px-5 py-3.5">
                  <span className="inline-flex items-center gap-1 font-mono text-[12.5px] text-mid">
                    {k.prefix}
                    <span className="text-low">…</span>
                    <CopyButton text={k.prefix} label="Copy prefix" />
                  </span>
                </td>
                <td className="px-5 py-3.5">
                  {k.limits.rpm == null && k.limits.requestsPerDay == null ? (
                    <span className="text-[12.5px] text-low">No limits</span>
                  ) : (
                    <span className="flex gap-1.5">
                      {k.limits.rpm != null && (
                        <span className="rounded border border-line px-1.5 py-px font-mono text-[11px] text-mid">
                          {k.limits.rpm} rpm
                        </span>
                      )}
                      {k.limits.requestsPerDay != null && (
                        <span className="rounded border border-line px-1.5 py-px font-mono text-[11px] text-mid">
                          {k.limits.requestsPerDay.toLocaleString()}/day
                        </span>
                      )}
                    </span>
                  )}
                </td>
                <td className="px-5 py-3.5 text-mid">{relTime(k.lastUsedAt)}</td>
                <td className="px-5 py-3.5">
                  {k.status === "active" ? (
                    <span className="flex items-center gap-1.5 text-[12.5px] text-mid">
                      <span className="size-1.5 rounded-full bg-ok" />
                      Active
                    </span>
                  ) : (
                    <span className="rounded border border-line px-1.5 py-px text-[11px] text-low">
                      Revoked
                    </span>
                  )}
                </td>
                <td className="px-5 py-3.5 text-right">
                  {k.status === "active" && (
                    <DangerConfirm
                      label="Revoke"
                      confirmLabel="Revoke key?"
                      onConfirm={async () => {
                        await api.keys.revoke(k.id);
                        toast(`${k.name} revoked`);
                        void load();
                      }}
                    />
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        </div>
      </Panel>

      <Modal
        open={createOpen}
        onClose={closeCreate}
        title={created ? "Key created" : "Create API key"}
      >
        {created ? (
          <div>
            <p className="text-[13px] text-mid">
              This is the only time the full key is shown. Copy it into your client now.
            </p>
            <div className="mt-4 flex items-start gap-1.5 rounded-lg border border-line2 bg-bg0 p-3.5">
              <code className="min-w-0 flex-1 break-all font-mono text-[12.5px] leading-5 text-hi">
                {created.secret}
              </code>
              <CopyButton text={created.secret} label="Copy key" />
            </div>
            <p className="mt-3 text-[12px] text-low">
              Client usage: set <span className="font-mono text-mid">Authorization: Bearer</span> to
              this value, point the base URL at the proxy.
            </p>
            <Button variant="primary" className="mt-5 w-full" onClick={closeCreate}>
              Done
            </Button>
          </div>
        ) : (
          <div className="flex flex-col gap-4">
            <Field label="Name" hint="Who or what uses this key — e.g. opencode on the t3 fleet.">
              <Input
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="opencode-fleet"
                autoFocus
              />
            </Field>
            <div className="grid grid-cols-2 gap-4">
              <Field label="Requests / minute" hint="Blank for unlimited">
                <Input
                  type="number"
                  min={1}
                  value={rpm}
                  onChange={(e) => setRpm(e.target.value)}
                  placeholder="none"
                />
              </Field>
              <Field label="Requests / day" hint="Blank for unlimited">
                <Input
                  type="number"
                  min={1}
                  value={rpd}
                  onChange={(e) => setRpd(e.target.value)}
                  placeholder="none"
                />
              </Field>
            </div>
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

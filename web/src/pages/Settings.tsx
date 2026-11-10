import { useEffect, useRef, useState } from "react";
import { Download, RotateCcw, Upload } from "lucide-react";
import { api } from "../api/client";
import type { Settings } from "../api/types";
import { Page, PageError, PageLoading } from "../components/Page";
import { PageHeader } from "../components/Panel";
import { Button } from "../components/Button";
import { Disclosure } from "../components/Disclosure";
import { Field, Input, NumField } from "../components/Field";
import { CopyButton } from "../components/CopyButton";
import { DangerConfirm } from "../components/DangerConfirm";
import { Modal } from "../components/Modal";
import { ControlRow } from "../components/ControlRow";
import { Toggle } from "../components/Toggle";
import { useToast } from "../components/Toast";
import { plural } from "../lib/format";

export default function SettingsPage() {
  const [loadError, setLoadError] = useState<string | null>(null);
  const [attempt, setAttempt] = useState(0);
  const [settings, setSettings] = useState<Settings | null>(null);
  const [yaml, setYaml] = useState("");
  const [bind, setBind] = useState({ host: "", port: 8080 });
  const [pw, setPw] = useState({ current: "", next: "", confirm: "" });
  const [pwError, setPwError] = useState<string | null>(null);
  const [confirmGateway, setConfirmGateway] = useState(false);
  const [busy, setBusy] = useState<string | null>(null);
  const fileRef = useRef<HTMLInputElement | null>(null);
  const toast = useToast();

  useEffect(() => {
    let alive = true;
    api.settings
      .get()
      .then((s) => {
        if (!alive) return;
        setSettings(s);
        setYaml(s.configYaml);
        setBind(s.bind);
      })
      .catch((e) => {
        if (alive)
          setLoadError(
            e instanceof Error
              ? e.message
              : "Couldn’t load settings. Try again.",
          );
      });
    return () => {
      alive = false;
    };
  }, [toast, attempt]);

  if (loadError && !settings)
    return (
      <PageError
        title="Settings"
        message={loadError}
        onRetry={() => {
          setLoadError(null);
          setAttempt((n) => n + 1);
        }}
      />
    );
  if (!settings) return <PageLoading rows={3} />;

  const yamlDirty = yaml !== settings.configYaml;
  const bindDirty =
    bind.host !== settings.bind.host || bind.port !== settings.bind.port;

  const saveBind = async () => {
    setBusy("bind");
    try {
      const saved = await api.settings.save({
        bind,
        ...(yamlDirty ? { configYaml: yaml } : {}),
      });
      setSettings(saved);
      setBind(saved.bind);
      setYaml(saved.configYaml);
      toast("Bind address saved. Restart hangar to apply");
    } catch (e) {
      toast(
        e instanceof Error
          ? e.message
          : "Could not save the bind address. Try again",
        "err",
      );
    } finally {
      setBusy(null);
    }
  };

  const saveYaml = async () => {
    setBusy("yaml");
    try {
      const saved = await api.settings.save({
        configYaml: yaml,
        ...(bindDirty ? { bind } : {}),
      });
      setSettings(saved);
      setYaml(saved.configYaml);
      setBind(saved.bind);
      toast("Config saved. Bind changes apply after a restart.");
    } catch (e) {
      toast(
        e instanceof Error
          ? e.message
          : "Could not write config.yaml. Try again",
        "err",
      );
    } finally {
      setBusy(null);
    }
  };

  const changePassword = async () => {
    if (pw.next !== pw.confirm) {
      setPwError("The new passwords don't match.");
      return;
    }
    setBusy("pw");
    try {
      await api.auth.changePassword(pw.current, pw.next);
      setPw({ current: "", next: "", confirm: "" });
      setPwError(null);
      toast("Admin password updated. Other sessions were signed out");
    } catch (e) {
      setPwError(
        e instanceof Error ? e.message : "Could not change the password.",
      );
    } finally {
      setBusy(null);
    }
  };

  // ---- gateway auth mode ----

  const gatewayOn = settings.auth.authMode === "gateway";

  // The engine rewrote config.yaml (mode + secret); mirror both the settings
  // state and the raw editor. Safe against clobbering edits because flips
  // are disabled while the editor is dirty.
  const applyAuthSave = (saved: Settings) => {
    setSettings(saved);
    setBind(saved.bind);
    setYaml(saved.configYaml);
  };

  const enableGateway = async () => {
    setBusy("auth");
    try {
      const saved = await api.settings.setAuthMode("gateway");
      applyAuthSave(saved);
      setConfirmGateway(false);
      toast(
        "Proxy sign-in is on and password login is off. Copy the trust secret into your proxy.",
      );
    } catch (e) {
      toast(
        e instanceof Error ? e.message : "Could not turn on proxy sign-in",
        "err",
      );
    } finally {
      setBusy(null);
    }
  };

  const disableGateway = async () => {
    setBusy("auth");
    try {
      const saved = await api.settings.setAuthMode("password");
      applyAuthSave(saved);
      toast("Password login is back, the trust secret was cleared");
    } catch (e) {
      toast(
        e instanceof Error ? e.message : "Could not restore password login",
        "err",
      );
    } finally {
      setBusy(null);
    }
  };

  const regenerateSecret = async () => {
    setBusy("regen");
    try {
      const saved = await api.settings.setAuthMode("gateway", true);
      applyAuthSave(saved);
      toast("New trust secret generated. Paste it into your proxy config");
    } catch (e) {
      toast(
        e instanceof Error ? e.message : "Could not regenerate the secret",
        "err",
      );
    } finally {
      setBusy(null);
    }
  };

  const download = (name: string, text: string, type = "text/plain") => {
    const url = URL.createObjectURL(new Blob([text], { type }));
    const a = document.createElement("a");
    a.href = url;
    a.download = name;
    a.click();
    URL.revokeObjectURL(url);
    toast(`${name} exported`);
  };

  const exportUsageCsv = async () => {
    try {
      const events = await api.events.recent(1000);
      const rows = [
        "ts,account,provider,model,key,face,status,latency_ms,tokens_in,tokens_out",
      ];
      for (const e of events) {
        rows.push(
          [
            e.ts,
            e.accountId,
            e.provider,
            e.model,
            e.keyName ?? "",
            e.endpoint.replace("/v1/", ""),
            e.status,
            e.latencyMs,
            e.tokensIn,
            e.tokensOut,
          ]
            .map((value) => `"${String(value).replaceAll('"', '""')}"`)
            .join(","),
        );
      }
      download("hangar-usage.csv", rows.join("\n") + "\n", "text/csv");
    } catch (e) {
      toast(e instanceof Error ? e.message : "Could not export. Try again");
    }
  };

  const yamlLines = yaml.split("\n").length;
  const bindSummary = `${settings.bind.host || "127.0.0.1"}:${settings.bind.port}`;

  return (
    <Page>
      <PageHeader
        title="Settings"
        description="Manage panel access, server setup and configuration."
      />

      {bindDirty && yamlDirty && (
        <p className="mb-3 text-small text-warn">
          Server address and config edits will be saved together.
        </p>
      )}
      <div className="flex max-w-3xl flex-col gap-3">
        <Disclosure
          title="Access & login"
          summary={
            gatewayOn ? (
              <span className="text-warn">Proxy sign-in</span>
            ) : (
              "Password login"
            )
          }
        >
          <div className="flex flex-col gap-6">
            {/* gateway mode */}
            <div>
              <ControlRow
                title="Proxy sign-in"
                control={
                  <Toggle
                    checked={gatewayOn}
                    disabled={busy !== null || yamlDirty || bindDirty}
                    onChange={(next) =>
                      next ? setConfirmGateway(true) : void disableGateway()
                    }
                    label="Proxy sign-in (disable admin login)"
                  />
                }
              >
                <p className="mt-1 text-caption leading-5 text-low">
                  {gatewayOn
                    ? "On. Your reverse proxy signs people in and proves it with a secret header. Password login is off."
                    : "Off. The panel's own password login is the only way in."}
                </p>
              </ControlRow>
              {yamlDirty && (
                <p className="mt-2 text-caption text-warn">
                  Save or revert the config editor below before changing the
                  sign-in mode. The sign-in mode updates the saved config.
                </p>
              )}
              {gatewayOn && settings.auth.gatewaySecret && (
                <div className="mt-3 flex flex-col gap-3">
                  <div>
                    <p className="mb-1.5 text-caption text-mid">
                      Trust secret{" "}
                      <span className="text-low">
                        (your proxy sends it in the X-Hangar-Trust header)
                      </span>
                    </p>
                    <div className="flex items-center gap-2 rounded-md border border-line2 bg-bg0 px-3 py-2">
                      <code
                        className="min-w-0 flex-1 truncate font-mono text-caption text-hi"
                        title="First and last 6 characters shown; Copy carries the full secret"
                      >
                        {settings.auth.gatewaySecret.slice(0, 6)}…
                        {settings.auth.gatewaySecret.slice(-6)}
                      </code>
                      <CopyButton
                        text={settings.auth.gatewaySecret}
                        label="Copy trust secret"
                      />
                    </div>
                  </div>
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <p className="max-w-md text-caption text-low">
                      Regenerating immediately invalidates the secret your proxy
                      currently sends. Do it only with the proxy config at hand.
                    </p>
                    <DangerConfirm
                      label="Regenerate secret"
                      confirmLabel="Regenerate?"
                      onConfirm={regenerateSecret}
                    />
                  </div>
                </div>
              )}
            </div>

            {/* admin password */}
            <div className="border-t border-line pt-5">
              <p className="text-small text-hi">Admin password</p>
              <p className="mt-1 text-caption text-low">
                Sessions last 24 hours. Changing it signs out every other
                session.
              </p>
              <div className="mt-4 flex flex-col gap-4">
                <Field label="Current password">
                  <Input
                    type="password"
                    value={pw.current}
                    autoComplete="current-password"
                    onChange={(e) =>
                      setPw((p) => ({ ...p, current: e.target.value }))
                    }
                  />
                </Field>
                <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                  <Field label="New password" hint="At least 8 characters">
                    <Input
                      type="password"
                      value={pw.next}
                      autoComplete="new-password"
                      onChange={(e) =>
                        setPw((p) => ({ ...p, next: e.target.value }))
                      }
                    />
                  </Field>
                  <Field label="Confirm new password">
                    <Input
                      type="password"
                      value={pw.confirm}
                      autoComplete="new-password"
                      onChange={(e) =>
                        setPw((p) => ({ ...p, confirm: e.target.value }))
                      }
                    />
                  </Field>
                </div>
                {pwError && <p className="text-small text-err">{pwError}</p>}
                <div>
                  <Button
                    variant="primary"
                    disabled={
                      !pw.current || !pw.next || !pw.confirm || busy !== null
                    }
                    onClick={changePassword}
                  >
                    {busy === "pw" ? "Updating" : "Update password"}
                  </Button>
                </div>
              </div>
            </div>
          </div>
        </Disclosure>

        <Disclosure
          title="Server address"
          summary={
            bindDirty ? (
              <span className="text-warn">edited</span>
            ) : (
              `${bindSummary} · needs a restart to change`
            )
          }
        >
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-[1fr_120px]">
            <Field label="Bind host" hint="Empty binds every network interface">
              <Input
                value={bind.host}
                onChange={(e) =>
                  setBind((b) => ({ ...b, host: e.target.value }))
                }
                placeholder="127.0.0.1"
              />
            </Field>
            <Field label="Port">
              <NumField
                min={1}
                max={65535}
                value={bind.port}
                onCommit={(n) => setBind((b) => ({ ...b, port: n }))}
              />
            </Field>
          </div>
          <p className="mt-2 text-caption text-low">
            Until an admin password is set, hangar forces 127.0.0.1 regardless.
            An empty host (":8080") exposes the panel and API to the network on
            purpose. Saving rewrites config.yaml and needs one restart.
          </p>
          <div className="mt-4">
            <Button
              disabled={!bindDirty || busy !== null || !bind.port}
              onClick={saveBind}
            >
              {busy === "bind"
                ? "Saving"
                : yamlDirty
                  ? "Save changes"
                  : "Save bind address"}
            </Button>
          </div>
        </Disclosure>

        <Disclosure
          title="config.yaml"
          summary={
            yamlDirty ? (
              <span className="text-warn">edited · not saved</span>
            ) : settings.firstRun ? (
              "not on disk yet"
            ) : (
              plural(yamlLines, "line") + " · saved"
            )
          }
        >
          {settings.firstRun && (
            <p className="mb-3 rounded-md border border-line bg-bg2/40 px-3 py-2 text-small text-mid">
              config.yaml does not exist yet, so the engine is running on
              defaults. The editor below starts empty. Paste or write a config
              and save to create it.
            </p>
          )}
          <textarea
            value={yaml}
            onChange={(e) => setYaml(e.target.value)}
            spellCheck={false}
            className="h-64 w-full resize-y rounded-md border border-line2 bg-bg0 p-3 font-mono text-base leading-6 text-hi focus:border-accent/70 sm:h-80 sm:p-4 lg:text-caption lg:leading-5"
            aria-label="config.yaml contents"
          />
          <div className="mt-4 flex flex-wrap items-center gap-2">
            <Button
              variant="primary"
              disabled={!yamlDirty || busy !== null || !yaml.trim()}
              onClick={saveYaml}
            >
              {busy === "yaml"
                ? "Saving"
                : bindDirty
                  ? "Save changes"
                  : "Save config"}
            </Button>
            <Button
              variant="ghost"
              disabled={!yamlDirty}
              onClick={() => setYaml(settings.configYaml)}
            >
              <RotateCcw size={13} /> Revert
            </Button>
            <p className="text-caption text-low">
              Routing and visibility apply immediately. Bind changes require a
              restart.
            </p>
          </div>
        </Disclosure>

        <Disclosure title="Export & import" summary="Config and usage files">
          <div className="flex flex-wrap gap-2">
            <Button
              onClick={() =>
                download("hangar-config.yaml", settings.configYaml, "text/yaml")
              }
              disabled={settings.firstRun}
            >
              <Download size={13} /> Export config
            </Button>
            <Button onClick={() => void exportUsageCsv()}>
              <Download size={13} /> Export usage (CSV)
            </Button>
            <Button onClick={() => fileRef.current?.click()}>
              <Upload size={13} /> Import config
            </Button>
            <input
              ref={fileRef}
              type="file"
              accept=".yaml,.yml,text/yaml"
              className="hidden"
              onChange={async (e) => {
                const file = e.target.files?.[0];
                if (!file) return;
                try {
                  setYaml(await file.text());
                  toast(`${file.name} loaded, review and save`);
                } catch {
                  toast("Couldn’t read the file. Choose it again.", "err");
                }
                e.target.value = "";
              }}
            />
          </div>
          <p className="mt-3 text-caption text-low">
            Config exports are the file on disk. The usage export contains the
            most recent 1000 requests from the event log. Importing only fills
            the editor. Nothing is written until you save.
          </p>
        </Disclosure>
      </div>

      <Modal
        open={confirmGateway}
        dismissible={busy !== "auth"}
        onClose={() => setConfirmGateway(false)}
        title="Disable admin login?"
        footer={
          <>
            <Button variant="ghost" onClick={() => setConfirmGateway(false)}>
              Cancel
            </Button>
            <Button
              variant="danger"
              disabled={busy === "auth"}
              onClick={() => void enableGateway()}
            >
              {busy === "auth" ? "Enabling" : "Enable proxy sign-in"}
            </Button>
          </>
        }
      >
        <div className="flex flex-col gap-3 text-small leading-6 text-mid">
          <p>
            Hangar will stop accepting password logins. The public URL only
            keeps working when your reverse proxy sends{" "}
            <code className="rounded bg-bg2 px-1 py-0.5 font-mono text-caption text-hi">
              X-Hangar-Trust
            </code>{" "}
            with the shared secret on every proxied request.
          </p>
          <p className="rounded-md border border-err/25 bg-err/10 px-3 py-2 text-caption text-err">
            Your proxy must send X-Hangar-Trust on every request, or the public
            URL locks you out. Loopback access keeps working with the secret.
          </p>
          <p>
            A fresh 64-character secret is generated now; copy it into the
            gateway config. Your current session stays valid, and flipping back
            to password login is one toggle away.
          </p>
        </div>
      </Modal>
    </Page>
  );
}

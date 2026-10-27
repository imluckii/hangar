import { useEffect, useRef, useState } from "react";
import { Download, RotateCcw, Upload } from "lucide-react";
import { api } from "../api/client";
import type { Settings } from "../api/types";
import { Page, PageLoading } from "../components/Page";
import { PageHeader, Panel } from "../components/Panel";
import { Button } from "../components/Button";
import { Field, Input } from "../components/Field";
import { useToast } from "../components/Toast";

export default function SettingsPage() {
  const [settings, setSettings] = useState<Settings | null>(null);
  const [yaml, setYaml] = useState("");
  const [bind, setBind] = useState({ host: "", port: 8080 });
  const [pw, setPw] = useState({ current: "", next: "", confirm: "" });
  const [pwError, setPwError] = useState<string | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const fileRef = useRef<HTMLInputElement | null>(null);
  const toast = useToast();

  useEffect(() => {
    let alive = true;
    api.settings.get().then((s) => {
      if (!alive) return;
      setSettings(s);
      setYaml(s.configYaml);
      setBind(s.bind);
    });
    return () => {
      alive = false;
    };
  }, []);

  if (!settings) return <PageLoading rows={3} />;

  const yamlDirty = yaml !== settings.configYaml;
  const bindDirty = bind.host !== settings.bind.host || bind.port !== settings.bind.port;

  const saveAll = async (next: Settings, msg: string) => {
    setBusy("settings");
    try {
      const saved = await api.settings.save(next);
      setSettings(saved);
      toast(msg);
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
      toast("Admin password updated");
    } catch (e) {
      setPwError(e instanceof Error ? e.message : "Could not change the password.");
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

  const yamlLines = yaml.split("\n").length;

  return (
    <Page>
      <PageHeader
        title="Settings"
        description="Server binding, admin access, and the raw config — the YAML file is the truth."
      />

      <div className="grid grid-cols-1 gap-4 xl:grid-cols-2">
        <Panel title="Server">
          <div className="grid grid-cols-[1fr_120px] gap-4">
            <Field label="Bind host">
              <Input
                value={bind.host}
                onChange={(e) => setBind((b) => ({ ...b, host: e.target.value }))}
                placeholder="0.0.0.0"
              />
            </Field>
            <Field label="Port">
              <Input
                type="number"
                min={1}
                max={65535}
                value={bind.port}
                onChange={(e) => setBind((b) => ({ ...b, port: Number(e.target.value) || 0 }))}
              />
            </Field>
          </div>
          <p className="mt-2 text-[12px] text-low">
            Binding changes rewrite config.yaml and need one restart to take effect.
          </p>
          <div className="mt-4">
            <Button
              disabled={!bindDirty || busy === "settings"}
              onClick={() => saveAll({ ...settings, bind }, "Bind address saved — restart to apply")}
            >
              {busy === "settings" ? "Saving" : "Save bind address"}
            </Button>
          </div>
        </Panel>

        <Panel title="Admin password">
          <div className="flex flex-col gap-4">
            <Field label="Current password">
              <Input
                type="password"
                value={pw.current}
                autoComplete="current-password"
                onChange={(e) => setPw((p) => ({ ...p, current: e.target.value }))}
              />
            </Field>
            <div className="grid grid-cols-2 gap-4">
              <Field label="New password">
                <Input
                  type="password"
                  value={pw.next}
                  autoComplete="new-password"
                  onChange={(e) => setPw((p) => ({ ...p, next: e.target.value }))}
                />
              </Field>
              <Field label="Confirm new password">
                <Input
                  type="password"
                  value={pw.confirm}
                  autoComplete="new-password"
                  onChange={(e) => setPw((p) => ({ ...p, confirm: e.target.value }))}
                />
              </Field>
            </div>
            {pwError && <p className="text-[12.5px] text-err">{pwError}</p>}
            <div>
              <Button
                disabled={!pw.current || !pw.next || !pw.confirm || busy === "pw"}
                onClick={changePassword}
              >
                {busy === "pw" ? "Updating" : "Update password"}
              </Button>
            </div>
          </div>
        </Panel>
      </div>

      <Panel
        title="Configuration"
        className="mt-4"
        right={
          <span className="flex items-center gap-2 font-mono text-[11px] text-low">
            {yamlDirty && <span className="size-1.5 rounded-full bg-warn" />}
            {yamlLines} lines {yamlDirty ? "· edited" : ""}
          </span>
        }
      >
        <textarea
          value={yaml}
          onChange={(e) => setYaml(e.target.value)}
          spellCheck={false}
          className="h-80 w-full resize-y rounded-md border border-line2 bg-bg0 p-4 font-mono text-[12px] leading-5 text-hi focus:border-accent/70 focus:outline-none"
          aria-label="config.yaml contents"
        />
        <div className="mt-4 flex flex-wrap items-center gap-2">
          <Button
            variant="primary"
            disabled={!yamlDirty || busy === "settings"}
            onClick={() => saveAll({ ...settings, configYaml: yaml }, "config.yaml written — hot reload queued")}
          >
            {busy === "settings" ? "Writing" : "Save config"}
          </Button>
          <Button variant="ghost" disabled={!yamlDirty} onClick={() => setYaml(settings.configYaml)}>
            <RotateCcw size={13} /> Revert
          </Button>
        </div>
      </Panel>

      <Panel title="Data" className="mt-4">
        <div className="flex flex-wrap gap-2">
          <Button
            onClick={() => download("hangar-config.yaml", settings.configYaml, "text/yaml")}
          >
            <Download size={13} /> Export config
          </Button>
          <Button
            onClick={() =>
              download(
                "hangar-usage.csv",
                "ts,account,provider,model,tokens_in,tokens_out,latency_ms,status\n",
                "text/csv",
              )
            }
          >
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
              setYaml(await file.text());
              toast(`${file.name} loaded — review and save`);
              e.target.value = "";
            }}
          />
        </div>
        <p className="mt-3 text-[12px] text-low">
          Exports are plain files on your machine. Importing only fills the editor — nothing is
          written until you save.
        </p>
      </Panel>
    </Page>
  );
}

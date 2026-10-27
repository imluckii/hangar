import { useCallback, useEffect, useRef, useState } from "react";
import { Check, ExternalLink, Loader2 } from "lucide-react";
import type { DeviceLogin, LoginPoll, Provider } from "../api/types";
import { api } from "../api/client";
import { Button } from "./Button";
import { CopyButton } from "./CopyButton";
import { Modal } from "./Modal";
import { ProviderTag } from "./Status";
import { cn } from "../lib/cn";

type Step = "pick" | "authorize" | "done";

type ParkedAccount = Extract<LoginPoll, { status: "complete" }>["account"];

const PROVIDERS: Array<{
  id: Provider;
  name: string;
  flow: string;
  note: string;
  enabled: boolean;
}> = [
  {
    id: "codex",
    name: "Codex",
    flow: "Device flow",
    note: "ChatGPT Plus, Max and Pro accounts. Hangar shows a code, you approve it at chatgpt.com.",
    enabled: true,
  },
  {
    id: "claude",
    name: "Claude",
    flow: "OAuth",
    note: "Claude Pro and Max accounts. Opens claude.ai, you approve, Hangar finishes the rest.",
    enabled: true,
  },
];

/**
 * Add-account wizard: provider pick -> device code / OAuth URL -> polling -> parked.
 * Talks to POST /api/admin/accounts/login/{start,poll,cancel}.
 */
export function AddAccountWizard({
  open,
  onClose,
  onAdded,
}: {
  open: boolean;
  onClose: () => void;
  onAdded: (label: string) => void;
}) {
  const [step, setStep] = useState<Step>("pick");
  const [device, setDevice] = useState<DeviceLogin | null>(null);
  const [pollMsg, setPollMsg] = useState("Waiting for authorization");
  const [elapsed, setElapsed] = useState(0);
  const [done, setDone] = useState<ParkedAccount | null>(null);
  const [error, setError] = useState<string | null>(null);
  const cancelled = useRef(false);

  const reset = useCallback(() => {
    setStep("pick");
    setDevice(null);
    setPollMsg("Waiting for authorization");
    setElapsed(0);
    setDone(null);
    setError(null);
  }, []);

  const close = useCallback(() => {
    cancelled.current = true;
    if (device) void api.accounts.loginCancel(device.deviceCode).catch(() => {});
    reset();
    onClose();
  }, [device, onClose, reset]);

  const start = async (p: Provider) => {
    cancelled.current = false;
    setError(null);
    try {
      const d = await api.accounts.loginStart(p);
      setDevice(d);
      setElapsed(0);
      setStep("authorize");
    } catch (e) {
      setError(e instanceof Error ? e.message : "Could not start the login flow. Try again.");
    }
  };

  // poll while authorizing
  useEffect(() => {
    if (step !== "authorize" || !device) return;
    const tick = async () => {
      if (cancelled.current) return;
      try {
        const res = await api.accounts.loginPoll(device.deviceCode);
        if (cancelled.current) return;
        if (res.status === "complete") {
          setDone(res.account);
          setStep("done");
          onAdded(res.account.label);
          return;
        }
        if (res.status === "expired") {
          setError(res.error ?? "The code expired. Start again.");
          setStep("pick");
          return;
        }
        setPollMsg(res.message ?? "Waiting for authorization");
        timer = setTimeout(tick, device.intervalSec * 1000);
      } catch (e) {
        if (cancelled.current) return;
        setError(e instanceof Error ? e.message : "Login polling failed.");
        setStep("pick");
      }
    };
    let timer = setTimeout(tick, device.intervalSec * 1000);
    const clock = setInterval(() => setElapsed((e) => e + 1), 1000);
    return () => {
      clearTimeout(timer);
      clearInterval(clock);
    };
  }, [step, device, onAdded]);

  return (
    <Modal
      open={open}
      onClose={close}
      title={step === "pick" ? "Add account" : step === "authorize" ? "Authorize Hangar" : "Account parked"}
    >
      {step === "pick" && (
        <div className="flex flex-col gap-2.5">
          {PROVIDERS.map((p) => (
            <button
              key={p.id}
              disabled={!p.enabled}
              onClick={() => {
                void start(p.id);
              }}
              className={cn(
                "flex cursor-pointer items-start gap-3 rounded-lg border p-4 text-left transition-colors duration-150",
                p.enabled
                  ? "border-line2 hover:border-accent/50 hover:bg-bg2"
                  : "cursor-not-allowed border-line opacity-45",
              )}
            >
              <ProviderTag provider={p.id} />
              <div className="min-w-0 flex-1">
                <div className="flex items-baseline justify-between gap-2">
                  <span className="text-[13.5px] font-medium text-hi">{p.name}</span>
                  <span className="text-[11px] text-low">{p.flow}</span>
                </div>
                <p className="mt-1 text-[12.5px] leading-5 text-mid">{p.note}</p>
              </div>
            </button>
          ))}
          {error && <p className="text-[12.5px] text-err">{error}</p>}
          <p className="mt-1 text-[12px] text-low">
            Logins run through the provider's own device flow — Hangar never sees your password.
          </p>
        </div>
      )}

      {step === "authorize" && device && (
        <div className="flex flex-col items-center py-2 text-center">
          {device.userCode ? (
            <>
              <p className="text-[13px] text-mid">Enter this code at</p>
              <a
                href={device.verificationUrl}
                target="_blank"
                rel="noreferrer"
                className="inline-flex items-center gap-1.5 text-[13.5px] text-accent hover:text-accent-hi"
              >
                {device.verificationUrl}
                <ExternalLink size={12} />
              </a>
              <div className="mt-5 flex items-center gap-2 rounded-lg border border-line2 bg-bg0 px-6 py-4">
                <span className="font-mono text-2xl font-medium tracking-[0.18em] text-hi">
                  {device.userCode}
                </span>
                <CopyButton text={device.userCode} label="Copy code" />
              </div>
            </>
          ) : (
            <>
              <p className="text-[13px] text-mid">Open this link to authorize Hangar</p>
              <div className="mt-4 flex items-center gap-2 rounded-lg border border-line2 bg-bg0 px-5 py-3">
                <span className="truncate font-mono text-[13px] text-hi">
                  {device.verificationUrl}
                </span>
                <CopyButton text={device.verificationUrl} label="Copy link" />
              </div>
              <p className="mt-3 max-w-[380px] text-[12px] text-low">
                The browser must land on the local callback — forward the port first when working
                over SSH (ssh -L 54545:localhost:54545 this-host).
              </p>
            </>
          )}

          <div className="mt-6 flex items-center gap-2.5 text-[12.5px] text-mid">
            <Loader2 size={13} className="animate-spin text-accent" />
            {pollMsg}
            <span className="tnum font-mono text-[11.5px] text-low">{elapsed}s</span>
          </div>
          <p className="mt-2 text-[12px] text-low">Closing this dialog cancels the login.</p>
        </div>
      )}

      {step === "done" && done && (
        <div className="flex flex-col items-center py-2 text-center">
          <span className="flex size-10 items-center justify-center rounded-full border border-ok/30 bg-ok/10">
            <Check size={18} className="text-ok" />
          </span>
          <p className="mt-4 text-[15px] font-medium text-hi">{done.label} parked</p>
          <p className="mt-1 text-[13px] text-mid">
            {done.provider === "codex" ? "Codex" : "Claude"}
            {done.plan ? ` · ${done.plan}` : ""} · routing enabled
          </p>
          <Button variant="primary" className="mt-6 w-full" onClick={close}>
            Done
          </Button>
        </div>
      )}

      {step !== "done" && (
        <div className="mt-6 flex justify-end">
          <Button variant="ghost" onClick={close}>
            Cancel
          </Button>
        </div>
      )}
    </Modal>
  );
}

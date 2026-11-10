import { useCallback, useEffect, useRef, useState } from "react";
import { Check, ExternalLink } from "lucide-react";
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
  const [starting, setStarting] = useState(false);
  const startingRef = useRef(false);
  const runId = useRef(0);
  const onAddedRef = useRef(onAdded);
  onAddedRef.current = onAdded;
  useEffect(() => {
    if (open) cancelled.current = false;
    return () => {
      cancelled.current = true;
      runId.current++;
    };
  }, [open]);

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
    runId.current++;
    if (device)
      void api.accounts.loginCancel(device.deviceCode).catch(() => {});
    reset();
    onClose();
  }, [device, onClose, reset]);

  const start = async (p: Provider) => {
    if (startingRef.current) return;
    startingRef.current = true;
    setStarting(true);
    const run = ++runId.current;
    cancelled.current = false;
    setError(null);
    try {
      const d = await api.accounts.loginStart(p);
      if (cancelled.current || run !== runId.current) {
        void api.accounts.loginCancel(d.deviceCode).catch(() => {});
        return;
      }
      setDevice(d);
      setElapsed(0);
      setStep("authorize");
    } catch (e) {
      if (!cancelled.current && run === runId.current)
        setError(
          e instanceof Error
            ? e.message
            : "Could not start the login flow. Try again.",
        );
    } finally {
      startingRef.current = false;
      setStarting(false);
    }
  };

  // poll while authorizing
  useEffect(() => {
    if (!open || step !== "authorize" || !device) return;
    let alive = true;
    const tick = async () => {
      if (!alive || cancelled.current) return;
      try {
        const res = await api.accounts.loginPoll(device.deviceCode);
        if (!alive || cancelled.current) return;
        if (res.status === "complete") {
          setDone(res.account);
          setStep("done");
          onAddedRef.current(res.account.label);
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
        if (!alive || cancelled.current) return;
        setError(
          e instanceof Error
            ? e.message
            : "Could not check the login status. Start again.",
        );
        setStep("pick");
      }
    };
    let timer = setTimeout(tick, device.intervalSec * 1000);
    const clock = setInterval(() => setElapsed((e) => e + 1), 1000);
    return () => {
      alive = false;
      clearTimeout(timer);
      clearInterval(clock);
    };
  }, [step, device, open]);

  return (
    <Modal
      open={open}
      onClose={close}
      title={
        step === "pick"
          ? "Add account"
          : step === "authorize"
            ? "Authorize Hangar"
            : "Account added"
      }
    >
      {step === "pick" && (
        <div className="flex flex-col gap-3">
          {PROVIDERS.map((p) => (
            <button
              key={p.id}
              disabled={!p.enabled || starting}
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
                  <span className="text-small font-medium text-hi">
                    {p.name}
                  </span>
                  <span className="text-fine text-low">{p.flow}</span>
                </div>
                <p className="mt-1 text-small leading-5 text-mid">{p.note}</p>
              </div>
            </button>
          ))}
          {error && <p className="text-small text-err">{error}</p>}
          <p className="mt-1 text-caption text-low">
            Logins run through the provider's own device flow. Hangar never sees
            your password.
          </p>
        </div>
      )}

      {step === "authorize" && device && (
        <div className="flex flex-col items-center py-2 text-center">
          {device.userCode ? (
            <>
              <p className="text-small text-mid">Enter this code at</p>
              <a
                href={device.verificationUrl}
                target="_blank"
                rel="noreferrer"
                className="inline-flex max-w-full items-center gap-1.5 break-all text-small text-accent hover:text-accent-hi"
              >
                {device.verificationUrl}
                <ExternalLink size={12} className="shrink-0" />
              </a>
              <div className="mt-5 flex items-center gap-2 rounded-lg border border-line2 bg-bg0 px-6 py-4">
                <span className="font-mono text-title font-medium tracking-[0.18em] text-hi">
                  {device.userCode}
                </span>
                <CopyButton text={device.userCode} label="Copy code" />
              </div>
            </>
          ) : (
            <>
              <p className="text-small text-mid">
                Open this link to authorize Hangar
              </p>
              <div className="mt-4 flex max-w-full items-center gap-2 rounded-lg border border-line2 bg-bg0 px-5 py-3">
                <span className="min-w-0 truncate font-mono text-small text-hi">
                  {device.verificationUrl}
                </span>
                <CopyButton text={device.verificationUrl} label="Copy link" />
              </div>
              <p className="mt-3 max-w-[380px] text-caption text-low">
                The browser must land on the local callback. When working over
                SSH, forward the port first (ssh -L 54545:localhost:54545
                this-host).
              </p>
            </>
          )}

          <div className="mt-6 flex items-center gap-3 text-small text-mid">
            <span
              className="size-1.5 shrink-0 rounded-full bg-accent"
              aria-hidden
            />
            {pollMsg}
            <span className="tnum font-mono text-fine text-low">
              {elapsed}s
            </span>
          </div>
          <p className="mt-2 text-caption text-low">
            Closing this dialog cancels the login.
          </p>
        </div>
      )}

      {step === "done" && done && (
        <div className="flex flex-col items-center py-2 text-center">
          <span className="flex size-10 items-center justify-center rounded-full border border-ok/30 bg-ok/10">
            <Check size={18} className="text-ok" />
          </span>
          <p className="mt-4 text-lead font-medium text-hi">
            {done.label} added
          </p>
          <p className="mt-1 text-small text-mid">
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

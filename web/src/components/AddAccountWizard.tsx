import { useCallback, useEffect, useRef, useState } from "react";
import { ExternalLink } from "lucide-react";
import type { DeviceLogin, LoginPoll, Provider } from "../api/types";
import { api } from "../api/client";
import { Button } from "./Button";
import { CopyButton } from "./CopyButton";
import { Modal } from "./Modal";
import { cn } from "../lib/cn";

type Step = "pick" | "authorize" | "done";

type ParkedAccount = Extract<LoginPoll, { status: "complete" }>["account"];

const PROVIDERS: Array<{
  id: Provider;
  name: string;
  note: string;
  enabled: boolean;
}> = [
  {
    id: "codex",
    name: "Codex",
    note: "Approve a device code with your subscription account.",
    enabled: true,
  },
  {
    id: "claude",
    name: "Claude",
    note: "Sign in with your subscription account in the browser.",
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
  const activeCode = useRef<string | null>(null);
  const startStatusRef = useRef<HTMLParagraphElement | null>(null);
  const pickErrorRef = useRef<HTMLParagraphElement | null>(null);
  const cancelLogin = useCallback(() => {
    const code = activeCode.current;
    activeCode.current = null;
    if (code) void api.accounts.loginCancel(code).catch(() => {});
  }, []);
  useEffect(() => {
    onAddedRef.current = onAdded;
  }, [onAdded]);
  // The tapped card disables while the start request runs, which would drop
  // keyboard focus to <body>. Keep focus on the pending status, then on the
  // error if the start fails.
  useEffect(() => {
    if (starting) startStatusRef.current?.focus();
  }, [starting]);
  useEffect(() => {
    if (error && step === "pick") pickErrorRef.current?.focus();
  }, [error, step]);
  useEffect(() => {
    if (open) cancelled.current = false;
    const leave = () => {
      cancelled.current = true;
      runId.current++;
      cancelLogin();
    };
    window.addEventListener("pagehide", leave);
    return () => {
      window.removeEventListener("pagehide", leave);
      leave();
    };
  }, [open, cancelLogin]);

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
    cancelLogin();
    reset();
    onClose();
  }, [cancelLogin, onClose, reset]);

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
      activeCode.current = d.deviceCode;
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
          activeCode.current = null;
          setDone(res.account);
          setStep("done");
          onAddedRef.current(res.account.label);
          return;
        }
        if (res.status === "expired") {
          activeCode.current = null;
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
        cancelLogin();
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
  }, [step, device, open, cancelLogin]);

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
                "flex cursor-pointer items-start gap-3 rounded-lg border p-4 text-left transition-colors duration-[var(--dur-1)]",
                p.enabled
                  ? "border-line2 hover:border-accent/50 hover:bg-bg2"
                  : "cursor-not-allowed border-line opacity-45",
              )}
            >
              <div className="min-w-0 flex-1">
                <span className="text-small font-medium text-hi">{p.name}</span>
                <p className="mt-2 text-small leading-5 text-mid">{p.note}</p>
              </div>
            </button>
          ))}
          {starting && (
            <p
              className="text-small text-mid"
              role="status"
              tabIndex={-1}
              ref={startStatusRef}
            >
              Starting sign-in… You can cancel while you wait.
            </p>
          )}
          {error && (
            <p
              className="text-small text-err"
              role="alert"
              tabIndex={-1}
              ref={pickErrorRef}
            >
              {error}
            </p>
          )}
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
                className="inline-flex max-w-full items-center gap-2 break-all text-small text-accent hover:text-accent-hi"
              >
                {device.verificationUrl}
                <ExternalLink
                  size={16}
                  strokeWidth={1.5}
                  className="shrink-0"
                />
              </a>
              <div className="mt-5 flex max-w-full items-center gap-2 rounded-lg bg-bg0 p-4">
                <span className="min-w-0 break-all font-mono text-stat font-medium text-hi">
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
                <span className="min-w-0 break-all font-mono text-small text-hi">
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
            <span className="tnum text-fine text-low">{elapsed}s</span>
          </div>
          <p className="mt-2 text-caption text-low">
            Closing this dialog or leaving this page cancels the login.
          </p>
        </div>
      )}

      {step === "done" && done && (
        <div className="flex flex-col items-center py-2 text-center">
          <p className="max-w-full break-words text-lead font-medium text-hi">
            {done.label}
          </p>
          <p className="mt-2 text-small text-mid">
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

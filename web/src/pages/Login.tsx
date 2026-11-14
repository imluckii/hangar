import { useState, type FormEvent } from "react";
import { api, ApiError } from "../api/client";
import { Button } from "../components/Button";
import { Input } from "../components/Field";
import { Mark } from "../components/Mark";

/**
 * One screen, three modes:
 * - bootstrap (first run, no password on the engine): set the admin password,
 *   then sign straight in with it
 * - login: the regular password prompt
 * - gateway: admin login is disabled — the fleet's auth-gateway fronts the
 *   panel, so show a notice instead of the (403) password form
 */
export default function LoginPage({
  bootstrap,
  gateway,
  onLogin,
}: {
  bootstrap: boolean;
  gateway: boolean;
  onLogin: () => void;
}) {
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const [setupComplete, setSetupComplete] = useState(false);
  const needsSetup = bootstrap && !setupComplete;
  const mismatch = needsSetup && confirm !== "" && password !== confirm;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!password || busy || mismatch) return;
    if (needsSetup && password.length < 8) {
      setError("Use at least 8 characters, then try again.");
      return;
    }
    setBusy(true);
    setError(null);
    try {
      if (needsSetup) {
        await api.auth.setPassword(password);
        setSetupComplete(true);
        // The engine set the hash; mint the session with the same password.
        await api.auth.login(password);
      } else {
        await api.auth.login(password);
      }
      onLogin();
    } catch (err) {
      setError(
        err instanceof ApiError && err.status === 401
          ? "The password didn’t match; enter it again."
          : err instanceof Error
            ? err.message
            : "Couldn’t sign in. Try again.",
      );
      setBusy(false);
    }
  };

  return (
    <div
      className="relative flex min-h-dvh items-center justify-center px-5 py-6 sm:p-6"
      style={{
        paddingTop: "max(2rem, env(safe-area-inset-top))",
        paddingBottom: "max(2rem, env(safe-area-inset-bottom))",
      }}
    >
      <div className="data-enter w-full max-w-[340px]">
        <div className="mb-6 flex flex-col items-start">
          <div className="mb-6 flex items-center gap-3 text-lead font-semibold">
            <Mark size={26} />
            Hangar
          </div>
          <h1 className="text-title font-medium tracking-tight text-hi">
            {gateway
              ? "Open through your proxy"
              : needsSetup
                ? "Set your password"
                : "Sign in"}
          </h1>
          <p className="mt-2 text-small leading-6 text-mid">
            {gateway
              ? "Your reverse proxy handles sign-in."
              : needsSetup
                ? "Use at least 8 characters."
                : "Sign in to manage this proxy."}
          </p>
        </div>

        {gateway ? (
          <div className="rounded-lg bg-bg1 p-4 md:p-5" role="status">
            <p className="text-small leading-6 text-mid">
              Open the panel through its public URL to sign in. Password sign-in
              is disabled here.
            </p>
          </div>
        ) : (
          <form onSubmit={submit} className="rounded-lg bg-bg1 p-4 md:p-5">
            <label className="block">
              <span className="mb-1.5 block text-caption text-mid">
                {needsSetup ? "New admin password" : "Admin password"}
              </span>
              <Input
                type="password"
                value={password}
                autoFocus
                autoComplete={needsSetup ? "new-password" : "current-password"}
                placeholder="••••••••"
                onChange={(e) => {
                  setPassword(e.target.value);
                  setError(null);
                }}
              />
            </label>

            {needsSetup && (
              <label className="mt-3 block">
                <span className="mb-1.5 block text-caption text-mid">
                  Confirm password
                </span>
                <Input
                  type="password"
                  value={confirm}
                  autoComplete="new-password"
                  placeholder="••••••••"
                  onChange={(e) => {
                    setConfirm(e.target.value);
                    setError(null);
                  }}
                />
              </label>
            )}

            {(error || mismatch) && (
              <p className="mt-2 text-small text-err" role="alert">
                {mismatch
                  ? "The passwords don't match. Re-enter the confirmation."
                  : error}
              </p>
            )}

            <Button
              type="submit"
              variant="primary"
              className="mt-4 min-h-11 w-full"
              disabled={!password || busy || mismatch}
            >
              {busy
                ? "Checking"
                : needsSetup
                  ? "Set password and sign in"
                  : "Sign in"}
            </Button>
          </form>
        )}

        {needsSetup && !gateway && (
          <p className="mt-4 text-caption text-low">
            Until you set a password, the panel only accepts connections from
            this machine.
          </p>
        )}
      </div>
    </div>
  );
}

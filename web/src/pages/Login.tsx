import { useState, type FormEvent } from "react";
import { ShieldCheck } from "lucide-react";
import { api } from "../api/client";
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
      setError("Pick at least 8 characters.");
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
        err instanceof Error ? err.message : "Sign-in failed. Try again",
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
      <div className="w-full max-w-[340px]">
        <div className="mb-6 flex flex-col items-start">
          <div className="mb-6 flex items-center gap-3 text-lead font-semibold">
            <Mark size={26} />
            Hangar
          </div>
          <h1 className="mt-4 text-title font-medium tracking-tight text-hi">
            {gateway
              ? "Open through your proxy"
              : needsSetup
                ? "Set your password"
                : "Sign in"}
          </h1>
          <p className="mt-1 text-small text-mid">
            {gateway
              ? "Admin login is disabled"
              : needsSetup
                ? "Set the admin password"
                : "Manage accounts, routing and client access."}
          </p>
        </div>

        {gateway ? (
          <div
            className="rounded-xl border border-line bg-bg1 p-5"
            role="status"
          >
            <div className="flex items-start gap-3">
              <span className="mt-0.5 flex size-8 shrink-0 items-center justify-center rounded-lg bg-accent/10 text-accent">
                <ShieldCheck size={16} />
              </span>
              <div>
                <p className="text-small text-hi">
                  This panel uses proxy sign-in
                </p>
                <p className="mt-1.5 text-caption leading-5 text-mid">
                  Your reverse proxy signs you in. Open hangar through its
                  public URL and you'll be signed in automatically. There is no
                  password to enter here.
                </p>
              </div>
            </div>
          </div>
        ) : (
          <form
            onSubmit={submit}
            className="rounded-xl border border-line bg-bg1 p-5"
          >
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
                {mismatch ? "The passwords don't match." : error}
              </p>
            )}

            <Button
              type="submit"
              variant="primary"
              className="mt-4 h-12 w-full sm:h-10"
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

        <p className="mt-4 text-center text-fine text-low">
          {gateway
            ? "Password sign-in is off. Open the panel through your reverse proxy instead."
            : bootstrap
              ? "First run: until this password is set, the panel only answers on this machine."
              : "Single admin account. Sessions last 24 hours."}
        </p>
      </div>
    </div>
  );
}

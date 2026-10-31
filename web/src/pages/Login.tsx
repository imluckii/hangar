import { useState, type FormEvent } from "react";
import { motion } from "framer-motion";
import { Loader2, ShieldCheck } from "lucide-react";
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

  const mismatch = bootstrap && confirm !== "" && password !== confirm;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!password || busy || mismatch) return;
    if (bootstrap && password.length < 8) {
      setError("Pick at least 8 characters.");
      return;
    }
    setBusy(true);
    setError(null);
    try {
      if (bootstrap) {
        await api.auth.setPassword(password);
        // The engine set the hash; mint the session with the same password.
        await api.auth.login(password);
      } else {
        await api.auth.login(password);
      }
      onLogin();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Sign-in failed");
      setBusy(false);
    }
  };

  return (
    <div
      className="relative flex min-h-dvh items-center justify-center px-5 py-8 sm:p-6"
      style={{
        paddingTop: "max(2rem, env(safe-area-inset-top))",
        paddingBottom: "max(2rem, env(safe-area-inset-bottom))",
      }}
    >
      <motion.div
        initial={{ opacity: 0, y: 14 }}
        animate={{ opacity: 1, y: 0 }}
        transition={{ duration: 0.24, ease: [0.22, 1, 0.36, 1] }}
        className="w-full max-w-[340px]"
      >
        <div className="mb-8 flex flex-col items-center">
          <Mark size={38} />
          <h1 className="mt-4 text-stat font-semibold tracking-tight text-hi">Hangar</h1>
          <p className="mt-1 text-small text-mid">
            {gateway ? "Admin login is disabled" : bootstrap ? "Set the admin password" : "Sign in to the admin panel"}
          </p>
        </div>

        {gateway ? (
          <motion.div
            initial={{ opacity: 0, y: 10 }}
            animate={{ opacity: 1, y: 0 }}
            transition={{ duration: 0.24, ease: [0.22, 1, 0.36, 1], delay: 0.05 }}
            className="rounded-xl border border-line bg-bg1 p-5 shadow-[0_16px_64px_-24px_rgba(0,0,0,0.7)]"
            role="status"
          >
            <div className="flex items-start gap-3">
              <span className="mt-0.5 flex size-8 shrink-0 items-center justify-center rounded-lg bg-accent/10 text-accent">
                <ShieldCheck size={16} />
              </span>
              <div>
                <p className="text-small text-hi">This panel is gateway-fronted</p>
                <p className="mt-1.5 text-caption leading-5 text-mid">
                  Admin auth is handled by the gateway. Open hangar through the fleet's
                  auth-gateway and you'll be signed in automatically — there is no password
                  to enter here.
                </p>
              </div>
            </div>
          </motion.div>
        ) : (
        <form
          onSubmit={submit}
          className="rounded-xl border border-line bg-bg1 p-5 shadow-[0_16px_64px_-24px_rgba(0,0,0,0.7)]"
        >
          <label className="block">
            <span className="mb-1.5 block text-caption text-mid">
              {bootstrap ? "New admin password" : "Admin password"}
            </span>
            <Input
              type="password"
              value={password}
              autoFocus
              autoComplete={bootstrap ? "new-password" : "current-password"}
              placeholder="••••••••"
              onChange={(e) => {
                setPassword(e.target.value);
                setError(null);
              }}
            />
          </label>

          {bootstrap && (
            <label className="mt-3 block">
              <span className="mb-1.5 block text-caption text-mid">Confirm password</span>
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
            <motion.p
              initial={{ x: -4 }}
              animate={{ x: [0, -5, 5, -3, 3, 0] }}
              transition={{ duration: 0.3 }}
              className="mt-2.5 text-small text-err"
              role="alert"
            >
              {mismatch ? "The passwords don't match." : error}
            </motion.p>
          )}

          <Button
            type="submit"
            variant="primary"
            className="mt-4 h-12 w-full sm:h-10"
            disabled={!password || busy || mismatch}
          >
            {busy && <Loader2 size={14} className="animate-spin" />}
            {busy ? "Checking" : bootstrap ? "Set password & unlock" : "Unlock panel"}
          </Button>
        </form>
        )}

        <p className="mt-4 text-center text-fine text-low">
          {gateway
            ? "Password sign-in is disabled in gateway mode — reach the panel via the auth-gateway."
            : bootstrap
              ? "First run — the panel is loopback-only until this password is set."
              : "Single admin account. Sessions last 24 hours."}
        </p>
      </motion.div>
    </div>
  );
}

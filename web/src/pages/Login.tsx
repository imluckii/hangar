import { useState, type FormEvent } from "react";
import { motion } from "framer-motion";
import { Loader2 } from "lucide-react";
import { api } from "../api/client";
import { Button } from "../components/Button";
import { Input } from "../components/Field";
import { Mark } from "../components/Mark";

/**
 * One screen, two modes:
 * - bootstrap (first run, no password on the engine): set the admin password,
 *   then sign straight in with it
 * - login: the regular password prompt
 */
export default function LoginPage({
  bootstrap,
  onLogin,
}: {
  bootstrap: boolean;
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
      <div
        className="pointer-events-none absolute inset-0"
        style={{
          background:
            "radial-gradient(560px 320px at 50% 38%, rgba(232,163,61,0.055), transparent 70%)",
        }}
        aria-hidden
      />
      <motion.div
        initial={{ opacity: 0, y: 14 }}
        animate={{ opacity: 1, y: 0 }}
        transition={{ duration: 0.24, ease: [0.22, 1, 0.36, 1] }}
        className="w-full max-w-[340px]"
      >
        <div className="mb-8 flex flex-col items-center">
          <Mark size={38} />
          <h1 className="mt-4 text-[19px] font-semibold tracking-tight text-hi">Hangar</h1>
          <p className="mt-1 text-[13px] text-mid">
            {bootstrap ? "Set the admin password" : "Sign in to the admin panel"}
          </p>
        </div>

        <form
          onSubmit={submit}
          className="rounded-xl border border-line bg-bg1 p-5 shadow-[0_16px_64px_-24px_rgba(0,0,0,0.7)]"
        >
          <label className="block">
            <span className="mb-1.5 block text-[12px] text-mid">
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
              <span className="mb-1.5 block text-[12px] text-mid">Confirm password</span>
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
              className="mt-2.5 text-[12.5px] text-err"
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

        <p className="mt-4 text-center text-[11.5px] text-low">
          {bootstrap
            ? "First run — the panel is loopback-only until this password is set."
            : "Single admin account. Sessions last 24 hours."}
        </p>
      </motion.div>
    </div>
  );
}

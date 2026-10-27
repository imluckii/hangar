import { useState, type FormEvent } from "react";
import { motion } from "framer-motion";
import { Loader2 } from "lucide-react";
import { api } from "../api/client";
import { Button } from "../components/Button";
import { Input } from "../components/Field";
import { Mark } from "../components/Mark";

export default function LoginPage({ onLogin }: { onLogin: () => void }) {
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!password || busy) return;
    setBusy(true);
    setError(null);
    try {
      await api.auth.login(password);
      onLogin();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Sign-in failed");
      setBusy(false);
    }
  };

  return (
    <div className="relative flex min-h-screen items-center justify-center p-6">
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
          <p className="mt-1 text-[13px] text-mid">Sign in to the admin panel</p>
        </div>

        <form
          onSubmit={submit}
          className="rounded-xl border border-line bg-bg1 p-5 shadow-[0_16px_64px_-24px_rgba(0,0,0,0.7)]"
        >
          <label className="block">
            <span className="mb-1.5 block text-[12px] text-mid">Admin password</span>
            <Input
              type="password"
              value={password}
              autoFocus
              autoComplete="current-password"
              placeholder="••••••••"
              onChange={(e) => {
                setPassword(e.target.value);
                setError(null);
              }}
            />
          </label>

          {error && (
            <motion.p
              initial={{ x: -4 }}
              animate={{ x: [0, -5, 5, -3, 3, 0] }}
              transition={{ duration: 0.3 }}
              className="mt-2.5 text-[12.5px] text-err"
              role="alert"
            >
              {error}
            </motion.p>
          )}

          <Button
            type="submit"
            variant="primary"
            className="mt-4 h-10 w-full"
            disabled={!password || busy}
          >
            {busy && <Loader2 size={14} className="animate-spin" />}
            {busy ? "Checking" : "Unlock panel"}
          </Button>
        </form>

        <p className="mt-4 text-center text-[11.5px] text-low">
          Mock mode — any password opens the panel.
        </p>
      </motion.div>
    </div>
  );
}

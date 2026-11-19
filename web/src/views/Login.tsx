import { useState } from "react";
import { api } from "../api/client";

/** Password-mode sign-in. Gateway instances never see this screen. */
export default function LoginView({ onSuccess, note }: { onSuccess: () => void; note?: string }) {
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!password || busy) return;
    setBusy(true);
    setError("");
    try {
      await api.login(password);
      onSuccess();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Sign-in failed");
      setBusy(false);
    }
  };

  return (
    <div className="min-h-screen flex items-center justify-center px-6">
      <form onSubmit={submit} className="w-full max-w-xs">
        <div className="flex items-center gap-2.5 mb-6 justify-center">
          <span className="beacon" aria-hidden />
          <span className="font-semibold text-body">Hangar</span>
        </div>
        {note && <p className="text-caption text-mid text-center mb-4">{note}</p>}
        <input
          type="password"
          value={password}
          autoFocus
          onChange={(e) => setPassword(e.target.value)}
          placeholder="Password"
          className="w-full bg-bg1 border border-line2 rounded-ctrl px-3.5 py-2.5 text-small text-hi mb-3"
        />
        {error && (
          <p className="font-mono text-tiny mb-3" style={{ color: "var(--color-err)" }}>
            {error}
          </p>
        )}
        <button
          type="submit"
          disabled={!password || busy}
          className="w-full py-2.5 rounded-ctrl text-small font-medium text-bg0 transition-opacity duration-150 disabled:opacity-40"
          style={{ background: "var(--color-hi)" }}
        >
          {busy ? "Signing in…" : "Sign in"}
        </button>
      </form>
    </div>
  );
}

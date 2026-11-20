import { useState } from "react";
import { api } from "../api/client";

/** The instance's minimum admin password (engine-side constant). */
const MIN_PASSWORD = 8;

/**
 * Password-mode signs in here. Gateway instances never see this screen —
 * but a first-run instance does, in set-password mode: no password exists
 * yet and the only way in is to create one.
 */
export default function LoginView({
  onSuccess,
  note,
  mode = "signin",
}: {
  onSuccess: () => void;
  note?: string;
  mode?: "signin" | "set";
}) {
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const setting = mode === "set";
  const mismatch = setting && confirm !== "" && confirm !== password;
  const ready = setting
    ? password.length >= MIN_PASSWORD && password === confirm && !busy
    : password !== "" && !busy;

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!ready) return;
    setBusy(true);
    setError("");
    try {
      if (setting) {
        // 201 {bootstrap:true, authed:true} with the session cookie already
        // set — straight into the panel, no second sign-in.
        await api.setPasswordFirst(password);
      } else {
        await api.login(password);
      }
      onSuccess();
    } catch (err) {
      setError(err instanceof Error ? err.message : setting ? "Could not set the password" : "Sign-in failed");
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
        <p className="text-caption text-mid text-center mb-4">
          {note ??
            (setting
              ? "First run — set the admin password to finish setup"
              : "This instance uses password auth — sign in to continue")}
        </p>
        <input
          type="password"
          value={password}
          autoFocus
          autoComplete={setting ? "new-password" : "current-password"}
          onChange={(e) => setPassword(e.target.value)}
          placeholder={setting ? `New password (min ${MIN_PASSWORD} chars)` : "Password"}
          className="w-full bg-bg1 border border-line2 rounded-ctrl px-3.5 py-2.5 text-small text-hi mb-3"
        />
        {setting && (
          <input
            type="password"
            value={confirm}
            autoComplete="new-password"
            onChange={(e) => setConfirm(e.target.value)}
            placeholder="Confirm password"
            className="w-full bg-bg1 border border-line2 rounded-ctrl px-3.5 py-2.5 text-small text-hi mb-3"
          />
        )}
        {setting && password.length > 0 && password.length < MIN_PASSWORD && (
          <p className="font-mono text-tiny mb-3" style={{ color: "var(--color-warn)" }}>
            at least {MIN_PASSWORD} characters
          </p>
        )}
        {mismatch && (
          <p className="font-mono text-tiny mb-3" style={{ color: "var(--color-warn)" }}>
            passwords do not match
          </p>
        )}
        {error && (
          <p className="font-mono text-tiny mb-3" style={{ color: "var(--color-err)" }}>
            {error}
          </p>
        )}
        <button
          type="submit"
          disabled={!ready}
          className="w-full py-2.5 rounded-ctrl text-small font-medium text-bg0 transition-opacity duration-150 disabled:opacity-40"
          style={{ background: "var(--color-hi)" }}
        >
          {busy ? (setting ? "Setting up…" : "Signing in…") : setting ? "Set password & continue" : "Sign in"}
        </button>
      </form>
    </div>
  );
}

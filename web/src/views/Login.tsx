import { useState } from "react";
import { api } from "../api/client";
import { AppMark } from "../components/ui";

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
    <div
      className="min-h-screen flex items-center justify-center px-6"
      style={{ paddingTop: "env(safe-area-inset-top, 0px)" }}
    >
      <form onSubmit={submit} className="w-full max-w-[340px] rise">
        <div className="card px-5 py-7 md:px-7">
          <div className="flex items-center gap-2.5 mb-1.5">
            <AppMark size={30} />
            <span className="text-[22px] font-semibold text-label leading-none">Hangar</span>
          </div>
          <p className="text-footnote text-label2 leading-relaxed mb-6">
            {note ??
              (setting
                ? "First run — set the admin password to finish setup"
                : "This instance uses password auth — sign in to continue")}
          </p>
          <div className="flex flex-col gap-2.5">
            <input
              type="password"
              value={password}
              autoFocus
              autoComplete={setting ? "new-password" : "current-password"}
              onChange={(e) => setPassword(e.target.value)}
              placeholder={setting ? "New password" : "Password"}
              aria-label={setting ? "New admin password" : "Admin password"}
              className="field w-full text-body"
            />
            {setting && (
              <input
                type="password"
                value={confirm}
                autoComplete="new-password"
                onChange={(e) => setConfirm(e.target.value)}
                placeholder="Confirm password"
                aria-label="Confirm password"
                className="field w-full text-body"
              />
            )}
          </div>
          {setting && password.length > 0 && password.length < MIN_PASSWORD && (
            <p className="text-footnote mt-3" style={{ color: "var(--color-orange)" }}>
              at least {MIN_PASSWORD} characters
            </p>
          )}
          {mismatch && (
            <p className="text-footnote mt-3" style={{ color: "var(--color-orange)" }}>
              passwords do not match
            </p>
          )}
          {error && (
            <p className="text-footnote mt-3" style={{ color: "var(--color-red)" }} role="alert">
              {error}
            </p>
          )}
          <button type="submit" disabled={!ready} className="btn btn-primary btn-full mt-5">
            {busy ? (setting ? "Setting up…" : "Signing in…") : setting ? "Set password" : "Sign in"}
          </button>
        </div>
      </form>
    </div>
  );
}

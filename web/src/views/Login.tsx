import { useState, type FormEvent } from "react";
import { api } from "../api/client";
import { Brand } from "../components/ui";

/** The instance's minimum admin password (engine-side constant). */
const MIN_PASSWORD = 8;

/**
 * Password-mode signs in here. Gateway instances never see this screen —
 * but a first-run instance does, in set-password mode: no password exists
 * yet and the only way in is to create one.
 *
 * One column: the mark, a panel with the one action in it.
 */
export default function LoginView({
  onSuccess,
  mode = "signin",
}: {
  onSuccess: () => void;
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

  const submit = async (e: FormEvent<HTMLFormElement>) => {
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
    <div className="auth">
      <form onSubmit={submit} className="auth-body" noValidate>
        <div className="auth-brand">
          <Brand size={28} />
        </div>
        <div className="card auth-panel">
          {/* the title and the fields say what this is; nothing is added under them */}
          <h1 className="auth-title">{setting ? "Set the admin password" : "Sign in"}</h1>
          <div className="auth-fields">
            <input
              type="password"
              value={password}
              autoFocus
              autoComplete={setting ? "new-password" : "current-password"}
              onChange={(e) => setPassword(e.target.value)}
              placeholder={setting ? "New password" : "Password"}
              aria-label={setting ? "New admin password" : "Admin password"}
              className="field w-full"
            />
            {setting && (
              <input
                type="password"
                value={confirm}
                autoComplete="new-password"
                onChange={(e) => setConfirm(e.target.value)}
                placeholder="Confirm password"
                aria-label="Confirm password"
                className="field w-full"
              />
            )}
          </div>
          {setting && password.length > 0 && password.length < MIN_PASSWORD && (
            <p className="auth-hint auth-hint--warn">At least {MIN_PASSWORD} characters</p>
          )}
          {mismatch && <p className="auth-hint auth-hint--warn">Passwords do not match</p>}
          {error && (
            <p className="auth-hint auth-hint--bad" role="alert">
              {error}
            </p>
          )}
          <button type="submit" disabled={!ready} className="btn btn-primary btn-full">
            {busy ? (setting ? "Setting up…" : "Signing in…") : setting ? "Set password" : "Sign in"}
          </button>
        </div>
      </form>
    </div>
  );
}

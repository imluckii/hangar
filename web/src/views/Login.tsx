import { useState, type FormEvent } from "react";
import { api } from "../api/client";
import { BrandMark } from "../components/ui";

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
    <div className="min-h-dvh flex items-center justify-center px-6 py-10">
      <form onSubmit={submit} className="w-full max-w-[360px] flex flex-col gap-6">
        <div className="brand justify-center">
          <BrandMark size={28} />
          <span className="brand-name" style={{ fontSize: 20, lineHeight: 28 }}>
            Hangar
          </span>
        </div>
        <div className="card card-in p-6 flex flex-col gap-4">
          <p className="text-footnote text-ink-2 leading-5">{note}</p>
          <div className="flex flex-col gap-2">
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
            <p className="text-footnote leading-5 text-warn">At least {MIN_PASSWORD} characters</p>
          )}
          {mismatch && <p className="text-footnote leading-5 text-warn">Passwords do not match</p>}
          {error && (
            <p className="text-footnote leading-5 text-bad-ink" role="alert">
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

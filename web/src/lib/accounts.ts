/**
 * Account auth-health and re-authentication helpers.
 *
 * Kept pure (no DOM/React) so the panel's state logic is directly unit-tested
 * and the list row, stale banner and account sheet never disagree about which
 * accounts need re-authentication or how they sign in.
 */
import type { Account } from "../api/types.ts";
import { providerLoginKind, type ProviderMeta } from "./palette.ts";

export type ReauthMode = "device" | "key" | null;

const AUTH_COOLDOWN_RE = /authentication failed|invalid_grant|\b(401|403)\b/i;
const AUTH_QUOTA_RE = /status\s+(401|403)\b/i;
const CREDENTIAL_ERROR_RE = /auth file|credential|token (?:expired|refresh)|sign.in required|invalid (?:api )?key/i;
const MISSING_FILE_RE = /auth file missing/i;

/** Reports whether an account's stored credentials appear stale, rejected or
 *  missing, based on pool state/cooldown class and polled quota errors. */
export function isAuthStale(a: Account): boolean {
  if (a.activation === "restart_required" || a.activation === "unavailable") {
    return false;
  }
  if (a.state === "cooldown") {
    if (a.cooldown_class === "auth") return true;
    if (!a.cooldown_class && AUTH_COOLDOWN_RE.test(a.reason ?? "")) return true;
  }
  if (a.state === "error" && (CREDENTIAL_ERROR_RE.test(a.reason ?? "") || AUTH_COOLDOWN_RE.test(a.reason ?? ""))) {
    return true;
  }
  if (a.quota?.stale && AUTH_QUOTA_RE.test(a.quota.error ?? "")) {
    return true;
  }
  return false;
}

/** How an existing account can be re-authenticated right now: browser device
 *  flow, pasted API key, or null when its provider has no live login flow. */
export function canReauthAccount(a: Account, directory: readonly ProviderMeta[]): ReauthMode {
  if (a.activation === "restart_required" || a.activation === "unavailable") {
    return null;
  }
  const login = directory.find((p) => p.id === a.provider)?.login ?? providerLoginKind(a.provider);
  if (login === "device" || login === "key") return login;
  return null;
}

/** One short line for an account row whose credentials need attention, or
 *  null when the account looks healthy. */
export function staleAuthHint(a: Account, mode: ReauthMode): string | null {
  if (!isAuthStale(a)) return null;
  const action = mode === "key" ? "update API key" : "re-authenticate";
  if (a.state === "error" && MISSING_FILE_RE.test(a.reason ?? "")) {
    return mode ? `Credentials missing · ${action}` : "Credentials missing";
  }
  return mode ? `Authentication expired · ${action}` : "Authentication expired";
}

/** The concrete explanation shown in the account sheet's stale-auth banner. */
export function staleAuthDetail(a: Account, mode: ReauthMode): string {
  if ((a.state === "cooldown" || a.state === "error") && a.reason) {
    return a.reason;
  }
  if (a.quota?.stale && a.quota.error) {
    return a.quota.error;
  }
  return mode === "key" ? "Paste a new API key to replace the stored credential" : "Sign in again to refresh credentials";
}

/** Sentence-case toast wording for a completed add or re-authentication. */
export function formatAuthCompletion(message: string | undefined, reauthenticated?: boolean): string {
  const trimmed = message?.trim();
  if (trimmed) {
    return trimmed.charAt(0).toUpperCase() + trimmed.slice(1);
  }
  return reauthenticated ? "Account re-authenticated" : "Account added";
}

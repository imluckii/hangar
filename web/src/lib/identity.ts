/**
 * What the panel calls an account, a key, a scope and a machine.
 *
 * A provider's name always comes from the one provider table (palette.ts):
 * the engine's directory when it has reported one, the panel's own fallback
 * otherwise. An operator's own labels are theirs: they are shown as typed
 * and never rewritten into a provider's name.
 */
import type { Account } from "../api/types.ts";
import { BUILTIN_PROVIDERS, knownProviderLabel, noteProviderLabel, providerLabel } from "./palette.ts";

/** Values that look like login identities are not display names. */
export function isEmailLike(value: string | undefined): boolean {
  return Boolean(value && value.includes("@"));
}

/** The accounts as the engine last listed them, by id. This is the server's
 *  own metadata for an account a key's scope names: it wins over any guess
 *  the panel could make from the id's spelling. */
const accountsById = new Map<string, { label: string; provider: string }>();

/** Called by the API client on every accounts read. */
export function rememberAccounts(accounts: Account[] | null | undefined): void {
  if (!Array.isArray(accounts)) return;
  accountsById.clear();
  for (const a of accounts) {
    if (a && typeof a.id === "string") {
      accountsById.set(a.id, { label: typeof a.label === "string" ? a.label : "", provider: typeof a.provider === "string" ? a.provider : "" });
      // the engine's own name for the provider, when the row carries one
      noteProviderLabel(a.provider, a.provider_label);
    }
  }
}

/** Prefer the configured account label; never fall back to its internal id. */
function providerDisplayName(provider: string | undefined): string {
  return providerLabel(provider || undefined);
}

export function displayAccountName(label: string | undefined, provider: string | undefined): string {
  if (label && !isEmailLike(label)) return label;
  return providerDisplayName(provider);
}

/** Key names are user-supplied; hide them if somebody used an email as one. */
export function displayKeyName(name: string | undefined): string {
  if (!name || isEmailLike(name)) return "API key";
  return name;
}

/** The built-ins whose login ids carry the provider as a prefix
 *  (`codex-<slug>`). Only these are parsed out of an id: a custom
 *  provider's account id is never split apart. */
const PREFIXED_BUILTINS = BUILTIN_PROVIDERS.map((p) => p.id);

/** A scope id in words. The server's own metadata decides: a usable label,
 *  then the account as the engine last listed it, then a provider whose id
 *  this is exactly. An id that is only spelled like a built-in account still
 *  reads as that provider's; anything else stays the neutral "Account"
 *  rather than exposing an internal id. */
export function displayAccountScope(id: string, label?: string): string {
  if (label && !isEmailLike(label)) return label;
  const listed = accountsById.get(id);
  if (listed) return displayAccountName(listed.label, listed.provider);
  // the id is a provider's own (a custom provider's first account is named
  // after it): its name is metadata, not a spelling guess
  const named = knownProviderLabel(id);
  if (named) return named;
  const low = id.toLowerCase();
  for (const provider of PREFIXED_BUILTINS) {
    if (low === provider || low.startsWith(`${provider}-`)) return providerDisplayName(provider);
  }
  return "Account";
}

/** Environment names and client keys can also be chosen by a user. */
export function displayEnvironmentName(name: string | undefined): string {
  if (!name || isEmailLike(name)) return "Environment";
  return name;
}

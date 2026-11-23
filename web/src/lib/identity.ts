const PROVIDER_NAMES: Record<string, string> = {
  codex: "Codex",
  "opencode-go": "OpenCode",
  zai: "Zai",
  grok: "Grok",
  claude: "Claude",
  cursor: "Cursor",
};

/** Values that look like login identities are not display names. */
export function isEmailLike(value: string | undefined): boolean {
  return Boolean(value && value.includes("@"));
}

/** Prefer the configured account label; never fall back to its internal id. */
function providerDisplayName(provider: string | undefined): string {
  return provider ? PROVIDER_NAMES[provider] ?? provider : "Other";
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

/** Scope ids are internal identifiers. Resolve known ids to provider names;
 *  for removed or unfamiliar ids, use a neutral label rather than exposing it. */
export function displayAccountScope(id: string, label?: string): string {
  if (label && !isEmailLike(label)) return label;
  const low = id.toLowerCase();
  for (const provider of ["codex", "opencode-go", "zai", "grok", "claude", "cursor"]) {
    if (low === provider || low.startsWith(`${provider}-`)) return providerDisplayName(provider);
  }
  return "Account";
}

/** Environment names and client keys can also be chosen by a user. */
export function displayEnvironmentName(name: string | undefined): string {
  if (!name || isEmailLike(name)) return "Environment";
  return name;
}

/**
 * Provider identities and the tail-number code a model id renders as.
 * The four pool providers each own one hue; everything else is slate.
 */

export type ProviderId = "codex" | "opencode-go" | "zai" | "grok" | "other";

export const PROVIDERS: { id: ProviderId; label: string; color: string }[] = [
  { id: "codex", label: "Codex", color: "#3fcf8e" },
  { id: "opencode-go", label: "OpenCode", color: "#5b9cf6" },
  { id: "zai", label: "Zai", color: "#a78bfa" },
  { id: "grok", label: "Grok", color: "#e8875a" },
  // truly unknown providers only — light slate, 6.3:1 on the panel ink
  { id: "other", label: "Other", color: "#7d94a6" },
];

const BY_ID = new Map(PROVIDERS.map((p) => [p.id, p]));

export function providerColor(id: string | undefined): string {
  if (!id) return BY_ID.get("other")!.color;
  return BY_ID.get(id as ProviderId)?.color ?? BY_ID.get("other")!.color;
}

export function providerLabel(id: string | undefined): string {
  if (!id) return "Other";
  return BY_ID.get(id as ProviderId)?.label ?? id;
}

export function providerOrder(id: string): number {
  const i = PROVIDERS.findIndex((p) => p.id === id);
  return i === -1 ? PROVIDERS.length - 1 : i;
}

/** The fill color of a quota meter, by how much of it is used: green under
 *  half, orange from half, red from 90% — the same lamps on every quota
 *  surface. Named by token, so the meters follow the theme. */
export function quotaLamp(percentUsed: number): string {
  if (percentUsed >= 90) return "var(--color-red)";
  if (percentUsed >= 50) return "var(--color-orange)";
  return "var(--color-green)";
}

/**
 * The registration mark: the model id compressed to the distinctive part.
 *   gpt-6.1-sol          -> 6.1 SOL
 *   deepseek-v4.1-flash  -> V4.1 FLASH
 *   glm-5.3-flash        -> 5.3 FLASH
 *   grok-4.7             -> 4.7
 *   muse-ember-1.0       -> EMBER 1.0
 *   opencode-go/pulse-alpha-free -> PULSE ALPHA
 */
export function tailCode(modelId: string): string {
  if (!modelId) return "—";
  let id = modelId.toLowerCase();
  id = id.replace(/^(opencode-go|openai|anthropic|zai|grok)\//, "");
  id = id.replace(/^(gpt|glm|grok|deepseek|gemini|claude|mimo)-/, "");
  id = id.replace(/^muse-/, "").replace(/-free$/, "");
  id = id.replace(/(^|-)codex(-|$)/g, "$1$2"); // codex-auto-review -> auto-review
  id = id.replace(/^gpt/, "");
  id = id.replace(/^v?(\d)/, "$1");
  const code = id
    .split("-")
    .filter(Boolean)
    .map((seg) => (/^\d/.test(seg) ? seg : seg.toUpperCase()))
    .slice(0, 3)
    .join(" ");
  return code.length > 14 ? code.slice(0, 14) : code || modelId.toUpperCase().slice(0, 8);
}

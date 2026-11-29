/**
 * Provider identities and the tail-number code a model id renders as.
 * The pool providers each own one hue; everything else is slate.
 */

export type ProviderId = "codex" | "opencode-go" | "zai" | "grok" | "tinygrad" | "other";

export const PROVIDERS: { id: ProviderId; label: string; color: string }[] = [
  { id: "codex", label: "Codex", color: "#3fcf8e" },
  { id: "opencode-go", label: "OpenCode", color: "#5b9cf6" },
  { id: "zai", label: "Zai", color: "#a78bfa" },
  { id: "grok", label: "Grok", color: "#e8875a" },
  { id: "tinygrad", label: "Tinygrad", color: "#7d94a6" },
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

/** How full a window is, in the meter's three levels: fine under half, worth
 *  a look from half, critical from 90 percent — the same lamp on every quota
 *  surface. */
export type Lamp = "ok" | "warn" | "bad";

export function quotaLamp(percentUsed: number): Lamp {
  if (percentUsed >= 90) return "bad";
  if (percentUsed >= 50) return "warn";
  return "ok";
}

/** A meter's fill by level: neutral while there is nothing to watch, amber
 *  and red when there is. Named by token, so the meters follow the theme. */
export const lampBar: Record<Lamp, string> = {
  ok: "rgb(241 236 227 / 0.55)",
  warn: "var(--color-warn)",
  bad: "var(--color-bad)",
};

/** The same level as the figure beside the meter. */
export const lampInk: Record<Lamp, string> = {
  ok: "var(--color-ink)",
  warn: "var(--color-warn)",
  bad: "var(--color-bad)",
};

/**
 * The registration mark: the model id compressed to the distinctive part.
 *   gpt-6.1-sol          -> 6.1 SOL
 *   deepseek-v4.1-flash  -> V4.1 FLASH
 *   glm-5.3-flash        -> 5.3 FLASH
 *   grok-4.7             -> 4.7
 *   muse-ember-1.0       -> EMBER 1.0
 *   opencode-go/pulse-alpha-free -> PULSE ALPHA
 *   zai-org/GLM-5.3-Flash -> 5.3 FLASH   (a vendor namespace is never the name)
 *   qwen/Qwen3.8-Flash-Next -> 3.8 FLASH NEXT
 */
export function tailCode(modelId: string): string {
  if (!modelId) return "—";
  let id = modelId.toLowerCase();
  // every leading vendor namespace (openai/, opencode-go/, zai-org/,
  // tinygrad/zai-org/) is routing chrome: the model keeps its own name
  // whichever path served it, so it renders like its siblings on other pools
  id = id.replace(/^([a-z0-9][a-z0-9.-]*\/)+/, "");
  id = id.replace(/^(gpt|glm|grok|deepseek|gemini|claude|mimo)-/, "");
  id = id.replace(/^muse-/, "").replace(/-free$/, "");
  id = id.replace(/(^|-)codex(-|$)/g, "$1$2"); // codex-auto-review -> auto-review
  id = id.replace(/^gpt|^qwen/, "");
  id = id.replace(/^v?(\d)/, "$1");
  const code = id
    .split("-")
    .filter(Boolean)
    .map((seg) => (/^\d/.test(seg) ? seg : seg.toUpperCase()))
    .slice(0, 3)
    .join(" ");
  return code.length > 14 ? code.slice(0, 14) : code || modelId.toUpperCase().slice(0, 8);
}

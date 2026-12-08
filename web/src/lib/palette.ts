/**
 * Provider identities, the series palette and the tail-number code a model id
 * renders as.
 *
 * This is the panel's ONE provider table. Charts, dots, badges and legends
 * all read their color from it, so a provider is the same hue everywhere it
 * appears, and every screen reads a provider's name from it too: the picker,
 * account rows, quota cards and chart legends can no longer disagree about
 * what a provider is called. The names come from the engine's directory
 * (GET /api/admin/providers, fed in by the API client through
 * `setProviderDirectory`); `KNOWN` below is what the panel says while that
 * directory has not arrived, and for ids history keeps.
 */
import type { ProviderInfo, ProviderLogin } from "../api/types.ts";

/** The categorical palette, in its standing order. */
export const SERIES = {
  blue: "#4d8df5",
  yellow: "#f2c14e",
  pink: "#e8619f",
  purple: "#8f6fe8",
  teal: "#3fbfb2",
  slate: "#7d94a6",
} as const;

export type SeriesColor = (typeof SERIES)[keyof typeof SERIES];

/**
 * Every id the panel knows on its own, in picker order: the built-ins, the
 * retired Tinygrad identity, Cursor (usage only), and the neutral series.
 *
 * - `label` is the fallback display name; a name the engine's directory
 *   reports for the same id wins over it.
 * - `color` is the provider's series hue. Custom providers and ids the panel
 *   has never seen take the neutral slate; an unmapped id is never given a
 *   hue that means another provider.
 * - `login` is how a built-in's accounts are added when the directory is
 *   unavailable. `null`: not a picker entry. Tinygrad keeps its name and hue
 *   so its history stays recognizable, but it is added like any other custom
 *   provider now.
 */
const KNOWN: { id: string; label: string; color: SeriesColor; login: ProviderLogin | null }[] = [
  { id: "codex", label: "Codex", color: SERIES.blue, login: "device" },
  { id: "claude", label: "Claude", color: SERIES.slate, login: "device" },
  { id: "grok", label: "Grok", color: SERIES.pink, login: "device" },
  { id: "opencode-go", label: "OpenCode Go", color: SERIES.yellow, login: "key" },
  { id: "zai", label: "Z.ai", color: SERIES.purple, login: "key" },
  { id: "tinygrad", label: "Tinygrad", color: SERIES.teal, login: null },
  { id: "cursor", label: "Cursor", color: SERIES.slate, login: null },
  // truly unknown providers, and traffic nobody can attribute
  { id: "other", label: "Unknown provider", color: SERIES.slate, login: null },
];

const KNOWN_BY_ID = new Map(KNOWN.map((p) => [p.id, p]));

/** Every provider with a series hue, in the table's order. Each clears 3:1
 *  on the card surface (#151515). */
export const PROVIDERS: { id: string; label: string; color: SeriesColor }[] = KNOWN.map((p) => ({
  id: p.id,
  label: p.label,
  color: p.color,
}));

/** What the panel knows about one provider, whichever side said it. */
export type ProviderMeta = Omit<ProviderInfo, "faces">;

/** The built-ins as the picker lists them while the engine's directory is
 *  unavailable: the fallback directory. */
export const BUILTIN_PROVIDERS: ProviderMeta[] = KNOWN.filter((p) => p.login !== null).map((p) => ({
  id: p.id,
  label: p.label,
  kind: "builtin",
  login: p.login as ProviderLogin,
  activation: "active",
}));

const BUILTIN_BY_ID = new Map(BUILTIN_PROVIDERS.map((p) => [p.id, p]));

/* ---------- the engine's directory ---------- */

let directory: ProviderMeta[] = [];
const directoryById = new Map<string, ProviderMeta>();
const listeners = new Set<() => void>();

/** One directory row, or null: anything without a string id is not a row. */
function metaFrom(row: unknown): ProviderMeta | null {
  if (!row || typeof row !== "object") return null;
  const r = row as Partial<ProviderInfo>;
  if (typeof r.id !== "string" || r.id === "") return null;
  const known = KNOWN_BY_ID.get(r.id);
  const label = typeof r.label === "string" && r.label.trim() ? r.label.trim() : (known?.label ?? r.id);
  return {
    id: r.id,
    label,
    kind: r.kind === "custom" ? "custom" : "builtin",
    // a login kind this panel does not know gets no way to start one
    login: r.login === "device" || r.login === "key" ? r.login : "disabled",
    activation:
      r.activation === "restart_required" || r.activation === "unavailable" ? r.activation : "active",
  };
}

function sameDirectory(next: ProviderMeta[]): boolean {
  if (next.length !== directory.length) return false;
  return next.every((m, i) => {
    const prev = directory[i];
    return (
      prev.id === m.id &&
      prev.label === m.label &&
      prev.kind === m.kind &&
      prev.login === m.login &&
      prev.activation === m.activation
    );
  });
}

/**
 * Feed the engine's directory (GET /api/admin/providers). Malformed rows are
 * dropped, and an unreadable login kind or activation gets the value that
 * offers the least (no login, active). A failed read never reaches this
 * function, so the last good directory stays until a real reply replaces it.
 */
export function setProviderDirectory(rows: ProviderInfo[] | null | undefined): void {
  const next: ProviderMeta[] = [];
  for (const row of Array.isArray(rows) ? rows : []) {
    const meta = metaFrom(row);
    if (meta) next.push(meta);
  }
  if (sameDirectory(next)) return;
  directory = next;
  directoryById.clear();
  for (const meta of next) directoryById.set(meta.id, meta);
  for (const notify of listeners) notify();
}

/** The directory as the client last heard it. A stable reference until it
 *  changes, so it works as an external-store snapshot. Empty until a read
 *  lands: lookups then read the fallback table. */
export function providerDirectory(): ProviderMeta[] {
  return directory;
}

export function subscribeProviders(listener: () => void): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

/**
 * Labels the engine put on account rows (provider_label) for providers the
 * directory has not named: its read failed, or an older engine carries none.
 * The directory wins over these at every lookup; they win over the panel's
 * own fallback names, which are guesses beside a name the engine sent.
 */
const notedLabels = new Map<string, string>();

export function noteProviderLabel(id: string | undefined, label: string | undefined): void {
  if (!id || !label || !label.trim()) return;
  if (directoryById.has(id)) return;
  notedLabels.set(id, label.trim());
}

/* ---------- lookups ---------- */

/**
 * One provider's metadata: the engine's row when it has one, else the
 *  panel's own for a built-in, else null (a custom provider the directory
 *  has not named yet, or an id nobody knows).
 */
export function providerMeta(id: string | undefined): ProviderMeta | null {
  if (!id) return null;
  return directoryById.get(id) ?? BUILTIN_BY_ID.get(id) ?? null;
}

export function providerColor(id: string | undefined): string {
  if (!id) return SERIES.slate;
  return KNOWN_BY_ID.get(id)?.color ?? SERIES.slate;
}

/** The name the tables hold for this exact provider id (the directory's, a
 *  name the engine put on an account row, or the panel's own for an id it
 *  knows), or null when nobody names it. */
export function knownProviderLabel(id: string): string | null {
  return directoryById.get(id)?.label ?? notedLabels.get(id) ?? KNOWN_BY_ID.get(id)?.label ?? null;
}

/** A provider's display name. A custom provider keeps its configured label
 *  and an unmapped id shows its own name; no provider at all reads "Unknown
 *  provider". */
export function providerLabel(id: string | undefined): string {
  if (!id) return KNOWN_BY_ID.get("other")!.label;
  return knownProviderLabel(id) ?? id;
}

export function providerOrder(id: string): number {
  const i = KNOWN.findIndex((p) => p.id === id);
  return i === -1 ? KNOWN.length - 1 : i;
}

/** How an account is added for a provider, per the engine's directory: a
 *  browser device sign-in, a pasted key, or not at all in this
 *  configuration. */
export function providerLoginKind(id: string | undefined): ProviderLogin {
  return providerMeta(id)?.login ?? "disabled";
}

/** Whether the directory names an id as a custom provider. */
export function isCustomProvider(id: string | undefined): boolean {
  return providerMeta(id)?.kind === "custom";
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

/** A meter's fill by level: the quiet ink while there is nothing to watch
 *  (a healthy meter carries no hue), yellow and red when there is. Named
 *  by token, so the meters follow the theme. */
export const lampBar: Record<Lamp, string> = {
  ok: "var(--color-ink-2)",
  warn: "var(--color-warn)",
  bad: "var(--color-bad)",
};

/** The same level as the figure beside the meter. */
export const lampInk: Record<Lamp, string> = {
  ok: "var(--color-ink)",
  warn: "var(--color-warn)",
  bad: "var(--color-bad-ink)",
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

/**
 * The figures Usage and Live share, and the names those figures are
 * labelled by.
 *
 * Three measurements have one name each, everywhere they are named: the
 * KPI card, the chart's selector and title, the Live ledger's headers and
 * the tooltips (BOTH-05). Each is measured one exact way, over the rows
 * that actually measured it, and says so in a plain sentence with its
 * sample count (never an average of averages, never a request with nothing
 * measured counted as an instant one).
 *
 * Then the two helpers that label rows by model: which provider a model
 * row belongs to (BOTH-16) and a model's compact name with its family kept
 * (BOTH-12).
 *
 * Nothing here reads the DOM, so the tests load the file directly.
 */
import { fmtInt } from "./format.ts";
import { tailCode } from "./palette.ts";

/* ---------- the three measurements ---------- */

export type SpeedMetric = "latency" | "ttft" | "tok/s";

/** The sums a set of aggregate rows carries; every figure below is one of
 *  these over another, so it is computed the same way wherever it shows. */
export interface Measures {
  /** Requests counted (client cancels are left out of every usage total). */
  requests: number;
  /** Sum of every counted request's response time. */
  latencySum: number;
  /** Sum of first-token timings over the requests that reported one. */
  ttftSum: number;
  /** How many requests reported a first token. */
  ttftCount: number;
  output: number;
}

/** Response time: the mean of every counted request, end to end. Null when
 *  nothing was counted. */
export function meanLatency(m: Measures): number | null {
  return m.requests > 0 ? m.latencySum / m.requests : null;
}

/** Time to first token: the mean over the requests that reported one. A
 *  request that did not stream, or reported none, is no data, not an
 *  instant reply. */
export function firstTokenAvg(m: Measures): number | null {
  return m.ttftCount > 0 ? m.ttftSum / m.ttftCount : null;
}

/** Output speed: output tokens per second of request time, across every
 *  counted request (the rows do not carry output for the first-token
 *  requests alone). */
export function outputSpeed(m: Measures): number | null {
  return m.latencySum > 0 ? m.output / (m.latencySum / 1000) : null;
}

/** One measurement of a `Measures` set, null where it was not measured. */
export function measure(metric: SpeedMetric, m: Measures): number | null {
  if (metric === "latency") return meanLatency(m);
  if (metric === "ttft") return firstTokenAvg(m);
  return outputSpeed(m);
}

/** The one name of each measurement. */
export const METRIC_LABELS: Readonly<Record<SpeedMetric, string>> = {
  latency: "Response time",
  ttft: "Time to first token",
  "tok/s": "Output speed (tok/s)",
};

/** How a measurement is taken, in one plain sentence with its samples.
 *  `estimated` marks a count the engine did not send and the panel
 *  inferred, which the sentence says. That client cancels are left out is
 *  said once, by the Requests figure's caption on the same page. */
export function metricDefinition(metric: SpeedMetric, m: Measures, estimated = false): string {
  if (metric === "latency") {
    return m.requests > 0
      ? `Average time per request, over ${fmtInt(m.requests)} ${plural(m.requests, "request")}.`
      : "Average time per request. No requests in this range.";
  }
  if (metric === "ttft") {
    if (m.ttftCount <= 0) return "Time until the first token reached the client. No streamed request reported one in this range.";
    const over = `over the ${fmtInt(m.ttftCount)} streamed ${plural(m.ttftCount, "request")} that reported one`;
    return estimated
      ? `Average time until the first token reached the client, ${over}. The engine did not send a sample count, so this may include non-streaming samples.`
      : `Average time until the first token reached the client, ${over}.`;
  }
  return "Output tokens per second of request time, across every counted request.";
}

function plural(n: number, noun: string): string {
  return n === 1 ? noun : `${noun}s`;
}

/* ---------- which provider a model row belongs to ---------- */

/**
 * The model id without a leading provider segment: "zai/glm-5.3" is
 * "glm-5.3". A leading segment that is not a provider the instance knows
 * (a vendor namespace such as "qwen/") is part of the name and stays.
 */
export function stripProvider(id: string, known: ReadonlySet<string>): string {
  const cut = id.indexOf("/");
  if (cut <= 0) return id;
  return known.has(id.slice(0, cut)) ? id.slice(cut + 1) : id;
}

/**
 * The model catalog as model → the providers that list it, keyed by the
 * id without its provider segment.
 */
export function indexCatalog(
  models: ReadonlyArray<{ id?: string; provider?: string }>,
  known: ReadonlySet<string>,
): Map<string, Set<string>> {
  const out = new Map<string, Set<string>>();
  for (const m of models) {
    if (!m?.id || !m.provider) continue;
    const bare = stripProvider(m.id, known);
    let set = out.get(bare);
    if (!set) {
      set = new Set();
      out.set(bare, set);
    }
    set.add(m.provider);
  }
  return out;
}

export interface Attribution {
  /** Every provider id this instance has: the catalog's and the ones with rows. */
  known: ReadonlySet<string>;
  /** The catalog, as indexCatalog shapes it. */
  catalog: ReadonlyMap<string, ReadonlySet<string>>;
  /** The providers with traffic in the range on screen. */
  active?: ReadonlySet<string>;
}

/**
 * A model row's provider, or null for none known (the panel shows that as
 * neutral: its own slate mark and no provider name).
 *
 * In order: the provider the row itself names ("acme/rocket-1" is acme's);
 * then the catalog, when exactly one provider lists this exact id; then,
 * where several do (one model id on two providers), the one of them that
 * has traffic in the range, if that is exactly one. Never a guess from the
 * model's name: an unknown model is not anyone's.
 */
export function attributeModel(id: string, a: Attribution): string | null {
  const cut = id.indexOf("/");
  if (cut > 0 && a.known.has(id.slice(0, cut))) return id.slice(0, cut);
  const listed = a.catalog.get(id);
  if (!listed || listed.size === 0) return null;
  if (listed.size === 1) return [...listed][0];
  if (!a.active) return null;
  const serving = [...listed].filter((p) => a.active?.has(p));
  return serving.length === 1 ? serving[0] : null;
}

/** The providers an attribution reads: the catalog's own, and whichever
 *  the usage rows name. The ids are data (the catalog and the store), not
 *  a list the panel keeps. */
export function knownProviders(models: ReadonlyArray<{ provider?: string }>, providerRows: readonly string[] = []): Set<string> {
  const out = new Set<string>();
  for (const m of models) if (m?.provider) out.add(m.provider);
  for (const p of providerRows) if (p) out.add(p);
  return out;
}

/* ---------- a model's compact name ---------- */

/** The model families a tail code drops from the front of an id ("glm-5.3"
 *  reads "5.3 FLASH"); the family is put back in front of the mark. */
const FAMILY = /^(gpt|glm|grok|deepseek|gemini|claude|mimo|muse|qwen)(?=[-\d_]|$)/i;

/**
 * A model's compact name with its family kept: the tail code the panel
 * already labels series by, fronted by the family word that code cuts
 * off, in the same upper-case mark.
 *   glm-5.3-flash              -> GLM 5.3 FLASH
 *   gpt-6.2-sol               -> GPT 6.2 SOL
 *   zai-org/GLM-5.3-Flash     -> GLM 5.3 FLASH   (a namespace is never the name)
 *   qwen/Qwen3.8-Flash-Next   -> QWEN 3.8 FLASH NEXT
 *   pulse-alpha-free          -> PULSE ALPHA     (no family to put back)
 * The id itself stays the row's name wherever there is room for it.
 */
export function modelMark(id: string): string {
  if (!id) return "—";
  const bare = id.toLowerCase().replace(/^([a-z0-9][a-z0-9.-]*\/)+/, "");
  const family = FAMILY.exec(bare)?.[1]?.toUpperCase() ?? "";
  const tail = tailCode(id);
  return family && !tail.startsWith(family) ? `${family} ${tail}` : tail;
}

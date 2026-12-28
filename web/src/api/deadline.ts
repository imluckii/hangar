export type ReadOutcome = "live" | "cancelled" | "expired";

/**
 * A caller's AbortSignal and a request deadline as one signal: whichever
 * comes first aborts the fetch, and the outcome says which, so the caller's
 * cancel is never reported as a timeout. `dispose` detaches from the
 * caller once the read is over.
 */
export function deadlineSignal(
  caller: AbortSignal | undefined,
  timeoutMs: number,
): { signal: AbortSignal; outcome: () => ReadOutcome; dispose: () => void } {
  const controller = new AbortController();
  let expired = false;
  const onAbort = () => controller.abort();
  if (caller?.aborted) controller.abort();
  else caller?.addEventListener("abort", onAbort, { once: true });
  const timer = setTimeout(() => {
    expired = true;
    controller.abort();
  }, timeoutMs);
  return {
    signal: controller.signal,
    // the caller's reason wins over a deadline that fired at the same moment
    outcome: () => (caller?.aborted ? "cancelled" : expired ? "expired" : "live"),
    dispose: () => {
      clearTimeout(timer);
      caller?.removeEventListener("abort", onAbort);
    },
  };
}

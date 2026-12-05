/** DOM timelines share one frame callback. A callback returns true while it
 * still has work, or is removed by its caller when the target changes. */
const updates = new Set<(time: number) => boolean>();
const reads = new Set<() => (() => void) | void>();
let frame = 0;

function queue() {
  if (!frame) frame = requestAnimationFrame(tick);
}

function tick(time: number) {
  frame = 0;
  const pending = [...reads];
  reads.clear();
  const writes = pending.map((read) => read());
  for (const write of writes) write?.();
  for (const update of updates) {
    if (!update(time)) updates.delete(update);
  }
  if (updates.size || reads.size) queue();
}

export function onFrame(update: (time: number) => boolean): () => void {
  updates.add(update);
  queue();
  return () => { updates.delete(update); };
}

/** Batched geometry reads run before any animation writes on this frame. */
export function batchLayout(read: () => (() => void) | void): () => void {
  reads.add(read);
  queue();
  return () => { reads.delete(read); };
}

/** Let the previous commit paint before running the next piece of work. */
export function afterPaint(update: () => void): () => void {
  let task = 0;
  const request = requestAnimationFrame(() => { task = window.setTimeout(update, 0); });
  return () => {
    cancelAnimationFrame(request);
    window.clearTimeout(task);
  };
}

import type { AggRow, UsageReply } from "../api/types";

const sumFields = ["requests", "errors", "input_tokens", "output_tokens", "cached_tokens", "latency_ms_sum", "ttft_ms_sum"] as const;

/** Sum hours into local days before structured-cloning the response. The
 * browser timezone (including DST) is inherited by the worker. */
function byLocalDay(reply: UsageReply): UsageReply {
  if (!reply.rows?.length) return reply;
  const days = new Map<string, string>();
  const groups = new Map<string, Map<string, AggRow>>();
  let estimated = false;
  for (const row of reply.rows) {
    let day = days.get(row.bucket);
    if (!day) {
      const t = new Date(row.bucket);
      if (!Number.isFinite(t.getTime())) continue;
      day = new Date(t.getFullYear(), t.getMonth(), t.getDate()).toISOString();
      days.set(row.bucket, day);
    }
    const group = row.group ?? "";
    let buckets = groups.get(group);
    if (!buckets) groups.set(group, buckets = new Map());
    const total = buckets.get(day);
    if (row.ttft_count == null) estimated = true;
    const ttft = row.ttft_count ?? (row.ttft_ms_sum > 0 ? row.requests : 0);
    if (!total) {
      buckets.set(day, { ...row, group, bucket: day, ttft_count: ttft });
      continue;
    }
    for (const field of sumFields) total[field] += row[field];
    total.ttft_count = (total.ttft_count ?? 0) + ttft;
  }
  return { ...reply, ttftEstimated: estimated, rows: [...groups.values()].flatMap((buckets) => [...buckets.values()]) };
}

self.addEventListener("message", ({ data }: MessageEvent<{ id: number; bytes: ArrayBuffer; localDays: boolean }>) => {
  try {
    const text = new TextDecoder().decode(data.bytes);
    const reply = text.trim() ? JSON.parse(text) : undefined;
    self.postMessage({ id: data.id, data: data.localDays && reply ? byLocalDay(reply) : reply });
  } catch {
    self.postMessage({ id: data.id, error: true });
  }
});

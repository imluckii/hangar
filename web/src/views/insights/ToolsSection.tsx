import { useState } from "react";
import type { ToolCount, ToolInsight } from "../../api/types";
import { toCount, toolLeaderboard, toolsCapped, type ToolLead } from "../../lib/insights";
import { fmtCompact, fmtInt } from "../../lib/format";
import { BOARD_PEEK_PX, showMore } from "../../lib/fold";
import { Empty, Fold, RankRow, StatStrip } from "../../components/ui";
import { ModelTitle } from "./ModelTitle";

/** Tools on the first view of the leaderboard, models of the breakdown, and
 *  tools of one model; the rest folds. */
const LEAD_SHOWN = 8;
const MODEL_SHOWN = 4;
const TOOL_SHOWN = 5;

/**
 * Tool usage: totals, the leaderboard (every tool summed across models,
 * ranked by calls), then the same calls grouped per model. Calls and the
 * requests that used a tool are different numbers on purpose — a model
 * that calls `read` nine times in one request is nine calls, one request.
 */
export function ToolsSection({ tools }: { tools: ToolInsight[] }) {
  const [leadOpen, setLeadOpen] = useState(false);
  const [modelsOpen, setModelsOpen] = useState(false);
  /** Each model's tool fold, keyed by provider/model. */
  const [openTools, setOpenTools] = useState<Record<string, boolean>>({});
  const lead = toolLeaderboard(tools);
  const models = [...tools].sort(
    (a, b) =>
      toCount(b.calls) - toCount(a.calls) ||
      (a.model ?? "").localeCompare(b.model ?? "") ||
      (a.provider ?? "").localeCompare(b.provider ?? ""),
  );
  const calls = models.reduce((s, m) => s + toCount(m.calls), 0);
  const requests = models.reduce((s, m) => s + toCount(m.requests), 0);
  const capped = toolsCapped(tools);

  if (tools.length === 0) {
    return (
      <div className="card">
        <Empty note="No tool calls in this range" />
      </div>
    );
  }

  const leadRow = (t: ToolLead) => (
    <RankRow
      key={t.name}
      title={<span title={t.name}>{t.name}</span>}
      value={fmtInt(toCount(t.calls))}
      meta={`${fmtInt(toCount(t.requests))} req${t.models > 1 ? ` · ${fmtInt(toCount(t.models))} models` : ""}`}
      share={calls > 0 ? t.calls / calls : 0}
      bar
    />
  );

  const modelGroup = (m: ToolInsight) => {
    const key = `${m.provider}/${m.model}`;
    const open = Boolean(openTools[key]);
    const toolRow = (t: ToolCount) => (
      <RankRow
        key={t.name}
        className="!pl-7"
        title={<span title={t.name}>{t.name}</span>}
        value={fmtInt(toCount(t.calls))}
        meta={`${fmtInt(toCount(t.requests))} req`}
        share={toCount(m.calls) > 0 ? toCount(t.calls) / toCount(m.calls) : 0}
        bar
      />
    );
    return (
      <div key={key}>
        <div className="row !min-h-[40px] !py-2">
          <ModelTitle model={m.model} provider={m.provider} grow />
          <span className="text-caption text-label2 tnum shrink-0">{fmtInt(toCount(m.requests))} req</span>
          <span className="text-footnote text-label font-semibold tnum shrink-0">{fmtInt(toCount(m.calls))} calls</span>
        </div>
        {m.tools.length === 0 && (
          <p className="row !min-h-0 !py-2.5 pl-7 text-caption text-label2">no tool names recorded</p>
        )}
        {m.tools.slice(0, TOOL_SHOWN).map(toolRow)}
        {m.tools.length > TOOL_SHOWN && (
          <Fold
            open={open}
            collapsedPx={BOARD_PEEK_PX}
            board
            moreLabel={showMore(m.tools.length - TOOL_SHOWN, "tool")}
            lessLabel="Show fewer"
            onToggle={() => setOpenTools((o) => ({ ...o, [key]: !open }))}
          >
            {m.tools.slice(TOOL_SHOWN).map(toolRow)}
          </Fold>
        )}
      </div>
    );
  };

  return (
    <div className="space-y-3">
      <StatStrip
        label="Tool calls"
        cells={[
          { label: "calls", value: fmtCompact(calls) },
          { label: "requests", value: fmtCompact(requests) },
          { label: "tools", value: fmtInt(lead.length) },
          { label: "models", value: fmtInt(models.length) },
        ]}
      />

      {/* the leaderboard: every tool summed across models, ranked by calls */}
      <div className="card list-cq">
        <div className="row !min-h-0 !py-2.5">
          <span className="text-footnote font-semibold text-label">Top tools</span>
          <span className="ml-auto text-caption text-label2 tnum">calls · requests using each</span>
        </div>
        {lead.slice(0, LEAD_SHOWN).map(leadRow)}
        {lead.length > LEAD_SHOWN && (
          <Fold
            open={leadOpen}
            collapsedPx={BOARD_PEEK_PX}
            board
            moreLabel={showMore(lead.length - LEAD_SHOWN, "tool")}
            lessLabel="Show fewer"
            onToggle={() => setLeadOpen((v) => !v)}
          >
            {lead.slice(LEAD_SHOWN).map(leadRow)}
          </Fold>
        )}
      </div>

      {/* the breakdown: each model's calls, its tools ranked inside it */}
      <div className="card list-cq">
        <div className="row !min-h-0 !py-2.5">
          <span className="text-footnote font-semibold text-label">By model</span>
          <span className="ml-auto text-caption text-label2 tnum">calls · requests using each</span>
        </div>
        {models.slice(0, MODEL_SHOWN).map(modelGroup)}
        {models.length > MODEL_SHOWN && (
          <Fold
            open={modelsOpen}
            collapsedPx={BOARD_PEEK_PX}
            board
            moreLabel={showMore(models.length - MODEL_SHOWN, "model")}
            lessLabel="Show fewer"
            onToggle={() => setModelsOpen((v) => !v)}
          >
            {models.slice(MODEL_SHOWN).map(modelGroup)}
          </Fold>
        )}
        {capped && (
          <p className="row !min-h-0 !py-2.5 text-caption text-label2">
            a model lists its 20 most-used tools — its totals still cover every call
          </p>
        )}
      </div>
    </div>
  );
}

import { useState } from "react";
import type { ToolCount, ToolInsight } from "../../api/types";
import { toCount, toolLeaderboard, toolsCapped, type ToolLead } from "../../lib/insights";
import { fmtCompact, fmtInt } from "../../lib/format";
import { BOARD_PEEK_PX, showMore } from "../../lib/fold";
import { Empty, Fold, Glyph, RankRow, StatStrip } from "../../components/ui";
import { ModelTitle } from "./ModelTitle";

/** Tools on the first view of the leaderboard, models of the breakdown, and
 *  tools of one model; the rest folds. */
const LEAD_SHOWN = 8;
const MODEL_SHOWN = 4;
const TOOL_SHOWN = 5;

/**
 * Tool usage: the totals, the leaderboard (every tool summed across models,
 * ranked by calls), then the same calls grouped per model. Calls and the
 * requests that used a tool are different numbers on purpose — a model
 * that calls `read` nine times in one request is nine calls, one request.
 */
export function ToolsSection({ tools }: { tools: ToolInsight[] }) {
  const [leadOpen, setLeadOpen] = useState(false);
  const [modelsOpen, setModelsOpen] = useState(false);
  /** Model groups opened from their header, and each model's tool fold,
   *  both keyed by provider/model. */
  const [openTools, setOpenTools] = useState<Record<string, boolean>>({});
  const [openFolds, setOpenFolds] = useState<Record<string, boolean>>({});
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
      title={
        <span title={t.name}>
          <span className="mono text-body">{t.name}</span>
        </span>
      }
      value={fmtInt(toCount(t.calls))}
      meta={`${fmtInt(toCount(t.requests))} req${t.models > 1 ? ` · ${fmtInt(toCount(t.models))} models` : ""}`}
      share={calls > 0 ? t.calls / calls : 0}
      bar
    />
  );

  const modelGroup = (m: ToolInsight, i: number) => {
    const key = `${m.provider}/${m.model}`;
    // the leading model opens on its tools; every group after it folds
    // behind its own header, so the breakdown never dwarfs the leaderboard
    const open = i === 0 || Boolean(openTools[key]);
    const toolRow = (t: ToolCount) => (
      <RankRow
        key={t.name}
        className="pl-8"
        title={
          <span title={t.name}>
            <span className="mono text-footnote">{t.name}</span>
          </span>
        }
        value={fmtInt(toCount(t.calls))}
        meta={`${fmtInt(toCount(t.requests))} req`}
        share={toCount(m.calls) > 0 ? toCount(t.calls) / toCount(m.calls) : 0}
        bar
      />
    );
    const figures = (
      <>
        <span className="text-caption text-ink-3 tnum shrink-0">{fmtInt(toCount(m.requests))} req</span>
        <span className="text-footnote text-ink font-medium tnum shrink-0">{fmtInt(toCount(m.calls))} calls</span>
      </>
    );
    return (
      <div key={key}>
        {i === 0 ? (
          <div className="row">
            <ModelTitle model={m.model} provider={m.provider} />
            {figures}
          </div>
        ) : (
          <button
            type="button"
            className="row row-btn"
            aria-expanded={open}
            aria-label={`${m.model}: ${fmtInt(toCount(m.tools.length))} tools`}
            onClick={() => setOpenTools((o) => ({ ...o, [key]: !open }))}
          >
            <ModelTitle model={m.model} provider={m.provider} />
            {figures}
            <span className={`chev flex flex-none ${open ? "rotate-180" : ""}`} aria-hidden>
              <Glyph name="chevron" />
            </span>
          </button>
        )}
        {open && (
          <>
            {m.tools.length === 0 && <p className="row text-caption text-ink-3 pl-8">No tool names recorded</p>}
            {m.tools.slice(0, TOOL_SHOWN).map(toolRow)}
            {m.tools.length > TOOL_SHOWN && (
              <Fold
                open={Boolean(openFolds[key])}
                collapsedPx={BOARD_PEEK_PX}
                board
                moreLabel={showMore(m.tools.length - TOOL_SHOWN, "tool")}
                lessLabel="Show fewer"
                onToggle={() => setOpenFolds((o) => ({ ...o, [key]: !o[key] }))}
              >
                {m.tools.slice(TOOL_SHOWN).map(toolRow)}
              </Fold>
            )}
          </>
        )}
      </div>
    );
  };

  return (
    <div className="stack">
      <StatStrip
        label="Tool calls"
        cells={[
          { label: "Calls", value: fmtCompact(calls) },
          { label: "Requests", value: fmtCompact(requests) },
          { label: "Tools", value: fmtInt(lead.length) },
          { label: "Models", value: fmtInt(models.length) },
        ]}
      />

      {/* the leaderboard beside the breakdown: the same calls, ranked two ways */}
      <div className="duo duo--flush">
        <div className="card barlist list-cq span-5">
          <div className="list-head">
            <span>Top tools</span>
            <span className="list-head-meta">Calls · requests using each</span>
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

        <div className="card list-cq span-7">
          <div className="list-head">
            <span>By model</span>
            <span className="list-head-meta">Calls · requests using each</span>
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
          {capped && <p className="list-foot list-foot--line">A model lists its 20 most-used tools; its totals still cover every call</p>}
        </div>
      </div>
    </div>
  );
}

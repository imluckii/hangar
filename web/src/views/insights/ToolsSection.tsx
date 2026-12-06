import { useId, useState } from "react";
import { TOOLS_SHOWN, toolShare, type ToolBoard, type ToolLead, type ToolModelView } from "../../lib/insights";
import { fmtInt } from "../../lib/format";
import { Empty, Glyph } from "../../components/ui";
import { ModelTitle, ProviderName } from "./ModelTitle";

/**
 * Tool usage: what the models called most often. One exact leaderboard,
 * the engine's own ranked names, every bar on the single scale of the
 * leader's calls; then the same calls by model behind one closed
 * disclosure, as plain counts (a bar per model once made 31 calls look
 * longer than 5,221).
 *
 * The two headline figures are the two totals the engine vouches for.
 * Nothing else is summed here: a count of names or of models would be a
 * guess at lists the engine may have cut, so coverage is said in the
 * engine's own words, and only when its flags say so.
 */
export function ToolsSection({ board }: { board: ToolBoard }) {
  const [shown, setShown] = useState(TOOLS_SHOWN);
  const [modelsOpen, setModelsOpen] = useState(false);
  const id = useId();

  if (board.calls === 0 && board.top.length === 0) {
    return (
      <div className="card">
        <Empty note="No tool calls in this range." />
      </div>
    );
  }

  const leadRow = (t: ToolLead, index: number) => (
    <li key={t.name} className="ins-tl">
      <span className="ins-tl-rank" aria-hidden="true">{index + 1}</span>
      <span className="ins-tl-name">{t.name}</span>
      <span className="rk-track ins-tl-track" aria-hidden="true">
        <i style={{ transform: `scaleX(${toolShare(t.calls, board.top)})` }} />
      </span>
      <span className="ins-tl-calls">{fmtInt(t.calls)} calls</span>
      <span className="ins-tl-requests">{fmtInt(t.requests)} requests</span>
    </li>
  );

  const model = (m: ToolModelView) => (
    <li key={m.key} className="ins-tm">
      <div className="ins-tm-head">
        <ModelTitle model={m.model} provider={m.provider} />
        <ProviderName id={m.provider} />
        <span className="ins-tm-total">{fmtInt(m.calls)} calls · {fmtInt(m.requests)} requests</span>
      </div>
      {m.tools.length === 0 ? (
        <p className="ins-tm-empty">No tool names recorded</p>
      ) : (
        <ul className="ins-tm-tools">
          {m.tools.map((t) => (
            <li key={t.name}>
              <span className="ins-tl-name">{t.name}</span>
              <span className="ins-tm-count">{fmtInt(t.calls)} calls · {fmtInt(t.requests)} requests</span>
            </li>
          ))}
        </ul>
      )}
    </li>
  );

  const hidden = board.top.length - Math.min(shown, board.top.length);

  return (
    <div className="card ins-list">
      <div className="ins-totals">
        <span className="ins-total">
          <span className="ins-label">Tool calls</span>
          <span className="ins-num">{fmtInt(board.calls)} calls</span>
        </span>
        <span className="ins-total">
          <span className="ins-label">Requests that used tools</span>
          <span className="ins-num">{fmtInt(board.requests)} requests</span>
        </span>
      </div>

      {board.top.length > 0 ? (
        <>
          <div className="ins-subhead">{board.namesTruncated ? "Reported tool names" : "Top tools"}</div>
          <div className="ins-cols ins-tl-cols" aria-hidden="true">
            <span>Rank</span>
            <span>Tool</span>
            <span />
            <span>Calls</span>
            <span>Requests</span>
          </div>
          <ol className="ins-rows">{board.top.slice(0, shown).map(leadRow)}</ol>
          {hidden > 0 && (
            <button type="button" className="ins-toggle ins-toggle--foot" onClick={() => setShown(board.top.length)}>
              Show {hidden} more
            </button>
          )}
        </>
      ) : (
        <p className="ins-pad ins-note">Tools were called, but no tool names were recorded in this range.</p>
      )}

      {board.namesTruncated && <p className="ins-foot">Only the most-called tool names are listed.</p>}
      {board.someListsShortened && <p className="ins-foot">Some model tool lists are shortened.</p>}
      {board.modelsTruncated && <p className="ins-foot">Some models are not listed in the breakdown.</p>}

      <button
        type="button"
        className="ins-toggle ins-toggle--foot"
        aria-expanded={modelsOpen}
        aria-controls={modelsOpen ? id : undefined}
        onClick={() => setModelsOpen((v) => !v)}
      >
        <span className="ins-chev" aria-hidden="true">
          <Glyph name="chevron" />
        </span>
        {modelsOpen ? "Hide" : "Show"} tools by model ({board.models.length})
      </button>
      {modelsOpen && <ul id={id} className="ins-rows ins-rows--models">{board.models.map(model)}</ul>}
    </div>
  );
}

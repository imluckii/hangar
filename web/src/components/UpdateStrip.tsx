import { useEffect, useState, type ReactNode } from "react";
import { ApiError } from "../api/client";
import { useFlowPresence } from "../lib/motion";
import { useUpdate } from "../lib/useUpdate";
import type { UpdateNotice } from "../lib/update";
import { useToast } from "./useToast";
import { Dot, Glyph } from "./ui";

/**
 * The strip under the bar: a newer release exists, an update is on its way,
 * or one just ended. One sentence at a time and one button to take the
 * update; nothing at all while there is nothing to say. The update restarts
 * the engine, so the strip outlives its own connection: it keeps asking,
 * and reports how the run ended once the new version answers.
 */
export function UpdateStrip({ onRecovered }: { onRecovered: () => void }) {
  const { notice, request, settle, markSeen } = useUpdate(onRecovered);
  const toast = useToast();
  const [busy, setBusy] = useState(false);

  // A finished update is a toast, once per browser, and then the strip rests.
  useEffect(() => {
    if (notice.kind !== "updated") return;
    toast("ok", `Updated to ${notice.to}`);
    markSeen(notice.id);
    settle();
  }, [notice, toast, markSeen, settle]);

  const start = async () => {
    setBusy(true);
    try {
      await request();
    } catch (err) {
      toast("err", err instanceof ApiError ? err.message : "The update could not be requested");
    } finally {
      setBusy(false);
    }
  };

  const shown = notice.kind === "available" || notice.kind === "updating" || notice.kind === "failed";
  // the strip rises in and, on leaving, is pinned where it stood while the
  // page under it follows (useFlowPresence in lib/motion.ts)
  const flow = useFlowPresence(shown);
  return flow.mounted ? <Band setNode={flow.setNode} notice={notice} busy={busy} onStart={() => void start()} /> : null;
}

/** The band itself: one lead, the line that qualifies it, the one action. */
function Band({
  setNode,
  notice,
  busy,
  onStart,
}: {
  setNode: (node: HTMLElement | null) => void;
  notice: UpdateNotice;
  busy: boolean;
  onStart: () => void;
}) {
  let lead: ReactNode = null;
  let line: ReactNode = null;
  let action: ReactNode = null;
  if (notice.kind === "available") {
    lead = (
      <>
        Hangar {notice.latest} is available<span className="strip-quiet"> · this is {notice.current}</span>
        {notice.blocked ? <>. {commands(notice.blocked)}</> : null}
      </>
    );
    if (!notice.blocked) {
      action = (
        <button type="button" className="btn btn-primary btn-sm strip-act" onClick={onStart} disabled={busy}>
          Update
        </button>
      );
    }
  } else if (notice.kind === "updating") {
    lead = (
      <>
        Updating to {notice.to}
        <span className="strip-quiet">
          {notice.running ? ". The update is installing" : ". Hangar restarts, then this panel reconnects"}
        </span>
      </>
    );
  } else if (notice.kind === "failed") {
    lead = (
      <>
        The update to {notice.to} didn’t finish
        <span className="strip-quiet">
          {notice.rolledBack ? ". The previous version is back and running" : notice.current ? `. This is still ${notice.current}` : ""}
        </span>
      </>
    );
    line = <span className="strip-line">{commands(notice.error)}</span>;
    if (notice.retry) {
      action = (
        <button type="button" className="btn btn-secondary btn-sm strip-act" onClick={onStart} disabled={busy}>
          Try again
        </button>
      );
    } else if (notice.blocked && !notice.error.includes(notice.blocked)) {
      // no button here: the engine's sentence says what to run instead (the
      // reason itself often already ends with it)
      line = (
        <>
          {line}
          <span className="strip-line">{commands(notice.blocked)}</span>
        </>
      );
    }
  }
  const failed = notice.kind === "failed";
  return (
    <div ref={setNode} className="strip strip--update" data-update={notice.kind} role="status" aria-live="polite">
      {failed ? <Glyph name="alert" /> : <Dot color="var(--color-warn)" />}
      <span className="strip-text">
        {lead}
        {line}
        {failed && notice.log ? (
          <details className="strip-more">
            <summary>Details</summary>
            <pre>{notice.log}</pre>
          </details>
        ) : null}
      </span>
      {action}
    </div>
  );
}

/** The engine writes commands in backticks (`sudo hangar update`); those
 *  are set in the mono face, the words around them stay prose. */
function commands(text: string): ReactNode {
  const parts = text.split("`");
  return parts.map((part, i) => (i % 2 === 1 ? <code key={i}>{part}</code> : part));
}

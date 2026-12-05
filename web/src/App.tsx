import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { api, broadcastAuth, subscribeAuthSignal } from "./api/client";
import type { AuthStatus } from "./api/types";
import { ToastHost } from "./components/Toast";
import { Brand, Glyph, KebabMenu, Switch } from "./components/ui";
import { useNarrow } from "./useNarrow";
import { RangePicker } from "./components/RangePicker";
import { fmtInt } from "./lib/format";
import { dissolveRemovedSkeletons, type SkeletonDissolve } from "./dissolve";
import { EASE_OUT, useFlowPresence } from "./lib/motion";
import { DEFAULT_RANGE, type Range } from "./lib/ranges";
import LoginView from "./views/Login";
import UsageView from "./views/UsageView";
import InsightsView from "./views/InsightsView";
import OpsView from "./views/OpsView";
import TowerView from "./views/TowerView";

/**
 * The shell's gate. `offline` is only ever a starting state: once the engine
 * has answered, a failed re-check keeps the last good gate and shows a stale
 * strip instead of wiping a healthy panel.
 */
type Gate = "loading" | "ok" | "gateway" | "firstrun" | "password" | "offline";

type Shell = "usage" | "insights" | "ops" | "tower";

/** The four views, each named in one plain word. Insights is Usage's deeper
 *  read, so it sits beside it; Live keeps last place as the passive feed. */
const NAV_MAIN: [Shell, string][] = [
  ["usage", "Usage"],
  ["insights", "Insights"],
  ["ops", "Settings"],
  ["tower", "Live"],
];

/** What the top bar's lamp shows of the live feed (TowerView owns the
 *  stream and reports; the lamp only reads). */
export interface FeedLamp {
  conn: "connecting" | "live" | "disconnected";
  paused: boolean;
  buffered: number;
  stale: boolean;
}

/**
 * `#/` is Usage; `#/insights`, `#/settings` and `#/live` are the other three
 * views. The old hashes (#/ops, #/tower, #/usage/<tab>) land on their nearest
 * view.
 */
function parseHash(): Shell {
  const head = window.location.hash.replace(/^#\/?/, "").split("/")[0];
  if (head === "insights") return "insights";
  if (head === "ops" || head === "settings") return "ops";
  if (head === "tower" || head === "live") return "tower";
  return "usage";
}

function hashFor(shell: Shell): string {
  if (shell === "insights") return "#/insights";
  if (shell === "ops") return "#/settings";
  if (shell === "tower") return "#/live";
  return "#/";
}

/**
 * Authed wins outright. A first-run instance must never be sent to the
 * gateway splash — there is no password yet, so the only way in is the
 * set-password form.
 */
function gateFor(s: AuthStatus): Gate {
  if (s.authed) return "ok";
  if (s.password_set === false) return "firstrun";
  return s.auth_mode === "gateway" ? "gateway" : "password";
}

/** Two auth probes in a quarter second (parallel 401s, focus + stream
 *  errors) are one probe. */
const AUTH_RECHECK_MS = 250;

/** Entrances that play once per element: kpi-in, chart-draw (a line and its
 *  wash), feed-enter, layer-in. */
const ONE_SHOT = new Set(["kpi-in", "chart-draw", "chart-draw-fill", "feed-enter", "layer-in"]);

/** The selectors whose one-shot entrances the switch sweep retires. */
const ONE_SHOT_SEL = ".kpi-in, .chart-draw, .chart-draw-fill, .feed-arrival, .chart-layer";

/** A CSS animation restarts whenever its ancestor comes back from
 *  display: none, so every tab switch replayed the whole entrance set:
 *  all sections of the view dropped to opacity 0 together (a blank frame)
 *  and faded back in. The recordings show that shape on every switch: a
 *  drop to the page background in one frame, then the fade back in. Once
 *  an entrance has finished it is taken off the element; nothing is left
 *  to restart. Sections that mount later still get their entrance. */
function retireEntrance(e: AnimationEvent) {
  if (!ONE_SHOT.has(e.animationName)) return;
  const el = e.target;
  if (el instanceof Element) (el as HTMLElement | SVGElement).style.animation = "none";
}

/** What a pinned view's folds were given back when the view is released. */
const frozenFolds = new WeakMap<HTMLElement, { maxHeight: string; transition: string; at: string }>();

/** A fold's max-height transition must not keep running inside the departing
 *  view while that view is pinned (a layout animation in a fixed, composited
 *  layer is what leaves ghost tiles on the owner's phone): each fold is
 *  frozen at the height it has reached for the length of the dissolve. */
function holdFolds(host: HTMLElement) {
  for (const fold of host.querySelectorAll<HTMLElement>(".expandable")) {
    const at = getComputedStyle(fold).maxHeight;
    frozenFolds.set(fold, { maxHeight: fold.style.maxHeight, transition: fold.style.transition, at });
    fold.style.transition = "none";
    fold.style.maxHeight = at;
  }
}
/** The folds resume their own styles: `maxHeight` is React's to write, so it
 *  gets back what React had written, unless React has written again since. */
function releaseFolds(host: HTMLElement) {
  for (const fold of host.querySelectorAll<HTMLElement>(".expandable")) {
    const saved = frozenFolds.get(fold);
    if (!saved) continue;
    frozenFolds.delete(fold);
    if (fold.style.maxHeight === saved.at) fold.style.maxHeight = saved.maxHeight;
    fold.style.transition = saved.transition;
  }
}

/** Our marks on history entries: a sheet's entry is the one Back steps over
 *  to close it. */
type Entry = { hangar?: "sheet" };
const entryMark = (): Entry | null => window.history.state as Entry | null;

export default function App() {
  const [gate, setGate] = useState<Gate>("loading");
  const [stale, setStale] = useState(false);
  const initial = parseHash();
  const [shell, setShell] = useState<Shell>(initial);

  // One range for the two analytics views: Usage and Insights read the same
  // window, so switching between them never changes the story under it. Its
  // control lives in the tab strip, so there is never a second one in a page.
  const [range, setRange] = useState<Range>(DEFAULT_RANGE);
  // The Usage chart's cumulative drawing. Its switch sits beside the range
  // (the strip's "..." card); the chart it shapes reads it from here.
  const [cumulative, setCumulative] = useState(false);
  // the top bar's lamp: the live feed's state, reported by TowerView
  const [feed, setFeed] = useState<FeedLamp>({ conn: "connecting", paused: false, buffered: 0, stale: false });

  // Entrances retire themselves the moment they finish (see retireEntrance).
  useEffect(() => {
    document.addEventListener("animationend", retireEntrance);
    return () => document.removeEventListener("animationend", retireEntrance);
  }, []);

  // A tab switch is a dissolve: the outgoing view is pinned exactly where
  // it stood (fixed, at its last rect) and fades out over the new view,
  // which is fully opaque underneath from the first frame. Only one layer
  // moves: fading the new view in at the same time would let the page
  // background show between the two (a quarter of it at mid-fade, a dip
  // on every switch). Not the View Transitions API: its one build (2a0e227)
  // never reached the panel (the served asset hash did not change), so it
  // is unproven on Brave for Android, the browser this panel is used on,
  // and this way asks no engine feature to cooperate. The rect is read
  // before the commit, while the view is still laid out in flow and at
  // its scroll offset.
  const hosts = useRef<Partial<Record<Shell, HTMLDivElement | null>>>({});
  // Skeletons dissolve under the content that replaces them (dissolve.ts).
  const dissolveRef = useRef<SkeletonDissolve | null>(null);
  const holdSkeletons = useCallback((node: HTMLElement | null): (() => void) => {
    dissolveRef.current = node ? dissolveRemovedSkeletons(node) : null;
    return () => {
      dissolveRef.current?.disconnect();
      dissolveRef.current = null;
    };
  }, []);
  const leaving = useRef<HTMLElement | null>(null);
  const nextLeave = useRef<{ el: HTMLElement; rect: DOMRect } | null>(null);

  const releaseLeaving = useCallback(() => {
    const el = leaving.current;
    if (!el) return;
    leaving.current = null;
    el.getAnimations().forEach((a) => a.cancel());
    releaseFolds(el);
    el.removeAttribute("aria-hidden");
    const s = el.style;
    s.display = s.position = s.top = s.left = s.width = s.zIndex = s.pointerEvents = "";
  }, []);

  const switchShell = useCallback(
    (next: Shell) => {
      if (next === shell) return;
      const from = hosts.current[shell];
      nextLeave.current = from ? { el: from, rect: from.getBoundingClientRect() } : null;
      // A switch landed while the last one was still fading: put that view
      // back under its class before React moves the hidden classes around.
      releaseLeaving();
      setShell(next);
    },
    [shell, releaseLeaving],
  );

  // Runs after the commit and before paint, so the first frame of the
  // switch is already the settled layout: new view at the top, old view
  // pinned over it. A tab switch starts at the top because all four views
  // stay mounted, and the old view's scroll offset would carry over.
  useLayoutEffect(() => {
    const job = nextLeave.current;
    nextLeave.current = null;
    window.scrollTo({ top: 0, behavior: "instant" });
    const host = hosts.current[shell];
    if (!host) return;
    host.getAnimations().forEach((a) => a.cancel());
    // A skeleton still dissolving belongs to the view that was on screen.
    // It sits in the layer under the content, so it would show through the
    // empty areas of the view arriving now.
    dissolveRef.current?.clear();
    // First showing or re-show, same thing: an entrance still waiting inside
    // view starts now, over a view that is already leaving: the blank and
    // the fade again. An entrance belongs to content that arrives while the
    // view is on screen, never to the switch itself.
    host.querySelectorAll<HTMLElement | SVGElement>(ONE_SHOT_SEL).forEach((el) => {
      if (el.getAnimations().some((a) => a instanceof CSSAnimation && ONE_SHOT.has(a.animationName))) {
        el.style.animation = "none";
      }
    });
    if (window.matchMedia("(prefers-reduced-motion: reduce)").matches || typeof host.animate !== "function") {
      return;
    }
    // Ease-out, so the old view is mostly gone in the first frames and
    // only its ghost lingers: the switch reads as instant. The ghost also
    // lifts a few pixels as it goes, so the old page reads as leaving
    // upward rather than as a cross-dissolve between two stills.
    const ease = EASE_OUT;
    const ms = 240;
    const out = job?.el;
    const r = job?.rect;
    if (out && r && r.bottom > 0 && r.top < window.innerHeight && r.width > 0) {
      Object.assign(out.style, {
        display: "block",
        position: "fixed",
        top: `${r.top}px`,
        left: `${r.left}px`,
        width: `${r.width}px`,
        zIndex: "30",
        pointerEvents: "none",
      });
      out.setAttribute("aria-hidden", "true");
      holdFolds(out);
      leaving.current = out;
      const fade = out.animate(
        [{ opacity: 1, transform: "none" }, { opacity: 0, transform: "translateY(-6px)" }],
        { duration: ms, easing: ease, fill: "forwards" },
      );
      fade.onfinish = releaseLeaving;
    }
    // The arriving view is whole from its first frame. Its own entrances
    // (a figure still fading in) were cancelled above: an entrance belongs
    // to content that arrives while the view is on screen, never to the
    // switch itself. The tab that was pressed is what says where you landed.
  }, [shell, releaseLeaving]);

  // Listeners outlive renders; the gate must be readable without re-binding.
  const gateRef = useRef<Gate>("loading");
  const lastCheck = useRef(0);
  const inflight = useRef<Promise<void> | null>(null);

  const applyGate = useCallback((g: Gate) => {
    gateRef.current = g;
    setGate(g);
  }, []);

  const check = useCallback(
    (force = false): Promise<void> => {
      if (!force) {
        if (inflight.current) return inflight.current;
        const now = Date.now();
        if (now - lastCheck.current < AUTH_RECHECK_MS) return Promise.resolve();
      }
      lastCheck.current = Date.now();
      const p = api
        .authStatus()
        .then((s) => {
          applyGate(gateFor(s));
          setStale(false);
        })
        .catch(() => {
          // A blip (or a dev-server reload) keeps the last good gate and the
          // data already on screen; only a cold start reports offline.
          if (gateRef.current === "loading") applyGate("offline");
          else setStale(true);
        })
        .finally(() => {
          inflight.current = null;
        });
      inflight.current = p;
      return p;
    },
    [applyGate],
  );

  // Back/Forward must drive the UI, not just the address bar, and take
  // the same crossfade as a tap (the handler is bound once, so it reads
  // the switch through a ref instead of closing over a stale shell).
  const switchRef = useRef(switchShell);
  const shellRef = useRef(shell);
  useLayoutEffect(() => {
    switchRef.current = switchShell;
    shellRef.current = shell;
  });

  // A tap on a tab is a navigation step: it PUSHES a history entry, so the
  // phone's back gesture (the owner's main navigation) walks back through
  // the views instead of leaving the panel. Every view
  // change used to replace the entry, and Back had nothing to return to.
  // Every switch starts at the top, Back and Forward included (the views stay
  // mounted and would otherwise carry their old offset over); the outgoing
  // view is scrolled there BEFORE its entry is left, so the offset the
  // browser saves for that entry is the top too and its own restore, a frame
  // later, lands on the same place.
  const navigate = useCallback(
    (next: Shell) => {
      if (next === shell) return;
      window.scrollTo({ top: 0, behavior: "instant" });
      const h = hashFor(next);
      // Leave a bare URL alone; "#/" only appears when the view needs saying.
      if (!(h === "#/" && window.location.hash === "") && window.location.hash !== h) {
        window.history.pushState({ hangar: "view" }, "", h);
      }
      switchShell(next);
    },
    [shell, switchShell],
  );

  // History is owned here; sheets know nothing of it (they live in
  // ui.tsx, outside the router). Order, when a sheet is open and Back is
  // pressed: the sheet closes, the view does NOT change.
  //  - the first sheet of a stack gets an entry of its own the moment it
  //    mounts; Back steps over that entry (same URL), which asks the top
  //    sheet to close the way a route change does (it listens for
  //    hashchange; its veto and busy lock still apply) and leaves the view;
  //  - a sheet without an entry of its own (a second one over the first,
  //    after that first Back): Back has already moved to the previous entry,
  //    so the view's entry is put back and the top sheet is asked to close;
  //  - a sheet closed by its own buttons drops its entry at once (a step
  //    of its own would otherwise be a Back press that does nothing);
  //  - with no sheet open, a traversal simply follows the address.
  // A reload (or a duplicated tab) on a sheet's entry comes back without the
  // sheet: that entry is dropped at start.
  useEffect(() => {
    let sheetEntry = false;
    let sheetsOpen = document.querySelector(".sheet-panel") !== null;
    let selfBack = false;
    let selfBackTimer = 0;
    const selfTraverse = () => {
      selfBack = true;
      // if that traversal never reports (a new navigation superseded it), it must not swallow a real Back
      window.clearTimeout(selfBackTimer);
      selfBackTimer = window.setTimeout(() => (selfBack = false), 1500);
      window.history.back();
    };
    /** The address is the truth: no history is written, the browser already moved. */
    const follow = () => {
      const next = parseHash();
      const h = hashFor(next);
      // an alias hash (#/ops, #/tower) is written as its view's own, in place
      if (!(h === "#/" && window.location.hash === "") && window.location.hash !== h) {
        window.history.replaceState(window.history.state, "", h);
      }
      switchRef.current(next);
    };
    if (entryMark()?.hangar === "sheet") selfTraverse();
    else follow(); // the first URL only: an alias is normalised, the view is already this one

    const onPop = () => {
      if (selfBack) {
        selfBack = false;
        window.clearTimeout(selfBackTimer);
        return;
      }
      if (!document.querySelector(".sheet-panel")) {
        follow();
        return;
      }
      if (sheetEntry) sheetEntry = false;
      else window.history.pushState({ hangar: "view" }, "", hashFor(shellRef.current));
      // the top sheet closes the way a route change makes it (ui.tsx listens
      // for hashchange); the view stays where it is
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    };
    const onHash = () => follow();
    const onBody = () => {
      const open = document.querySelector(".sheet-panel") !== null;
      if (open === sheetsOpen) return;
      sheetsOpen = open;
      if (open) {
        if (!sheetEntry) {
          sheetEntry = true;
          window.history.pushState({ hangar: "sheet" }, "", window.location.href);
        }
      } else if (sheetEntry) {
        sheetEntry = false;
        if (entryMark()?.hangar === "sheet") selfTraverse();
      }
    };
    const observer = new MutationObserver(onBody);
    observer.observe(document.body, { childList: true });
    window.addEventListener("popstate", onPop);
    window.addEventListener("hashchange", onHash);
    return () => {
      observer.disconnect();
      window.removeEventListener("popstate", onPop);
      window.removeEventListener("hashchange", onHash);
      window.clearTimeout(selfBackTimer);
    };
  }, []);

  useEffect(() => {
    check(true);
    const onUnauthed = () => {
      // Already gated on a login screen: a 401 there is the form's answer.
      if (gateRef.current !== "ok") return;
      check();
    };
    const onVisible = () => {
      if (document.visibilityState !== "visible") return;
      if (gateRef.current === "ok" || gateRef.current === "offline" || gateRef.current === "gateway") {
        check();
      }
    };
    // A logout (or login) in a sibling tab applies here too.
    const offAuth = subscribeAuthSignal(() => {
      check(true);
    });
    window.addEventListener("hangar:unauthed", onUnauthed);
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      window.removeEventListener("hangar:unauthed", onUnauthed);
      document.removeEventListener("visibilitychange", onVisible);
      offAuth();
    };
  }, [check]);

  const onAuthed = () => {
    broadcastAuth("login");
    applyGate("ok");
    setStale(false);
    check(true);
  };

  const retry = () => check(true);
  // the stale strip rises in and, on leaving, is pinned where it stood while
  // the page under it follows (useFlowPresence in lib/motion.ts)
  const strip = useFlowPresence(stale);

  if (gate === "loading") {
    return <Splash note="Connecting to the engine" />;
  }
  if (gate === "offline") {
    return <Splash note="Can’t reach the engine. Check the service, then retry" retry={retry} />;
  }
  if (gate === "firstrun") {
    return (
      <LoginView
        mode="set"
        onSuccess={onAuthed}
        note="First run: set the admin password to finish setup"
      />
    );
  }
  if (gate === "password") {
    return <LoginView onSuccess={onAuthed} note="This instance uses password auth. Sign in to continue" />;
  }
  if (gate === "gateway") {
    return (
      <Splash
        note="Not signed in through the gateway. Open the panel at hangar.example.com"
        retry={retry}
      />
    );
  }

  const analytics = shell === "usage" || shell === "insights";
  return (
    <ToastHost>
      <div className="min-h-dvh flex flex-col">
        <TopBar feed={feed} />
        <TabStrip
          view={shell}
          navigate={navigate}
          showRange={analytics}
          showChartOptions={shell === "usage"}
          range={range}
          setRange={setRange}
          cumulative={cumulative}
          setCumulative={setCumulative}
        />
        {strip.mounted && <StaleStrip setNode={strip.setNode} onRetry={retry} />}
        {/* all four views stay mounted — a tab switch back never refetches
            or re-skeletons what is already on the client. Insights is the
            one store scan that waits for its first showing. The top bar and
            the tab strip are this column's first children, not a wrapper of
            their own: a sticky element sticks only inside its parent. */}
        <main ref={holdSkeletons} className="flex-1 min-h-0">
          <div ref={(el) => {
              hosts.current.usage = el;
            }} className={`view-host${shell === "usage" ? "" : " hidden"}`}>
            <UsageView range={range} cumulative={cumulative} setCumulative={setCumulative} />
          </div>
          <div ref={(el) => {
              hosts.current.insights = el;
            }} className={`view-host${shell === "insights" ? "" : " hidden"}`}>
            <InsightsView active={shell === "insights"} range={range} />
          </div>
          <div ref={(el) => {
              hosts.current.ops = el;
            }} className={`view-host${shell === "ops" ? "" : " hidden"}`}>
            <OpsView />
          </div>
          <div ref={(el) => {
              hosts.current.tower = el;
            }} className={`view-host${shell === "tower" ? "" : " hidden"}`}>
            <TowerView onLamp={setFeed} />
          </div>
        </main>
      </div>
    </ToastHost>
  );
}

/** The strip over the panel while the engine cannot be reached: what is on
 *  screen is the last known state. */
function StaleStrip({ setNode, onRetry }: { setNode: (node: HTMLElement | null) => void; onRetry: () => void }) {
  return (
    <div ref={setNode} role="status" className="strip">
      <Glyph name="alert" />
      <span>Can’t reach the engine, showing the last known state</span>
      <button
        onClick={onRetry}
        className="ml-auto flex-none font-medium text-ink underline underline-offset-4 decoration-line-2 hover:decoration-ink-3"
      >
        Retry
      </button>
    </div>
  );
}

/** The top bar: the lockup (with the pill that says this is the preview) and,
 * on the right, the live feed's lamp and nothing else. */
function TopBar({ feed }: { feed: FeedLamp }) {
  // paused or stalled is worth a look (yellow); a closed stream is a fault
  const tone =
    feed.paused || feed.stale
      ? "var(--color-warn)"
      : feed.conn === "live"
        ? "var(--color-ok)"
        : feed.conn === "disconnected"
          ? "var(--color-bad)"
          : "var(--color-warn)";
  const word =
    feed.paused
      ? feed.buffered > 0
        ? `paused, ${fmtInt(feed.buffered)} held`
        : "paused"
      : feed.conn === "live"
        ? "live"
        : feed.conn === "disconnected"
          ? "disconnected"
          : "connecting";
  return (
    <header className="topbar">
      <div className="shell-row">
        <Brand />
        <span className="live-lamp" role="status" title="The live feed (the Live view)">
          <i className="dot" style={{ background: tone }} />
          {word}
        </span>
      </div>
    </header>
  );
}

/** The tab strip: the four views as one bordered group, the active tab the
 *  raised surface (the raised tab is the state; it carries no lamp), and on
 *  the right whatever shapes the view on screen: the range on the two
 *  analytics views, the chart's "..." card on Usage. Narrower than both
 *  together, the controls take a second row; the tab group itself scrolls
 *  sideways before it ever clips. */
function TabStrip({
  view,
  navigate,
  showRange,
  showChartOptions,
  range,
  setRange,
  cumulative,
  setCumulative,
}: {
  view: Shell;
  navigate: (v: Shell) => void;
  showRange: boolean;
  showChartOptions: boolean;
  range: Range;
  setRange: (r: Range) => void;
  cumulative: boolean;
  setCumulative: (v: boolean) => void;
}) {
  // a phone keeps one 44px row: the range control is a bare calendar glyph
  // and the chart's "..." card gives way to a switch in the chart card's head
  const narrow = useNarrow();
  return (
    <nav className="tabstrip" aria-label="Views">
      <div className="shell-row tabstrip-row">
        <div className="tab-group">
          {NAV_MAIN.map(([id, label]) => {
            const on = view === id;
            return (
              <button key={id} type="button" className={`tab${on ? " on" : ""}`} aria-pressed={on} onClick={() => navigate(id)}>
                {label}
              </button>
            );
          })}
        </div>
        {(showRange || showChartOptions) && (
          <div className="tab-tools">
            {showRange && <RangePicker range={range} onChange={setRange} />}
            {showChartOptions && !narrow && (
              <KebabMenu label="Chart options">
                <div className="kebab-row">
                  <span>Cumulative</span>
                  <Switch checked={cumulative} onChange={setCumulative} label="Cumulative graph" />
                </div>
              </KebabMenu>
            )}
          </div>
        )}
      </div>
    </nav>
  );
}

/** The gates before the panel: connecting, offline, or outside the gateway. */
function Splash({ note, retry }: { note: string; retry?: () => void }) {
  return (
    <div className="min-h-dvh flex items-center justify-center px-6 py-10">
      <div className="flex flex-col items-center text-center gap-4">
        <Brand size={24} />
        <p className="text-footnote text-ink-2 leading-5 max-w-[320px]">{note}</p>
        {retry && (
          <button onClick={retry} className="btn btn-secondary btn-sm mt-2">
            <Glyph name="retry" />
            Retry
          </button>
        )}
      </div>
    </div>
  );
}

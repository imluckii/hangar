import { lazy, Suspense, startTransition, useCallback, useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore, type ReactNode } from "react";
import { api, broadcastAuth, subscribeAuthSignal } from "./api/client";
import type { AuthStatus } from "./api/types";
import { afterPaint } from "./lib/frame";
import { ToastHost } from "./components/Toast";
import { Brand, BrandMark, Glyph, KebabMenu, Switch, type IconName } from "./components/ui";
import { RangePicker } from "./components/RangePicker";
import { InsightsSkeleton, LiveSkeleton, SettingsSkeleton, UsageSkeleton } from "./components/Boot";
import { useNarrow } from "./useNarrow";
import { fmtInt } from "./lib/format";
import { dissolveRemovedSkeletons, type SkeletonDissolve } from "./dissolve";
import { EASE_OUT, SNAPPY, SOFT, guardCssAnimations, reducedMotion, scrollAtLastPaint, useFlowPresence, useSelectionThumb } from "./lib/motion";
import { DEFAULT_RANGE, INSIGHTS_DEFAULT_RANGE, INSIGHTS_RANGES, RANGES, rangeKey, type Range, type RangePresentation } from "./lib/ranges";
guardCssAnimations();
document.documentElement.style.setProperty("--spring-snappy", SNAPPY);
document.documentElement.style.setProperty("--spring-soft", SOFT);

const LoginView = lazy(() => import("./views/Login"));
const UsageView = lazy(() => import("./views/UsageView"));
const InsightsView = lazy(() => import("./views/InsightsView"));
const OpsView = lazy(() => import("./views/OpsView"));
const TowerView = lazy(() => import("./views/TowerView"));

/**
 * The shell's gate. `offline` is only ever a starting state: once the engine
 * has answered, a failed re-check keeps the last good gate and shows a stale
 * strip instead of wiping a healthy panel.
 */
type Gate = "loading" | "ok" | "gateway" | "firstrun" | "password" | "offline";

type Shell = "usage" | "insights" | "ops" | "tower";

/** The four views, each named in one plain word, each with its glyph.
 *  Insights is Usage's deeper read, so it sits beside it; Live keeps last
 *  place as the passive feed. */
const NAV: [Shell, string, IconName][] = [
  ["usage", "Usage", "bars"],
  ["insights", "Insights", "radar"],
  ["ops", "Settings", "sliders"],
  ["tower", "Live", "pulse"],
];

/** The rail shows from here up; under it the destinations sit in the dock
 *  and the bar carries the wordmark. One breakpoint, written once. */
const RAIL_AT = "(min-width: 768px)";
const railShown = () => window.matchMedia(RAIL_AT).matches;
const subscribeRail = (onChange: () => void) => {
  const mq = window.matchMedia(RAIL_AT);
  mq.addEventListener("change", onChange);
  return () => mq.removeEventListener("change", onChange);
};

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

function retireEntrance(e: AnimationEvent) {
  if (e.animationName !== "layer-in" && e.animationName !== "list-in") return;
  const el = e.target;
  if (el instanceof Element) (el as HTMLElement | SVGElement).style.animation = "none";
}

/** Our marks on history entries: a sheet's entry is the one Back steps over
 *  to close it. */
type Entry = { hangar?: "sheet" };
const entryMark = (): Entry | null => window.history.state as Entry | null;

export default function App() {
  const [gate, setGate] = useState<Gate>("loading");
  const [stale, setStale] = useState(false);
  const [initial] = useState(parseHash);
  const [shell, setShell] = useState<Shell>(initial);
  const [opened, setOpened] = useState(() => new Set([initial]));

  // One range for Usage: its control lives in the tab strip, so there is
  // never a second one in a page.
  const [range, setRange] = useState<Range>(DEFAULT_RANGE);
  const [usageRange, setUsageRange] = useState<RangePresentation>();
  // Insights selects from its own, smaller set: elapsed windows that end at
  // the request, the last 24 hours first (the read that always fits the
  // engine's budget). It is a selection of its own, so opening Insights or
  // narrowing its read never changes the window Usage shows.
  const [insightsSelection, setInsightsSelection] = useState<Range>(INSIGHTS_DEFAULT_RANGE);
  const [insightsRange, setInsightsRange] = useState<RangePresentation>();
  const onInsights = shell === "insights";
  const selection = onInsights ? insightsSelection : range;
  const activeRange = shell === "usage" ? usageRange : insightsRange;
  const requested = rangeKey(range);
  const shownRequested = rangeKey(selection);
  // Insights is pending until its own selection settles, the first time
  // too; Usage waits, as ever, for a change from its default
  const rangePending = onInsights
    ? activeRange?.requested !== shownRequested
    : shownRequested !== (activeRange?.requested ?? rangeKey(DEFAULT_RANGE));
  // The Usage chart's cumulative drawing. Its switch sits beside the range
  // (the strip's "..." card); the chart it shapes reads it from here.
  const [cumulative, setCumulative] = useState(false);
  // the top bar's lamp: the live feed's state, reported by TowerView
  const [streamEnabled, setStreamEnabled] = useState(false);
  useEffect(() => {
    if (gate !== "ok") return;
    const timer = window.setTimeout(() => setStreamEnabled(true), 360);
    return () => window.clearTimeout(timer);
  }, [gate]);
  const [feed, setFeed] = useState<FeedLamp>({ conn: "connecting", paused: false, buffered: 0, stale: false });

  // The list and chart entrances play only once for a mounted element.
  useEffect(() => {
    scrollAtLastPaint();
    document.addEventListener("animationend", retireEntrance);
    return () => document.removeEventListener("animationend", retireEntrance);
  }, []);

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
  const leaving = useRef<{ node: HTMLElement; animation: Animation } | null>(null);
  const nextLeave = useRef<HTMLElement | null>(null);
  const entered = useRef(new Set<Shell>());
  // The first range change ends every view's entrance: from then on a data
  // reply morphs the content that is already on screen.
  const firstRange = useRef(true);
  useEffect(() => {
    if (firstRange.current) {
      firstRange.current = false;
      return;
    }
    for (const host of Object.values(hosts.current)) host?.removeAttribute("data-entrance");
  }, [requested]);

  const releaseLeaving = useCallback(() => {
    const flight = leaving.current;
    if (!flight) return;
    leaving.current = null;
    flight.animation.cancel();
    const el = flight.node;
    el.removeAttribute("aria-hidden");
    el.inert = false;
    delete el.dataset.entrance;
    const s = el.style;
    s.display = s.position = s.top = s.left = s.width = s.zIndex = s.pointerEvents = s.background = "";
  }, []);

  const switchShell = useCallback(
    (next: Shell) => {
      if (next === shell) return;
      nextLeave.current = hosts.current[shell] ?? null;
      setShell(next);
    },
    [shell],
  );

  useEffect(() => {
    if (opened.has(shell)) return;
    return afterPaint(() => startTransition(() => setOpened((views) => new Set([...views, shell]))));
  }, [shell, opened]);

  useLayoutEffect(() => {
    const out = nextLeave.current;
    nextLeave.current = null;
    const host = hosts.current[shell];
    if (!host) return;
    if (out) {
      releaseLeaving();
      const scroll = scrollAtLastPaint();
      if (scroll) window.scrollTo({ top: 0, behavior: "instant" });
      dissolveRef.current?.clear();
      if (!reducedMotion() && typeof out.animate === "function") {
        // Both views fill the same main column. The overlay uses that shared
        // geometry and the scroll offset saved by the passive scroll listener.
        Object.assign(out.style, {
          display: "block", position: "absolute", top: `${-scroll}px`, left: "0", width: "100%",
          zIndex: "30", pointerEvents: "none", background: "var(--color-canvas)",
        });
        out.setAttribute("aria-hidden", "true");
        out.inert = true;
        const fade = out.animate([
          { clipPath: "inset(0)" },
          { transform: "translateY(-4px)", clipPath: "inset(0 100% 0 0)" },
        ], { duration: 120, easing: EASE_OUT, fill: "forwards" });
        leaving.current = { node: out, animation: fade };
        fade.onfinish = releaseLeaving;
      } else {
        delete out.dataset.entrance;
      }
    }
    if (!entered.current.has(shell)) {
      entered.current.add(shell);
      host.dataset.entrance = shell === initial ? "boot" : "fast";
      // The entrance belongs to the view's first showing. It retires at the
      // first range change (below), or on a long timer, so a later data reply
      // (a range change swaps a card's skeleton for its content) does not
      // replay the cascade, the sparkline draw and the chart rise.
      const kind = host.dataset.entrance;
      window.setTimeout(() => {
        if (host.dataset.entrance === kind) delete host.dataset.entrance;
      }, kind === "boot" ? 5000 : 1500);
    }
  }, [shell, initial, releaseLeaving]);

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

  // the shell's two widths, read live (both before any gate returns: a hook
  // cannot sit below one)
  const rail = useSyncExternalStore(subscribeRail, railShown, () => true);
  // a phone keeps the chart's Cumulative switch inside the chart card, so
  // the bar carries no "..." card there
  const narrow = useNarrow();

  if (gate === "offline") {
    return <Splash note="Can’t reach the engine. Check the service, then retry" retry={retry} />;
  }
  if (gate === "firstrun") {
    return (
      <Suspense fallback={null}><LoginView
        mode="set"
        onSuccess={onAuthed}
        note="First run: set the admin password to finish setup"
      /></Suspense>
    );
  }
  if (gate === "password") {
    return <Suspense fallback={null}><LoginView onSuccess={onAuthed} note="This instance uses password auth. Sign in to continue" /></Suspense>;
  }
  if (gate === "gateway") {
    return (
      <Splash
        note="Not signed in through the gateway. Open the panel at hangar.example.com"
        retry={retry}
      />
    );
  }

  const authed = gate === "ok";
  const analytics = shell === "usage" || shell === "insights";
  const tools: ReactNode = analytics ? (
    <>
      <RangePicker
        range={selection}
        presentation={activeRange}
        onChange={onInsights ? setInsightsSelection : setRange}
        presets={onInsights ? INSIGHTS_RANGES : RANGES}
      />
      {shell === "usage" && !narrow && (
        <KebabMenu label="Chart options">
          <div className="kebab-row">
            <span>Cumulative</span>
            <Switch checked={cumulative} onChange={setCumulative} label="Cumulative graph" />
          </div>
        </KebabMenu>
      )}
    </>
  ) : null;

  return (
    <ToastHost>
      <div className="app">
        <Rail view={shell} navigate={navigate} feed={rail ? feed : undefined} />
        <div className="main">
          <TopBar view={shell} navigate={navigate} tools={tools} feed={rail ? undefined : feed} pending={analytics && rangePending} />
          {strip.mounted && <StaleStrip setNode={strip.setNode} onRetry={retry} />}
          {/* all four views stay mounted — a tab switch back never refetches
              or re-skeletons what is already on the client. Insights reads its
              sections the first time it is shown, and aborts them whenever it
              is hidden. The bar is this column's first child, not a wrapper
              of its own: a sticky element sticks only inside its parent. */}
          <main ref={holdSkeletons} className="relative flex-1 min-h-0">
            <div ref={(el) => {
                hosts.current.usage = el;
              }} className={`view-host${shell === "usage" ? "" : " hidden"}`}>
              {opened.has("usage") && (authed ? (
                <Suspense fallback={<BootView view="usage" range={range} />}>
                  <UsageView range={range} cumulative={cumulative} setCumulative={setCumulative} onRangeApplied={setUsageRange} />
                </Suspense>
              ) : <BootView view="usage" range={range} />)}
              {!opened.has("usage") && shell === "usage" && <BootView view="usage" range={range} />}
            </div>
            <div ref={(el) => {
                hosts.current.insights = el;
              }} className={`view-host${shell === "insights" ? "" : " hidden"}`}>
              {opened.has("insights") && (authed ? (
                <Suspense fallback={<BootView view="insights" range={range} />}>
                  <InsightsView
                    active={shell === "insights"}
                    range={insightsSelection}
                    onRangeChange={setInsightsSelection}
                    onRangeApplied={setInsightsRange}
                  />
                </Suspense>
              ) : <BootView view="insights" range={range} />)}
              {!opened.has("insights") && shell === "insights" && <BootView view="insights" range={range} />}
            </div>
            <div ref={(el) => {
                hosts.current.ops = el;
              }} className={`view-host${shell === "ops" ? "" : " hidden"}`}>
              {opened.has("ops") && (authed ? (
                <Suspense fallback={<BootView view="ops" range={range} />}><OpsView /></Suspense>
              ) : <BootView view="ops" range={range} />)}
              {!opened.has("ops") && shell === "ops" && <BootView view="ops" range={range} />}
            </div>
            <div ref={(el) => {
                hosts.current.tower = el;
              }} className={`view-host${shell === "tower" ? "" : " hidden"}`}>
              {authed && (streamEnabled || opened.has("tower")) ? (
                <Suspense fallback={shell === "tower" ? <BootView view="tower" range={range} /> : null}>
                  <TowerView onLamp={setFeed} showLedger={opened.has("tower")} active={shell === "tower"} />
                </Suspense>
              ) : shell === "tower" && <BootView view="tower" range={range} />}
            </div>
          </main>
        </div>
        <Dock view={shell} navigate={navigate} />
      </div>
    </ToastHost>
  );
}

/** The page before its first read answers: the shape of what is coming
 *  (components/Boot.tsx), so the view that replaces it moves nothing. */
function BootView({ view }: { view: Shell; range: Range }) {
  if (view === "tower") return <LiveSkeleton />;
  if (view === "usage") {
    return (
      <div className="view boot" aria-busy="true">
        <UsageSkeleton />
      </div>
    );
  }
  if (view === "insights") return <InsightsSkeleton />;
  return <SettingsSkeleton />;
}

/** The strip over the panel while the engine cannot be reached: what is on
 *  screen is the last known state. */
function StaleStrip({ setNode, onRetry }: { setNode: (node: HTMLElement | null) => void; onRetry: () => void }) {
  return (
    <div ref={setNode} role="status" className="strip">
      <Glyph name="alert" />
      <span>Can’t reach the engine, showing the last known state</span>
      <button onClick={onRetry} className="strip-retry">
        Retry
      </button>
    </div>
  );
}

/** The rail (a desk): the mark, the four destinations, the live feed's lamp
 *  at its foot. The selection is one surface that travels between the tiles,
 *  with a tick on the rail's own edge saying where you are. */
function Rail({ view, navigate, feed }: { view: Shell; navigate: (v: Shell) => void; feed?: FeedLamp }) {
  const { groupRef, thumb } = useSelectionThumb(view);
  return (
    <nav className="rail" aria-label="Views">
      <button type="button" className="rail-brand" aria-label="Hangar" title="Hangar" onClick={() => navigate("usage")}>
        <BrandMark size={26} />
      </button>
      <div ref={groupRef} className="rail-group">
        <span ref={thumb} className="rail-thumb" aria-hidden />
        {NAV.map(([id, label, icon]) => {
          const on = view === id;
          return (
            <button key={id} type="button" className="rail-item" aria-pressed={on} aria-current={on ? "page" : undefined} onClick={() => navigate(id)}>
              <Glyph name={icon} size={18} />
              <span className="rail-label">{label}</span>
            </button>
          );
        })}
      </div>
      {feed && (
        <div className="rail-foot">
          <LiveLamp feed={feed} rail />
        </div>
      )}
    </nav>
  );
}

/** The dock (a phone): the same four destinations under the thumb. */
function Dock({ view, navigate }: { view: Shell; navigate: (v: Shell) => void }) {
  const { groupRef, thumb } = useSelectionThumb(view);
  return (
    <nav className="dock" aria-label="Views">
      <div ref={groupRef} className="dock-group">
        <span ref={thumb} className="dock-thumb" aria-hidden />
        {NAV.map(([id, label, icon]) => {
          const on = view === id;
          return (
            <button key={id} type="button" className="dock-item" aria-pressed={on} aria-current={on ? "page" : undefined} onClick={() => navigate(id)}>
              <Glyph name={icon} size={19} />
              <span className="dock-label">{label}</span>
            </button>
          );
        })}
      </div>
    </nav>
  );
}

/** The bar: the view's name at the left (the wordmark on a phone, where the
 *  rail is not there to say it), and at the right whatever shapes the view
 *  on screen — the range on the two analytics views, each with its own
 *  presets and its own selection, and the chart's "..." on Usage. On a phone
 *  it carries the live lamp too, the rail's foot being out of reach. */
function TopBar({ view, navigate, tools, feed, pending }: {
  view: Shell;
  navigate: (v: Shell) => void;
  tools: ReactNode;
  feed?: FeedLamp;
  pending: boolean;
}) {
  const title = NAV.find(([id]) => id === view)?.[1] ?? "";
  return (
    <header className="topbar">
      <div className="topbar-row">
        <button type="button" className="topbar-brand" aria-label="Hangar" title="Hangar" onClick={() => navigate("usage")}>
          <BrandMark size={22} />
        </button>
        <div className="view-title" aria-hidden="true">{title}</div>
        {feed && <LiveLamp feed={feed} />}
        {tools && <div className="topbar-tools">{tools}</div>}
        {pending && <div className="range-progress" role="progressbar" aria-label="Updating time range"><span /></div>}
      </div>
    </header>
  );
}

/** The live feed's lamp: a dot in its state's color and a word. */
function LiveLamp({ feed, rail = false }: { feed: FeedLamp; rail?: boolean }) {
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
  // the rail is 64px wide: its lamp says the same state in a word that fits,
  // and the whole of it in its tooltip
  const short = feed.paused
    ? feed.buffered > 0
      ? `${fmtInt(feed.buffered)} held`
      : "paused"
    : feed.conn === "live"
      ? "live"
      : feed.conn === "disconnected"
        ? "offline"
        : "connecting";
  return (
    <span
      key={word}
      className={`live-lamp${rail ? " live-lamp--rail" : ""}`}
      data-live={feed.conn === "live" && !feed.paused && !feed.stale ? "" : undefined}
      role="status"
      title={rail ? `${word} (the Live view)` : "The live feed (the Live view)"}
    >
      <i className="dot" style={{ background: tone }} />
      {rail ? short : word}
    </span>
  );
}

/** The gates before the panel: connecting, offline, or outside the gateway. */
function Splash({ note, retry }: { note: string; retry?: () => void }) {
  return (
    <div className="splash">
      <div className="splash-body">
        <Brand size={28} />
        <p className="splash-note">{note}</p>
        {retry && (
          <button onClick={retry} className="btn btn-secondary">
            <Glyph name="retry" />
            Retry
          </button>
        )}
      </div>
    </div>
  );
}

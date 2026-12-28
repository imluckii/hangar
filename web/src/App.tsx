import { lazy, Suspense, useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { api, broadcastAuth, subscribeAuthSignal } from "./api/client";
import type { AuthStatus } from "./api/types";
import { ToastHost } from "./components/Toast";
import { UpdateStrip } from "./components/UpdateStrip";
import { Brand, BrandMark, Glyph, MenuButton, type IconName } from "./components/ui";
import { RangePicker } from "./components/RangePicker";
import { InsightsSkeleton, LiveSkeleton, SettingsSkeleton, UsageSkeleton } from "./components/Boot";
import { useNarrow } from "./useNarrow";
import { fmtInt } from "./lib/format";
import { guardCssAnimations, useFlowPresence } from "./lib/motion";
import { DEFAULT_RANGE, INSIGHTS_DEFAULT_RANGE, INSIGHTS_RANGES, RANGES, rangeKey, type Range, type RangePresentation } from "./lib/ranges";
guardCssAnimations();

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
  const shownRequested = rangeKey(selection);
  // Insights is pending until its own selection settles, the first time
  // too; Usage waits, as ever, for a change from its default
  const rangePending = onInsights
    ? activeRange?.requested !== shownRequested
    : shownRequested !== (activeRange?.requested ?? rangeKey(DEFAULT_RANGE));
  // the top bar's lamp: the live feed's state, reported by TowerView
  const [streamEnabled, setStreamEnabled] = useState(false);
  useEffect(() => {
    if (gate !== "ok") return;
    const timer = window.setTimeout(() => setStreamEnabled(true), 360);
    return () => window.clearTimeout(timer);
  }, [gate]);
  const [feed, setFeed] = useState<FeedLamp>({ conn: "connecting", paused: false, buffered: 0, stale: false });

  // Keep the visited views mounted, including unsaved edits. A new view
  // starts at the top even when the previous view was deeply scrolled.
  const switchShell = useCallback((next: Shell) => {
    setShell(next);
    setOpened((views) => views.has(next) ? views : new Set([...views, next]));
  }, []);
  useLayoutEffect(() => {
    window.scrollTo({ top: 0, behavior: "instant" });
  }, [shell]);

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
          if (inflight.current !== p) return;
          applyGate(gateFor(s));
          setStale(false);
        })
        .catch(() => {
          if (inflight.current !== p) return;
          // A blip (or a dev-server reload) keeps the last good gate and the
          // data already on screen; only a cold start reports offline.
          if (gateRef.current === "loading") applyGate("offline");
          else setStale(true);
        })
        .finally(() => {
          if (inflight.current === p) inflight.current = null;
        });
      inflight.current = p;
      return p;
    },
    [applyGate],
  );

  const shellRef = useRef(shell);
  useLayoutEffect(() => { shellRef.current = shell; }, [shell]);

  // Browser Back walks the views in visit order.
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
      switchShell(next);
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
  }, [switchShell]);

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

  if (gate === "offline") {
    return <Splash note="Engine unreachable. Check the service" retry={retry} />;
  }
  if (gate === "firstrun") {
    return (
      <Suspense fallback={null}><LoginView mode="set" onSuccess={onAuthed} /></Suspense>
    );
  }
  if (gate === "password") {
    return <Suspense fallback={null}><LoginView onSuccess={onAuthed} /></Suspense>;
  }
  if (gate === "gateway") {
    return (
      <Splash
        note="Sign in through your gateway, then retry"
        retry={retry}
      />
    );
  }

  const authed = gate === "ok";
  const analytics = shell === "usage" || shell === "insights";
  const tools: ReactNode = analytics ? (
    <RangePicker
        range={selection}
        presentation={activeRange}
        onChange={onInsights ? setInsightsSelection : setRange}
        presets={onInsights ? INSIGHTS_RANGES : RANGES}
    />
  ) : null;

  return (
    <ToastHost>
      <div className="app">
        <TopBar view={shell} navigate={navigate} tools={tools} feed={feed} pending={analytics && rangePending} />
        {strip.mounted && <StaleStrip setNode={strip.setNode} onRetry={retry} />}
        {authed && <UpdateStrip onRecovered={() => check(true)} />}
        <main className="relative flex-1 min-h-0">
          {NAV.map(([id]) => {
            const active = shell === id;
            const visited = opened.has(id);
            if (!visited && !(id === "tower" && streamEnabled)) return null;
            const loading = active ? <BootView view={id} /> : null;
            return (
              <div key={id} className={active ? "view-host" : "view-host hidden"}>
                {authed ? (
                  <Suspense fallback={loading}>
                    {id === "usage" && <UsageView active={active} range={range} onRangeApplied={setUsageRange} />}
                    {id === "insights" && (
                      <InsightsView active={active} range={insightsSelection} onRangeChange={setInsightsSelection} onRangeApplied={setInsightsRange} />
                    )}
                    {id === "ops" && <OpsView active={active} />}
                    {id === "tower" && <TowerView onLamp={setFeed} showLedger={visited} active={active} />}
                  </Suspense>
                ) : loading}
              </div>
            );
          })}
        </main>
      </div>
    </ToastHost>
  );
}

/** The page before its first read answers: the shape of what is coming
 *  (components/Boot.tsx), so the view that replaces it moves nothing. */
function BootView({ view }: { view: Shell }) {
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
      <span>Engine unreachable, showing the last known state</span>
      <button onClick={onRetry} className="strip-retry">
        Retry
      </button>
    </div>
  );
}

function TopBar({ view, navigate, tools, feed, pending }: {
  view: Shell;
  navigate: (v: Shell) => void;
  tools: ReactNode;
  feed: FeedLamp;
  pending: boolean;
}) {
  const narrow = useNarrow();
  return (
    <header className="topbar">
      <div className="topbar-row">
        {!narrow && (
          <button type="button" className="home" onClick={() => navigate("usage")}>
            <Brand size={32} />
          </button>
        )}
        <nav className="views" aria-label="Views">
          {narrow ? (
            <MenuButton
              ariaLabel={`Switch view, currently ${NAV.find(([id]) => id === view)?.[1]}`}
              className="view-title"
              lead={<BrandMark size={28} />}
              items={NAV.map(([value, label, icon]) => ({ value, label, icon }))}
              value={view}
              onChange={(v) => navigate(v as Shell)}
            />
          ) : NAV.map(([id, label, icon]) => (
            <button key={id} type="button" className={id === view ? "view-title" : undefined}
              aria-current={id === view ? "page" : undefined} onClick={() => navigate(id)}>
              <Glyph name={icon} />
              {label}
            </button>
          ))}
        </nav>
        <LiveLamp feed={feed} />
        {tools}
        {pending && <div className="range-progress" role="progressbar" aria-label="Updating time range"><span /></div>}
      </div>
    </header>
  );
}

function LiveLamp({ feed }: { feed: FeedLamp }) {
  const live = feed.conn === "live" && !feed.paused && !feed.stale;
  const tone = live ? "ok" : feed.conn === "disconnected" ? "bad" : "warn";
  const word = feed.paused
    ? feed.buffered ? `paused, ${fmtInt(feed.buffered)} held` : "paused"
    : live ? "connected" : feed.stale && feed.conn === "live" ? "stale" : feed.conn;
  return (
    <span className="live-lamp" role="status" aria-label={`Live feed: ${word}`} title={`Live feed: ${word}`}>
      <i className="dot" style={{ background: `var(--color-${tone})` }} />
      <span>{word}</span>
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

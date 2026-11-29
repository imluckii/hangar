import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { api, broadcastAuth, subscribeAuthSignal } from "./api/client";
import type { AuthStatus } from "./api/types";
import { ToastHost } from "./components/Toast";
import { BrandMark, Glyph, type IconName } from "./components/ui";
import { dissolveRemovedSkeletons, type SkeletonDissolve } from "./dissolve";
import { EASE_OUT, canAnimate, reducedMotion } from "./lib/motion";
import type { RangeId } from "./lib/ranges";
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

/** Sidebar + dock share one vocabulary: id, icon, one word. Insights is
 *  Usage's deeper read, so it sits beside it; Live keeps last place as the
 *  passive feed. */
const NAV_MAIN: [Shell, IconName, string][] = [
  ["usage", "trend", "Usage"],
  ["insights", "gauge", "Insights"],
  ["ops", "gear", "Settings"],
  ["tower", "live", "Live"],
];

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

/** Entrances that play once per element: card-in, chart-in, feed-enter, layer-in. */
const ONE_SHOT = new Set(["card-in", "chart-in", "feed-enter", "layer-in"]);

/** The selectors whose one-shot entrances the switch sweep retires. */
const ONE_SHOT_SEL = ".card-in, .chart-in, .feed-arrival, .chart-layer";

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

export default function App() {
  const [gate, setGate] = useState<Gate>("loading");
  const [stale, setStale] = useState(false);
  const initial = parseHash();
  const [shell, setShell] = useState<Shell>(initial);

  // One range for the two analytics views: Usage and Insights read the same
  // window, so switching between them never changes the story under it.
  const [range, setRange] = useState<RangeId>("30d");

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
      leaving.current = out;
      const fade = out.animate(
        [{ opacity: 1, transform: "none" }, { opacity: 0, transform: "translateY(-6px)" }],
        { duration: ms, easing: ease, fill: "forwards" },
      );
      fade.onfinish = releaseLeaving;
    }
    // The arriving view is whole from the first frame; only its title
    // rises into place, a small movement at the top that says where you
    // landed. Never on the first showing: that is the page's own entrance.
    if (job) {
      const head = host.querySelector<HTMLElement>(".page-head");
      if (head && typeof head.animate === "function") {
        head.animate([{ opacity: 0, transform: "translateY(4px)" }, { opacity: 1, transform: "none" }], {
          duration: 260,
          easing: ease,
        });
      }
    }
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
  useLayoutEffect(() => {
    switchRef.current = switchShell;
  });
  useEffect(() => {
    const onHash = () => switchRef.current(parseHash());
    window.addEventListener("hashchange", onHash);
    return () => window.removeEventListener("hashchange", onHash);
  }, []);

  // Tab switches replace history: a click is not a navigation step.
  useEffect(() => {
    const h = hashFor(shell);
    // Leave a bare URL alone; "#/" only appears when the view needs saying.
    if (h === "#/" && window.location.hash === "") return;
    if (window.location.hash !== h) window.history.replaceState(null, "", h);
  }, [shell]);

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

  return (
    <ToastHost>
      <div className="min-h-screen md:flex">
        <Sidebar view={shell} setView={switchShell} />
        <div className="flex-1 min-w-0 min-h-screen flex flex-col">
          {stale && (
            <div role="status" className="strip">
              <Glyph name="alert" />
              <span>Can’t reach the engine, showing the last known state</span>
              <button
                onClick={retry}
                className="ml-auto flex-none font-medium text-ink underline underline-offset-4 decoration-line-2 hover:decoration-ink-3"
              >
                Retry
              </button>
            </div>
          )}
          {/* all four views stay mounted — a tab switch back never refetches
              or re-skeletons what is already on the client. Insights is the
              one store scan that waits for its first showing. */}
          <main ref={holdSkeletons} className="flex-1 min-h-0">
            <div ref={(el) => {
              hosts.current.usage = el;
            }} className={`view-host${shell === "usage" ? "" : " hidden"}`}>
              <UsageView range={range} setRange={setRange} />
            </div>
            <div ref={(el) => {
              hosts.current.insights = el;
            }} className={`view-host${shell === "insights" ? "" : " hidden"}`}>
              <InsightsView active={shell === "insights"} range={range} setRange={setRange} />
            </div>
            <div ref={(el) => {
              hosts.current.ops = el;
            }} className={`view-host${shell === "ops" ? "" : " hidden"}`}>
              <OpsView />
            </div>
            <div ref={(el) => {
              hosts.current.tower = el;
            }} className={`view-host${shell === "tower" ? "" : " hidden"}`}>
              <TowerView />
            </div>
          </main>
        </div>
        <TabBar view={shell} setView={switchShell} />
      </div>
    </ToastHost>
  );
}

/** Desktop: the sidebar. Mark, four numbered bays, and the stencil wordmark
 *  down the rail's foot. The active bay carries the lamp: the one amber dot
 *  of the panel's language, lit where you are standing. The lamp is one
 *  element that travels between the bays, so a switch carries it down the
 *  rail instead of putting one out and lighting another. */
function Sidebar({ view, setView }: { view: Shell; setView: (v: Shell) => void }) {
  const navRef = useRef<HTMLElement>(null);
  const [lamp, setLamp] = useState<{ y: number; h: number } | null>(null);
  const index = NAV_MAIN.findIndex(([id]) => id === view);

  const place = useCallback(() => {
    const row = navRef.current?.querySelectorAll<HTMLElement>(".nav-row")[index];
    // hidden (a phone width) the rows have no box: keep the last place
    if (!row || row.offsetHeight === 0) return;
    const y = row.offsetTop + 9; // the bar is inset 9px like the row's old ::before, centred
    const h = row.offsetHeight - 18;
    setLamp((prev) => (prev && prev.y === y && prev.h === h ? prev : { y, h }));
  }, [index]);

  // before the first paint, so the lamp is never seen at the wrong bay, and
  // again whenever the rows change size
  useLayoutEffect(place, [place]);
  useEffect(() => {
    const nav = navRef.current;
    if (!nav || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(place);
    ro.observe(nav);
    return () => ro.disconnect();
  }, [place]);

  return (
    <aside className="sidebar hidden md:flex" aria-label="Views">
      <div className="brand">
        <BrandMark />
        <span className="brand-name">Hangar</span>
      </div>
      <nav ref={navRef} className="side-nav" aria-label="Views">
        {lamp && (
          <span
            className="nav-lamp"
            aria-hidden
            style={{ transform: `translateY(${lamp.y}px)`, height: lamp.h }}
          />
        )}
        {NAV_MAIN.map(([id, icon, label], i) => {
          const on = view === id;
          return (
            <button key={id} className={`nav-row${on ? " on" : ""}`} aria-pressed={on} onClick={() => setView(id)}>
              <span className="nav-bay" aria-hidden>
                {String(i + 1).padStart(2, "0")}
              </span>
              <Glyph name={icon} />
              {label}
            </button>
          );
        })}
      </nav>
      <div className="rail-foot" aria-hidden>
        <span className="rail-tick" />
        <span className="rail-word">Hangar</span>
      </div>
    </aside>
  );
}

/** Phones: the dock along the bottom edge, four items and a quiet chevron
 *  column that hides it; a small button brings it back. The hidden choice
 *  persists across visits. The lamp over the active bay is one dot that
 *  slides between the items. */
function TabBar({ view, setView }: { view: Shell; setView: (v: Shell) => void }) {
  const navRef = useRef<HTMLElement>(null);
  const [lamp, setLamp] = useState<number | null>(null);
  const index = NAV_MAIN.findIndex(([id]) => id === view);

  const place = useCallback(() => {
    const item = navRef.current?.querySelectorAll<HTMLElement>(".dock-item")[index];
    if (!item || item.offsetWidth === 0) return;
    const x = item.offsetLeft + item.offsetWidth / 2 - 2;
    setLamp((prev) => (prev === x ? prev : x));
  }, [index]);

  const [hidden, setHidden] = useState(() => {
    try {
      return localStorage.getItem("hangar.dock") === "hidden";
    } catch {
      return false;
    }
  });
  // The dock unmounts while hidden and comes back as a NEW element, so every
  // placement effect must also key on `hidden`: a `place` whose identity did
  // not change never re-ran, the observer stayed on the dead node, and the
  // lamp was missing after a reload with the dock hidden, sat a bay off
  // after a hash change while hidden, and drifted on resize after any
  // hide/show (audit 2026-11-29). A hidden dock also drops its lamp state so
  // a stale position is never rendered on the way back.
  useEffect(() => {
    if (hidden) setLamp(null);
  }, [hidden]);
  useLayoutEffect(place, [place, hidden]);
  // `hidden` is a dependency on purpose: the dock unmounts while hidden and
  // comes back as a new element, and an observer left on the old one never
  // saw a resize again (the lamp then sat a few pixels off after a rotation)
  useEffect(() => {
    const nav = navRef.current;
    if (!nav || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(place);
    ro.observe(nav);
    return () => ro.disconnect();
  }, [place, hidden]);
  // collapsing animates the dock off-screen first; only then does it unmount.
  // Showing it again must also clear `closing`, or the dock remounts with the
  // closing transform still on it: off-screen, unclickable, for good.
  const [closing, setClosing] = useState(false);
  // Hide: the dock slides out on its CSS transition and unmounts when that
  // transition ENDS (a fixed timer killed it 30 ms early and left the corner
  // empty before the chip appeared); the timer stays only as a failsafe.
  const hide = () => {
    setClosing(true);
    const nav = navRef.current;
    const done = () => setHidden(true);
    if (!nav) {
      setTimeout(done, 230);
      return;
    }
    let finished = false;
    const finish = () => {
      if (finished) return;
      finished = true;
      done();
    };
    nav.addEventListener("transitionend", (e) => {
      if (e.target === nav && e.propertyName === "transform") finish();
    }, { once: true });
    setTimeout(finish, 320);
  };
  const show = () => {
    setClosing(false);
    setHidden(false);
  };
  useEffect(() => {
    try {
      localStorage.setItem("hangar.dock", hidden ? "hidden" : "shown");
    } catch {
      /* private mode: the choice just does not persist */
    }
  }, [hidden]);

  // Both entrances (the dock rising, the chip appearing) run through Web
  // Animations with an explicit cancel a moment after they should end. The
  // CSS keyframes with fill both that used to do this are the shape that
  // frozen at its first keyframe on some Android compositors (the dock
  // translated 110% down, the chip at opacity 0, both for good).
  useLayoutEffect(() => {
    const nav = navRef.current;
    if (!nav || reducedMotion() || !canAnimate(nav)) return;
    const a = nav.animate([{ transform: "translateY(110%)" }, { transform: "none" }], { duration: 380, easing: EASE_OUT });
    const failsafe = setTimeout(() => a.cancel(), 700);
    return () => {
      clearTimeout(failsafe);
      a.cancel();
    };
  }, [hidden]);
  const chipRef = useRef<HTMLButtonElement>(null);
  useLayoutEffect(() => {
    const chip = chipRef.current;
    if (!chip || reducedMotion() || !canAnimate(chip)) return;
    const a = chip.animate(
      [{ opacity: 0, transform: "translateY(24px) scale(0.9)" }, { opacity: 1, transform: "none" }],
      { duration: 220, easing: EASE_OUT },
    );
    const failsafe = setTimeout(() => a.cancel(), 500);
    return () => {
      clearTimeout(failsafe);
      a.cancel();
    };
  }, [hidden]);

  if (hidden) {
    return (
      <button
        ref={chipRef}
        onClick={show}
        aria-label="Show navigation"
        title="Show the navigation dock"
        className="dock-show md:hidden"
      >
        <span className="flex rotate-180">
          <Glyph name="chevrons" />
        </span>
      </button>
    );
  }
  return (
    <nav ref={navRef} className={`tabbar md:hidden${closing ? " closing" : ""}`} aria-label="Views" aria-hidden={closing}>
      {lamp != null && <span className="dock-lamp" aria-hidden style={{ transform: `translateX(${lamp}px)` }} />}
      {NAV_MAIN.map(([id, icon, label]) => {
        const on = view === id;
        return (
          <button
            key={id}
            onClick={() => setView(id)}
            aria-pressed={on}
            aria-label={label}
            className={`dock-item${on ? " on" : ""}`}
          >
            <Glyph name={icon} size={22} />
            <span>{label}</span>
          </button>
        );
      })}
      <button
        onClick={hide}
        aria-label="Hide navigation"
        title="Hide the navigation dock"
        className="dock-hide"
      >
        <Glyph name="chevron" />
      </button>
    </nav>
  );
}

/** The gates before the panel: connecting, offline, or outside the gateway. */
function Splash({ note, retry }: { note: string; retry?: () => void }) {
  return (
    <div className="min-h-dvh flex items-center justify-center px-6 py-10">
      <div className="flex flex-col items-center text-center gap-4">
        <div className="brand justify-center">
          <BrandMark size={24} />
          <span className="brand-name">Hangar</span>
        </div>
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

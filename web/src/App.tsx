import { useCallback, useEffect, useRef, useState } from "react";
import { api, broadcastAuth, subscribeAuthSignal } from "./api/client";
import type { AuthStatus } from "./api/types";
import { ToastHost } from "./components/Toast";
import { BrandMark, Glyph, type IconName } from "./components/ui";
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

export default function App() {
  const [gate, setGate] = useState<Gate>("loading");
  const [stale, setStale] = useState(false);
  const initial = parseHash();
  const [shell, setShell] = useState<Shell>(initial);
  // One range for the two analytics views: Usage and Insights read the same
  // window, so switching between them never changes the story under it.
  const [range, setRange] = useState<RangeId>("30d");

  // A tab switch starts the new view at the top: all four views stay
  // mounted, so without this the old view's scroll offset carries over.
  useEffect(() => {
    window.scrollTo({ top: 0, behavior: "instant" });
  }, [shell]);

  // The incoming view rises in and its sections cascade after it, top to
  // bottom — every tab switch moves, not just the first load. Views stay
  // mounted, so this animates the host the shell just revealed. The first
  // mount already has the sections' own stagger; skip it there.
  const firstShell = useRef(true);
  useEffect(() => {
    if (firstShell.current) {
      firstShell.current = false;
      return;
    }
    if (window.matchMedia("(prefers-reduced-motion: reduce)").matches) return;
    const el = document.querySelector<HTMLElement>(".view-host:not(.hidden)");
    if (!el || typeof el.animate !== "function") return;
    const ease = "cubic-bezier(0.22, 1, 0.36, 1)";
    el.animate([{ opacity: 0, transform: "translateY(12px)" }, { opacity: 1, transform: "none" }], {
      duration: 300,
      easing: ease,
    });
    // cascade only the sections already on screen — below-fold ones belong
    // to the scroll-driven reveal, and animating them here would snap them
    // back to hidden when the cascade hands back to the timeline
    let shown = 0;
    el.querySelectorAll<HTMLElement>(".card-in").forEach((sec) => {
      const r = sec.getBoundingClientRect();
      if (r.top >= window.innerHeight || r.height === 0) return;
      sec.animate(
        [{ opacity: 0, transform: "translateY(14px)" }, { opacity: 1, transform: "none" }],
        { duration: 360, delay: 60 + shown * 50, easing: ease },
      );
      shown += 1;
    });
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

  // Back/Forward must drive the UI, not just the address bar.
  useEffect(() => {
    const onHash = () => setShell(parseHash());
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
        <Sidebar view={shell} setView={setShell} />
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
          <main className="flex-1 min-h-0">
            <div className={`view-host${shell === "usage" ? "" : " hidden"}`}>
              <UsageView range={range} setRange={setRange} />
            </div>
            <div className={`view-host${shell === "insights" ? "" : " hidden"}`}>
              <InsightsView active={shell === "insights"} range={range} setRange={setRange} />
            </div>
            <div className={`view-host${shell === "ops" ? "" : " hidden"}`}>
              <OpsView />
            </div>
            <div className={`view-host${shell === "tower" ? "" : " hidden"}`}>
              <TowerView />
            </div>
          </main>
        </div>
        <TabBar view={shell} setView={setShell} />
      </div>
    </ToastHost>
  );
}

/** Desktop: the sidebar. Mark, four numbered bays, and the stencil wordmark
 *  down the rail's foot. The active bay carries the lamp: the one amber dot
 *  of the panel's language, lit where you are standing. */
function Sidebar({ view, setView }: { view: Shell; setView: (v: Shell) => void }) {
  return (
    <aside className="sidebar hidden md:flex" aria-label="Views">
      <div className="brand">
        <BrandMark />
        <span className="brand-name">Hangar</span>
      </div>
      <nav className="side-nav" aria-label="Views">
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
 *  persists across visits. */
function TabBar({ view, setView }: { view: Shell; setView: (v: Shell) => void }) {
  const [hidden, setHidden] = useState(() => {
    try {
      return localStorage.getItem("hangar.dock") === "hidden";
    } catch {
      return false;
    }
  });
  useEffect(() => {
    try {
      localStorage.setItem("hangar.dock", hidden ? "hidden" : "shown");
    } catch {
      /* private mode: the choice just does not persist */
    }
  }, [hidden]);
  if (hidden) {
    return (
      <button onClick={() => setHidden(false)} aria-label="Show navigation" title="Show the navigation dock" className="dock-show md:hidden">
        <span className="flex rotate-180">
          <Glyph name="chevrons" />
        </span>
      </button>
    );
  }
  return (
    <nav className="tabbar md:hidden" aria-label="Views">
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
        onClick={() => setHidden(true)}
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

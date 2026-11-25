import { useCallback, useEffect, useRef, useState } from "react";
import { api, broadcastAuth, subscribeAuthSignal } from "./api/client";
import type { AuthStatus } from "./api/types";
import { ToastHost } from "./components/Toast";
import { AppMark, Glyph, type IconName } from "./components/ui";
import { FROST24, FROST40 } from "./charts/theme";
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

/** Sidebar + tab bar share one vocabulary: id, icon, one word. Insights is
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
    return <Splash note="connecting" />;
  }
  if (gate === "offline") {
    return <Splash note="can’t reach the engine — check the service and retry" retry={retry} />;
  }
  if (gate === "firstrun") {
    return (
      <LoginView
        mode="set"
        onSuccess={onAuthed}
        note="first run — set the admin password to finish setup"
      />
    );
  }
  if (gate === "password") {
    return <LoginView onSuccess={onAuthed} note="this instance uses password auth — sign in to continue" />;
  }
  if (gate === "gateway") {
    return (
      <Splash
        note="not signed in through the gateway — open the panel via hangar.example.com"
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
            <div
              role="status"
              className="frostbar border-b border-sep px-4 md:px-8 py-2 text-footnote flex items-center gap-3"
              style={{ color: "var(--color-orange)", ...FROST24 }}
            >
              <Glyph name="alert" size={14} strokeWidth={2} />
              <span>can’t reach the engine — showing the last known state</span>
              <button onClick={retry} className="ml-auto text-accent font-medium">
                Retry
              </button>
            </div>
          )}
          {/* all four views stay mounted — a tab switch back never refetches
              or re-skeletons what is already on the client. Insights is the
              one store scan that waits for its first showing. */}
          <main className="flex-1 min-h-0">
            <div className={shell === "usage" ? "" : "hidden"}>
              <UsageView range={range} setRange={setRange} />
            </div>
            <div className={shell === "insights" ? "" : "hidden"}>
              <InsightsView active={shell === "insights"} range={range} setRange={setRange} />
            </div>
            <div className={shell === "ops" ? "" : "hidden"}>
              <OpsView />
            </div>
            <div className={shell === "tower" ? "" : "hidden"}>
              <TowerView />
            </div>
          </main>
        </div>
        <TabBar view={shell} setView={setShell} />
      </div>
    </ToastHost>
  );
}

/** Desktop: the frosted sidebar — Apple's News/Music pattern. Icon + label
 *  rows, hairline right edge, the active row takes the accent tint. */
function Sidebar({ view, setView }: { view: Shell; setView: (v: Shell) => void }) {
  return (
    <aside
      className="sidebar hidden md:flex sticky top-0 h-screen w-[232px] shrink-0 flex-col border-r border-sep px-3 pt-5 pb-4"
      aria-label="Views"
      style={FROST40}
    >
      <div className="flex items-center gap-2.5 px-2.5 mb-5">
        <AppMark size={26} />
        <span className="text-body font-semibold text-label">Hangar</span>
      </div>
      <nav className="flex flex-col gap-1" aria-label="Views">
        {NAV_MAIN.map(([id, icon, label]) => {
          const on = view === id;
          return (
            <button
              key={id}
              className={`nav-row${on ? " on" : ""}`}
              aria-pressed={on}
              onClick={() => setView(id)}
            >
              <Glyph name={icon} size={19} strokeWidth={on ? 2.1 : 1.8} />
              {label}
            </button>
          );
        })}
      </nav>
    </aside>
  );
}

/** Phones: a floating frosted dock — icon + 10px label, inset from the
 *  screen edges, with a quiet chevron column that hides it; a small round
 *  chip brings it back. The hidden choice persists across visits. */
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
      <button
        onClick={() => setHidden(false)}
        aria-label="Show navigation"
        className="tabbar md:hidden fixed z-40 flex items-center justify-center rounded-full border border-sep"
        style={{
          width: 42,
          height: 42,
          right: "calc(14px + env(safe-area-inset-right, 0px))",
          bottom: "calc(14px + env(safe-area-inset-bottom, 0px))",
          boxShadow: "0 6px 24px rgb(0 0 0 / 0.45)",
          ...FROST24,
        }}
      >
        <span className="flex" style={{ transform: "rotate(180deg)" }}>
          <Glyph name="chevron" size={18} strokeWidth={2.2} />
        </span>
      </button>
    );
  }
  return (
    <nav
      className="tabbar md:hidden fixed z-40 flex items-stretch rounded-[26px] border border-sep"
      style={{
        left: "calc(12px + env(safe-area-inset-left, 0px))",
        right: "calc(12px + env(safe-area-inset-right, 0px))",
        bottom: "calc(10px + env(safe-area-inset-bottom, 0px))",
        boxShadow: "0 10px 34px rgb(0 0 0 / 0.5)",
        ...FROST24,
      }}
      aria-label="Views"
    >
      {NAV_MAIN.map(([id, icon, label]) => {
        const on = view === id;
        return (
          <button
            key={id}
            onClick={() => setView(id)}
            aria-pressed={on}
            aria-label={label}
            className="flex-1 min-h-[52px] flex flex-col items-center justify-center gap-[3px]"
            style={{ color: on ? "var(--color-accent)" : "var(--color-label2)" }}
          >
            <Glyph name={icon} size={22} strokeWidth={on ? 2.1 : 1.7} />
            <span className="text-[10px] font-medium leading-none">{label.toLowerCase()}</span>
          </button>
        );
      })}
      <button
        onClick={() => setHidden(true)}
        aria-label="Hide navigation"
        title="Hide the navigation dock"
        className="flex-none w-9 flex items-center justify-center border-l border-sep"
        style={{ color: "var(--color-label2)" }}
      >
        <Glyph name="chevron" size={15} strokeWidth={2} />
      </button>
    </nav>
  );
}

function Splash({ note, retry }: { note: string; retry?: () => void }) {
  return (
    <div className="min-h-dvh flex items-center justify-center px-6 py-10">
      <div className="text-center">
        <div className="flex items-center justify-center gap-2.5 mb-4">
          <AppMark size={30} />
          <span className="text-body font-semibold text-label">Hangar</span>
        </div>
        <p className="text-footnote text-label2 mb-4 max-w-[300px]">{note}</p>
        {retry && (
          <button onClick={retry} className="text-footnote font-medium text-accent">
            Retry
          </button>
        )}
      </div>
    </div>
  );
}

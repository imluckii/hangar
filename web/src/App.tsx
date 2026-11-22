import { useCallback, useEffect, useRef, useState } from "react";
import { api, broadcastAuth, subscribeAuthSignal } from "./api/client";
import type { AuthStatus } from "./api/types";
import { ToastHost } from "./components/Toast";
import { Glyph, type IconName } from "./components/ui";
import LoginView from "./views/Login";
import UsageView from "./views/UsageView";
import OpsView from "./views/OpsView";
import TowerView from "./views/TowerView";

/**
 * The shell's gate. `offline` is only ever a starting state: once the engine
 * has answered, a failed re-check keeps the last good gate and shows a stale
 * strip instead of wiping a healthy panel.
 */
type Gate = "loading" | "ok" | "gateway" | "firstrun" | "password" | "offline";

type Shell = "usage" | "ops" | "tower";

/** The working views, in rail order. */
const NAV_MAIN: [Shell, IconName, string][] = [
  ["usage", "activity", "usage"],
  ["ops", "sliders", "settings"],
];
/** Live is the passive feed — it sits at the bottom of the rail, quieter. */
const NAV_LIVE: [Shell, IconName, string] = ["tower", "tower", "live"];

/**
 * `#/` is Usage; `#/live` and `#/settings` are the other two views.
 * The old hashes (#/ops, #/tower, #/usage/<tab>) land on their nearest view.
 */
function parseHash(): Shell {
  const head = window.location.hash.replace(/^#\/?/, "").split("/")[0];
  if (head === "ops" || head === "settings") return "ops";
  if (head === "tower" || head === "live") return "tower";
  return "usage";
}

function hashFor(shell: Shell): string {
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
      window.removeEventListener("visibilitychange", onVisible);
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
      <div className="min-h-screen flex flex-col md:flex-row">
        <Rail view={shell} setView={setShell} />
        <div className="flex-1 min-w-0 min-h-screen flex flex-col">
          <MobileBar />
          {stale && (
            <div
              role="status"
              className="border-b px-4 md:px-7 py-1.5 text-caption flex items-center gap-3"
              style={{ borderColor: "rgb(229 184 103 / 0.4)", background: "rgb(229 184 103 / 0.08)", color: "var(--color-warn)" }}
            >
              <span>can’t reach the engine — showing the last known state</span>
              <button onClick={retry} className="underline underline-offset-2">
                retry
              </button>
            </div>
          )}
          <main className="flex-1 min-h-0">
            {shell === "usage" ? (
              <UsageView />
            ) : shell === "ops" ? (
              <OpsView />
            ) : (
              <TowerView />
            )}
          </main>
        </div>
        <MobileTabs view={shell} setView={setShell} />
      </div>
    </ToastHost>
  );
}

/** Desktop: the portal's side rail — slim, hairline-edged, lowercase words. */
function Rail({ view, setView }: { view: Shell; setView: (v: Shell) => void }) {
  return (
    <aside
      className="hidden md:flex sticky top-0 h-screen w-[72px] shrink-0 flex-col items-center border-r border-line pt-4"
      aria-label="Views"
    >
      <div className="flex flex-col items-center gap-1.5 mb-6">
        <span className="beacon" aria-hidden />
        <span className="font-mono text-[10px] text-mid leading-none">hangar</span>
      </div>
      <nav className="flex flex-col gap-1.5" aria-label="Views">
        {NAV_MAIN.map(([id, icon, label]) => (
          <button key={id} className="rail-btn" aria-pressed={view === id} onClick={() => setView(id)} title={label}>
            <Glyph name={icon} size={17} />
            <span className="rl">{label}</span>
          </button>
        ))}
      </nav>
      {/* live — the passive feed, parked at the rail's foot */}
      <div className="mt-auto mb-4">
        <button className="rail-btn rail-live" aria-pressed={view === "tower"} onClick={() => setView("tower")} title="live">
          <Glyph name="tower" size={15} />
          <span className="rl">live</span>
        </button>
      </div>
    </aside>
  );
}

/** Phones: a slim brand bar; the views sit under the bottom tab bar. */
function MobileBar() {
  return (
    <header className="md:hidden sticky top-0 z-40 bg-bg0/85 backdrop-blur border-b border-line">
      <div className="h-12 px-4 flex items-center gap-2.5">
        <span className="beacon" aria-hidden />
        <span className="font-medium text-body">hangar</span>
      </div>
    </header>
  );
}

function MobileTabs({ view, setView }: { view: Shell; setView: (v: Shell) => void }) {
  const items: [Shell, IconName, string, boolean][] = [
    ...NAV_MAIN.map((n) => [n[0], n[1], n[2], false] as [Shell, IconName, string, boolean]),
    [NAV_LIVE[0], NAV_LIVE[1], NAV_LIVE[2], true], // live: last, quieter
  ];
  return (
    <nav
      className="md:hidden fixed bottom-0 inset-x-0 z-40 bg-bg0/90 backdrop-blur border-t border-line flex"
      aria-label="Views"
    >
      {items.map(([id, icon, label, quiet]) => (
        <button
          key={id}
          onClick={() => setView(id)}
          aria-pressed={view === id}
          className="flex-1 min-h-[56px] flex flex-col items-center justify-center gap-1 transition-colors"
          style={{ color: view === id ? "var(--color-hi)" : quiet ? "var(--color-low)" : "var(--color-mid)" }}
        >
          <Glyph name={icon} size={quiet ? 15 : 17} />
          <span className={`font-mono leading-none ${quiet ? "text-[10px]" : "text-tiny"}`}>{label}</span>
        </button>
      ))}
    </nav>
  );
}

function Splash({ note, retry }: { note: string; retry?: () => void }) {
  return (
    <div className="min-h-screen flex items-center justify-center px-6">
      <div className="text-center">
        <div className="flex items-center justify-center gap-2.5 mb-3">
          <span className="beacon" aria-hidden />
          <span className="font-medium text-body">hangar</span>
        </div>
        <p className="text-caption text-mid mb-3">{note}</p>
        {retry && (
          <button onClick={retry} className="text-caption underline underline-offset-2" style={{ color: "var(--color-ok)" }}>
            retry
          </button>
        )}
      </div>
    </div>
  );
}

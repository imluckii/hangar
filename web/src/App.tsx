import { useCallback, useEffect, useRef, useState } from "react";
import { api, broadcastAuth, subscribeAuthSignal } from "./api/client";
import type { AuthStatus } from "./api/types";
import { ToastHost } from "./components/Toast";
import LoginView from "./views/Login";
import UsageView from "./views/UsageView";
import OpsView from "./views/OpsView";
import TowerView from "./views/TowerView";
import type { ViewId } from "./lib/ranges";

/**
 * The shell's gate. `offline` is only ever a starting state: once the engine
 * has answered, a failed re-check keeps the last good gate and shows a stale
 * strip instead of wiping a healthy panel.
 */
type Gate = "loading" | "ok" | "gateway" | "firstrun" | "password" | "offline";

type Shell = "usage" | "ops" | "tower";

const VIEWS: ViewId[] = ["current", "daily", "weekly", "monthly", "custom"];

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

/** `#/ops`, `#/tower`, `#/usage/daily`; anything unknown is Usage. */
function parseHash(): { shell: Shell; view: ViewId } {
  const raw = window.location.hash.replace(/^#\/?/, "");
  const [head, sub] = raw.split("/");
  if (head === "ops") return { shell: "ops", view: "current" };
  if (head === "tower") return { shell: "tower", view: "current" };
  if (head === "usage" && sub && (VIEWS as string[]).includes(sub)) {
    return { shell: "usage", view: sub as ViewId };
  }
  return { shell: "usage", view: "current" };
}

function hashFor(shell: Shell, view: ViewId): string {
  if (shell !== "usage") return `#/${shell}`;
  return view === "current" ? "#/" : `#/usage/${view}`;
}

/** Two auth probes in a quarter second (parallel 401s, focus + stream
 *  errors) are one probe. */
const AUTH_RECHECK_MS = 250;

export default function App() {
  const [gate, setGate] = useState<Gate>("loading");
  const [stale, setStale] = useState(false);
  const initial = parseHash();
  const [shell, setShell] = useState<Shell>(initial.shell);
  const [view, setView] = useState<ViewId>(initial.view);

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
    const onHash = () => {
      const p = parseHash();
      setShell(p.shell);
      setView(p.view);
    };
    window.addEventListener("hashchange", onHash);
    return () => window.removeEventListener("hashchange", onHash);
  }, []);

  // Tab switches replace history: a click is not a navigation step.
  useEffect(() => {
    const h = hashFor(shell, view);
    // Leave a bare URL alone; "#/" only appears when the view needs saying.
    if (h === "#/" && window.location.hash === "") return;
    if (window.location.hash !== h) window.history.replaceState(null, "", h);
  }, [shell, view]);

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
    return <Splash note="Connecting" />;
  }
  if (gate === "offline") {
    return <Splash note="Can’t reach the engine — check the service and retry" retry={retry} />;
  }
  if (gate === "firstrun") {
    return (
      <LoginView
        mode="set"
        onSuccess={onAuthed}
        note="First run — set the admin password to finish setup"
      />
    );
  }
  if (gate === "password") {
    return <LoginView onSuccess={onAuthed} note="This instance uses password auth — sign in to continue" />;
  }
  if (gate === "gateway") {
    return (
      <Splash
        note="Not signed in through the gateway — open the panel via hangar.example.com"
        retry={retry}
      />
    );
  }

  return (
    <ToastHost>
      <div className="min-h-screen flex flex-col">
        <TopBar view={shell} setView={setShell} />
        {stale && (
          <div
            role="status"
            className="border-b px-4 md:px-7 py-1.5 text-caption flex items-center gap-3"
            style={{ borderColor: "rgb(229 184 103 / 0.4)", background: "rgb(229 184 103 / 0.08)", color: "var(--color-warn)" }}
          >
            <span>Can’t reach the engine — showing the last known state</span>
            <button onClick={retry} className="underline underline-offset-2">
              Retry
            </button>
          </div>
        )}
        <main className="flex-1 min-h-0">
          {shell === "usage" ? (
            <UsageView view={view} setView={setView} />
          ) : shell === "ops" ? (
            <OpsView />
          ) : (
            <TowerView />
          )}
        </main>
        <MobileTabs view={shell} setView={setShell} />
      </div>
    </ToastHost>
  );
}

function TopBar({ view, setView }: { view: Shell; setView: (v: Shell) => void }) {
  return (
    <header className="sticky top-0 z-40 bg-bg0/85 backdrop-blur border-b border-line">
      <div className="max-w-[1400px] mx-auto px-4 md:px-7 h-14 flex items-center gap-6">
        <span className="flex items-center gap-2.5">
          <span className="beacon" aria-hidden />
          <span className="font-semibold text-body tracking-tight">Hangar</span>
        </span>
        <nav className="seg ml-auto hidden md:inline-flex" aria-label="Views">
          {(
            [
              ["usage", "Usage"],
              ["ops", "Manage"],
              ["tower", "Live"],
            ] as [Shell, string][]
          ).map(([id, label]) => (
            <button key={id} aria-pressed={view === id} onClick={() => setView(id)}>
              {label}
            </button>
          ))}
        </nav>
      </div>
    </header>
  );
}

function MobileTabs({ view, setView }: { view: Shell; setView: (v: Shell) => void }) {
  return (
    <nav
      className="md:hidden fixed bottom-0 inset-x-0 z-40 bg-bg0/90 backdrop-blur border-t border-line flex"
      aria-label="Views"
    >
      {(
        [
          ["usage", "Usage"],
          ["ops", "Manage"],
          ["tower", "Live"],
        ] as [Shell, string][]
      ).map(([id, label]) => (
        <button
          key={id}
          onClick={() => setView(id)}
          aria-pressed={view === id}
          className="flex-1 py-3 text-caption font-medium transition-colors duration-150"
          style={{ color: view === id ? "var(--color-hi)" : "var(--color-low)" }}
        >
          {label}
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
          <span className="font-semibold text-body">Hangar</span>
        </div>
        <p className="text-caption text-mid mb-3">{note}</p>
        {retry && (
          <button onClick={retry} className="text-caption underline underline-offset-2" style={{ color: "var(--color-ok)" }}>
            Retry
          </button>
        )}
      </div>
    </div>
  );
}

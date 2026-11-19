import { useEffect, useState } from "react";
import { api } from "./api/client";
import { ToastHost } from "./components/Toast";
import LoginView from "./views/Login";
import UsageView from "./views/UsageView";
import OpsView from "./views/OpsView";
import TowerView from "./views/TowerView";
import type { ViewId } from "./lib/ranges";

export default function App() {
  const [status, setStatus] = useState<"loading" | "ok" | "password" | "gateway">("loading");
  const [view, setView] = useState<ViewId>("current");
  const [tower, setTower] = useState<Shell>(() => {
    const h = window.location.hash.replace("#/", "");
    return h === "ops" || h === "tower" ? (h as Shell) : "usage";
  });

  const check = () =>
    api
      .authStatus()
      .then((s) => setStatus(s.authed || s.auth_mode === "gateway" ? "ok" : s.password_set ? "password" : "gateway"))
      .catch(() => setStatus("gateway"));

  useEffect(() => {
    check();
    const onUnauthed = () => check();
    window.addEventListener("hangar:unauthed", onUnauthed);
    return () => window.removeEventListener("hangar:unauthed", onUnauthed);
  }, []);

  useEffect(() => {
    window.location.hash = tower === "usage" ? "" : `/${tower}`;
  }, [tower]);

  if (status === "loading") {
    return <Splash note="Connecting" />;
  }
  if (status === "password") {
    return (
      <LoginView
        onSuccess={() => setStatus("ok")}
        note="This instance uses password auth — sign in to continue"
      />
    );
  }
  if (status === "gateway") {
    return (
      <Splash
        note="Not signed in through the gateway — open the panel via hangar.example.com"
        retry={check}
      />
    );
  }

  return (
    <ToastHost>
      <div className="min-h-screen flex flex-col">
        <TopBar view={tower} setView={setTower} />
        <main className="flex-1 min-h-0">
          {tower === "usage" ? (
            <UsageView view={view} setView={setView} />
          ) : tower === "ops" ? (
            <OpsView />
          ) : (
            <TowerView />
          )}
        </main>
        <MobileTabs view={tower} setView={setTower} />
      </div>
    </ToastHost>
  );
}

type Shell = "usage" | "ops" | "tower";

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

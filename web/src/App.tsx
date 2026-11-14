import { Component, useEffect, useState, type ReactNode } from "react";
import {
  BrowserRouter,
  Link,
  Navigate,
  Route,
  Routes,
  useLocation,
} from "react-router-dom";
import { api, onUnauthed } from "./api/client";
import { ToastProvider } from "./components/Toast";
import { Shell } from "./components/Shell";
import LoginPage from "./pages/Login";
import DashboardPage from "./pages/Dashboard";
import AccountsPage from "./pages/Accounts";
import UsagePage from "./pages/Usage";
import LiveFeedPage from "./pages/LiveFeed";
import RoutingPage from "./pages/Routing";
import ModelsPage from "./pages/Models";
import KeysPage from "./pages/Keys";
import EnvironmentsPage from "./pages/Environments";
import SettingsPage from "./pages/Settings";
import { Mark } from "./components/Mark";
import { PageError } from "./components/Page";

class PanelBoundary extends Component<
  { children: ReactNode },
  { failed: boolean }
> {
  state = { failed: false };
  static getDerivedStateFromError() {
    return { failed: true };
  }
  componentDidCatch(error: Error) {
    console.error("Panel render failed", error);
  }
  render() {
    return this.state.failed ? (
      <div className="page-width p-4 md:p-5">
        <PageError
          title="The panel couldn’t load"
          message="Reload the panel to try again, then check the connection if it keeps happening."
          onRetry={() => window.location.reload()}
        />
      </div>
    ) : (
      this.props.children
    );
  }
}

function ScrollReset() {
  const { pathname } = useLocation();
  useEffect(() => {
    window.scrollTo(0, 0);
    document.querySelector(".app-scroll")?.scrollTo(0, 0);
  }, [pathname]);
  return null;
}

type Boot = "loading" | "ready";

function AnimatedRoutes() {
  const location = useLocation();
  const [boot, setBoot] = useState<Boot>("loading");
  const [authed, setAuthed] = useState(false);
  const [passwordSet, setPasswordSet] = useState(true);
  const [authMode, setAuthMode] = useState<"password" | "gateway">("password");
  const [version, setVersion] = useState("");
  const [bootError, setBootError] = useState(false);
  const [attempt, setAttempt] = useState(0);

  // The panel's first call: are we set up, and do we already hold a session?
  useEffect(() => {
    let alive = true;
    api.auth
      .status()
      .then((s) => {
        if (!alive) return;
        setAuthed(s.authed);
        setPasswordSet(s.passwordSet);
        setAuthMode(s.authMode);
        setVersion(s.version);
        setBoot("ready");
      })
      .catch(() => {
        if (alive) {
          setBootError(true);
          setBoot("ready");
        }
      });
    return () => {
      alive = false;
    };
  }, [attempt]);

  // Any later 401 (session expiry) drops back to the login screen. In
  // gateway mode that screen shows the "handled by the gateway" notice —
  // the public URL fronts the auth-gateway, which intercepts before us.
  useEffect(() => onUnauthed(() => setAuthed(false)), []);

  if (boot === "loading") {
    return (
      <div className="flex min-h-dvh items-center justify-center">
        <Mark size={34} />
      </div>
    );
  }

  if (bootError)
    return (
      <div className="page-width p-4 md:p-5">
        <PageError
          title="Connect to Hangar"
          message="Couldn’t reach the panel; check the connection and try again."
          onRetry={() => {
            setBootError(false);
            setBoot("loading");
            setAttempt((n) => n + 1);
          }}
        />
      </div>
    );

  return (
    <>
      <ScrollReset />
      <Routes location={location}>
        <Route
          path="/login"
          element={
            authed ? (
              <Navigate
                to={
                  typeof location.state?.from === "string" &&
                  location.state.from.startsWith("/") &&
                  !location.state.from.startsWith("//") &&
                  location.state.from !== "/login"
                    ? location.state.from
                    : "/"
                }
                replace
              />
            ) : (
              <LoginPage
                bootstrap={!passwordSet}
                gateway={authMode === "gateway"}
                onLogin={() => setAuthed(true)}
              />
            )
          }
        />
        <Route
          element={
            authed ? (
              <Shell
                version={version}
                gatewayMode={authMode === "gateway"}
                onSignOut={() => setAuthed(false)}
              />
            ) : (
              <Navigate
                to="/login"
                replace
                state={{ from: location.pathname }}
              />
            )
          }
        >
          <Route index element={<DashboardPage />} />
          <Route path="/accounts" element={<AccountsPage />} />
          <Route path="/usage" element={<UsagePage />} />
          <Route path="/feed" element={<LiveFeedPage />} />
          <Route path="/routing" element={<RoutingPage />} />
          {/* /catalog, not /models: the engine answers GET /models with the
              codex CLI's model listing (wire compat), so the SPA route can
              never own that path. */}
          <Route path="/catalog" element={<ModelsPage />} />
          <Route path="/keys" element={<KeysPage />} />
          <Route path="/environments" element={<EnvironmentsPage />} />
          <Route path="/settings" element={<SettingsPage />} />
          <Route
            path="*"
            element={
              <main>
                <h1 className="text-title font-medium">Page not found</h1>
                <p className="mt-3 text-small text-mid">
                  Check the address or open Dashboard.
                </p>
                <Link
                  to="/"
                  className="quiet-link mt-3 inline-flex min-h-11 items-center"
                >
                  Open Dashboard
                </Link>
              </main>
            }
          />
        </Route>
      </Routes>
    </>
  );
}

export default function App() {
  return (
    <BrowserRouter>
      <PanelBoundary>
        <ToastProvider>
          <AnimatedRoutes />
        </ToastProvider>
      </PanelBoundary>
    </BrowserRouter>
  );
}

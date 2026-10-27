import { useEffect, useState } from "react";
import {
 AnimatePresence,
  MotionConfig,
} from "framer-motion";
import {
  BrowserRouter,
  Navigate,
  Route,
  Routes,
  useLocation,
} from "react-router-dom";
import { api } from "./api/client";
import { ToastProvider } from "./components/Toast";
import { Shell } from "./components/Shell";
import LoginPage from "./pages/Login";
import DashboardPage from "./pages/Dashboard";
import AccountsPage from "./pages/Accounts";
import UsagePage from "./pages/Usage";
import LiveFeedPage from "./pages/LiveFeed";
import RoutingPage from "./pages/Routing";
import KeysPage from "./pages/Keys";
import SettingsPage from "./pages/Settings";

function ScrollReset() {
  const { pathname } = useLocation();
  useEffect(() => {
    window.scrollTo(0, 0);
  }, [pathname]);
  return null;
}

function AnimatedRoutes() {
  const location = useLocation();
  const [authed, setAuthed] = useState(() => api.auth.isAuthed());

  return (
    <>
      <ScrollReset />
      <AnimatePresence mode="wait" initial={false}>
        <Routes location={location} key={location.pathname}>
          <Route
            path="/login"
            element={
              authed ? (
                <Navigate to="/" replace />
              ) : (
                <LoginPage onLogin={() => setAuthed(true)} />
              )
            }
          />
          <Route
            element={
              authed ? (
                <Shell />
              ) : (
                <Navigate to="/login" replace state={{ from: location.pathname }} />
              )
            }
          >
            <Route index element={<DashboardPage />} />
            <Route path="/accounts" element={<AccountsPage />} />
            <Route path="/usage" element={<UsagePage />} />
            <Route path="/feed" element={<LiveFeedPage />} />
            <Route path="/routing" element={<RoutingPage />} />
            <Route path="/keys" element={<KeysPage />} />
            <Route path="/settings" element={<SettingsPage />} />
            <Route path="*" element={<Navigate to="/" replace />} />
          </Route>
        </Routes>
      </AnimatePresence>
    </>
  );
}

export default function App() {
  return (
    <MotionConfig reducedMotion="user">
      <BrowserRouter>
        <ToastProvider>
          <AnimatedRoutes />
        </ToastProvider>
      </BrowserRouter>
    </MotionConfig>
  );
}

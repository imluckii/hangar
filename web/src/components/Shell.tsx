import { useState, type ComponentType } from "react";
import { useNavigate } from "react-router-dom";
import {
  Activity,
  BarChart3,
  ChevronRight,
  KeyRound,
  LayoutDashboard,
  LogOut,
  Menu,
  Plane,
  Route,
  Server,
  Settings2,
  ShieldCheck,
  X,
} from "lucide-react";
import { NavLink, Outlet, useLocation } from "react-router-dom";
import type { LucideProps } from "lucide-react";
import { Mark } from "./Mark";
import { PoolPill } from "./PoolPill";
import { IconButton } from "./Button";
import { api } from "../api/client";
import { cn } from "../lib/cn";

interface NavItem {
  to: string;
  label: string;
  icon: ComponentType<LucideProps>;
  end?: boolean;
}

const NAV: Array<{ group: string; items: NavItem[] }> = [
  {
    group: "Monitor",
    items: [
      { to: "/", label: "Dashboard", icon: LayoutDashboard, end: true },
      { to: "/feed", label: "Live feed", icon: Activity },
    ],
  },
  {
    group: "Fleet",
    items: [
      { to: "/accounts", label: "Accounts", icon: Plane },
      { to: "/environments", label: "Environments", icon: Server },
      { to: "/usage", label: "Usage", icon: BarChart3 },
    ],
  },
  {
    group: "Control",
    items: [
      { to: "/routing", label: "Routing", icon: Route },
      { to: "/keys", label: "API keys", icon: KeyRound },
      { to: "/settings", label: "Settings", icon: Settings2 },
    ],
  },
];

/** The four primary surfaces ride the bottom tab bar; the rest live in More. */
const TABS: NavItem[] = [
  { to: "/", label: "Home", icon: LayoutDashboard, end: true },
  { to: "/accounts", label: "Accounts", icon: Plane },
  { to: "/feed", label: "Feed", icon: Activity },
  { to: "/usage", label: "Usage", icon: BarChart3 },
];

const MORE_ITEMS = NAV[2].items;
const MORE_PATHS = MORE_ITEMS.map((i) => i.to);

function BottomTabs({ onMore, moreActive }: { onMore: () => void; moreActive: boolean }) {
  return (
    <nav
      aria-label="Primary"
      className="fixed inset-x-0 bottom-0 z-40 border-t border-line bg-bg0/90 backdrop-blur-md lg:hidden"
      style={{ paddingBottom: "env(safe-area-inset-bottom)" }}
    >
      <div className="mx-auto grid max-w-md grid-cols-5">
        {TABS.map((item) => (
          <NavLink
            key={item.to}
            to={item.to}
            end={item.end}
            className="hit relative flex h-14 min-w-0 flex-col items-center justify-center gap-1 rounded-lg px-1 active:opacity-70"
          >
            {({ isActive }) => (
              <>
                {isActive && (
                  <span className="absolute inset-x-2 inset-y-1.5 rounded-lg bg-bg2" />
                )}
                <item.icon
                  size={20}
                  strokeWidth={1.75}
                  className={cn(
                    "relative transition-colors duration-150",
                    isActive ? "text-accent" : "text-mid",
                  )}
                />
                <span
                  className={cn(
                    "relative text-micro leading-none transition-colors duration-150",
                    isActive ? "text-hi" : "text-mid",
                  )}
                >
                  {item.label}
                </span>
              </>
            )}
          </NavLink>
        ))}
        <button
          type="button"
          onClick={onMore}
          aria-label="More pages"
          aria-expanded={moreActive}
          className="hit relative flex h-14 min-w-0 cursor-pointer flex-col items-center justify-center gap-1 rounded-lg px-1 active:opacity-70"
        >
          {moreActive && (
            <span className="absolute inset-x-2 inset-y-1.5 rounded-lg bg-bg2" />
          )}
          {moreActive ? (
            <X size={20} strokeWidth={1.75} className="relative text-accent" />
          ) : (
            <Menu size={20} strokeWidth={1.75} className="relative text-mid" />
          )}
          <span
            className={cn(
              "relative text-micro leading-none",
              moreActive ? "text-hi" : "text-mid",
            )}
          >
            More
          </span>
        </button>
      </div>
    </nav>
  );
}

function MoreSheet({ open, onClose }: { open: boolean; onClose: () => void }) {
  if (!open) return null;
  return (
    <div className="fixed inset-0 z-50 lg:hidden">
      <div className="absolute inset-0 bg-black/55" onClick={onClose} aria-hidden />
      <div
        role="dialog"
        aria-modal="true"
        aria-label="More pages"
        className="absolute inset-x-0 bottom-0 rounded-t-2xl border-t border-line2 bg-bg1 shadow-[0_-16px_64px_rgba(0,0,0,0.6)]"
      >
        <div className="mx-auto mt-2.5 h-1 w-9 rounded-full bg-line2" aria-hidden />
        <div
          className="px-3 pt-3"
          style={{ paddingBottom: "max(0.5rem, env(safe-area-inset-bottom))" }}
        >
          {MORE_ITEMS.map((item) => (
            <NavLink
              key={item.to}
              to={item.to}
              onClick={onClose}
              className={({ isActive }) =>
                cn(
                  "flex h-12 items-center gap-3 rounded-lg px-3 text-body transition-colors duration-150 active:bg-bg3",
                  isActive ? "bg-bg2 text-hi" : "text-mid",
                )
              }
            >
              {({ isActive }) => (
                <>
                  <item.icon
                    size={17}
                    strokeWidth={1.75}
                    className={isActive ? "text-accent" : "text-mid"}
                  />
                  <span className="flex-1">{item.label}</span>
                  <ChevronRight size={15} className="text-low" />
                </>
              )}
            </NavLink>
          ))}
        </div>
      </div>
    </div>
  );
}

export function Shell({
  version,
  gatewayMode,
  onSignOut,
}: {
  version: string;
  /** Gateway-fronted mode: login is disabled, so no logout button exists. */
  gatewayMode: boolean;
  onSignOut: () => void;
}) {
  const navigate = useNavigate();
  const location = useLocation();
  const [moreOpen, setMoreOpen] = useState(false);
  const moreActive = MORE_PATHS.some((p) => location.pathname.startsWith(p));

  const signOut = async () => {
    try {
      await api.auth.logout();
    } finally {
      onSignOut();
      navigate("/login");
    }
  };

  return (
    <div className="min-h-dvh">
      {/* desktop sidebar */}
      <aside className="fixed inset-y-0 left-0 z-40 hidden w-52 flex-col border-r border-line bg-bg0 lg:flex">
        <div className="flex h-14 items-center gap-2.5 border-b border-line px-5">
          <Mark size={22} />
          <span className="text-lead font-semibold tracking-tight text-hi">Hangar</span>
        </div>

        <nav className="flex-1 overflow-y-auto px-3 py-5">
          {NAV.map((section) => (
            <div key={section.group} className="mb-6 last:mb-0">
              <p className="mb-1.5 px-2 text-fine text-low">{section.group}</p>
              <ul className="flex flex-col gap-0.5">
                {section.items.map((item) => (
                  <li key={item.to}>
                    <NavLink
                      to={item.to}
                      end={item.end}
                      className={({ isActive }) =>
                        cn(
                          "relative flex h-8 items-center gap-2.5 rounded-md px-2 text-small transition-colors duration-150",
                          isActive
                            ? "bg-bg2 text-hi"
                            : "text-mid hover:bg-bg2/60 hover:text-hi",
                        )
                      }
                    >
                      {({ isActive }) => (
                        <>
                          {isActive && (
                            <span className="absolute top-1.5 bottom-1.5 -left-3 w-[2px] rounded-full bg-accent" />
                          )}
                          <item.icon size={15} strokeWidth={1.75} />
                          {item.label}
                        </>
                      )}
                    </NavLink>
                  </li>
                ))}
              </ul>
            </div>
          ))}
        </nav>

        <div className="border-t border-line px-5 py-3.5">
          <p className="font-mono text-micro text-low">
            {version ? (version === "dev" ? "dev build" : `v${version}`) : "engine"}
          </p>
        </div>
      </aside>

      <div className="lg:pl-52">
        <header className="sticky top-0 z-30 flex h-14 items-center justify-between gap-3 border-b border-line bg-bg0/85 px-4 backdrop-blur sm:px-6 lg:px-10">
          {/* mobile: wordmark + pool pulse share the bar */}
          <div className="flex min-w-0 flex-1 items-center gap-3">
            <div className="flex shrink-0 items-center gap-2 lg:hidden">
              <Mark size={20} />
              <span className="text-body font-semibold tracking-tight text-hi">Hangar</span>
            </div>
            <PoolPill className="min-w-0" />
          </div>
          <div className="flex shrink-0 items-center gap-3 sm:gap-4">
            {gatewayMode && (
              <span
                title="Admin login is disabled — the auth-gateway fronts this panel (no logout button)"
                className="hidden items-center gap-1.5 rounded-full border border-accent/25 bg-accent/10 px-2.5 py-1 text-fine text-accent sm:inline-flex"
              >
                <ShieldCheck size={12} />
                login disabled — gateway-fronted
              </span>
            )}
            {!gatewayMode && (
              <IconButton label="Sign out" className="hit" onClick={() => void signOut()}>
                <LogOut size={15} />
              </IconButton>
            )}
          </div>
        </header>

        <main className="nav-clearance mx-auto w-full max-w-[1180px] px-4 pt-5 sm:px-6 sm:pt-8 lg:px-10 lg:pt-10">
          <Outlet />
        </main>
      </div>

      <BottomTabs onMore={() => setMoreOpen((v) => !v)} moreActive={moreActive} />
      <MoreSheet open={moreOpen} onClose={() => setMoreOpen(false)} />
    </div>
  );
}

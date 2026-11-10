import { useState } from "react";
import { NavLink, Outlet, useLocation, useNavigate } from "react-router-dom";
import {
  Activity,
  BarChart3,
  Ellipsis,
  LayoutDashboard,
  LogOut,
  Users,
} from "lucide-react";
import { Mark } from "./Mark";
import { PoolPill } from "./PoolPill";
import { IconButton } from "./Button";
import { Modal } from "./Modal";
import { api } from "../api/client";
import { useToast } from "./Toast";
import { cn } from "../lib/cn";
const groups = [
  [
    { to: "/", label: "Dashboard" },
    { to: "/feed", label: "Live feed" },
    { to: "/usage", label: "Usage" },
  ],
  [
    { to: "/accounts", label: "Accounts" },
    { to: "/catalog", label: "Models" },
    { to: "/routing", label: "Routing" },
  ],
  [
    { to: "/keys", label: "API keys" },
    { to: "/environments", label: "Environments" },
    { to: "/settings", label: "Settings" },
  ],
];
const tabs = [
  { to: "/", label: "Home", icon: LayoutDashboard },
  { to: "/accounts", label: "Accounts", icon: Users },
  { to: "/feed", label: "Feed", icon: Activity },
  { to: "/usage", label: "Usage", icon: BarChart3 },
];
const more = groups.flat().filter((i) => !tabs.some((t) => t.to === i.to));
export function Shell({
  version,
  gatewayMode,
  onSignOut,
}: {
  version: string;
  gatewayMode: boolean;
  onSignOut: () => void;
}) {
  const [moreOpen, setMoreOpen] = useState(false);
  const navigate = useNavigate();
  const location = useLocation();
  const toast = useToast();
  const signOut = async () => {
    try {
      await api.auth.logout();
      onSignOut();
      navigate("/login");
    } catch (e) {
      toast(
        e instanceof Error ? e.message : "Couldn’t sign out. Try again.",
        "err",
      );
    }
  };
  const moreActive = more.some((i) => i.to === location.pathname);
  const pathname = location.pathname;
  return (
    <div className="app-shell">
      <a
        href="#page-content"
        className="sr-only focus:not-sr-only focus:fixed focus:left-4 focus:top-4 focus:z-50 focus:bg-bg2 focus:p-3"
      >
        Skip to content
      </a>
      <aside className="fixed inset-y-0 left-0 hidden w-56 flex-col bg-bg0 px-5 lg:flex">
        <NavLink
          to="/"
          className="flex h-20 items-center gap-3 text-lead font-semibold"
        >
          <Mark size={24} />
          Hangar
        </NavLink>
        <nav aria-label="Pages" className="flex-1 pt-4">
          {groups.map((group, i) => (
            <div key={i} className="mb-6 flex flex-col gap-2">
              {group.map((item) => (
                <NavLink
                  key={item.to}
                  to={item.to}
                  end={item.to === "/"}
                  className={({ isActive }) =>
                    cn(
                      "flex min-h-11 items-center rounded-lg px-3 text-small",
                      isActive
                        ? "bg-bg2 text-hi font-medium"
                        : "text-mid hover:text-hi",
                    )
                  }
                >
                  {item.label}
                </NavLink>
              ))}
            </div>
          ))}
        </nav>
        <p className="py-5 text-caption text-low">
          {version === "dev" ? "Development build" : `Version ${version}`}
        </p>
      </aside>
      <div className="app-scroll lg:pl-56">
        <header className="flex h-20 items-center justify-between gap-3 px-4 sm:px-6">
          <div className="flex min-w-0 items-center gap-4">
            <NavLink
              to="/"
              className="flex min-h-11 shrink-0 items-center gap-2 text-body font-semibold lg:hidden"
            >
              <Mark size={22} />
              Hangar
            </NavLink>
            <PoolPill />
          </div>
          {!gatewayMode && (
            <IconButton label="Sign out" onClick={() => void signOut()}>
              <LogOut size={18} />
            </IconButton>
          )}
        </header>
        <div
          id="page-content"
          className="nav-clearance page-width px-4 pt-4 sm:px-6 lg:pt-6"
        >
          <Outlet />
        </div>
      </div>
      <nav
        aria-label="Primary"
        className="z-40 border-t border-line bg-bg0 lg:hidden"
        style={{ paddingBottom: "env(safe-area-inset-bottom)" }}
      >
        <div className="mx-auto grid max-w-lg grid-cols-5">
          {tabs.map((item) => {
            const active =
              item.to === "/" ? pathname === "/" : pathname.startsWith(item.to);
            return (
              <NavLink
                key={item.to}
                to={item.to}
                end={item.to === "/"}
                aria-label={item.label}
                aria-current={active ? "page" : undefined}
                className={cn(
                  "relative flex h-16 flex-col items-center justify-center gap-2 text-fine",
                  active ? "text-accent" : "text-mid",
                )}
              >
                <span
                  aria-hidden
                  className={cn(
                    "absolute top-0 h-0.5 w-8 rounded-full",
                    active ? "bg-accent" : "bg-transparent",
                  )}
                />
                <item.icon size={20} />
                <span
                  className={cn(
                    "max-w-full truncate max-[210px]:hidden",
                    active && "font-medium",
                  )}
                >
                  {item.label}
                </span>
              </NavLink>
            );
          })}
          <button
            type="button"
            aria-label="More pages"
            aria-expanded={moreOpen}
            aria-current={moreActive ? "page" : undefined}
            onClick={() => setMoreOpen(true)}
            className={cn(
              "relative flex h-16 cursor-pointer flex-col items-center justify-center gap-2 text-fine",
              moreActive ? "text-accent" : "text-mid",
            )}
          >
            <span
              aria-hidden
              className={cn(
                "absolute top-0 h-0.5 w-8 rounded-full",
                moreActive ? "bg-accent" : "bg-transparent",
              )}
            />
            <Ellipsis size={20} />
            <span className={cn("max-[210px]:hidden", moreActive && "font-medium")}>
              More
            </span>
          </button>
        </div>
      </nav>
      <Modal
        open={moreOpen}
        onClose={() => setMoreOpen(false)}
        title="More pages"
      >
        <nav className="flex flex-col gap-2">
          {more.map((i) => (
            <NavLink
              key={i.to}
              to={i.to}
              onClick={() => setMoreOpen(false)}
              className="flex min-h-12 items-center rounded-lg bg-bg2 px-4 text-body"
            >
              {i.label}
            </NavLink>
          ))}
        </nav>
      </Modal>
    </div>
  );
}

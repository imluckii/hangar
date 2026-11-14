import { useState } from "react";
import { NavLink, Outlet, useLocation, useNavigate } from "react-router-dom";
import {
  Activity,
  BarChart3,
  Ellipsis,
  Gauge,
  LogOut,
  Users,
  Boxes,
  Shuffle,
  KeyRound,
  MonitorSmartphone,
  Settings,
} from "lucide-react";
import { Mark } from "./Mark";
import { PoolPill } from "./PoolPill";
import { IconButton } from "./Button";
import { Modal } from "./Modal";
import { api } from "../api/client";
import { useToast } from "./Toast";
import { cn } from "../lib/cn";
const groups = [
  {
    label: "Observe",
    items: [
      { to: "/", label: "Dashboard", icon: Gauge },
      { to: "/feed", label: "Live feed", icon: Activity },
      { to: "/usage", label: "Usage", icon: BarChart3 },
    ],
  },
  {
    label: "Operate",
    items: [
      { to: "/accounts", label: "Accounts", icon: Users },
      { to: "/catalog", label: "Models", icon: Boxes },
      { to: "/routing", label: "Routing", icon: Shuffle },
    ],
  },
  {
    label: "Access",
    items: [
      { to: "/keys", label: "API keys", icon: KeyRound },
      { to: "/environments", label: "Environments", icon: MonitorSmartphone },
    ],
  },
];
const settings = { to: "/settings", label: "Settings", icon: Settings };
const tabs = [
  groups[0].items[0],
  groups[1].items[0],
  groups[0].items[1],
  groups[0].items[2],
];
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
  const { pathname } = useLocation();
  const toast = useToast();
  const activeIndex = tabs.findIndex((i) => i.to === pathname);
  const signOut = async () => {
    try {
      await api.auth.logout();
      onSignOut();
      navigate("/login");
    } catch (e) {
      toast(
        e instanceof Error ? e.message : "Couldn’t sign out; try again.",
        "err",
      );
    }
  };
  const railLink = (item: typeof settings) => (
    <NavLink
      key={item.to}
      to={item.to}
      end={item.to === "/"}
      viewTransition
      aria-label={item.label}
      className="rail-item"
    >
      <item.icon size={20} strokeWidth={1.6} />
      <span className="rail-tip" aria-hidden>
        {item.label}
      </span>
    </NavLink>
  );
  return (
    <div className="app-shell">
      <a
        href="#page-content"
        className="sr-only focus:not-sr-only focus:fixed focus:left-4 focus:top-4 focus:z-50 focus:bg-bg2 focus:p-3"
      >
        Skip to content
      </a>
      <aside className="rail hidden flex-col items-center py-4 lg:flex">
        <NavLink
          to="/"
          aria-label="Hangar dashboard"
          title={`Hangar ${version}`}
          className="rail-item mb-6"
        >
          <Mark size={28} />
        </NavLink>
        <nav aria-label="Pages" className="flex min-h-0 flex-1 flex-col gap-4">
          {groups.map((group) => (
            <div
              key={group.label}
              aria-label={group.label}
              className="flex flex-col gap-2"
            >
              {group.items.map(railLink)}
            </div>
          ))}
        </nav>
        <div className="mt-4 flex flex-col items-center gap-2">
          <PoolPill compact />
          {railLink(settings)}
          {!gatewayMode && (
            <IconButton label="Sign out" onClick={() => void signOut()}>
              <LogOut size={18} />
            </IconButton>
          )}
        </div>
      </aside>
      <div className="app-scroll lg:pl-16">
        <header className="flex h-14 items-center justify-between gap-3 px-4 lg:hidden">
          <NavLink
            to="/"
            className="flex min-h-11 items-center gap-2 text-body font-semibold"
          >
            <Mark size={24} />
            Hangar
          </NavLink>
          <div className="flex min-w-0 items-center gap-2">
            <PoolPill />
            {!gatewayMode && (
              <IconButton label="Sign out" onClick={() => void signOut()}>
                <LogOut size={18} />
              </IconButton>
            )}
          </div>
        </header>
        <div
          id="page-content"
          tabIndex={-1}
          className="nav-clearance page-width px-4 pt-4 sm:px-6 lg:pt-6"
        >
          <div key={pathname} className="route-enter">
            <Outlet />
          </div>
        </div>
      </div>
      <nav aria-label="Primary" className="mobile-tabs lg:hidden">
        <div className="relative mx-auto grid max-w-lg grid-cols-5">
          <span
            className="tab-tick"
            aria-hidden
            style={{
              transform: `translateX(${(activeIndex < 0 ? 4 : activeIndex) * 100}%)`,
            }}
          />
          {tabs.map((item, i) => (
            <NavLink
              key={item.to}
              to={item.to}
              end={item.to === "/"}
              viewTransition
              aria-label={i === 0 ? "Home" : i === 2 ? "Feed" : item.label}
              className={cn(
                "flex h-16 flex-col items-center justify-center gap-2 text-fine",
                activeIndex === i ? "text-accent" : "text-mid",
              )}
            >
              <item.icon size={20} strokeWidth={1.6} />
              <span>{i === 0 ? "Home" : i === 2 ? "Feed" : item.label}</span>
            </NavLink>
          ))}
          <button
            type="button"
            aria-label="More pages"
            aria-expanded={moreOpen}
            aria-current={activeIndex < 0 ? "page" : undefined}
            onClick={() => setMoreOpen(true)}
            className={cn(
              "flex h-16 cursor-pointer flex-col items-center justify-center gap-2 text-fine",
              activeIndex < 0 ? "text-accent" : "text-mid",
            )}
          >
            <Ellipsis size={20} />
            <span>More</span>
          </button>
        </div>
      </nav>
      <Modal
        open={moreOpen}
        onClose={() => setMoreOpen(false)}
        title="More pages"
        sheet
      >
        <nav aria-label="More pages" className="flex flex-col gap-4">
          {[
            { label: "Operate", items: groups[1].items.slice(1) },
            groups[2],
            { label: "System", items: [settings] },
          ].map((group) => (
            <div key={group.label}>
              <p className="mb-2 text-caption text-mid">{group.label}</p>
              <div className="flex flex-col gap-2">
                {group.items.map((item) => (
                  <NavLink
                    key={item.to}
                    to={item.to}
                    viewTransition
                    onClick={() => setMoreOpen(false)}
                    className={({ isActive }) =>
                      cn(
                        "flex min-h-12 items-center gap-3 rounded-lg px-3 text-small",
                        isActive
                          ? "bg-bg2 text-accent"
                          : "text-hi hover:bg-bg2",
                      )
                    }
                  >
                    <item.icon size={18} strokeWidth={1.6} />
                    {item.label}
                  </NavLink>
                ))}
              </div>
            </div>
          ))}
        </nav>
        <p className="mt-4 text-micro text-low">
          {version === "dev" ? "Development build" : `Version ${version}`}
        </p>
      </Modal>
    </div>
  );
}

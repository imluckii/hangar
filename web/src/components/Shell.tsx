import { useNavigate } from "react-router-dom";
import {
  Activity,
  BarChart3,
  KeyRound,
  LayoutDashboard,
  LogOut,
  Plane,
  Route,
  Settings2,
} from "lucide-react";
import { NavLink, Outlet } from "react-router-dom";
import type { ComponentType } from "react";
import type { LucideProps } from "lucide-react";
import { Mark } from "./Mark";
import { Clock, PoolPill } from "./PoolPill";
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
    group: "Overview",
    items: [
      { to: "/", label: "Dashboard", icon: LayoutDashboard, end: true },
      { to: "/feed", label: "Live feed", icon: Activity },
    ],
  },
  {
    group: "Fleet",
    items: [
      { to: "/accounts", label: "Accounts", icon: Plane },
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

export function Shell({
  version,
  onSignOut,
}: {
  version: string;
  onSignOut: () => void;
}) {
  const navigate = useNavigate();

  return (
    <div className="min-h-screen">
      <aside className="fixed inset-y-0 left-0 z-40 flex w-52 flex-col border-r border-line bg-bg0">
        <div className="flex h-14 items-center gap-2.5 border-b border-line px-5">
          <Mark size={22} />
          <span className="text-[15px] font-semibold tracking-tight text-hi">Hangar</span>
        </div>

        <nav className="flex-1 overflow-y-auto px-3 py-5">
          {NAV.map((section) => (
            <div key={section.group} className="mb-6 last:mb-0">
              <p className="mb-1.5 px-2 text-[11.5px] text-low">{section.group}</p>
              <ul className="flex flex-col gap-0.5">
                {section.items.map((item) => (
                  <li key={item.to}>
                    <NavLink
                      to={item.to}
                      end={item.end}
                      className={({ isActive }) =>
                        cn(
                          "relative flex h-8 items-center gap-2.5 rounded-md px-2 text-[13px] transition-colors duration-150",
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
          <p className="font-mono text-[10.5px] text-low">
            {version ? `v${version} · live` : "engine"}
          </p>
        </div>
      </aside>

      <div className="pl-52">
        <header className="sticky top-0 z-30 flex h-14 items-center justify-between border-b border-line bg-bg0/85 px-6 backdrop-blur lg:px-10">
          <PoolPill />
          <div className="flex items-center gap-4">
            <Clock />
            <IconButton
              label="Sign out"
              onClick={async () => {
                try {
                  await api.auth.logout();
                } finally {
                  onSignOut();
                  navigate("/login");
                }
              }}
            >
              <LogOut size={15} />
            </IconButton>
          </div>
        </header>

        <main className="mx-auto w-full max-w-[1180px] px-6 py-8 lg:px-10 lg:py-10">
          <Outlet />
        </main>
      </div>
    </div>
  );
}

import type { CSSProperties, ReactNode } from "react";
import { ChartBar, DotsThree, House, Pulse, SlidersHorizontal, Tray } from "@phosphor-icons/react";
import { api } from "../api/client";
import type { Overview } from "../api/types";
import { Link, useLocation } from "../lib/router";
import { useQuery } from "../lib/store";
import { useStreamConnected } from "../lib/stream";
import { Mark } from "../ui/Mark";

interface NavItem {
  to: string;
  label: string;
  icon: ReactNode;
  match: (path: string) => boolean;
  badge?: boolean;
  desktopOnly?: boolean;
}

const NAV: NavItem[] = [
  { to: "/", label: "Home", icon: <House size={24} />, match: (p) => p === "/" || p.startsWith("/children") },
  { to: "/activity", label: "Activity", icon: <Pulse size={24} />, match: (p) => p.startsWith("/activity") },
  { to: "/requests", label: "Requests", icon: <Tray size={24} />, match: (p) => p.startsWith("/requests"), badge: true },
  { to: "/rules", label: "Rules", icon: <SlidersHorizontal size={24} />, match: (p) => p.startsWith("/rules") },
  { to: "/reports", label: "Reports", icon: <ChartBar size={24} />, match: (p) => p.startsWith("/reports"), desktopOnly: true },
  { to: "/more", label: "More", icon: <DotsThree size={24} />, match: (p) => p.startsWith("/more") },
];

export function Shell({ children, userName }: { children: ReactNode; userName: string }) {
  const { path } = useLocation();
  const overview = useQuery<Overview>("overview", api.overview);
  const pending = overview.data?.pending.length ?? 0;
  const connected = useStreamConnected();
  const tabs = NAV.filter((n) => !n.desktopOnly);
  const tabIndex = tabs.findIndex((n) => n.match(path));

  return (
    <div className="app">
      <aside className="sidebar" aria-label="Main">
        <div className="brand">
          <Mark size={28} />
          <span className="brand-name">Harbor</span>
        </div>
        <nav className="side-nav" aria-label="Primary">
          {NAV.map((item) => {
            const active = item.match(path);
            return (
              <Link key={item.to} to={item.to} className="side-link" aria-current={active ? "page" : undefined}>
                <span className="side-icon">{item.icon}</span>
                <span>{item.label}</span>
                {item.badge && pending > 0 && <span className="badge mono">{pending}</span>}
              </Link>
            );
          })}
        </nav>
        <div className="side-foot">
          <span className={`live-dot ${connected ? "live-on" : ""}`} aria-hidden />
          <span className="caption truncate">{connected ? `Live, signed in as ${userName}` : "Reconnecting"}</span>
        </div>
      </aside>

      <div className="stage">
        {!connected && (
          <div className="offline-strip" role="status">
            Live updates paused. Reconnecting.
          </div>
        )}
        <main className="main" id="main">
          {children}
          <footer className="site-footer">
            Created &amp; Developed by{" "}
            <a href="https://wcws.net" target="_blank" rel="noopener noreferrer">
              WCWS Internet
            </a>{" "}
            &copy; {new Date().getFullYear()}
          </footer>
        </main>
      </div>

      <nav className="tabbar" aria-label="Primary">
        <span className="tab-indicator" data-hidden={tabIndex < 0 || undefined} style={{ "--idx": Math.max(0, tabIndex) } as CSSProperties} aria-hidden />
        {tabs.map((item) => {
          const active = item.match(path);
          return (
            <Link key={item.to} to={item.to} className="tab-link" aria-current={active ? "page" : undefined}>
              <span className="tab-icon">
                {item.icon}
                {item.badge && pending > 0 && (
                  <span className="badge mono" aria-label={`${pending} waiting`}>
                    {pending}
                  </span>
                )}
              </span>
              <span className="tab-label">{item.label}</span>
            </Link>
          );
        })}
      </nav>
    </div>
  );
}

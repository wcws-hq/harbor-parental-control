import type { AnchorHTMLAttributes, MouseEvent, ReactNode } from "react";
import { useSyncExternalStore } from "react";

const NAV_EVENT = "harbor:navigate";

function subscribe(cb: () => void): () => void {
  window.addEventListener("popstate", cb);
  window.addEventListener(NAV_EVENT, cb);
  return () => {
    window.removeEventListener("popstate", cb);
    window.removeEventListener(NAV_EVENT, cb);
  };
}

function snapshot(): string {
  return location.pathname + location.search;
}

interface Location {
  path: string;
  search: URLSearchParams;
}

export function useLocation(): Location {
  const raw = useSyncExternalStore(subscribe, snapshot, () => "/");
  const i = raw.indexOf("?");
  return { path: i < 0 ? raw : raw.slice(0, i), search: new URLSearchParams(i < 0 ? "" : raw.slice(i)) };
}

export function navigate(to: string, opts: { replace?: boolean } = {}): void {
  if (to === snapshot()) return;
  const pathChanged = to.split("?")[0] !== location.pathname;
  if (opts.replace) history.replaceState(null, "", to);
  else history.pushState(null, "", to);
  window.dispatchEvent(new Event(NAV_EVENT));
  if (pathChanged) window.scrollTo(0, 0);
}

export function back(fallback: string): void {
  if (history.length > 1 && document.referrer.startsWith(location.origin)) history.back();
  else navigate(fallback);
}

/** Matches "/children/:id/rules" style patterns. Returns params or null. */
export function match(pattern: string, path: string): Record<string, string> | null {
  const a = pattern.split("/").filter(Boolean);
  const b = path.split("/").filter(Boolean);
  if (a.length !== b.length) return null;
  const params: Record<string, string> = {};
  for (let i = 0; i < a.length; i++) {
    const p = a[i];
    const v = b[i];
    if (p === undefined || v === undefined) return null;
    if (p.startsWith(":")) params[p.slice(1)] = decodeURIComponent(v);
    else if (p !== v) return null;
  }
  return params;
}

interface LinkProps extends Omit<AnchorHTMLAttributes<HTMLAnchorElement>, "href"> {
  to: string;
  replace?: boolean;
  children: ReactNode;
}

export function Link({ to, replace, onClick, children, ...rest }: LinkProps) {
  const handle = (e: MouseEvent<HTMLAnchorElement>) => {
    onClick?.(e);
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    navigate(to, { replace });
  };
  return (
    <a href={to} onClick={handle} {...rest}>
      {children}
    </a>
  );
}

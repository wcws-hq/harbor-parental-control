import { navigate } from "./router";
import { toast } from "./toast";

/**
 * A path on this site from a message of the service worker: one leading slash,
 * never "//host" or "/\host", which a browser reads as another site. Anything
 * else is null.
 */
function localPath(value: unknown): string | null {
  if (typeof value !== "string" || !value.startsWith("/") || value.startsWith("//") || value.startsWith("/\\")) return null;
  try {
    const url = new URL(value, location.origin);
    return url.origin === location.origin ? url.pathname + url.search + url.hash : null;
  } catch {
    return null;
  }
}

/** Registers the service worker and wires update and notification-click messages. */
export function registerServiceWorker(): void {
  if (!("serviceWorker" in navigator) || !import.meta.env.PROD) return;

  navigator.serviceWorker.addEventListener("message", (e: MessageEvent<{ type?: string; url?: unknown }>) => {
    const path = e.data?.type === "navigate" ? localPath(e.data.url) : null;
    if (path) navigate(path);
  });

  let reloading = false;
  navigator.serviceWorker.addEventListener("controllerchange", () => {
    if (reloading) return;
    reloading = true;
    location.reload();
  });

  const offer = (worker: ServiceWorker) =>
    toast.show("Update available", { label: "Reload", run: () => worker.postMessage({ type: "skip-waiting" }) });

  void navigator.serviceWorker.register("/sw.js").then((reg) => {
    if (reg.waiting && navigator.serviceWorker.controller) offer(reg.waiting);
    reg.addEventListener("updatefound", () => {
      const next = reg.installing;
      next?.addEventListener("statechange", () => {
        if (next.state === "installed" && navigator.serviceWorker.controller) offer(next);
      });
    });
    window.setInterval(() => void reg.update(), 60 * 60 * 1000);
  });
}

/** Drops cached API responses held by the service worker (used on sign out). */
export function clearOfflineData(): void {
  navigator.serviceWorker?.controller?.postMessage({ type: "clear-api" });
}

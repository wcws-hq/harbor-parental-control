import { useEffect, useState, useSyncExternalStore } from "react";
import { api } from "../../api/client";

const FRAME_MS = 2000;
const KEEPALIVE_MS = 20_000;
const RETRY_MS = 5000;
const RECONNECT_AFTER = 3;

type LinkState = "connecting" | "waiting" | "live" | "reconnecting";

interface LiveFrame {
  url: string;
  /** Capture time reported by the server (X-Frame-Ts), unix ms. */
  ts: number;
}

export interface LiveSession {
  frame: LiveFrame | null;
  link: LinkState;
  /** Answer of the last screen request, null until the first one returns. */
  online: boolean | null;
  now: number;
}

function subscribeVisibility(notify: () => void): () => void {
  document.addEventListener("visibilitychange", notify);
  return () => document.removeEventListener("visibilitychange", notify);
}

function useDocumentVisible(): boolean {
  return useSyncExternalStore(
    subscribeVisibility,
    () => document.visibilityState === "visible",
    () => true,
  );
}

/**
 * Asks the computer to share its screen while `open` and the tab is visible,
 * keeps that request alive, and polls the latest frame without flicker.
 */
export function useLiveSession(deviceId: string, open: boolean): LiveSession {
  const visible = useDocumentVisible();
  const active = open && visible;
  const [frame, setFrame] = useState<LiveFrame | null>(null);
  const [link, setLink] = useState<LinkState>("connecting");
  const [online, setOnline] = useState<boolean | null>(null);
  const [now, setNow] = useState(() => Date.now());
  const polling = active && online !== false;

  useEffect(() => {
    if (!open) return;
    const stop = () => {
      api.screen(deviceId, false).catch(() => undefined);
    };
    window.addEventListener("pagehide", stop);
    return () => {
      window.removeEventListener("pagehide", stop);
      stop();
    };
  }, [open, deviceId]);

  useEffect(() => {
    if (!active) return;
    let stopped = false;
    let timer = 0;
    const post = async () => {
      let next = KEEPALIVE_MS;
      try {
        const res = await api.screen(deviceId, true);
        if (stopped) return;
        setOnline(res.online);
        if (!res.online) next = RETRY_MS;
      } catch {
        if (stopped) return;
        next = RETRY_MS;
      }
      timer = window.setTimeout(post, next);
    };
    void post();
    return () => {
      stopped = true;
      window.clearTimeout(timer);
    };
  }, [active, deviceId]);

  useEffect(() => {
    if (!polling) return;
    const ctrl = new AbortController();
    let timer = 0;
    let misses = 0;
    const tick = async () => {
      const started = Date.now();
      try {
        const res = await fetch(api.screenUrl(deviceId, started), { cache: "no-store", credentials: "same-origin", signal: ctrl.signal });
        if (res.status === 404) {
          misses = 0;
          setLink((prev) => (prev === "live" ? prev : "waiting"));
        } else if (!res.ok) {
          throw new Error(`Frame request failed (${res.status})`);
        } else {
          const url = URL.createObjectURL(await res.blob());
          try {
            const preload = new Image();
            preload.src = url;
            await preload.decode();
          } catch (err) {
            URL.revokeObjectURL(url);
            throw err;
          }
          if (ctrl.signal.aborted) {
            URL.revokeObjectURL(url);
            return;
          }
          misses = 0;
          setFrame({ url, ts: Number(res.headers.get("X-Frame-Ts")) || Date.now() });
          setLink("live");
        }
      } catch {
        if (ctrl.signal.aborted) return;
        misses += 1;
        if (misses >= RECONNECT_AFTER) setLink("reconnecting");
      }
      timer = window.setTimeout(tick, Math.max(300, FRAME_MS - (Date.now() - started)));
    };
    void tick();
    return () => {
      ctrl.abort();
      window.clearTimeout(timer);
    };
  }, [polling, deviceId]);

  useEffect(() => {
    if (!active) return;
    const id = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(id);
  }, [active]);

  const url = frame?.url;
  useEffect(() => {
    if (!url) return;
    return () => URL.revokeObjectURL(url);
  }, [url]);

  return { frame, link, online, now };
}

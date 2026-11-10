import { useEffect } from "react";
import { api } from "../../api/client";
import type { StoredEvent, Stats } from "../../api/types";
import { onBus } from "../../lib/bus";
import { invalidate, setCache, useQuery } from "../../lib/store";
import type { Query } from "../../lib/store";

const KEY = "stats";
/** Wait this long after the last stream event before refetching, so a burst becomes one request. */
const DEBOUNCE_MS = 2000;
/** Safety net for a stream that dropped without telling us. */
const POLL_MS = 60_000;
const MINUTE = 60_000;

/** Counts a live event in its minute right away; the debounced refetch then replaces it with the server's numbers. */
function bump(ev: StoredEvent): void {
  if (!ev.profileId) return;
  const t = Math.floor(ev.ts / MINUTE) * MINUTE;
  setCache<Stats>(KEY, (prev) => {
    if (!prev) return undefined;
    const first = prev.perMinute[0];
    const last = prev.perMinute[prev.perMinute.length - 1];
    if (!first || !last || t < first.t || t > last.t + 5 * MINUTE) return prev;
    const perMinute = prev.perMinute.some((p) => p.t === t) ? prev.perMinute.map((p) => (p.t === t ? { ...p, count: p.count + 1 } : p)) : [...prev.perMinute, { t, count: 1 }];
    return { ...prev, perMinute: perMinute.filter((p) => p.t > t - 61 * MINUTE).sort((a, b) => a.t - b.t) };
  });
}

/** Stats for the Home charts: stream driven with a slow poll as fallback. */
export function useStats(): Query<Stats> {
  const query = useQuery<Stats>(KEY, () => api.stats(7));

  useEffect(() => {
    let timer: number | undefined;
    const refreshSoon = () => {
      window.clearTimeout(timer);
      timer = window.setTimeout(() => invalidate(KEY), DEBOUNCE_MS);
    };
    const offActivity = onBus("activity", (ev) => {
      bump(ev);
      refreshSoon();
    });
    const offRequest = onBus("request", refreshSoon);
    const poll = window.setInterval(() => {
      if (document.visibilityState === "visible") invalidate(KEY);
    }, POLL_MS);
    return () => {
      offActivity();
      offRequest();
      window.clearTimeout(timer);
      window.clearInterval(poll);
    };
  }, []);

  return query;
}

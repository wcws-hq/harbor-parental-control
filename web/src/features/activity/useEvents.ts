import { useCallback, useEffect, useRef, useState } from "react";
import { api } from "../../api/client";
import type { EventPage, StoredEvent } from "../../api/types";

export interface EventParams {
  profile?: string;
  device?: string;
  kinds: string[];
  q: string;
  /** Inclusive bounds of the day being shown, unix ms. */
  from: number;
  to: number;
}

interface State {
  events: StoredEvent[];
  next: number | null;
  status: "loading" | "ready" | "more" | "error";
  error: Error | null;
}

/** Events fetched per request. The feed shows this many, then waits for "Load more". */
export const PAGE = 100;
/** loadUntil stops after this many pages so a very busy day cannot loop for long. */
const MAX_PAGES = 20;

export function matchesParams(ev: StoredEvent, p: EventParams): boolean {
  if (ev.ts < p.from || ev.ts > p.to) return false;
  if (!p.kinds.includes(ev.kind)) return false;
  if (p.profile && ev.profileId !== p.profile) return false;
  if (p.device && ev.deviceId !== p.device) return false;
  if (p.q && !JSON.stringify(ev.data).toLowerCase().includes(p.q.toLowerCase())) return false;
  return true;
}

export function useEvents(params: EventParams) {
  const [state, setState] = useState<State>({ events: [], next: null, status: "loading", error: null });
  const token = useRef(0);
  const paramsKey = JSON.stringify(params);
  const latest = useRef(params);
  latest.current = params;
  const nextRef = useRef<number | null>(null);
  nextRef.current = state.next;
  const busy = useRef(false);

  const fetchPage = useCallback(async (before: number | null, replace: boolean): Promise<EventPage | null> => {
    const mine = replace ? ++token.current : token.current;
    busy.current = true;
    setState((s) => (replace ? { events: [], next: null, status: "loading", error: null } : { ...s, status: "more", error: null }));
    try {
      const p = latest.current;
      const page = await api.events({ profile: p.profile, device: p.device, kinds: p.kinds, q: p.q || undefined, from: p.from, to: p.to, limit: PAGE, before });
      if (mine !== token.current) return null;
      setState((s) => {
        const seen = new Set(s.events.map((e) => e.seq));
        const merged = replace ? page.events : [...s.events, ...page.events.filter((e) => !seen.has(e.seq))];
        return { events: merged, next: page.next, status: "ready", error: null };
      });
      return page;
    } catch (err) {
      if (mine !== token.current) return null;
      setState((s) => ({ ...s, status: "error", error: err instanceof Error ? err : new Error(String(err)) }));
      return null;
    } finally {
      if (mine === token.current) busy.current = false;
    }
  }, []);

  useEffect(() => {
    void fetchPage(null, true);
  }, [paramsKey, fetchPage]);

  const loadMore = useCallback(() => {
    if (busy.current || nextRef.current === null) return;
    void fetchPage(nextRef.current, false);
  }, [fetchPage]);

  /** Keeps loading pages until an event at or before ts is in the list, or the day has no more events. */
  const loadUntil = useCallback(
    async (ts: number) => {
      if (busy.current) return;
      let cursor = nextRef.current;
      for (let i = 0; i < MAX_PAGES && cursor !== null; i++) {
        const page = await fetchPage(cursor, false);
        if (!page) return;
        cursor = page.next;
        const oldest = page.events[page.events.length - 1];
        if (oldest && oldest.ts <= ts) return;
      }
    },
    [fetchPage],
  );

  const reload = useCallback(() => void fetchPage(null, true), [fetchPage]);

  const prepend = useCallback((ev: StoredEvent) => {
    setState((s) => (s.status === "loading" || s.events.some((e) => e.seq === ev.seq) ? s : { ...s, events: [ev, ...s.events] }));
  }, []);

  return { ...state, loadMore, loadUntil, reload, prepend };
}

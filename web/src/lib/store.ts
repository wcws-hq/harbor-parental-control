// A small stale-while-revalidate cache. Components read through useQuery; the
// SSE stream and mutations call invalidate / setCache to keep screens current.
import { useCallback, useEffect, useRef, useSyncExternalStore } from "react";

interface Snap<T> {
  data: T | undefined;
  error: Error | null;
  fetching: boolean;
  ts: number;
}

const EMPTY: Snap<never> = { data: undefined, error: null, fetching: false, ts: 0 };

const snaps = new Map<string, Snap<unknown>>();
const subs = new Map<string, Set<() => void>>();
const fetchers = new Map<string, () => Promise<unknown>>();
const inflight = new Map<string, Promise<void>>();
const rerun = new Set<string>();

function read<T>(key: string): Snap<T> {
  return (snaps.get(key) as Snap<T> | undefined) ?? EMPTY;
}

function write<T>(key: string, patch: Partial<Snap<T>>): void {
  snaps.set(key, { ...read<T>(key), ...patch });
  subs.get(key)?.forEach((notify) => notify());
}

function subscribe(key: string, notify: () => void): () => void {
  let set = subs.get(key);
  if (!set) {
    set = new Set();
    subs.set(key, set);
  }
  set.add(notify);
  return () => {
    set.delete(notify);
  };
}

function revalidate(key: string): Promise<void> {
  const running = inflight.get(key);
  if (running) {
    rerun.add(key);
    return running;
  }
  const fetcher = fetchers.get(key);
  if (!fetcher) return Promise.resolve();
  write(key, { fetching: true });
  const run = fetcher()
    .then(
      (data) => write(key, { data, error: null, fetching: false, ts: Date.now() }),
      (error: unknown) => write(key, { error: error instanceof Error ? error : new Error(String(error)), fetching: false }),
    )
    .finally(() => {
      inflight.delete(key);
      if (rerun.delete(key)) void revalidate(key);
    });
  inflight.set(key, run);
  return run;
}

/** Marks every key that starts with prefix stale and refetches the ones on screen. */
export function invalidate(prefix: string): void {
  for (const key of fetchers.keys()) {
    if (!key.startsWith(prefix)) continue;
    if (subs.get(key)?.size) void revalidate(key);
    else write(key, { ts: 0 });
  }
}

export function invalidateAll(): void {
  invalidate("");
}

/** Replaces cached data for a key without a network call. */
export function setCache<T>(key: string, update: (prev: T | undefined) => T | undefined): void {
  const next = update(read<T>(key).data);
  if (next !== undefined) write<T>(key, { data: next, error: null, ts: Date.now() });
}

export function peekCache<T>(key: string): T | undefined {
  return read<T>(key).data;
}

/**
 * Applies an optimistic change to the cache, runs the request, and restores
 * the previous value if the request fails.
 */
export async function optimistic<T, R>(key: string, apply: (prev: T) => T, request: () => Promise<R>): Promise<R> {
  const before = read<T>(key).data;
  if (before !== undefined) write<T>(key, { data: apply(before) });
  try {
    return await request();
  } catch (err) {
    if (before !== undefined) write<T>(key, { data: before });
    throw err;
  }
}

export interface Query<T> {
  data: T | undefined;
  error: Error | null;
  /** True only while there is nothing to show yet. */
  loading: boolean;
  /** True while a refetch runs behind existing data. */
  refreshing: boolean;
  reload: () => Promise<void>;
}

const STALE_MS = 20_000;

export function useQuery<T>(key: string | null, fetcher: () => Promise<T>): Query<T> {
  const latest = useRef(fetcher);
  useEffect(() => {
    latest.current = fetcher;
  });

  const sub = useCallback((notify: () => void) => (key ? subscribe(key, notify) : () => {}), [key]);
  const snap = useSyncExternalStore(
    sub,
    () => (key ? read<T>(key) : (EMPTY as Snap<T>)),
    () => EMPTY as Snap<T>,
  );

  useEffect(() => {
    if (!key) return;
    if (!fetchers.has(key)) fetchers.set(key, () => latest.current());
    const s = read<T>(key);
    if (!s.fetching && (s.data === undefined || Date.now() - s.ts > STALE_MS)) void revalidate(key);
  }, [key]);

  const reload = useCallback(() => (key ? revalidate(key) : Promise.resolve()), [key]);

  return {
    data: snap.data,
    error: snap.data === undefined ? snap.error : null,
    loading: key !== null && snap.data === undefined && snap.error === null,
    refreshing: snap.fetching && snap.data !== undefined,
    reload,
  };
}

/** Clears everything, used on sign out. */
export function resetCache(): void {
  snaps.clear();
  fetchers.clear();
  inflight.clear();
  rerun.clear();
}

if (typeof document !== "undefined") {
  const refresh = () => {
    if (document.visibilityState === "visible") invalidateAll();
  };
  document.addEventListener("visibilitychange", refresh);
  window.addEventListener("online", refresh);
}

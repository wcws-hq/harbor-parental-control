// One SSE connection to /api/stream. Patches or invalidates the cache and feeds the bus.
import { useSyncExternalStore } from "react";
import { api } from "../api/client";
import type { DeviceLive, Overview, RequestRow, StoredEvent } from "../api/types";
import { emitBus } from "./bus";
import { invalidate, invalidateAll, setCache } from "./store";

let source: EventSource | null = null;
let connected = false;
const listeners = new Set<() => void>();
let overviewTimer: number | undefined;

function setConnected(value: boolean): void {
  if (connected === value) return;
  connected = value;
  listeners.forEach((l) => l());
}

export function useStreamConnected(): boolean {
  return useSyncExternalStore(
    (cb) => {
      listeners.add(cb);
      return () => listeners.delete(cb);
    },
    () => connected,
    () => true,
  );
}

function refreshOverviewSoon(): void {
  window.clearTimeout(overviewTimer);
  overviewTimer = window.setTimeout(() => invalidate("overview"), 250);
}

function parse<T>(raw: string): T | null {
  try {
    return JSON.parse(raw) as T;
  } catch {
    return null;
  }
}

function patchDevice(device: DeviceLive): void {
  setCache<DeviceLive[]>("devices", (prev) => {
    if (!prev) return undefined;
    return prev.some((d) => d.id === device.id) ? prev.map((d) => (d.id === device.id ? device : d)) : [...prev, device];
  });
  setCache<Overview>("overview", (prev) =>
    prev
      ? { ...prev, devices: prev.devices.some((d) => d.id === device.id) ? prev.devices.map((d) => (d.id === device.id ? device : d)) : [...prev.devices, device] }
      : undefined,
  );
  refreshOverviewSoon();
}

export function startStream(): void {
  if (source) return;
  const es = new EventSource("/api/stream");
  source = es;
  es.onopen = () => setConnected(true);
  es.onerror = () => {
    setConnected(false);
    if (es.readyState === EventSource.CLOSED) {
      stopStream();
      void api.session().catch(() => undefined);
    }
  };
  es.addEventListener("hello", () => {
    setConnected(true);
    invalidateAll();
  });
  es.addEventListener("device", (e) => {
    const device = parse<DeviceLive>((e as MessageEvent<string>).data);
    if (device) patchDevice(device);
  });
  es.addEventListener("request", (e) => {
    const row = parse<RequestRow>((e as MessageEvent<string>).data);
    if (!row) return;
    emitBus("request", row);
    invalidate("requests");
    invalidate("overview");
  });
  es.addEventListener("activity", (e) => {
    const ev = parse<StoredEvent>((e as MessageEvent<string>).data);
    if (ev) emitBus("activity", ev);
  });
  es.addEventListener("profile", (e) => {
    const body = parse<{ id: string }>((e as MessageEvent<string>).data);
    invalidate("profiles");
    if (body) invalidate(`profile:${body.id}`);
    invalidate("overview");
  });
}

export function stopStream(): void {
  source?.close();
  source = null;
  window.clearTimeout(overviewTimer);
  setConnected(false);
}

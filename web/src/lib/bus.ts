// Tiny typed event bus for stream events that are not cache data (new activity, new requests).
import type { RequestRow, StoredEvent } from "../api/types";

interface Events {
  activity: StoredEvent;
  request: RequestRow;
}

type Handler<K extends keyof Events> = (payload: Events[K]) => void;
const handlers: { [K in keyof Events]: Set<Handler<K>> } = { activity: new Set(), request: new Set() };

export function onBus<K extends keyof Events>(name: K, handler: Handler<K>): () => void {
  handlers[name].add(handler);
  return () => {
    handlers[name].delete(handler);
  };
}

export function emitBus<K extends keyof Events>(name: K, payload: Events[K]): void {
  for (const handler of handlers[name]) handler(payload);
}

import { useSyncExternalStore } from "react";

interface ToastItem {
  id: number;
  text: string;
  tone: "neutral" | "error";
  action?: { label: string; run: () => void };
}

let items: ToastItem[] = [];
let nextId = 1;
const listeners = new Set<() => void>();

function emit(): void {
  listeners.forEach((l) => l());
}

function remove(id: number): void {
  items = items.filter((t) => t.id !== id);
  emit();
}

function push(text: string, tone: ToastItem["tone"], action?: ToastItem["action"], ttl = 4200): void {
  const id = nextId++;
  items = [...items.slice(-2), { id, text, tone, action }];
  emit();
  window.setTimeout(() => remove(id), action ? Math.max(ttl, 12_000) : ttl);
}

export const toast = {
  show: (text: string, action?: ToastItem["action"]) => push(text, "neutral", action),
  error: (text: string) => push(text, "error", undefined, 6000),
  dismiss: remove,
};

export function useToasts(): ToastItem[] {
  return useSyncExternalStore(
    (cb) => {
      listeners.add(cb);
      return () => listeners.delete(cb);
    },
    () => items,
    () => items,
  );
}

export function errorText(err: unknown): string {
  return err instanceof Error ? err.message : "Something went wrong.";
}

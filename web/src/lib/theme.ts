import { useSyncExternalStore } from "react";

export type ThemePref = "system" | "light" | "dark";
const KEY = "harbor.theme";
const CANVAS = { dark: "#000000", light: "#f6f6f7" };
const listeners = new Set<() => void>();

function load(): ThemePref {
  const v = localStorage.getItem(KEY);
  return v === "light" || v === "system" ? v : "dark";
}

let pref: ThemePref = load();

function paint(): void {
  document.documentElement.setAttribute("data-theme", pref);
  const dark = pref === "dark" || (pref === "system" && matchMedia("(prefers-color-scheme: dark)").matches);
  const meta = document.querySelector<HTMLMetaElement>('meta[name="theme-color"]');
  if (meta) meta.content = dark ? CANVAS.dark : CANVAS.light;
}

export function initTheme(): void {
  paint();
  matchMedia("(prefers-color-scheme: dark)").addEventListener("change", paint);
}

export function setTheme(next: ThemePref): void {
  pref = next;
  localStorage.setItem(KEY, next);
  paint();
  listeners.forEach((l) => l());
}

export function useTheme(): ThemePref {
  return useSyncExternalStore(
    (cb) => {
      listeners.add(cb);
      return () => listeners.delete(cb);
    },
    () => pref,
    () => "dark",
  );
}

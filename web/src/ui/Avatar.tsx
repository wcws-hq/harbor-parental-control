import type { ChildStatus } from "../api/types";
import { COLOR_KEYS } from "../api/types";

function colorKey(color: string): string {
  return (COLOR_KEYS as string[]).includes(color) ? color : "slate";
}

export function Avatar({ name, color, size = 40, status }: { name: string; color: string; size?: number; status?: ChildStatus }) {
  const initial = [...name.trim()][0]?.toUpperCase() ?? "?";
  const tile = (
    <span className="avatar" data-color={colorKey(color)} style={{ width: size, height: size, fontSize: Math.round(size * 0.42), borderRadius: Math.round(size * 0.27) }} aria-hidden>
      {initial}
    </span>
  );
  if (!status) return tile;
  return (
    <span className="avatar-wrap">
      {tile}
      <span className={`avatar-dot avatar-dot-${status}`} aria-hidden />
    </span>
  );
}

const LABEL: Record<ChildStatus, string> = { active: "Active", idle: "Idle", locked: "Locked", offline: "Offline" };

export function StatusPill({ status, signedOut = false }: { status: ChildStatus; signedOut?: boolean }) {
  const label = status === "offline" && signedOut ? "Not signed in" : LABEL[status];
  return (
    <span className={`pill pill-${status}`}>
      <span className="pill-dot" aria-hidden />
      {label}
    </span>
  );
}

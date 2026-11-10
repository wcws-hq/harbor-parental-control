import type { DayRule } from "../../api/types";
import { minutesLabel } from "../../lib/fmt";

const EMPTY_DAY: DayRule = { from: "", to: "", limitMin: 0, off: false };

/** Display order, Monday first. Indexes match the API (0 = Sunday). */
export const DAY_ORDER: readonly number[] = [1, 2, 3, 4, 5, 6, 0];
export const WEEKDAYS: readonly number[] = [1, 2, 3, 4, 5];
export const WEEKEND: readonly number[] = [6, 0];

export const LIMIT_STEP_MIN = 15;
export const LIMIT_MAX_MIN = 720;

export function dayAt(schedule: DayRule[], index: number): DayRule {
  return schedule[index] ?? EMPTY_DAY;
}

/** Always seven entries, Sunday first. */
export function fullSchedule(schedule: DayRule[]): DayRule[] {
  return Array.from({ length: 7 }, (_, i) => dayAt(schedule, i));
}

export function hasWindow(rule: DayRule): boolean {
  return rule.from !== "" || rule.to !== "";
}

export function dayError(rule: DayRule): string | null {
  if (rule.off || !hasWindow(rule)) return null;
  if (!rule.from || !rule.to) return "Set both times, or choose No window.";
  if (rule.from >= rule.to) return "The end time must be after the start time.";
  return null;
}

export function scheduleValid(schedule: DayRule[]): boolean {
  return fullSchedule(schedule).every((d) => dayError(d) === null);
}

export function limitLabel(min: number): string {
  return min > 0 ? minutesLabel(min) : "No limit";
}

export function isRestricted(rule: DayRule): boolean {
  return rule.off || hasWindow(rule) || rule.limitMin > 0;
}

/** One line for a collapsed day, e.g. "07:00-20:00, 2h". */
export function daySummary(rule: DayRule): string {
  if (rule.off) return "Off all day";
  const window = hasWindow(rule) && rule.from && rule.to ? `${rule.from}-${rule.to}` : "";
  const limit = rule.limitMin > 0 ? minutesLabel(rule.limitMin) : "";
  if (window && limit) return `${window}, ${limit}`;
  if (window) return window;
  if (limit) return `Up to ${limit}`;
  return "No limits";
}

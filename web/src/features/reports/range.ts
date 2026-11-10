import { dayKey } from "../../lib/fmt";

const DAY_MS = 86_400_000;
const HOUR_MS = 3_600_000;

export const MAX_RANGE_DAYS = 31;

export type RangeKind = "week" | "last-week" | "7d" | "custom";

export interface DateRange {
  /** First and last calendar day, as 2026-11-09 keys. */
  first: string;
  last: string;
  /** First millisecond of the first day and last millisecond of the last day, in the configured time zone. */
  from: number;
  to: number;
}

function utcOf(key: string): number | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(key);
  if (!m) return null;
  return Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3]));
}

export function addDays(key: string, n: number): string {
  const t = utcOf(key);
  return t === null ? key : new Date(t + n * DAY_MS).toISOString().slice(0, 10);
}

/** 0 = Sunday. */
export function weekdayOfKey(key: string): number {
  const t = utcOf(key);
  return t === null ? 0 : new Date(t).getUTCDay();
}

export function dayOfMonth(key: string): number {
  const t = utcOf(key);
  return t === null ? 0 : new Date(t).getUTCDate();
}

/** First instant of a calendar day in the configured time zone (handles DST). */
export function startOfDay(key: string): number {
  const base = utcOf(key) ?? 0;
  // UTC offsets span -12h..+14h, so 15h either side of the UTC midnight brackets the local midnight.
  let lo = base - 15 * HOUR_MS;
  let hi = base + 15 * HOUR_MS;
  while (hi - lo > 1) {
    const mid = Math.floor((lo + hi) / 2);
    if (dayKey(mid) < key) lo = mid;
    else hi = mid;
  }
  return hi;
}

function keyRange(first: string, last: string): DateRange {
  return { first, last, from: startOfDay(first), to: startOfDay(addDays(last, 1)) - 1 };
}

function dayCount(first: string, last: string): number {
  const a = utcOf(first);
  const b = utcOf(last);
  return a === null || b === null ? 0 : Math.round((b - a) / DAY_MS) + 1;
}

export function presetRange(kind: Exclude<RangeKind, "custom">, now = Date.now()): DateRange {
  const today = dayKey(now);
  const monday = addDays(today, -((weekdayOfKey(today) + 6) % 7));
  switch (kind) {
    case "week":
      return keyRange(monday, addDays(monday, 6));
    case "last-week":
      return keyRange(addDays(monday, -7), addDays(monday, -1));
    case "7d":
      return keyRange(addDays(today, -6), today);
  }
}

export function customRange(first: string, last: string): { range: DateRange } | { error: string } {
  if (!first || !last) return { error: "Pick both dates." };
  if (first > last) return { error: "The end date must be on or after the start date." };
  if (dayCount(first, last) > MAX_RANGE_DAYS) return { error: `Pick ${MAX_RANGE_DAYS} days or fewer.` };
  return { range: keyRange(first, last) };
}

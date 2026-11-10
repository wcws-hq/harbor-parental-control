import type { DeviceLive } from "../api/types";
let timeZone: string | undefined;

export function setTimeZone(tz: string | undefined): void {
  timeZone = tz || undefined;
  clockFmt = null;
  dayFmt = null;
  hourFmt = null;
}

let clockFmt: Intl.DateTimeFormat | null = null;
let dayFmt: Intl.DateTimeFormat | null = null;
let hourFmt: Intl.DateTimeFormat | null = null;

function clockFormat(): Intl.DateTimeFormat {
  clockFmt ??= new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit", hourCycle: "h23", timeZone });
  return clockFmt;
}
function dayFormat(): Intl.DateTimeFormat {
  dayFmt ??= new Intl.DateTimeFormat("en-CA", { year: "numeric", month: "2-digit", day: "2-digit", timeZone });
  return dayFmt;
}

/** 24 hour clock time, e.g. 16:42. */
export function clock(ts: number): string {
  return clockFormat().format(ts);
}

/** Calendar day key in the configured time zone, e.g. 2026-11-09. */
export function dayKey(ts: number): string {
  return dayFormat().format(ts);
}

export function hourOf(ts: number): number {
  hourFmt ??= new Intl.DateTimeFormat("en-GB", { hour: "2-digit", hourCycle: "h23", timeZone });
  return Number(hourFmt.format(ts));
}

export function dayLabel(ts: number, now = Date.now()): string {
  const key = dayKey(ts);
  if (key === dayKey(now)) return "Today";
  if (key === dayKey(now - 86_400_000)) return "Yesterday";
  return new Intl.DateTimeFormat(undefined, { weekday: "long", day: "numeric", month: "short", timeZone }).format(ts);
}

/** Full date of a day, e.g. Monday 9 November. */
export function dayFull(ts: number): string {
  return new Intl.DateTimeFormat(undefined, { weekday: "long", day: "numeric", month: "long", timeZone }).format(ts);
}

export function dateShort(ts: number): string {
  return new Intl.DateTimeFormat(undefined, { day: "numeric", month: "short", timeZone }).format(ts);
}

export function dateTime(ts: number): string {
  return `${dateShort(ts)}, ${clock(ts)}`;
}

/** Seconds as 1h 24m, 42m, or under 1m. */
export function duration(sec: number): string {
  const s = Math.max(0, Math.round(sec));
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  if (h > 0) return m > 0 ? `${h}h ${m}m` : `${h}h`;
  if (m > 0) return `${m}m`;
  return s > 0 ? "<1m" : "0m";
}

export function minutesLabel(min: number): string {
  return duration(min * 60);
}

/** 2m ago, 3h ago, Mon. */
export function ago(ts: number, now = Date.now()): string {
  if (!ts) return "never";
  const sec = Math.max(0, Math.round((now - ts) / 1000));
  if (sec < 45) return "just now";
  if (sec < 3600) return `${Math.max(1, Math.round(sec / 60))}m ago`;
  if (sec < 86_400) return `${Math.round(sec / 3600)}h ago`;
  if (sec < 7 * 86_400) return `${Math.round(sec / 86_400)}d ago`;
  return dateShort(ts);
}

const BROWSERS: [RegExp, string][] = [
  [/Edg\//, "Edge"],
  [/OPR\//, "Opera"],
  [/Firefox|FxiOS/, "Firefox"],
  [/Chrome|CriOS/, "Chrome"],
  [/Safari/, "Safari"],
];
const SYSTEMS: [RegExp, string][] = [
  [/iPhone/, "iPhone"],
  [/iPad/, "iPad"],
  [/Android/, "Android"],
  [/Windows/, "Windows"],
  [/Macintosh|Mac OS X/, "Mac"],
  [/CrOS/, "ChromeOS"],
  [/Linux/, "Linux"],
];

/** A short label for a browser's User-Agent, such as "Safari on iPhone". Empty when there is nothing to say. */
export function userAgentLabel(ua: string): string {
  const browser = BROWSERS.find(([re]) => re.test(ua))?.[1];
  const system = SYSTEMS.find(([re]) => re.test(ua))?.[1];
  return browser && system ? `${browser} on ${system}` : (browser ?? system ?? "");
}

export function countdown(ms: number): string {
  const total = Math.max(0, Math.ceil(ms / 1000));
  const m = Math.floor(total / 60);
  const s = total % 60;
  return `${m}:${String(s).padStart(2, "0")}`;
}

const HOST_RE = /^(?=.{1,253}$)(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])$/;

/**
 * Turns anything a parent might paste (a full URL, www.example.com/path, a
 * domain) into a bare lowercase domain, or null when it is not a valid host.
 */
export function normaliseDomain(input: string): string | null {
  let value = input.trim().toLowerCase();
  if (!value) return null;
  if (!/^[a-z][a-z0-9+.-]*:\/\//.test(value)) value = `https://${value.replace(/^\*?\./, "")}`;
  let host: string;
  try {
    host = new URL(value).hostname;
  } catch {
    return null;
  }
  host = host.replace(/^www\./, "").replace(/\.$/, "");
  return HOST_RE.test(host) ? host : null;
}

const WEEKDAYS = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];
export function weekdayName(index: number): string {
  return WEEKDAYS[index] ?? "";
}
export function weekdayShort(index: number): string {
  return weekdayName(index).slice(0, 3);
}

export function plural(n: number, one: string, many = `${one}s`): string {
  return `${n} ${n === 1 ? one : many}`;
}

export function durationLabel(d: "" | "15m" | "1h" | "today" | "always"): string {
  switch (d) {
    case "15m":
      return "15 minutes";
    case "1h":
      return "1 hour";
    case "today":
      return "today";
    case "always":
      return "always";
    default:
      return "";
  }
}

export function osLabel(os: "windows" | "darwin"): string {
  return os === "windows" ? "Windows" : "macOS";
}

/** True when a computer with one of the child's accounts is online (so "offline" means signed out, not unreachable). */
export function childComputerOnline(devices: DeviceLive[], profileId: string): boolean {
  return devices.some((d) => d.online && d.accounts.some((a) => a.profileId === profileId));
}

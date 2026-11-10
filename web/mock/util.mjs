// Small shared helpers: seeded randomness, time zone math, HTTP errors.

export const DAY = 86_400_000;
export const MIN = 60_000;

export class HttpError extends Error {
  constructor(status, message, headers = {}, code = '') {
    super(message);
    this.status = status;
    this.headers = headers;
    this.code = code;
  }
}

export const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

function mulberry32(seed) {
  let a = seed >>> 0;
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = a;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

export function makeRng(seed = Date.now()) {
  const next = mulberry32(seed);
  const rng = {
    next,
    int: (a, b) => a + Math.floor(next() * (b - a + 1)),
    float: (a, b) => a + next() * (b - a),
    chance: (p) => next() < p,
    pick: (arr) => arr[Math.floor(next() * arr.length)],
    id: (len = 6) => {
      const abc = 'abcdefghjkmnpqrstuvwxyz23456789';
      let s = '';
      for (let i = 0; i < len; i++) s += abc[Math.floor(next() * abc.length)];
      return s;
    },
  };
  return rng;
}

/** Unseeded generator for runtime behaviour (ticks, ids of new objects). */
export const rt = makeRng();

// ---------------------------------------------------------------- time zones

const fmtCache = new Map();
const WD = { Sun: 0, Mon: 1, Tue: 2, Wed: 3, Thu: 4, Fri: 5, Sat: 6 };

function formatter(tz) {
  let f = fmtCache.get(tz);
  if (!f) {
    f = new Intl.DateTimeFormat('en-GB', {
      timeZone: tz,
      hourCycle: 'h23',
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      second: '2-digit',
      weekday: 'short',
    });
    fmtCache.set(tz, f);
  }
  return f;
}

export function validTimezone(tz) {
  try {
    new Intl.DateTimeFormat('en-GB', { timeZone: tz });
    return typeof tz === 'string' && tz.length > 0;
  } catch {
    return false;
  }
}

export const pad2 = (n) => String(n).padStart(2, '0');

/** Wall-clock parts of an instant in a zone. dow: 0 = Sunday. */
export function tzParts(ms, tz) {
  const o = {};
  for (const p of formatter(tz).formatToParts(ms)) o[p.type] = p.value;
  return { y: +o.year, m: +o.month, d: +o.day, hh: +o.hour % 24, mm: +o.minute, ss: +o.second, dow: WD[o.weekday] };
}

export function dateKey(ms, tz) {
  const p = tzParts(ms, tz);
  return `${p.y}-${pad2(p.m)}-${pad2(p.d)}`;
}

function offsetAt(ms, tz) {
  const p = tzParts(ms, tz);
  return Date.UTC(p.y, p.m - 1, p.d, p.hh, p.mm, p.ss) - Math.floor(ms / 1000) * 1000;
}

/** Instant for a wall-clock time in a zone (m is 1-based). */
export function zonedMs(y, m, d, hh, mm, tz, ss = 0) {
  const guess = Date.UTC(y, m - 1, d, hh, mm, ss);
  let t = guess - offsetAt(guess, tz);
  t = guess - offsetAt(t, tz);
  return t;
}

export function keyParts(key) {
  const [y, m, d] = key.split('-').map(Number);
  return { y, m, d };
}

export function dayStart(key, tz) {
  const { y, m, d } = keyParts(key);
  return zonedMs(y, m, d, 0, 0, tz);
}

export function addDaysKey(key, n) {
  const { y, m, d } = keyParts(key);
  return new Date(Date.UTC(y, m - 1, d + n)).toISOString().slice(0, 10);
}

export function dowOfKey(key) {
  return new Date(`${key}T00:00:00Z`).getUTCDay();
}

export function endOfDay(ms, tz) {
  return dayStart(addDaysKey(dateKey(ms, tz), 1), tz) - 1;
}

/** "15:30" -> minutes since midnight, or null. */
export function hhmm(s) {
  const m = /^([01]\d|2[0-3]):([0-5]\d)$/.exec(s ?? '');
  return m ? +m[1] * 60 + +m[2] : null;
}

export const b64url = (buf) => Buffer.from(buf).toString('base64url');

// Request body validation for profile and settings writes.

import { CATEGORY_NAMES, PALETTE, emptySchedule, profileById } from './store.mjs';
import { mergeModes } from './packs.mjs';
import { HttpError, hhmm, validTimezone } from './util.mjs';

const bad = (msg) => new HttpError(400, msg);

function strList(v, field, { lower = true, max = 300 } = {}) {
  if (!Array.isArray(v)) throw bad(`${field} must be a list`);
  const out = [];
  for (const item of v) {
    if (typeof item !== 'string') throw bad(`${field} must contain only text`);
    const s = (lower ? item.trim().toLowerCase() : item.trim()).slice(0, 120);
    if (s && !out.includes(s)) out.push(s);
  }
  if (out.length > max) throw bad(`${field} is too long`);
  return out;
}

function hostList(v, field) {
  return strList(v, field).map((h) => h.replace(/^[a-z]+:\/\//, '').replace(/[/?#].*$/, '').replace(/^www\./, ''));
}

function catList(v, field) {
  const list = strList(v, field);
  for (const c of list) if (!CATEGORY_NAMES.includes(c)) throw bad(`Unknown category "${c}"`);
  return list;
}

function scheduleOf(v) {
  if (!Array.isArray(v)) throw bad('schedule must be a list');
  if (v.length === 0) return emptySchedule();
  if (v.length !== 7) throw bad('schedule must have 7 entries, Sunday first');
  return v.map((r, i) => {
    if (!r || typeof r !== 'object') throw bad(`schedule[${i}] must be an object`);
    const from = r.from ?? '';
    const to = r.to ?? '';
    if ((from !== '' && hhmm(from) === null) || (to !== '' && hhmm(to) === null)) throw bad('Times must look like 15:30');
    if ((from === '') !== (to === '')) throw bad('Set both a start and an end time, or neither');
    if (from !== '' && hhmm(from) >= hhmm(to)) throw bad('The end time must be after the start time');
    const limitMin = r.limitMin ?? 0;
    if (!Number.isInteger(limitMin) || limitMin < 0 || limitMin > 1440) throw bad('Daily limit must be between 0 and 1440 minutes');
    if (r.off !== undefined && typeof r.off !== 'boolean') throw bad('schedule off must be true or false');
    return { from, to, limitMin, off: r.off === true };
  });
}

/** Apply a full-Profile PUT body onto an existing profile (ignores locked/bonus/grants). */
export function applyProfileBody(p, b) {
  const next = {};
  if (b.name !== undefined) {
    const name = typeof b.name === 'string' ? b.name.trim() : '';
    if (!name || name.length > 40) throw bad('Enter a name (up to 40 characters)');
    next.name = name;
  }
  if (b.color !== undefined) {
    if (!PALETTE.includes(b.color)) throw bad(`color must be one of ${PALETTE.join(', ')}`);
    next.color = b.color;
  }
  if (b.mode !== undefined) {
    if (b.mode !== 'open' && b.mode !== 'approved') throw bad('mode must be "open" or "approved"');
    next.mode = b.mode;
  }
  if (b.categories !== undefined) next.categories = catList(b.categories, 'categories');
  if (b.askCategories !== undefined) next.askCategories = catList(b.askCategories, 'askCategories');
  if (b.blocked !== undefined) next.blocked = hostList(b.blocked, 'blocked');
  if (b.allowed !== undefined) next.allowed = hostList(b.allowed, 'allowed');
  if (b.ask !== undefined) next.ask = hostList(b.ask, 'ask');
  if (b.blockKeywords !== undefined) next.blockKeywords = strList(b.blockKeywords, 'blockKeywords');
  if (b.alertKeywords !== undefined) next.alertKeywords = strList(b.alertKeywords, 'alertKeywords');
  if (b.keywordPacks !== undefined) next.keywordPacks = mergeModes(p, b.keywordPacks);
  if (b.safeSearch !== undefined) {
    if (typeof b.safeSearch !== 'boolean') throw bad('safeSearch must be true or false');
    next.safeSearch = b.safeSearch;
  }
  if (b.schedule !== undefined) next.schedule = scheduleOf(b.schedule);
  Object.assign(p, next);
}

export function applySettingsBody(s, b) {
  if (b.timezone !== undefined) {
    if (!validTimezone(b.timezone)) throw bad('Unknown time zone. Use a name like Europe/London');
    s.timezone = b.timezone;
  }
  if (b.inspectAllHttps !== undefined) {
    if (typeof b.inspectAllHttps !== 'boolean') throw bad('inspectAllHttps must be true or false');
    s.inspectAllHttps = b.inspectAllHttps;
  }
  if (b.defaultProfileId !== undefined) {
    const id = b.defaultProfileId === '' ? null : b.defaultProfileId;
    if (id !== null && (typeof id !== 'string' || !profileById(id))) throw bad('That child does not exist.');
    s.defaultProfileId = id;
  }
  if (b.retention !== undefined) {
    const r = b.retention ?? {};
    if (!Number.isInteger(r.eventsDays) || r.eventsDays < 1 || r.eventsDays > 3650) throw bad('Retention must be between 1 and 3650 days');
    s.retention = { eventsDays: r.eventsDays };
  }
  if (b.report !== undefined) {
    const r = b.report ?? {};
    if (typeof r.enabled !== 'boolean') throw bad('report.enabled must be true or false');
    if (!Number.isInteger(r.dayOfWeek) || r.dayOfWeek < 0 || r.dayOfWeek > 6) throw bad('Report day must be 0 (Sunday) to 6 (Saturday)');
    if (!Number.isInteger(r.hour) || r.hour < 0 || r.hour > 23) throw bad('Report hour must be between 0 and 23');
    if (!Array.isArray(r.recipients)) throw bad('recipients must be a list');
    const recipients = [];
    for (const e of r.recipients) {
      const email = typeof e === 'string' ? e.trim() : '';
      if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email)) throw bad(`"${e}" is not a valid email address`);
      if (!recipients.includes(email)) recipients.push(email);
    }
    s.report = { enabled: r.enabled, dayOfWeek: r.dayOfWeek, hour: r.hour, recipients };
  }
}

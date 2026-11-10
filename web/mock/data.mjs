// Seed data: three children, three devices, ten days of believable activity.
// Time-relative, so every start of the mock looks like "now".

import { CATALOG, CATEGORY_META, SEARCH_URL } from './catalog.mjs';
import { PACKS_VERSION } from './packs.mjs';
import { addGrant, activeGrants, setState, syncDevice, accountOf } from './store.mjs';
import { DAY, MIN, addDaysKey, dateKey, dowOfKey, hhmm, keyParts, makeRng, pad2, tzParts, zonedMs } from './util.mjs';

const TZ = 'Europe/London';
const rule = (from, to, limitMin) => ({ from, to, limitMin, off: false });
const schedule = (fn) => Array.from({ length: 7 }, (_, d) => fn(d));

const ID = {
  imran: 'pf_k3m7qa',
  zaynab: 'pf_x9d2wt',
  idris: 'pf_h5n8vc',
  lr: 'dv_lr7h2k',
  mb: 'dv_mb4n8x',
  ol: 'dv_ol1q5t',
};

/**
 * Keeps the demo lively at any hour: if the mock starts outside today's window, today's
 * window is stretched to cover "now" (the other six days keep their realistic rules).
 */
function widenToday(profs, now) {
  const t = tzParts(now, TZ);
  const nowMin = t.hh * 60 + t.mm;
  const clock = (min) => `${pad2(Math.floor(min / 60))}:${pad2(min % 60)}`;
  for (const p of profs) {
    const r = p.schedule[t.dow];
    if (nowMin < hhmm(r.from)) r.from = clock(Math.max(0, Math.floor((nowMin - 120) / 15) * 15));
    if (nowMin + 60 >= hhmm(r.to)) {
      const end = Math.ceil((nowMin + 120) / 15) * 15;
      r.to = end >= 1440 ? '23:59' : clock(end);
    }
  }
}

function profiles() {
  const base = {
    askCategories: [],
    blocked: [],
    allowed: [],
    ask: [],
    blockKeywords: [],
    alertKeywords: [],
    safeSearch: true,
    locked: false,
    bonusDate: '',
    bonusMinutes: 0,
    grants: [],
  };
  return [
    {
      ...base,
      id: ID.imran,
      name: 'Imran',
      color: 'indigo',
      mode: 'open',
      categories: ['adult', 'gambling', 'drugs', 'malware', 'proxy-vpn'],
      askCategories: ['social', 'chat'],
      blocked: ['tiktok.com', 'omegle.com', '4chan.org'],
      allowed: ['khanacademy.org', 'wikipedia.org', 'docs.google.com', 'classroom.google.com', 'minecraft.wiki'],
      ask: ['reddit.com', 'twitch.tv'],
      blockKeywords: ['nsfw'],
      alertKeywords: ['vaping', 'bullying', 'self harm', 'dont tell', 'runaway'],
      schedule: schedule((d) => (d <= 4 ? rule('07:00', '20:30', 120) : rule('08:00', '22:00', 240))),
    },
    {
      ...base,
      id: ID.zaynab,
      name: 'Zaynab',
      color: 'rose',
      mode: 'approved',
      categories: ['adult', 'gambling', 'drugs', 'malware', 'proxy-vpn', 'social', 'chat'],
      askCategories: ['games', 'video'],
      blocked: ['tiktok.com', 'snapchat.com'],
      allowed: ['khanacademy.org', 'wikipedia.org', 'docs.google.com', 'classroom.google.com', 'bbc.co.uk', 'nationalgeographic.com'],
      blockKeywords: ['porn'],
      alertKeywords: ['bullying', 'self harm', 'stranger'],
      keywordPacks: { gambling: 'off' },
      schedule: schedule((d) => (d <= 4 ? rule('07:00', '20:00', 90) : rule('08:00', '21:00', 180))),
    },
    {
      ...base,
      id: ID.idris,
      name: 'Idris',
      color: 'amber',
      mode: 'approved',
      categories: ['adult', 'gambling', 'drugs', 'malware', 'proxy-vpn', 'social', 'chat'],
      askCategories: ['games', 'video'],
      allowed: ['pbskids.org', 'khanacademy.org', 'abcya.com', 'kids.nationalgeographic.com', 'starfall.com'],
      blockKeywords: ['porn', 'nsfw'],
      alertKeywords: [],
      keywordPacks: { violence: 'block', strangers: 'block' },
      schedule: schedule((d) => (d === 0 || d >= 5 ? rule('08:00', '19:30', 90) : rule('08:00', '19:30', 60))),
    },
  ];
}

const HEALTH_OK = { proxyOk: true, dnsOk: true, caOk: true, quicBlocked: true, helperOk: true, screenOk: true, issues: [] };

function makeDevice(o, now) {
  return {
    id: o.id,
    name: o.name,
    os: o.os,
    hostname: o.hostname,
    agentVersion: o.agentVersion,
    online: o.online,
    lastSeen: o.lastSeen,
    pairedAt: o.pairedAt,
    accounts: o.accounts,
    lockNow: {},
    fg: o.fg,
    site: o.site,
    lastTick: now,
    screenUntil: 0,
    frameIdx: 0,
    state: {
      ts: o.lastSeen,
      sessions: o.sessions,
      activeUser: o.activeUser,
      locked: false,
      lockReason: '',
      idleSec: o.idleSec ?? 0,
      foreground: o.fg,
      site: o.site,
      usedTodaySec: o.used,
      screenOn: false,
      health: o.health ?? { ...HEALTH_OK },
    },
  };
}

export function buildState(now = Date.now()) {
  const rng = makeRng(20261109);
  const profs = profiles();
  widenToday(profs, now);
  const byKey = { imran: profs[0], zaynab: profs[1], idris: profs[2] };

  const S = {
    seq: 0,
    settings: {
      timezone: TZ,
      inspectAllHttps: false,
      retention: { eventsDays: 90 },
      report: { enabled: true, dayOfWeek: 0, hour: 18, recipients: ['hana@example.org', 'karim@example.org'] },
      email: { configured: true, from: 'harbor@example.org' },
      push: { configured: true },
      publicUrl: 'https://harbor.example.org',
      defaultProfileId: null,
    },
    profiles: profs,
    devices: [],
    events: [],
    requests: [],
    usageDays: { [ID.imran]: {}, [ID.zaynab]: {}, [ID.idris]: {} },
    categories: CATEGORY_META.map((c) => ({ ...c, base: c.count, source: 'builtin', updatedAt: 0 })),
    packEdits: { drugs: { added: ['energy drink'], removed: ['snus'] } },
    packRelease: { version: PACKS_VERSION, updatedAt: now - 3 * DAY },
    pushSubs: [{ endpoint: 'https://push.example.org/send/demo-subscription-1', label: "Hana's phone" }],
  };
  setState(S);
  const adult = S.categories.find((c) => c.name === 'adult');
  Object.assign(adult, { source: 'imported', count: 154_327, updatedAt: now - 2 * DAY });
  const gambling = S.categories.find((c) => c.name === 'gambling');
  Object.assign(gambling, { source: 'imported', count: 12_884, updatedAt: now - 9 * DAY });

  const todayKey = dateKey(now, TZ);
  const todayDow = tzParts(now, TZ).dow;
  const limitToday = (p) => (p.schedule[todayDow].limitMin || 0) * 60;

  // ------------------------------------------------------------ devices
  const usedImran = Math.round((limitToday(byKey.imran) * 0.52) / 60) * 60 + rng.int(5, 55);
  const usedZaynab = Math.round((limitToday(byKey.zaynab) * 0.41) / 60) * 60 + rng.int(5, 55);
  const usedIdris = limitToday(byKey.idris); // already at the daily limit

  const lr = makeDevice(
    {
      id: ID.lr,
      name: 'Living Room PC',
      os: 'windows',
      hostname: 'LIVINGROOM-PC',
      agentVersion: '0.9.2',
      online: true,
      lastSeen: now,
      pairedAt: now - 62 * DAY,
      accounts: [
        { user: 'imran', profileId: ID.imran, parent: false, admin: false, manual: false },
        { user: 'idris', profileId: ID.idris, parent: false, admin: false, manual: true },
        { user: 'sam', profileId: null, parent: false, admin: false, manual: false },
        { user: 'hana', profileId: null, parent: true, admin: true, manual: false },
      ],
      sessions: [
        { user: 'imran', state: 'active', since: now - 40 * MIN, admin: false },
        { user: 'idris', state: 'locked', since: now - 70 * MIN, admin: false },
        { user: 'sam', state: 'disconnected', since: now - 2 * DAY, admin: false },
        { user: 'hana', state: 'disconnected', since: now - 3 * DAY, admin: true },
      ],
      activeUser: 'imran',
      idleSec: 8,
      fg: { app: 'javaw.exe', title: 'Minecraft 1.21.4 - Singleplayer' },
      site: { host: 'minecraft.wiki', url: 'https://minecraft.wiki/w/Redstone_circuits', title: 'Redstone circuits - Minecraft Wiki', ts: now - 6 * MIN },
      used: { imran: usedImran, idris: usedIdris, sam: 1260, hana: 0 },
    },
    now,
  );
  const mb = makeDevice(
    {
      id: ID.mb,
      name: "Zaynab's MacBook",
      os: 'darwin',
      hostname: 'Zaynabs-MacBook-Air.local',
      agentVersion: '0.9.2',
      online: true,
      lastSeen: now,
      pairedAt: now - 41 * DAY,
      accounts: [
        { user: 'zaynab', profileId: ID.zaynab, parent: false, admin: false, manual: false },
        { user: 'hana', profileId: null, parent: true, admin: true, manual: false },
      ],
      sessions: [
        { user: 'zaynab', state: 'active', since: now - 28 * MIN, admin: false },
        { user: 'hana', state: 'disconnected', since: now - 9 * DAY, admin: true },
      ],
      activeUser: 'zaynab',
      idleSec: 31,
      fg: { app: 'Pages', title: 'Book report.pages' },
      site: { host: 'www.bbc.co.uk', url: 'https://www.bbc.co.uk/bitesize/articles/zjf2r2p', title: 'Equivalent fractions - Year 6 Maths - BBC Bitesize', ts: now - 11 * MIN },
      used: { zaynab: usedZaynab, hana: 0 },
      health: HEALTH_OK,
    },
    now,
  );
  const ol = makeDevice(
    {
      id: ID.ol,
      name: 'Old Laptop',
      os: 'windows',
      hostname: 'DESKTOP-4F2K9LQ',
      agentVersion: '0.9.0',
      online: false,
      lastSeen: now - 4 * DAY - 3 * 3600_000,
      pairedAt: now - 118 * DAY,
      accounts: [{ user: 'imran', profileId: ID.imran, parent: false, admin: false, manual: true }],
      sessions: [{ user: 'imran', state: 'disconnected', since: now - 4 * DAY - 3 * 3600_000, admin: false }],
      activeUser: '',
      idleSec: 0,
      fg: undefined,
      site: undefined,
      used: { imran: 2640 },
    },
    now,
  );
  S.devices = [lr, mb, ol];
  const devById = { [ID.lr]: lr, [ID.mb]: mb, [ID.ol]: ol };

  // ------------------------------------------------------------ events
  const raw = [];
  const push = (ts, deviceId, user, kind, data) => raw.push({ ts: Math.round(ts), deviceId, user, kind, data });
  const at = (key, hh, mm, ss = 0) => {
    const { y, m, d } = keyParts(key);
    return zonedMs(y, m, d, hh, mm, TZ, ss);
  };

  const KIDS = [
    {
      key: 'imran',
      user: 'imran',
      deviceFor: (daysAgo) => (daysAgo >= 5 && daysAgo % 2 === 1 ? ID.ol : ID.lr),
      blocks: (dow) => (dow >= 1 && dow <= 5 ? [[16, 10, 40, 65], [19, 5, 25, 50]] : [[10, 20, 60, 90], [14, 40, 45, 80], [19, 30, 30, 50]]),
    },
    {
      key: 'zaynab',
      user: 'zaynab',
      deviceFor: () => ID.mb,
      blocks: (dow) => (dow >= 1 && dow <= 5 ? [[16, 0, 30, 50], [18, 45, 15, 30]] : [[9, 45, 40, 60], [15, 10, 40, 60]]),
    },
    {
      key: 'idris',
      user: 'idris',
      deviceFor: () => ID.lr,
      blocks: (dow) => (dow >= 1 && dow <= 4 ? [[16, 30, 50, 70]] : [[9, 0, 40, 55], [14, 0, 30, 45]]),
    },
  ];

  const wl = (os) => (os === 'windows' ? 'Chrome' : 'Safari');

  function genBlock(kid, deviceId, t0, t1, opt) {
    const cat = CATALOG[kid.key];
    const os = devById[deviceId].os;
    const user = kid.user;
    const browserApp = cat.browser[os];
    push(t0, deviceId, user, 'session', { state: 'login' });
    let t = t0 + rng.int(25, 80) * 1000;
    let appAt = t0 + rng.int(7, 11) * MIN;
    let lastApp = t0;

    const appEvent = (ts) => {
      const secs = Math.max(30, Math.round(((ts - lastApp) / 1000) * rng.float(0.7, 0.95)));
      lastApp = ts;
      if (rng.chance(0.5) || cat.apps.length === 0) {
        const s = rng.pick(cat.sites);
        push(ts, deviceId, user, 'app', { app: browserApp, title: s.title, seconds: secs });
      } else {
        const a = rng.pick(cat.apps);
        push(ts, deviceId, user, 'app', { app: a.app, title: a.title, seconds: secs });
      }
    };

    while (t < t1 - 20_000) {
      const r = rng.next();
      if (r < 0.5) pushWeb(deviceId, user, cat, os, t);
      else if (r < 0.64 && cat.searches.length) pushSearch(deviceId, user, cat, t);
      else if (r < 0.74 && cat.blocks.length) pushBlock(deviceId, user, cat, t);
      else pushWeb(deviceId, user, cat, os, t);
      t += rng.int(35, 280) * 1000;
      while (appAt <= t && appAt < t1) {
        appEvent(appAt);
        appAt += rng.int(7, 11) * MIN;
      }
    }
    if (t1 - lastApp > 3 * MIN) appEvent(t1 - 10_000);

    if (!opt.clamped) {
      if (opt.forced) {
        push(t1, deviceId, user, 'session', { state: 'forced-lock', why: opt.forced });
        push(t1 + rng.int(60, 180) * 1000, deviceId, user, 'session', { state: 'logout' });
      } else push(t1, deviceId, user, 'session', { state: 'logout' });
    }

  }

  function pushWeb(deviceId, user, cat, os, ts) {
    const s = rng.pick(cat.sites);
    const decrypted = rng.chance(0.78);
    push(ts, deviceId, user, 'web', {
      host: s.host,
      url: decrypted ? `https://${s.host}${s.path}` : `https://${s.host}/`,
      title: decrypted ? s.title : '',
      decrypted,
      browser: wl(os),
    });
  }
  function pushSearch(deviceId, user, cat, ts) {
    const [engine, query] = rng.pick(cat.searches);
    push(ts, deviceId, user, 'search', { engine, query, url: SEARCH_URL[engine](query) });
  }
  function pushBlock(deviceId, user, cat, ts) {
    const b = rng.pick(cat.blocks);
    const data = { host: b.host, url: `https://${b.host}${b.path}`, reason: b.reason, detail: b.detail, askable: b.askable };
    if (b.dns) data.source = 'dns';
    push(ts, deviceId, user, 'block', data);
  }

  let forcedWindowUsed = false;
  let parentLockUsed = false;
  for (let daysAgo = 9; daysAgo >= 0; daysAgo--) {
    const key = addDaysKey(todayKey, -daysAgo);
    const dow = dowOfKey(key);
    for (const kid of KIDS) {
      const prof = byKey[kid.key];
      const limit = prof.schedule[dow].limitMin;
      let cum = 0;
      let done = 0;
      kid.blocks(dow).forEach(([hh, mm, dmin, dmax], bi) => {
        const t0 = at(key, hh, mm + rng.int(-8, 12), rng.int(0, 50));
        if (t0 >= now - 6 * MIN) return;
        let dur = rng.int(dmin, dmax);
        let forced = '';
        const lastBlock = bi === kid.blocks(dow).length - 1;
        if (kid.key === 'imran' && lastBlock && dow <= 4 && daysAgo >= 2 && !forcedWindowUsed) {
          forcedWindowUsed = true;
          dur = Math.round((at(key, 20, 30) - t0) / MIN);
          forced = 'schedule';
        } else if (cum + dur >= limit) {
          dur = limit - cum;
          forced = 'limit';
        }
        if (dur < 8) return;
        if (kid.key === 'zaynab' && daysAgo === 2 && bi === 0 && !parentLockUsed) {
          parentLockUsed = true;
          dur = Math.max(dur, 75);
        }
        let t1 = t0 + dur * MIN;
        let clamped = false;
        if (t1 > now - 2 * MIN) {
          t1 = now - 2 * MIN;
          clamped = true;
        }
        const dev = kid.deviceFor(daysAgo);
        genBlock(kid, dev, t0, t1, { daysAgo, clamped, forced });
        if (kid.key === 'zaynab' && daysAgo === 2 && bi === 0 && !clamped) {
          push(t0 + 28 * MIN, dev, kid.user, 'session', { state: 'forced-lock', why: 'parent' });
          push(t0 + 49 * MIN, dev, kid.user, 'session', { state: 'unlock' });
        }
        cum += dur;
        done += Math.round(((t1 - t0) / 1000) * 0.9);
      });
      if (daysAgo > 0) S.usageDays[prof.id][key] = done;
    }
  }

  // Hand-placed events: flagged searches, alerts, tamper, an unassigned account.
  const day = (n) => addDaysKey(todayKey, -n);
  const flaggedSearch = (key, hh, mm, kid, item, deviceId) => {
    const ts = at(key, hh, mm);
    push(ts, deviceId, kid, 'search', { engine: item.engine, query: item.query, url: SEARCH_URL[item.engine](item.query) });
    push(ts + 1500, deviceId, kid, 'alert', { reason: 'keyword', term: item.term, source: 'search', detail: item.query, ...(item.pack ? { pack: item.pack } : {}) });
  };
  flaggedSearch(day(4), 19, 35, 'imran', CATALOG.imran.flagged[0], ID.lr);
  flaggedSearch(day(7), 17, 5, 'imran', CATALOG.imran.flagged[1], ID.ol);
  flaggedSearch(day(2), 16, 42, 'zaynab', CATALOG.zaynab.flagged[0], ID.mb);
  push(at(day(6), 18, 20), ID.ol, 'imran', 'tamper', { detail: 'System proxy was changed and restored' });
  push(at(day(3), 17, 5), ID.lr, 'imran', 'tamper', { detail: 'Local certificate was removed and reinstalled' });
  push(at(day(1), 15, 55), ID.mb, 'zaynab', 'tamper', { detail: 'Harbor helper was stopped and restarted' });
  for (const [n, hh, mm] of [[2, 20, 10], [5, 18, 40]]) {
    const t0 = at(day(n), hh, mm);
    const cat = CATALOG.sam;
    push(t0, ID.lr, 'sam', 'session', { state: 'login' });
    for (let i = 0; i < 4; i++) pushWeb(ID.lr, 'sam', cat, 'windows', t0 + (2 + i * 5) * MIN);
    pushSearch(ID.lr, 'sam', cat, t0 + 12 * MIN);
    push(t0 + 26 * MIN, ID.lr, 'sam', 'session', { state: 'logout' });
  }

  // Requests (with the events the real server would have written).
  const reqs = [
    { p: 'zaynab', dev: ID.mb, host: 'canva.com', url: 'https://www.canva.com/', title: 'Canva: Visual Suite for Everyone', note: 'Can I use Canva for my ocean animals poster?', ago: 9 * MIN, fin: { status: 'allowed', duration: '1h', after: 3 * MIN } },
    { p: 'zaynab', dev: ID.mb, host: 'duolingo.com', url: 'https://www.duolingo.com/', title: 'Duolingo - Learn Arabic', note: 'Mama said I can practise my Arabic', ago: 8 * DAY, fin: { status: 'allowed', duration: 'always', after: 40 * MIN } },
    { p: 'zaynab', dev: ID.mb, host: 'scratch.mit.edu', url: 'https://scratch.mit.edu/', title: 'Scratch - Imagine, Program, Share', note: 'I want to learn coding', ago: 3 * DAY + 2 * 3600_000, fin: { status: 'denied', duration: '', after: 95 * MIN } },
    { p: 'zaynab', dev: ID.mb, host: 'youtube.com', url: 'https://www.youtube.com/', title: 'YouTube', note: 'Origami tutorial for school', ago: 5 * DAY + 3 * 3600_000, fin: { status: 'denied', duration: '', after: 20 * MIN } },
    { p: 'imran', dev: ID.lr, host: 'discord.com', url: 'https://discord.com/channels/@me', title: 'Discord - Group Chat for Friends', note: 'Group chat for the robotics club, everyone is on it', ago: 12 * MIN, fin: null },
    { p: 'imran', dev: ID.lr, host: 'twitch.tv', url: 'https://www.twitch.tv/directory/game/Minecraft', title: 'Minecraft - Twitch', note: 'Watching a speedrun for 5 mins', ago: 5 * DAY + 4 * 3600_000, fin: { status: 'allowed', duration: '1h', after: 7 * MIN } },
    { p: 'imran', dev: ID.lr, host: 'reddit.com', url: 'https://www.reddit.com/r/Minecraft/', title: 'r/Minecraft', note: 'For a build idea', ago: 2 * DAY + 5 * 3600_000, fin: { status: 'denied', duration: '', after: 3 * 3600_000 } },
    { p: 'imran', dev: ID.lr, host: 'instagram.com', url: 'https://www.instagram.com/', title: 'Instagram', note: '', ago: 6 * DAY + 6 * 3600_000, fin: { status: 'expired', duration: '', after: DAY } },
    { p: 'idris', dev: ID.lr, host: 'youtube.com', url: 'https://www.youtube.com/', title: 'YouTube', note: 'dino video pls', ago: 2 * DAY + 9 * 3600_000, fin: { status: 'allowed', duration: '15m', after: 6 * MIN } },
    { p: 'idris', dev: ID.lr, host: 'roblox.com', url: 'https://www.roblox.com/games', title: 'Roblox', note: 'my friend plays it', ago: 4 * DAY + 7 * 3600_000, fin: { status: 'denied', duration: '', after: 50 * MIN } },
  ];
  for (const r of reqs) {
    const prof = byKey[r.p];
    const createdAt = Math.round(now - r.ago);
    const row = {
      id: `rq_${rng.id(8)}`,
      profileId: prof.id,
      profileName: prof.name,
      deviceId: r.dev,
      deviceName: devById[r.dev].name,
      host: r.host,
      url: r.url,
      title: r.title,
      note: r.note,
      kind: 'site',
      minutes: 0,
      status: r.fin ? r.fin.status : 'pending',
      duration: r.fin?.duration ?? '',
      createdAt,
      decidedAt: 0,
      decidedBy: '',
    };
    const user = prof.name.toLowerCase();
    const reason = prof.mode === 'approved' ? 'not-approved' : 'ask-list';
    push(createdAt - 25_000, r.dev, user, 'block', { host: `www.${r.host}`, url: r.url, reason, detail: '', askable: true });
    push(createdAt, r.dev, user, 'request', { requestId: row.id, host: r.host, status: 'pending', duration: '', decidedBy: '' });
    if (r.fin) {
      row.decidedAt = createdAt + r.fin.after;
      if (r.fin.status !== 'expired') {
        row.decidedBy = 'Hana Rahman';
        push(row.decidedAt, r.dev, user, 'request', { requestId: row.id, host: r.host, status: row.status, duration: row.duration, decidedBy: 'Hana Rahman' });
        if (r.fin.status === 'allowed') addGrant(prof, r.host, r.fin.duration, row.decidedAt);
      }
    }
    S.requests.push(row);
  }
  const timeReqs = [
    { p: 'idris', dev: ID.lr, minutes: 30, note: 'can I finish my game level please', ago: 4 * MIN, fin: null },
    { p: 'imran', dev: ID.lr, minutes: 30, note: 'homework needs the computer', ago: 3 * DAY + 4 * 3600_000, fin: { status: 'allowed', minutes: 30, after: 11 * MIN } },
    { p: 'idris', dev: ID.lr, minutes: 15, note: '', ago: 6 * DAY + 2 * 3600_000, fin: { status: 'denied', minutes: 0, after: 25 * MIN } },
  ];
  for (const r of timeReqs) {
    const prof = byKey[r.p];
    const createdAt = Math.round(now - r.ago);
    const row = {
      id: `rq_${rng.id(8)}`,
      profileId: prof.id,
      profileName: prof.name,
      deviceId: r.dev,
      deviceName: devById[r.dev].name,
      host: '',
      url: '',
      title: '',
      note: r.note,
      kind: 'time',
      minutes: r.fin ? r.fin.minutes : r.minutes,
      status: r.fin ? r.fin.status : 'pending',
      duration: '',
      createdAt,
      decidedAt: r.fin ? createdAt + r.fin.after : 0,
      decidedBy: r.fin ? 'Hana Rahman' : '',
    };
    const user = prof.name.toLowerCase();
    push(createdAt, r.dev, user, 'request', { requestId: row.id, host: '', status: 'pending', duration: '', decidedBy: '' });
    if (r.fin) push(row.decidedAt, r.dev, user, 'request', { requestId: row.id, host: '', status: row.status, duration: '', decidedBy: 'Hana Rahman' });
    S.requests.push(row);
  }
  for (const p of profs) p.grants = activeGrants(p, now);

  // Order, number and attach profile ids.
  raw.sort((a, b) => a.ts - b.ts);

  for (const e of raw) {
    const dev = devById[e.deviceId];
    S.events.push({
      seq: ++S.seq,
      deviceId: e.deviceId,
      deviceName: dev.name,
      profileId: accountOf(dev, e.user)?.profileId ?? '',
      user: e.user,
      ts: e.ts,
      kind: e.kind,
      data: e.data,
    });
  }

  // Live sessions start at the last login event of that user on that device.
  for (const dev of S.devices) {
    if (!dev.online) continue;
    for (const s of dev.state.sessions) {
      if (s.state === 'disconnected') continue;
      for (let i = S.events.length - 1; i >= 0; i--) {
        const e = S.events[i];
        if (e.deviceId === dev.id && e.user === s.user && e.kind === 'session' && e.data.state === 'login') {
          s.since = e.ts;
          break;
        }
      }
    }
  }
  for (const dev of S.devices) syncDevice(dev, now, true);

  return S;
}

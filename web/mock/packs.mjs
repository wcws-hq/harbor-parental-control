// Word packs for the mock. The pack list, defaults and words are read from the
// real server sources under internal/lists, so the mock cannot drift from them.

import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { HttpError } from './util.mjs';

const dir = new URL('../../internal/lists/', import.meta.url);
const read = (name) => readFileSync(fileURLToPath(new URL(name, dir)), 'utf8');

const source = read('packs.go');
export const PACKS_VERSION = Number(/const PacksVersion = (\d+)/.exec(source)?.[1]);
export const PACKS = [...source.matchAll(/\{"([a-z-]+)", "([^"]+)", "([^"]+)", Mode(Off|Alert|Block), (true|false)\}/g)].map((m) => ({
  id: m[1],
  label: m[2],
  description: m[3],
  defaultMode: m[4].toLowerCase(),
  alertOnly: m[5] === 'true',
}));
if (PACKS.length === 0 || !Number.isInteger(PACKS_VERSION)) throw new Error('mock: cannot read internal/lists/packs.go');

const wordsOf = (id) => [
  ...new Set(
    read(`packs/${id}.txt`)
      .split('\n')
      .map((l) => l.trim())
      .filter((l) => l && !l.startsWith('#')),
  ),
].sort();
const BUILTIN = Object.fromEntries(PACKS.map((p) => [p.id, wordsOf(p.id)]));

export const MODES = ['off', 'alert', 'block'];
const bad = (msg) => new HttpError(400, msg);

export const packById = (id) => PACKS.find((p) => p.id === id) ?? null;
export const defaultModes = () => Object.fromEntries(PACKS.map((p) => [p.id, p.defaultMode]));

/** The mode of every pack for a child: stored choices over the defaults. */
export function modesOf(profile) {
  const out = defaultModes();
  for (const [id, mode] of Object.entries(profile.keywordPacks ?? {})) {
    const pack = packById(id);
    if (pack && MODES.includes(mode) && !(pack.alertOnly && mode === 'block')) out[id] = mode;
  }
  return out;
}

/** Validates a partial keywordPacks body and returns the merged choices. */
export function mergeModes(profile, body) {
  if (!body || typeof body !== 'object' || Array.isArray(body)) throw bad('keywordPacks must be an object');
  const next = modesOf(profile);
  for (const [id, mode] of Object.entries(body)) {
    const pack = packById(id);
    if (!pack) throw bad(`"${id.slice(0, 40)}" is not a known word list.`);
    if (!MODES.includes(mode)) throw bad(`Set the ${pack.label} word list to off, alert or block.`);
    if (pack.alertOnly && mode === 'block') throw bad(`The ${pack.label} word list can be off or alert. It never blocks, so a child can still look for help.`);
    next[id] = mode;
  }
  return next;
}

/** Edits that still change the built-in words, sorted. */
function normalize(id, edit) {
  const base = new Set(BUILTIN[id]);
  return {
    added: [...new Set(edit.added)].filter((w) => !base.has(w)).sort(),
    removed: [...new Set(edit.removed)].filter((w) => base.has(w)).sort(),
  };
}

export function effectiveWords(S, id) {
  const e = normalize(id, S.packEdits[id] ?? { added: [], removed: [] });
  const gone = new Set(e.removed);
  return [...BUILTIN[id].filter((w) => !gone.has(w)), ...e.added].sort();
}

export function packOut(S, pack, withWords) {
  const e = normalize(pack.id, S.packEdits[pack.id] ?? { added: [], removed: [] });
  const words = effectiveWords(S, pack.id);
  const out = {
    id: pack.id,
    label: pack.label,
    description: pack.description,
    defaultMode: pack.defaultMode,
    alertOnly: pack.alertOnly,
    count: words.length,
    added: e.added,
    removed: e.removed,
  };
  if (withWords) out.words = words;
  return out;
}

const cleanList = (v, field) => {
  if (!Array.isArray(v)) throw bad(`${field} must be a list`);
  if (v.length > 500) throw bad(`The ${field} list can hold at most 500 words.`);
  const out = [];
  for (const item of v) {
    if (typeof item !== 'string') throw bad(`${field} must contain only text`);
    const w = item.trim().toLowerCase();
    if (w.length > 80) throw bad('A word is too long (limit 80 characters).');
    if (w && !out.includes(w)) out.push(w);
  }
  return out;
};

/** Mirrors PUT /api/keyword-packs/{id}. */
export function saveEdit(S, id, body) {
  const added = cleanList(body.added ?? [], 'added words');
  const removed = cleanList(body.removed ?? [], 'removed words');
  for (const w of added) {
    if (w.length < 2) throw bad('A word needs at least 2 letters.');
    if (removed.includes(w)) throw bad(`"${w}" cannot be both added and removed.`);
  }
  for (const w of removed) if (!BUILTIN[id].includes(w)) throw bad(`"${w}" is not a word of this list, so it cannot be removed.`);
  const next = normalize(id, { added, removed });
  if (next.added.length + next.removed.length === 0) delete S.packEdits[id];
  else S.packEdits[id] = next;
}

/** Alert words in effect for a child: the child's own plus the packs set to alert or block. */
export function alertWords(S, profile) {
  const out = new Set(profile.alertKeywords);
  for (const [id, mode] of Object.entries(modesOf(profile))) {
    if (mode !== 'off') for (const w of effectiveWords(S, id)) out.add(w);
  }
  return [...out];
}

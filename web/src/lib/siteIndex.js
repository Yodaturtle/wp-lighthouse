// The settings of a site as a flat list for searching: every field of every plugin with the
// tab and section it is in. The forms are read from the site once and kept for a while.
import { get } from './api.js';

const KEEP_MS = 10 * 60 * 1000;
const cache = new Map(); // site id -> { at, promise }

// Runs fn over the list with at most limit calls at the same time.
async function eachLimited(list, limit, fn) {
  const out = new Array(list.length);
  let next = 0;
  const worker = async () => {
    while (next < list.length) {
      const i = next++;
      out[i] = await fn(list[i]);
    }
  };
  await Promise.all(Array.from({ length: Math.min(limit, list.length) }, worker));
  return out;
}

async function build(siteId) {
  const base = `/api/sites/${encodeURIComponent(siteId)}/settings`;
  const list = (await get(base + '?index=1', { quiet: true })).providers || [];
  const full = await eachLimited(list, 3, async (p) => {
    if (!p.partial) return p;
    try {
      return ((await get(`${base}?plugin=${encodeURIComponent(p.slug)}`, { quiet: true })).providers || []).find((x) => x.slug === p.slug) || null;
    } catch {
      return null;
    }
  });
  const out = [];
  for (const p of full) {
    if (!p) continue;
    const tabs = p.tabs || [];
    for (const f of p.fields || []) {
      const tab = tabs.find((t) => t.key === (f.tab || tabs[0]?.key));
      const section = (p.sections || []).find((x) => x.key === f.section);
      out.push({ plugin: p.slug, pluginTitle: p.title, tab: tab?.key || '', tabLabel: tab?.label || '', section: section?.label || '', key: f.key, label: f.label || f.key, help: f.help || '' });
    }
  }
  return out;
}

// settingsIndex returns the fields of all plugins of a site that share their settings.
export function settingsIndex(siteId) {
  const hit = cache.get(siteId);
  if (hit && Date.now() - hit.at < KEEP_MS) return hit.promise;
  const promise = build(siteId).catch((err) => {
    cache.delete(siteId);
    throw err;
  });
  cache.set(siteId, { at: Date.now(), promise });
  return promise;
}

// forgetSettingsIndex drops what was read, for example after settings were saved.
export function forgetSettingsIndex(siteId) {
  cache.delete(siteId);
}

// Words are compared without case and without accents; ß counts as ss.
export const fold = (s) => String(s || '').toLowerCase().normalize('NFD').replace(/[̀-ͯ]/g, '').replace(/ß/g, 'ss');

// score tells how well an entry fits the words typed: 0 for not at all, more for a better fit.
export function score(words, label, extra = '') {
  const l = fold(label);
  const e = fold(extra);
  let total = 0;
  for (const w of words) {
    if (l.startsWith(w)) total += 6;
    else if (l.split(/[\s\-–/(),.]+/).some((part) => part.startsWith(w))) total += 4;
    else if (l.includes(w)) total += 3;
    else if (e.includes(w)) total += 1;
    else return 0;
  }
  return total;
}

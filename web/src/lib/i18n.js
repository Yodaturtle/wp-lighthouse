// Texts of the interface. Every text is looked up by its key in the language file
// (internal/lang/<language>.json, shared with the server) through i18next; {name} in a text is filled from the parameters.
import i18next from 'i18next';
import de from '../../../internal/lang/de.json';
import en from '../../../internal/lang/en.json';

// The languages there are; a text another language lacks is shown in the first one.
export const languages = ['de', 'en'];
const stored = 'lh_language';

function remembered() {
  try {
    return localStorage.getItem(stored) || '';
  } catch {
    return '';
  }
}

// The language of the interface. Texts are read while the modules load, so it is settled before
// anything else: what this browser used last, otherwise the language of the browser. Once the
// instance has said which language applies (useLanguage), the page loads again if that is another one.
export const language = (() => {
  const last = remembered();
  if (languages.includes(last)) return last;
  const browser = typeof navigator !== 'undefined' ? (navigator.language || '').slice(0, 2).toLowerCase() : '';
  return languages.includes(browser) ? browser : 'en';
})();

// The locale for dates, numbers and sorting.
export const locale = { de: 'de-DE', en: 'en-GB' }[language];

// useLanguage makes the interface speak the given language: nothing happens if it already
// does, otherwise the choice is remembered and the page loads again in it.
export function useLanguage(code) {
  if (!languages.includes(code) || code === language) return false;
  try {
    localStorage.setItem(stored, code);
  } catch {
    return false;
  }
  location.reload();
  return true;
}

i18next.init({
  lng: language,
  fallbackLng: 'de',
  resources: { de: { translation: de }, en: { translation: en } },
  // The language files are part of the bundle: ready at once, no loading.
  initAsync: false,
  initImmediate: false,
  // Texts keep their braces: {name}. Svelte escapes what it shows, so i18next does not.
  interpolation: { prefix: '{', suffix: '}', escapeValue: false, nestingPrefix: '\u0000$t(', nestingSuffix: ')\u0000' },
  nsSeparator: false,
  returnNull: false
});

// tr('common.save') or tr('common.failed_of_total', { failed: 2, total: 5 }). An unknown key shows
// itself, so a gap is visible.
export function tr(key, params) {
  return i18next.t(key, params);
}

if (typeof document !== 'undefined') document.documentElement.lang = language;

// Texts the server stored or passed on may be references to the language pack: "@" + key,
// then a space and the values as JSON. txt() shows them in the language in use; any other
// text (older entries, answers of sites) is shown as it is.
const refPattern = /^@([a-z][a-z0-9_]*\.[a-z0-9_]+)(?: (\{[\s\S]*\}))?$/;
export function txt(value) {
  if (typeof value !== 'string') return value ?? '';
  const m = refPattern.exec(value);
  if (!m || !(i18next.exists(m[1]) || i18next.exists(m[1] + '_other'))) return value;
  let params = {};
  if (m[2]) {
    try {
      params = JSON.parse(m[2]);
    } catch {
      return value;
    }
  }
  // A value may itself be a reference, or a list of them shown separated by commas.
  for (const k of Object.keys(params)) {
    if (typeof params[k] === 'string') params[k] = txt(params[k]);
    else if (Array.isArray(params[k])) params[k] = params[k].map(txt).join(', ');
  }
  return tr(m[1], params);
}

// Every answer of the server passes through localize(): references anywhere in it become
// texts, so pages show what the server stored without knowing which fields hold texts.
export function localize(value) {
  if (typeof value === 'string') return value.charCodeAt(0) === 64 ? txt(value) : value;
  if (Array.isArray(value)) {
    for (let i = 0; i < value.length; i++) value[i] = localize(value[i]);
    return value;
  }
  if (value && typeof value === 'object') {
    for (const k of Object.keys(value)) value[k] = localize(value[k]);
  }
  return value;
}

// Reads one value back out of a text the server rendered from a key of the pack, e.g. the
// address in a finding: valueIn('checks.proxy_seen', text, 'address').
export function valueIn(key, text, name) {
  const raw = i18next.getResource(language, 'translation', key) || '';
  const at = raw.indexOf('{' + name + '}');
  if (at < 0 || typeof text !== 'string') return '';
  const esc = (s) => s.replace(/[.*+?^$()|[\]\\]/g, '\\$&').replace(/\{[a-z_]+\}/g, '.*?');
  const after = raw.slice(at + name.length + 2).split('{')[0];
  const m = new RegExp(esc(raw.slice(0, at)) + '(\\S+?)' + esc(after)).exec(text);
  return m ? m[1] : '';
}

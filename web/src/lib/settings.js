import { tr } from './i18n.js';
// Helpers for the settings forms of plugins (settings interface of the connector).

/** Words of a search, in lower case. */
export const words = (q) => String(q || '').toLowerCase().split(/\s+/).filter(Boolean);

/**
 * Choices matching a search: every word must occur in the label or the hint. Hits at the start
 * of a word come first, then the rest in their order.
 */
export function matchChoices(items, query) {
  const ws = words(query);
  if (!ws.length) return items;
  const scored = [];
  items.forEach((item, i) => {
    const text = `${item.label} ${item.hint || ''}`.toLowerCase();
    if (!ws.every((w) => text.includes(w))) return;
    const starts = ws.filter((w) => new RegExp(`(^|[\\s/\\-_.])${w.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}`).test(text)).length;
    const label = item.label.toLowerCase().startsWith(ws[0]) ? 1 : 0;
    scored.push({ item, i, rank: label * 100 + starts });
  });
  return scored.sort((a, b) => b.rank - a.rank || a.i - b.i).map((x) => x.item);
}

/** Text of one cell of a list of rows. */
export function cellText(column, value, labelOf) {
  if (column.type === 'bool') return value ? column.label : '';
  if (value === '' || value === null || value === undefined) return '';
  if (column.type === 'select') return labelOf(column, value);
  return String(value);
}

/** Text of a row: its cells with a value, joined. */
export function rowText(field, row, labelOf) {
  return field.columns.map((c) => cellText(c, row?.[c.key], labelOf)).filter(Boolean).join(' · ') || tr('settings.empty_row');
}

/** A row without anything in it. */
export const emptyRow = (row) => Object.values(row || {}).every((v) => v === '' || v === false || v === null || v === undefined);

/** Rows as they are saved: without empty ones. */
export const cleanRows = (rows) => (rows || []).filter((r) => !emptyRow(r));

/**
 * What changed between two lists of rows, row by row: added, removed, changed (same identity,
 * other content) and moved. The identity of a row is given by its unique columns, otherwise by
 * its whole content.
 */
export function rowsDiff(field, before, after) {
  const idOf = (r) => JSON.stringify(field.unique?.length ? field.unique.map((k) => r[k] ?? '') : field.columns.map((c) => r[c.key] ?? ''));
  const old = cleanRows(before);
  const now = cleanRows(after);
  const oldIds = old.map(idOf);
  const newIds = now.map(idOf);
  const out = [];
  old.forEach((r, i) => {
    if (!newIds.includes(oldIds[i])) out.push({ kind: 'removed', row: r });
  });
  // Rows that kept their order among each other stay; the others count as moved.
  const kept = stable(oldIds.filter((id) => newIds.includes(id)), newIds.filter((id) => oldIds.includes(id)));
  now.forEach((r, i) => {
    const id = newIds[i];
    if (!oldIds.includes(id)) {
      out.push({ kind: 'added', row: r });
      return;
    }
    const prev = old[oldIds.indexOf(id)];
    if (JSON.stringify(field.columns.map((c) => prev[c.key])) !== JSON.stringify(field.columns.map((c) => r[c.key]))) out.push({ kind: 'changed', row: r, before: prev });
    else if (!kept.has(id)) out.push({ kind: 'moved', row: r, position: i + 1 });
  });
  return out;
}

/** The longest run of ids two orders share (longest common subsequence). */
function stable(a, b) {
  const n = a.length;
  const m = b.length;
  const len = Array.from({ length: n + 1 }, () => new Array(m + 1).fill(0));
  for (let i = n - 1; i >= 0; i--) for (let j = m - 1; j >= 0; j--) len[i][j] = a[i] === b[j] ? len[i + 1][j + 1] + 1 : Math.max(len[i + 1][j], len[i][j + 1]);
  const out = new Set();
  for (let i = 0, j = 0; i < n && j < m; ) {
    if (a[i] === b[j]) {
      out.add(a[i]);
      i++;
      j++;
    } else if (len[i + 1][j] >= len[i][j + 1]) i++;
    else j++;
  }
  return out;
}

/** Name of a right of the application. */
export const rightText = (v) =>
  ({ read: tr('settings.level_read'), update: tr('settings.level_maintain'), manage: tr('settings.level_manage'), login: tr('common.backend_login'), repository: tr('settings.maintain_repo'), sysadmin: tr('settings.sysadmin') })[v] || v;

/** Label of a kind of group or role of the identity provider. */
export const claimKind = (type) =>
  ({ group: tr('common.group'), 'realm-role': tr('signin_mappings.kind_realm_role'), 'client-role': tr('signin_mappings.kind_client_role'), 'app-role': tr('signin_mappings.kind_app_role') })[type] || '';

// The names a tab with a privacy report goes by; the server knows the same list.
const PRIVACY_TABS = ['privacy', 'dsgvo', 'datenschutz', 'gdpr'];

/**
 * Whether a tab of a plugin holds its privacy report: it goes by one of the names above and
 * only shows things. A tab of that name with settings in it (the privacy page of WordPress) is none.
 */
export function isPrivacyTab(provider, key) {
  const tab = provider?.tabs?.find((t) => t.key === key);
  if (!tab || !(PRIVACY_TABS.includes(String(tab.key).trim().toLowerCase()) || PRIVACY_TABS.includes(String(tab.label).trim().toLowerCase()))) return false;
  const fields = (provider.fields || []).filter((f) => f.tab === key);
  const shown = fields.filter((f) => f.type === 'info' || (f.type === 'rows' && f.readonly));
  return shown.length > 0 && fields.every((f) => shown.includes(f) || f.type === 'action');
}

// Contrast of two colours after WCAG 2 (1 to 21); null unless both are full hex values.
const HEX = /^#[0-9a-fA-F]{6}$/;
function luminance(hex) {
  const [r, g, b] = [1, 3, 5].map((i) => {
    const c = parseInt(hex.slice(i, i + 2), 16) / 255;
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}
export function contrastRatio(a, b) {
  if (!HEX.test(a || '') || !HEX.test(b || '')) return null;
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
}

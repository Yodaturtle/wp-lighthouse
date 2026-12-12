// The context menu: a right click anywhere opens a menu with what can be done at that place.
// Its entries come from three sources, nearest first: what a page declares for an element
// (contextMenu), what the place itself shows (a table row with its buttons, a link, a value,
// the buttons of the dialog or of the page head), and a few entries that fit everywhere.
// Nothing here acts on its own: an entry runs the same control or function the page offers,
// with the same confirmations.
import { tr } from './i18n.js';
import { copyText } from './actions.js';

export const menu = $state({ open: false, x: 0, y: 0, title: '', groups: [] });

const providers = new WeakMap();

/**
 * Declares the entries of an element: use:contextMenu={() => ({ title, items })} or a plain
 * list of items. An item is { label, run, danger, disabled, hint }; a falsy item is left out.
 */
export function contextMenu(node, provider) {
  if (provider) providers.set(node, provider);
  return {
    update(next) {
      if (next) providers.set(node, next);
      else providers.delete(node);
    },
    destroy() {
      providers.delete(node);
    }
  };
}

// Inputs nothing is typed into; they get the menu like any other control.
const untyped = new Set(['checkbox', 'radio', 'button', 'submit', 'reset', 'file', 'range', 'color', 'image']);

const clip = (text, max = 36) => (text.length > max ? text.slice(0, max - 1).trimEnd() + '…' : text);
// The text of a control; one made of several parts is named by its title where it has one.
const labelOf = (el) => {
  const text = (el.innerText || '').replace(/\s+/g, ' ').trim();
  const named = el.getAttribute('aria-label') || el.getAttribute('title') || '';
  return text && (text.length <= 48 || !named) ? text : named || text;
};
const visible = (el) => !!el && el.getClientRects().length > 0;
const disabledOf = (el) => el.disabled === true || el.getAttribute('aria-disabled') === 'true';

// The actions behind an "Actions" button count like the buttons they are written as.
const inActions = (el) => !!el.closest('.action-items');

/** An entry that presses a control of the page. */
function press(el, label = labelOf(el)) {
  if (!label || !(visible(el) || inActions(el))) return null;
  return { label: clip(label, 48), el, danger: el.classList.contains('danger'), disabled: disabledOf(el), hint: disabledOf(el) ? el.getAttribute('title') || '' : '', run: () => el.click() };
}

/** The controls inside a container, in their order. */
function controls(container) {
  if (!container) return [];
  return [...container.querySelectorAll('button, a.btn')].filter((el) => !el.closest('.combo, .ctx-menu') && !el.hasAttribute('data-actions')).map((el) => press(el));
}

/** The actions of a list: those for the chosen rows, or (whole) those under a further heading. */
function listActions(box, whole) {
  const out = [];
  let group = 0;
  for (const el of box?.querySelectorAll('button, a.btn, [data-menu-heading]') || []) {
    if (el.hasAttribute('data-menu-heading')) group++;
    else if (group > 1 === whole) out.push(press(el));
  }
  return out;
}

function rowItems(row, target) {
  const items = [];
  if (row.classList.contains('clickable') && row.dataset.row !== 'pick') items.push({ label: tr('common.open'), el: row, run: () => row.click() });
  const box = row.querySelector('td.sel input[type=checkbox]');
  if (box) items.push({ label: box.checked ? tr('menu.unselect') : tr('menu.select'), el: box, run: () => box.click() });
  // The button that opens this very menu is not an entry of it.
  for (const el of row.querySelectorAll('td.actions button:not([data-more]), td.actions a')) items.push(press(el));
  const cell = target.closest('td');
  const text = cell && !cell.classList.contains('actions') && !cell.classList.contains('sel') ? (cell.innerText || '').replace(/\s+/g, ' ').trim() : '';
  if (text && text !== '–') items.push({ label: tr('menu.copy_value', { value: clip(text, 28) }), run: () => copyText(text) });
  return items;
}

function linkItems(link) {
  const href = link.href;
  const inApp = link.getAttribute('href').startsWith('#');
  return [
    inApp ? { label: tr('common.open'), el: link, run: () => link.click() } : null,
    { label: tr('menu.open_new_tab'), run: () => window.open(href, '_blank', 'noopener') },
    { label: tr('menu.copy_address'), run: () => copyText(href) }
  ];
}

/** The topmost dialog, if one is open. */
function topDialog() {
  const all = document.querySelectorAll('.overlay .dialog');
  return all.length ? all[all.length - 1] : null;
}

/** What fits everywhere; with all = false only the way back and reloading. */
function general(all) {
  const theme = all ? document.querySelector('.sidebar-foot .icon-btn') : null;
  const account = all ? document.querySelector('.sidebar-foot .account') : null;
  return [
    window.history.length > 1 ? { label: tr('common.back'), run: () => window.history.back() } : null,
    all && document.getElementById('quick-search') ? { label: tr('menu.search'), run: () => window.dispatchEvent(new Event('lh-quick-search')) } : null,
    { label: tr('menu.reload'), run: () => window.location.reload() },
    theme ? press(theme, theme.getAttribute('title')) : null,
    account ? press(account, tr('shell.my_account')) : null
  ];
}

/**
 * Builds the menu for a right click. Returns null where the menu of the browser stays:
 * in fields one types into, where it offers pasting and spelling.
 */
export function buildMenu(event) {
  const target = event.target instanceof Element ? event.target : event.target?.parentElement;
  if (!target || target.closest('.ctx-menu')) return null;
  const field = target.closest('input, textarea, [contenteditable=""], [contenteditable="true"]');
  if (field && !(field instanceof HTMLInputElement && untyped.has(field.type))) return null;

  const groups = [];
  const seen = new Set(); // controls and labels already in the menu: nothing appears twice
  let title = '';
  const add = (items) => {
    const list = [];
    for (const i of items || []) {
      if (!i || !i.label || seen.has(i.label) || (i.el && seen.has(i.el))) continue;
      seen.add(i.label);
      if (i.el) seen.add(i.el);
      list.push(i);
    }
    if (list.length) groups.push(list);
  };

  const selection = window.getSelection?.();
  const marked = selection && !selection.isCollapsed ? String(selection).trim() : '';
  if (marked && selection.containsNode(target, true)) add([{ label: tr('menu.copy_selection'), run: () => copyText(marked) }]);

  const row = target.closest('table.data tbody tr');
  // Opening comes first, before what the page adds for the thing in the row.
  const lead = row && row.classList.contains('clickable') && row.dataset.row !== 'pick' ? [{ label: tr('common.open'), el: row, run: () => row.click() }] : [];
  let declared = false;

  // What the page declares, from the place of the click outwards. The nearest names the menu.
  for (let el = target; el; el = el.parentElement) {
    const provider = providers.get(el);
    const given = provider ? provider(event) : null;
    if (!given) continue;
    if (!Array.isArray(given) && given.title && !title) title = given.title;
    const items = Array.isArray(given) ? given : given.items;
    add(declared ? items : [...lead, ...items]);
    declared = true;
  }

  if (row) {
    if (!title) title = clip((row.querySelector('.strong')?.innerText || '').trim(), 48);
    add(rowItems(row, target));
    // A row that is part of the selection also offers what applies to all chosen rows.
    if (row.querySelector('td.sel input[type=checkbox]:checked')) {
      const bar = row.closest('.table-wrap')?.previousElementSibling;
      if (bar?.classList.contains('select-bar')) add([...listActions(bar.querySelector('.action-items'), false), press(bar.querySelector('[data-clear-selection]'))]);
    }
  }

  const link = target.closest('a[href]');
  const plainLink = link && !link.classList.contains('btn') ? link : null;
  if (plainLink) {
    if (!title) title = clip(labelOf(plainLink), 48);
    add(linkItems(plainLink));
  }

  const value = target.closest('code, .mono, .secret');
  const valueText = value ? (value.innerText || '').trim() : '';
  if (valueText) add([{ label: tr('common.copy'), run: () => copyText(valueText) }]);

  const control = target.closest('button, a.btn, [role="tab"]');
  const ownControl = control && !(row && row.contains(control)) ? control : null;
  if (ownControl) add([press(ownControl)]);

  // On a thing the menu is about that thing; on free space it offers what the page offers.
  const onThing = declared || !!row || !!plainLink || !!valueText || !!ownControl;
  const dialog = target.closest('.dialog') || topDialog();
  if (dialog) {
    if (!title) title = clip((dialog.querySelector('.dialog-head h2')?.innerText || '').trim(), 48);
    if (!onThing) add(controls(dialog.querySelector('.dialog-foot')));
    const close = dialog.querySelector('.dialog-head button');
    if (close) add([press(close, tr('common.close'))]);
  } else {
    if (!onThing) add([...controls(document.querySelector('main .page-actions')), ...listActions(document.querySelector('main .select-bar .action-items'), true)]);
    add(general(!onThing));
  }
  if (!groups.length) add(general(true));
  return { title, groups };
}

/** Opens the menu at the place of the event; false when the menu of the browser stays. */
export function openMenu(event) {
  const built = buildMenu(event);
  if (!built) return false;
  event.preventDefault();
  let x = event.clientX;
  let y = event.clientY;
  // Opened with the keyboard there is no pointer: the menu appears at the focused element.
  if (!x && !y) {
    const box = (document.activeElement || document.body).getBoundingClientRect();
    x = box.left + Math.min(box.width / 2, 24);
    y = box.top + Math.min(box.height, 24);
  }
  Object.assign(menu, { open: true, x, y, title: built.title, groups: built.groups });
  return true;
}

export function closeMenu() {
  if (!menu.open) return;
  menu.open = false;
  menu.groups = [];
}

// Tab bars and button bars adapt to the width without a scrollbar and without a second line.
// When not everything fits, the entries from the right move into a last entry "More" (tabs) or
// "…" (buttons) that opens a menu; when only one or two tabs would be left besides it, the tab
// bar becomes the name of the active tab with a "…" menu holding all tabs. One module serves
// every bar of the interface; it finds new bars by itself. The same menu serves the "Actions"
// button of a list (ActionMenu), which shows all its entries in the menu from the start.
import { placeFor, applyPlace } from './float.js';
import { tr } from './i18n.js';

const TABS = '.tabs, .nav';
const BUTTONS = '.page-actions, .dialog-foot';
const HIDDEN = 'data-bar-hidden';

const isTabItem = (el) => el.matches?.('.tab, .chip, .nav > a') && !el.matches('[data-bar-ui]');
const isButtonItem = (el) => el.matches?.('button, a.btn, .split') && !el.matches('[data-bar-ui]');
const activeOf = (el) => el.classList.contains('active') || el.getAttribute('aria-selected') === 'true';
const labelOf = (el) => (el.matches('.split') ? el.querySelector('button')?.innerText : el.innerText || el.getAttribute('title') || el.getAttribute('aria-label') || '').replace(/\s+/g, ' ').trim();
const isHeading = (el) => el.hasAttribute('data-menu-heading');
const disabledOf = (el) => (el.matches('.split') ? !!el.querySelector('button:disabled') : !!el.disabled || el.getAttribute('aria-disabled') === 'true');
const dangerOf = (el) => el.classList.contains('danger');
const primaryOf = (el) => el.classList.contains('primary') || !!el.querySelector?.('.primary');

let menu = null; // the one open menu: { el, bar, onKey }

function closeMenu(restoreFocus = false) {
  if (!menu) return;
  menu.el.remove();
  document.removeEventListener('keydown', menu.onKey, true);
  document.removeEventListener('mousedown', menu.onDown, true);
  window.removeEventListener('resize', menu.onResize);
  window.removeEventListener('scroll', menu.onScroll, true);
  menu.trigger?.setAttribute('aria-expanded', 'false');
  if (restoreFocus) menu.trigger?.focus?.({ preventScroll: true });
  menu = null;
}

function openMenu(trigger, entries, align = 'end') {
  closeMenu();
  const el = document.createElement('ul');
  el.className = 'bar-menu';
  el.setAttribute('role', 'menu');
  let first = null;
  entries.forEach((item, i) => {
    const li = document.createElement('li');
    if (isHeading(item)) {
      li.setAttribute('role', 'presentation');
      li.className = 'heading';
      li.textContent = labelOf(item);
      el.appendChild(li);
      return;
    }
    li.setAttribute('role', 'menuitem');
    li.tabIndex = -1;
    li.textContent = labelOf(item);
    if (activeOf(item)) li.classList.add('active');
    if (dangerOf(item)) li.classList.add('danger');
    if (dangerOf(item) && i > 0 && !dangerOf(entries[i - 1]) && !isHeading(entries[i - 1])) li.classList.add('apart');
    if (disabledOf(item)) li.setAttribute('aria-disabled', 'true');
    if (item.id) li.dataset.for = item.id;
    if (item.title) li.title = item.title;
    const pick = (byKey) => {
      if (disabledOf(item)) return;
      closeMenu(byKey === true);
      (item.matches('.split') ? item.querySelector('button') : item).click();
    };
    li.addEventListener('click', () => pick(false));
    li.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' || e.key === ' ') {
        e.preventDefault();
        pick(true);
      }
    });
    el.appendChild(li);
    if (!first && li.getAttribute('aria-disabled') !== 'true') first = li;
  });
  document.body.appendChild(el);
  applyPlace(el, placeFor(trigger, { align, minHeight: Math.min(el.offsetHeight, 240), maxHeight: 420, maxWidth: 360, width: el.offsetWidth }));
  trigger.setAttribute('aria-expanded', 'true');
  const items = () => [...el.querySelectorAll('li[role="menuitem"]:not([aria-disabled="true"])')];
  const onKey = (e) => {
    if (e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      closeMenu(true);
    } else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      const list = items();
      const at = list.indexOf(document.activeElement);
      list[(at + (e.key === 'ArrowDown' ? 1 : list.length - 1)) % list.length]?.focus();
    }
  };
  const onDown = (e) => {
    if (!el.contains(e.target) && !trigger.contains(e.target)) closeMenu();
  };
  const onResize = () => closeMenu();
  const onScroll = (e) => {
    if (!el.contains(e.target)) closeMenu();
  };
  document.addEventListener('keydown', onKey, true);
  document.addEventListener('mousedown', onDown, true);
  window.addEventListener('resize', onResize);
  window.addEventListener('scroll', onScroll, true);
  menu = { el, trigger, onKey, onDown, onScroll, onResize };
  (el.querySelector('li.active') || first)?.focus({ preventScroll: true });
}

/** Opens the menu of entries below a trigger, or closes it when it is the open one. */
export function toggleMenu(trigger, entries, align = 'start') {
  if (menu?.trigger === trigger) closeMenu();
  else openMenu(trigger, entries, align);
}

function control(bar, kind) {
  let more = bar.querySelector(':scope > [data-bar-more]');
  if (!more) {
    more = document.createElement('button');
    more.type = 'button';
    more.setAttribute('data-bar-ui', '');
    more.setAttribute('data-bar-more', '');
    more.setAttribute('aria-haspopup', 'menu');
    more.setAttribute('aria-expanded', 'false');
    more.className = kind === 'tabs' ? 'tab bar-more' : 'btn bar-more';
    more.addEventListener('click', () => (menu?.trigger === more ? closeMenu() : openMenu(more, bar.__barHidden || [])));
    bar.appendChild(more);
  }
  more.textContent = kind === 'tabs' ? tr('bars.more') : tr('bars.dots');
  return more;
}

function compactControl(bar) {
  let box = bar.querySelector(':scope > [data-bar-compact]');
  if (!box) {
    box = document.createElement('div');
    box.setAttribute('data-bar-ui', '');
    box.setAttribute('data-bar-compact', '');
    box.className = 'bar-compact';
    const name = document.createElement('span');
    name.className = 'tab active bar-compact-name';
    const dots = document.createElement('button');
    dots.type = 'button';
    dots.className = 'tab bar-more';
    dots.setAttribute('aria-haspopup', 'menu');
    dots.setAttribute('aria-expanded', 'false');
    dots.setAttribute('aria-label', tr('bars.all_tabs'));
    dots.textContent = tr('bars.dots');
    dots.addEventListener('click', () => (menu?.trigger === dots ? closeMenu() : openMenu(dots, bar.__barItems || [])));
    box.append(name, dots);
    bar.appendChild(box);
  }
  return box;
}

const overflowing = (bar) => bar.scrollWidth > bar.clientWidth + 1;

function fit(bar) {
  const kind = bar.matches(TABS) ? 'tabs' : 'buttons';
  const items = [...bar.children].filter(kind === 'tabs' ? isTabItem : isButtonItem);
  for (const it of items) it.removeAttribute(HIDDEN);
  bar.querySelector(':scope > [data-bar-more]')?.setAttribute(HIDDEN, '');
  bar.querySelector(':scope > [data-bar-compact]')?.setAttribute(HIDDEN, '');
  bar.__barItems = items;
  bar.__barHidden = [];
  bar.classList.remove('bar-squeezed');
  if (!items.length || bar.clientWidth === 0 || !overflowing(bar)) return;

  const more = control(bar, kind);
  more.removeAttribute(HIDDEN);
  // Buttons leave by priority: plain ones from the right, then destructive ones, the primary last.
  const order = kind === 'tabs'
    ? [...items].reverse()
    : [...items.filter((i) => !primaryOf(i) && !dangerOf(i)).reverse(), ...items.filter((i) => dangerOf(i) && !primaryOf(i)).reverse(), ...items.filter(primaryOf).reverse()];
  const hidden = [];
  for (const it of order) {
    if (!overflowing(bar)) break;
    it.setAttribute(HIDDEN, '');
    hidden.push(it);
  }
  const visible = items.length - hidden.length;
  if (kind === 'tabs' && visible <= 2) {
    // Very little room: the name of the active tab and a menu with all tabs.
    for (const it of items) it.setAttribute(HIDDEN, '');
    more.setAttribute(HIDDEN, '');
    const box = compactControl(bar);
    box.removeAttribute(HIDDEN);
    const active = items.find(activeOf);
    box.querySelector('.bar-compact-name').textContent = active ? labelOf(active) : labelOf(items[0]);
    bar.classList.add('bar-squeezed');
    return;
  }
  // The menu keeps the order of the bar; destructive entries go to its end.
  const inBar = items.filter((i) => hidden.includes(i));
  bar.__barHidden = kind === 'tabs' ? inBar : [...inBar.filter((i) => !dangerOf(i)), ...inBar.filter(dangerOf)];
  more.classList.toggle('active', kind === 'tabs' && inBar.some(activeOf));
  more.disabled = kind === 'buttons' && bar.__barHidden.every(disabledOf);
}

const bars = new Map(); // bar -> observers

function watch(bar) {
  if (bars.has(bar)) return;
  let queued = false;
  const schedule = () => {
    if (queued) return;
    queued = true;
    requestAnimationFrame(() => {
      queued = false;
      if (!bar.isConnected) return unwatch(bar);
      fit(bar);
      mo.takeRecords(); // the changes of fit() itself do not count
    });
  };
  const ro = new ResizeObserver(schedule);
  ro.observe(bar);
  const mo = new MutationObserver((records) => {
    if (records.some((r) => !(r.type === 'attributes' && r.attributeName === HIDDEN) && !r.target.closest?.('[data-bar-ui]'))) schedule();
  });
  mo.observe(bar, { childList: true, subtree: true, characterData: true, attributes: true, attributeFilter: ['class', 'disabled', 'aria-selected', HIDDEN] });
  bars.set(bar, { ro, mo });
  schedule();
}

function unwatch(bar) {
  const o = bars.get(bar);
  if (!o) return;
  o.ro.disconnect();
  o.mo.disconnect();
  bars.delete(bar);
  if (menu && !menu.trigger.isConnected) closeMenu();
}

/** Starts watching every tab and button bar, now and as they appear. */
export function startBars() {
  const scan = (root) => {
    if (root.nodeType !== 1) return;
    if (root.matches(TABS) || root.matches(BUTTONS)) watch(root);
    root.querySelectorAll?.(`${TABS}, ${BUTTONS}`).forEach(watch);
  };
  scan(document.body);
  new MutationObserver((records) => {
    for (const r of records) {
      r.addedNodes.forEach(scan);
      r.removedNodes.forEach((n) => {
        if (n.nodeType !== 1) return;
        for (const bar of bars.keys()) if (!bar.isConnected) unwatch(bar);
      });
    }
  }).observe(document.body, { childList: true, subtree: true });
}

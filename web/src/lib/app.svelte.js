// Global application state: session, route, toasts, theme and the confirm dialog.
import { get, post } from './api.js';
import { PRODUCT, instanceName } from './format.js';
import { tr, useLanguage } from './i18n.js';

export const app = $state({
  ready: false,
  setupPending: false,
  info: null, // public state of the instance
  session: null, // signed-in user and grants
  route: { name: '', params: [], query: {} },
  // The WordPress users read by the user list while the window is open, for the quick search.
  people: [],
  // Job shown on top of the current page, so its progress can be followed without leaving it.
  job: 0,
  // Unfinished jobs, refreshed in the background; rows and buttons show their state from it.
  running: [],
  // Files about to be uploaded: { files, pluginId, done }.
  intake: null,
  // Jobs finished in the last minutes, for the live view.
  recent: [],
  // True while the live stream is connected; otherwise the state is asked for at intervals.
  live: false,
  toasts: [],
  theme: 'light',
  confirm: null,
  stepUp: null,
  // Backend or page of a site shown inside Lighthouse: { site, to, title }.
  frame: null,
  // Sites whose pending updates are shown for selection before they are installed.
  updates: null,
  // What Lighthouse tells under the bell: the newest notifications and how many are unseen.
  notes: { items: [], unread: 0, seen: 0 }
});

let notesAt = 0;

/** Loads the notifications of the bell. */
export async function refreshNotes() {
  if (!app.session) return;
  notesAt = Date.now();
  try {
    app.notes = await get('/api/notifications', { quiet: true });
    window.dispatchEvent(new CustomEvent('lh-notes'));
  } catch {
    // Signed out or offline; the next call tries again.
  }
}

/** Notes that the notifications shown were seen. */
export async function notesSeen() {
  const newest = app.notes.items[0]?.id || 0;
  if (!newest || newest <= app.notes.seen) return;
  try {
    await post('/api/notifications/seen', { id: newest });
    app.notes = { ...app.notes, unread: 0, seen: newest };
  } catch {
    // Stays unseen until the next time.
  }
}

// ---- routing (hash based, so the server needs no route knowledge) ----
export function parseRoute() {
  const raw = window.location.hash.replace(/^#\/?/, '');
  const [path, queryString] = raw.split('?');
  const parts = path.split('/').filter(Boolean).map(decodeURIComponent);
  const query = Object.fromEntries(new URLSearchParams(queryString || ''));
  app.route = { name: parts[0] || 'overview', params: parts.slice(1), query };
}

export function go(path) {
  window.location.hash = '#/' + path.replace(/^\/+/, '');
}

// ---- running jobs ----
// The server tells an open window about every change of the jobs (server-sent events), and
// the window then reads the new state. Without the stream, the state is asked for at
// intervals. A window in the background closes the stream after a while.
let runningTimer = 0;
let loading = null;
let again = false;
let source = null;
let hiddenTimer = 0;
let retryTimer = 0;
let failures = 0;

function schedule() {
  clearTimeout(runningTimer);
  if (!app.session) return;
  // With the stream a rare check is a safety net only; without it the state follows closely while something runs.
  runningTimer = setTimeout(refreshRunning, app.live ? 60000 : app.running.length ? 2500 : 15000);
}

/** Loads the running and the recently finished jobs. A job that finished since the last call makes the pages reload. */
export async function refreshRunning() {
  clearTimeout(runningTimer);
  if (!app.session) {
    app.running = [];
    app.recent = [];
    stopLive();
    return;
  }
  openLive();
  // One request at a time; a change during it leads to one more.
  if (loading) {
    again = true;
    return loading;
  }
  loading = (async () => {
    try {
      const res = await get('/api/jobs/live', { quiet: true });
      const before = app.running.map((j) => j.id);
      const now = new Set(res.running.map((j) => j.id));
      const finished = before.filter((id) => !now.has(id));
      app.running = res.running;
      app.recent = res.recent;
      window.dispatchEvent(new CustomEvent('lh-jobs'));
      // The stream announces new notifications; without it, and now and then anyway, they are asked for.
      if (!app.live || Date.now() - notesAt > 120000) refreshNotes();
      if (finished.length) {
        for (const id of finished) {
          const job = res.recent.find((j) => j.id === id);
          if (job?.failed > 0) toast(tr('app.failed_of_total', { title: job.title, failed: job.failed, total: job.total }), 'error');
        }
        window.dispatchEvent(new CustomEvent('lh-job-closed'));
      }
    } catch {
      // Signed out or offline; the next call tries again.
    }
  })();
  await loading;
  loading = null;
  if (again) {
    again = false;
    return refreshRunning();
  }
  schedule();
}

function openLive() {
  if (source || typeof EventSource === 'undefined' || document.hidden || retryTimer) return;
  source = new EventSource('/api/events');
  source.addEventListener('ready', () => {
    failures = 0;
    if (!app.live) {
      app.live = true;
      schedule();
    }
  });
  source.addEventListener('changed', (e) => {
    let topics = [];
    try {
      topics = JSON.parse(e.data).topics || [];
    } catch {
      // An event without topics still means the jobs may have changed.
    }
    if (topics.includes('sites')) siteChanged();
    if (topics.includes('privacy')) window.dispatchEvent(new CustomEvent('lh-privacy'));
    if (topics.includes('backups')) window.dispatchEvent(new CustomEvent('lh-backups'));
    if (topics.includes('storages')) window.dispatchEvent(new CustomEvent('lh-storages'));
    if (topics.includes('activity')) window.dispatchEvent(new CustomEvent('lh-activity'));
    if (topics.includes('notifications')) refreshNotes();
    if (!topics.length || topics.includes('jobs')) refreshRunning();
  });
  const end = (pause) => {
    stopLive();
    // After repeated failures (proxy without streaming, too many windows) the window asks at intervals for a while.
    retryTimer = setTimeout(() => {
      retryTimer = 0;
      refreshRunning();
    }, pause);
  };
  source.addEventListener('signedout', () => end(60000));
  source.addEventListener('bye', () => end(5000));
  source.onerror = () => {
    failures++;
    if (source?.readyState === EventSource.CLOSED || failures >= 3) end(failures >= 3 ? 120000 : 5000);
    else if (app.live) {
      app.live = false;
      schedule();
    }
  };
}

function stopLive() {
  if (source) source.close();
  source = null;
  if (app.live) app.live = false;
}

if (typeof document !== 'undefined') {
  document.addEventListener('visibilitychange', () => {
    clearTimeout(hiddenTimer);
    if (document.hidden) {
      // A window in the background keeps the stream a little, then lets it go.
      hiddenTimer = setTimeout(() => {
        stopLive();
        clearTimeout(runningTimer);
      }, 60000);
    } else if (app.session) {
      refreshRunning();
    }
  });
}

/** The running parts that concern a site, optionally only those working on a given plugin or theme. */
export function busyItems(siteId, target = '') {
  const out = [];
  for (const j of app.running) {
    for (const it of j.items) {
      if (it.site_id === siteId && (it.status === 'queued' || it.status === 'running') && (!target || it.target === target)) out.push({ ...it, job: j.id });
    }
  }
  return out;
}

// ---- session ----
export async function loadInfo() {
  app.info = await get('/api/state');
  document.title = instanceName(app.info.app_name) ? `${PRODUCT} – ${instanceName(app.info.app_name)}` : PRODUCT;
}

export async function loadSession() {
  try {
    const s = await get('/api/session', { quiet: true });
    app.session = s;
  } catch {
    app.session = null;
  }
  // The interface speaks the language of the person, and that of the instance where nobody is signed in.
  if (app.session) useLanguage(app.session.language);
  else if (app.info?.initialized) useLanguage(app.info.language);
}

export function grants() {
  return app.session?.grants || {};
}

// Whether the security check runs in this instance at all.
export const securityEnabled = () => app.session?.security?.security !== false;

export function isAdmin() {
  return !!grants().sysadmin;
}

/** True when the user may install plugins on at least one site group. */
export function canManageAny() {
  const g = grants();
  return !!g.sysadmin || g.all >= 3 || Object.values(g.groups || {}).some((l) => l >= 3);
}

export function canRepo() {
  return !!(grants().sysadmin || grants().repository);
}

// ---- toasts ----
let toastId = 0;
/** Opens the window for uploads with these files; pluginId when all of them are documents of one plugin. */
export function takeIn(files, pluginId = 0, done = null) {
  if (files?.length) app.intake = { files: [...files], pluginId, done };
}

export function toast(message, kind = 'ok') {
  const id = ++toastId;
  // A success message ends the unsaved state of open dialogs (see Dialog.svelte).
  if (kind === 'ok') window.dispatchEvent(new Event('lh-saved'));
  app.toasts.push({ id, message, kind });
  setTimeout(() => {
    const i = app.toasts.findIndex((t) => t.id === id);
    if (i >= 0) app.toasts.splice(i, 1);
  }, kind === 'error' ? 8000 : 4000);
}

// A click on a message removes all of them.
export function clearToasts() {
  app.toasts.splice(0, app.toasts.length);
}

export function fail(err) {
  if (err?.code === 'STEPUP_CANCELLED' || err?.code === 'UNAUTHENTICATED' || err?.code === 'SECOND_FACTOR_REQUIRED') return;
  toast(err?.message || tr('common.unexpected_error'), 'error');
}

// ---- confirm dialog ----
// check: a box that has to be ticked before the action can be chosen, for steps that touch many
// entries at once.
export function confirmAction({ title, message, action = tr('common.confirm'), danger = false, cancel = '', check = '' }) {
  return new Promise((resolve) => {
    app.confirm = { title, message, action, danger, cancel, check, checked: false, resolve };
  });
}

// From this many entries on, deleting them at once asks for the box above as well.
export const MANY_TO_DELETE = 10;

// The box for deleting n entries at once, or none below MANY_TO_DELETE.
export const manyCheck = (n) => (n >= MANY_TO_DELETE ? tr('common.delete_all_n', { n }) : '');

export function closeConfirm(result) {
  const c = app.confirm;
  app.confirm = null;
  c?.resolve(result);
}

// ---- theme ----
export function initTheme() {
  let saved = null;
  try {
    saved = localStorage.getItem('lh-theme');
  } catch {
    saved = null;
  }
  const prefersDark = window.matchMedia?.('(prefers-color-scheme: dark)').matches;
  setTheme(saved || (prefersDark ? 'dark' : 'light'), false);
}

export function setTheme(theme, persist = true) {
  app.theme = theme;
  document.documentElement.dataset.theme = theme;
  if (persist) {
    try {
      localStorage.setItem('lh-theme', theme);
    } catch {
      // The preference simply does not persist when storage is unavailable.
    }
  }
}

// Pages that show sites reload once when sites changed (a report, a sync, a new evaluation);
// several signals in quick succession lead to one reload.
let siteTimer = 0;
function siteChanged() {
  clearTimeout(siteTimer);
  siteTimer = setTimeout(() => window.dispatchEvent(new CustomEvent('lh-sites')), 400);
}

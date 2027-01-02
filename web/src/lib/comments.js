// Comments of the sites: their state in words, and the switch that turns them off on sites.
import { tr } from './i18n.js';
import { get } from './api.js';
import { confirmAction, toast } from './app.svelte.js';
import { startJob } from './actions.js';

// The first connector that manages comments.
export const COMMENTS_CONNECTOR = '1.9.0';

export const COMMENT_STATUS = {
  hold: { text: tr('comments.s_hold'), cls: 'warn' },
  approve: { text: tr('comments.s_approve'), cls: 'ok' },
  spam: { text: tr('comments.s_spam'), cls: 'error' },
  trash: { text: tr('comments.s_trash'), cls: '' }
};

/** Whether a site accepts comments: 'off' switched off, 'open', 'closed', or 'unknown' without numbers. */
export function commentState(c) {
  if (!c) return 'unknown';
  if (c.off) return 'off';
  return c.open_posts > 0 || c.default ? 'open' : 'closed';
}

export const COMMENT_STATES = {
  open: { text: tr('comments.state_open'), cls: 'warn' },
  closed: { text: tr('comments.state_closed'), cls: 'ok' },
  off: { text: tr('comments.state_off'), cls: 'ok' },
  unknown: { text: tr('comments.state_unknown'), cls: '' }
};

/** The state of a site in a sentence. */
export function commentNote(c) {
  const state = commentState(c);
  if (state === 'off') return tr('comments.off_note');
  if (state === 'closed') return tr('comments.closed_note');
  return c.open_posts > 0 ? tr('comments.open_on', { count: c.open_posts }) : tr('comments.open_new');
}

const CONNECTOR = 'lighthouse-connector';
const SWITCH = 'feature_comments';

/** Whether the comments of a site can be switched from here. */
export const canSwitchComments = (site) => site.level >= 3 && site.status === 'paired' && (site.caps || []).includes('settings');

/** Switches the comments of sites off or on, after a confirmation, as one job. Resolves to true once it runs. */
export async function switchComments(sites, off) {
  const names = sites.slice(0, 5).map((s) => s.name).join(', ') + (sites.length > 5 ? ' …' : '');
  const label = off ? tr('comments.switch_off') : tr('comments.switch_on');
  const message = off ? tr('comments.switch_off_question', { count: sites.length, names }) : tr('comments.switch_on_question', { count: sites.length, names });
  if (!(await confirmAction({ title: label, message, action: label, danger: off }))) return false;
  // Settings are saved over the state they were read in, so every site is read first.
  const hashes = {};
  const left = [];
  await Promise.all(
    sites.map(async (site) => {
      try {
        const res = await get(`/api/sites/${encodeURIComponent(site.id)}/settings?plugin=${CONNECTOR}`);
        const own = (res.providers || []).find((p) => p.slug === CONNECTOR);
        if (own?.fields?.some((f) => f.key === SWITCH && !f.readonly)) hashes[site.id] = own.hash;
        else left.push(site.name);
      } catch {
        left.push(site.name);
      }
    })
  );
  if (left.length) toast(tr('comments.not_switchable', { names: left.join(', ') }), 'error');
  const ids = Object.keys(hashes);
  if (!ids.length) return false;
  if (!(await startJob({ action: 'settings.apply', site_ids: ids, settings: { slug: CONNECTOR, values: { [SWITCH]: off }, hashes, caps: {} } }, { open: false }))) return false;
  toast(tr('comments.switching'));
  return true;
}

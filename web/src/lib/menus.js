// Entries of the context menu for the things that appear on several pages.
import { tr } from './i18n.js';
import { webLink } from './format.js';
import { app, go, toast, fail, canRepo } from './app.svelte.js';
import { post } from './api.js';
import { cancelJobs } from './jobs.js';
import { startJob, chooseUpdates, copyText, archiveRepoPlugin, restoreRepoPlugin, deleteRepoPlugin } from './actions.js';

const sitePath = (site, part = '') => `sites/${encodeURIComponent(site.id)}${part ? '/' + part : ''}`;

/** A site: where one can go from it and what can be started for it alone. */
export function siteMenu(site) {
  const paired = site.status === 'paired';
  const scan = async () => {
    if (await startJob({ action: 'security.check', site_ids: [site.id] }, { open: false })) toast(tr('sites.scanning_site'));
  };
  return {
    title: site.name,
    items: [
      paired ? { label: tr('sites.scan'), run: scan } : null,
      paired && site.level >= 2 && site.update_count > 0 ? { label: tr('menu.install_updates_n', { count: site.update_count }), run: () => chooseUpdates([site.id]) } : null,
      { label: tr('common.plugins'), run: () => go(sitePath(site, 'plugins')) },
      paired && site.level >= 3 ? { label: tr('comments.title'), run: () => go(sitePath(site, 'comments')) } : null,
      { label: tr('common.security'), run: () => go(sitePath(site, 'security')) },
      paired && site.level >= 3 ? { label: tr('common.users'), run: () => go(sitePath(site, 'users')) } : null,
      site.url ? { label: tr('menu.open_website'), run: () => window.open(site.url, '_blank', 'noopener') } : null,
      site.url ? { label: tr('menu.copy_address'), run: () => copyText(site.url) } : null
    ]
  };
}

/** An installed plugin; with installs also the way to the list of all its installations. */
/** Opens the menu of a table row at a button of that row, as a right click on the row would. */
export function openRowMenu(e) {
  e.stopPropagation();
  const box = e.currentTarget.getBoundingClientRect();
  e.currentTarget.closest('tr').dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: box.left, clientY: box.bottom + 4 }));
}

export function pluginMenu(row, installs = false, replace = null, extra = []) {
  const path = 'plugins/' + encodeURIComponent(row.slug);
  return {
    title: row.name,
    items: [
      installs ? { label: tr('menu.all_installs'), run: () => go(path) } : null,
      replace ? { label: tr('plugin_page.replace'), run: replace } : null,
      { label: tr('common.history'), run: () => go(path + '/history') },
      row.source === 'wporg' ? { label: tr('plugin_quick.plugin_page'), run: () => window.open('https://wordpress.org/plugins/' + encodeURIComponent(row.slug) + '/', '_blank', 'noopener') } : /^https?:\/\//.test(row.uri || '') ? { label: tr('plugin_quick.own_page'), run: () => window.open(row.uri, '_blank', 'noopener') } : null,
      { label: tr('menu.copy_slug'), run: () => copyText(row.slug) },
      ...extra
    ]
  };
}

/**
 * A plugin of the own repository. changed is called after the archive or the list changed.
 */
export function repoPluginMenu(plugin, changed) {
  const own = !plugin.remote_id && canRepo() && plugin.slug !== 'lighthouse-connector';
  const then = (action) => async () => {
    if (await action()) changed?.();
  };
  return {
    title: plugin.name,
    items: [
      { label: tr('plugins.versions'), run: () => go(`repo/${plugin.id}/versions`) },
      { label: tr('common.documents'), run: () => go(`repo/${plugin.id}/docs`) },
      { label: tr('common.history'), run: () => go(`repo/${plugin.id}/history`) },
      own && !plugin.archived_at ? { label: tr('common.archive'), disabled: plugin.install_count > 0, hint: plugin.install_count > 0 ? tr('plugin_page.archive_blocked', { count: plugin.install_count }) : '', run: then(() => archiveRepoPlugin(plugin)) } : null,
      own && plugin.archived_at ? { label: tr('plugin_page.restore'), run: then(() => restoreRepoPlugin(plugin)) } : null,
      own ? { label: tr('common.delete'), danger: true, run: then(() => deleteRepoPlugin(plugin, plugin.install_count)) } : null,
      { label: tr('menu.copy_slug'), run: () => copyText(plugin.slug) }
    ]
  };
}

/**
 * An entry of the security table: the way to the site and to the advisory, and its number.
 * all: the table lists several sites.
 */
export function findingMenu(row, all = false) {
  const site = row.site;
  return {
    title: row.label || row.title,
    items: [
      all ? { label: tr('menu.findings_of_site', { site: site.name }), run: () => go(sitePath(site, 'security')) } : null,
      all ? { label: tr('menu.open_site'), run: () => go(sitePath(site)) } : null,
      webLink(row.url) ? { label: tr('common.open_advisory'), run: () => window.open(webLink(row.url), '_blank', 'noopener') } : null,
      row.ref ? { label: tr('menu.copy_value', { value: row.ref }), run: () => copyText(row.ref) } : null
    ]
  };
}

/** A job: its failed parts can be repeated or set aside. changed is called afterwards. */
export function jobMenu(job, changed) {
  const failed = (job.failed > 0 || job.cancelled > 0) && job.open === 0;
  const live = app.running.find((j) => j.id === job.id);
  const act = (path, done) => async () => {
    try {
      const res = await post(`/api/jobs/${job.id}/${path}`);
      toast(done(res));
      changed?.();
    } catch (err) {
      fail(err);
    }
  };
  return {
    title: tr('job_dialog.title', { id: job.id, title: job.title }),
    items: [
      live?.can_cancel ? { label: tr('job_dialog.cancel'), danger: true, run: async () => (await cancelJobs([live])) && changed?.() } : null,
      failed ? { label: tr('job_dialog.retry_failed'), run: act('retry', (res) => tr('job_dialog.parts_requeued', { requeued: res.requeued })) } : null,
      failed && job.failed > 0 ? { label: tr('job_dialog.dismiss_failed'), run: act('dismiss', (res) => tr('job_dialog.parts_dismissed', { dismissed: res.dismissed })) } : null
    ]
  };
}

/** A part of a job: the site it ran on, and the job itself where the row does not open it. */
export function jobPartMenu(part, withJob = false) {
  return {
    title: part.site_name || part.job_title || '',
    items: [
      withJob && part.job_id ? { label: tr('menu.open_job'), run: () => (app.job = part.job_id) } : null,
      part.site_id ? { label: tr('menu.open_site'), run: () => go('sites/' + encodeURIComponent(part.site_id)) } : null,
      part.message ? { label: tr('menu.copy_message'), run: () => copyText(part.message) } : null
    ]
  };
}

/** A person of the user overview: the address and the name to copy, and the sites the account exists on. */
export function personMenu(person) {
  return {
    title: person.name,
    items: [
      person.email ? { label: tr('menu.copy_value', { value: person.email }), run: () => copyText(person.email) } : null,
      ...person.logins.slice(0, 3).map((login) => ({ label: tr('menu.copy_value', { value: login }), run: () => copyText(login) })),
      ...person.entries.slice(0, 6).map((e) => ({ label: tr('menu.users_of_site', { site: e.site.name }), run: () => go(sitePath(e.site, 'users')) }))
    ]
  };
}

// Shared actions used by several pages.
import { get, post, del, api } from './api.js';
import { app, toast, fail, refreshRunning, confirmAction } from './app.svelte.js';
import { tr } from './i18n.js';
import { followUp } from './upload.js';

/** Creates a job and shows its progress on top of the current page. Returns the job id or null. */
export async function startJob(body, { open = true } = {}) {
  try {
    const res = await post('/api/jobs', body);
    if (res.skipped?.length) toast(tr('actions.skipped_list', { join: res.skipped.join('; ') }), 'error');
    if (open) app.job = res.id;
    refreshRunning();
    return res.id;
  } catch (err) {
    fail(err);
    return null;
  }
}

/** Opens the backend of a site in a new tab, optionally on a named screen such as "users.php". */
export function openBackend(siteId, to = '') {
  window.open('/#/handoff/' + encodeURIComponent(siteId) + (to ? '?to=' + encodeURIComponent(to) : ''), '_blank', 'noopener');
}

/**
 * Shows the pending updates of the given sites for selection; installing starts from there.
 * With plugins (slugs) the list holds the updates of these plugins only; no sites means all.
 */
export function chooseUpdates(siteIds, plugins = null) {
  app.updates = { siteIds: [...siteIds], plugins };
}

/** Where a frame is remembered while the interface loads once more to be allowed to show it. */
export const FRAME_KEY = 'lh-frame';

/** Opens the frame that was requested right before the interface loaded again. */
export async function resumeFrame() {
  let wanted = null;
  try {
    wanted = JSON.parse(sessionStorage.getItem(FRAME_KEY) || 'null');
    sessionStorage.removeItem(FRAME_KEY);
  } catch {
    wanted = null;
  }
  if (!wanted?.id) return;
  try {
    const res = await get('/api/sites/' + encodeURIComponent(wanted.id), { quiet: true });
    if (canEmbed(res.site)) app.frame = { site: res.site, to: String(wanted.to || ''), title: String(wanted.title || tr('common.backend')), reloaded: true };
  } catch {
    // The site is gone or not visible anymore.
  }
}

/** Whether the backend of a site can be shown inside Lighthouse. */
export const canEmbed = (site) => !!site && site.can_login && (site.caps || []).includes('embed');

/**
 * Opens the backend of a site on a named screen: inside Lighthouse when the site allows
 * embedding, otherwise in a new tab.
 */
export function backend(site, to = '', title = tr('common.backend')) {
  if (canEmbed(site)) app.frame = { site, to, title };
  else openBackend(site.id, to);
}

/** Shows a page or post of a site as visitors see it, inside Lighthouse. Needs canEmbed(site). */
export function preview(site, postId) {
  app.frame = { site, to: `view?post=${postId}`, title: tr('common.preview') };
}

/** Runs a command of the standard management (pages, posts, media, users) on a site. */
export const manage = (siteId, command, args = {}) => post(`/api/sites/${encodeURIComponent(siteId)}/manage`, { command, args });

export async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
    toast(tr('common.copied'));
  } catch {
    toast(tr('common.copy_failed'), 'error');
  }
}

export function downloadText(name, text) {
  const blob = new Blob([text + '\n'], { type: 'text/plain' });
  const a = document.createElement('a');
  a.href = URL.createObjectURL(blob);
  a.download = name;
  a.click();
  URL.revokeObjectURL(a.href);
}

/** The content of a chosen file as base64, as it travels inside a request. */
export async function fileBase64(file) {
  const bytes = new Uint8Array(await file.arrayBuffer());
  let binary = '';
  for (let i = 0; i < bytes.length; i += 0x8000) binary += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  return btoa(binary);
}

/** Saves a file that came as base64. The browser stores it and never opens it as a page. */
export function saveFile(name, data) {
  const blob = new Blob([Uint8Array.from(atob(data), (c) => c.charCodeAt(0))], { type: 'application/octet-stream' });
  const a = document.createElement('a');
  a.href = URL.createObjectURL(blob);
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 60000);
}

/**
 * Deletes an own plugin with all versions and documents from the repository, after asking.
 * Copies installed on sites stay. Returns true when it is gone.
 */
export async function deleteRepoPlugin(plugin, installed = 0) {
  const where = installed ? ' ' + tr('actions.delete_plugin_installed', { where: installed === 1 ? tr('actions.one_site') : tr('actions.n_sites', { installed }) }) : '';
  const ok = await confirmAction({ title: tr('common.delete_plugin'), message: tr('actions.delete_plugin_question', { name: plugin.name, where }), action: tr('common.delete'), danger: true });
  if (!ok) return false;
  try {
    await api('DELETE', `/api/repo/plugins/${plugin.id}`);
    toast(tr('actions.plugin_deleted'));
    return true;
  } catch (err) {
    fail(err);
    return false;
  }
}

/** Puts a plugin of the repository into the archive, after a confirmation. Returns true when done. */
export async function archiveRepoPlugin(plugin) {
  const ok = await confirmAction({ title: tr('actions.archive_plugin'), message: tr('actions.archive_plugin_question', { name: plugin.name }), action: tr('common.archive') });
  if (!ok) return false;
  try {
    await post(`/api/repo/plugins/${plugin.id}/archive`, {});
    toast(tr('actions.plugin_archived'));
    return true;
  } catch (err) {
    fail(err);
    return false;
  }
}

/** Takes a plugin out of the archive again. Returns true when done. */
export async function restoreRepoPlugin(plugin) {
  try {
    await post(`/api/repo/plugins/${plugin.id}/restore`, {});
    toast(tr('actions.plugin_restored'));
    return true;
  } catch (err) {
    fail(err);
    return false;
  }
}

/** Uploads packages as new versions of one plugin of the repository. Returns true when one arrived. */
export async function uploadVersions(slug, files, replace = false, mode = 'upload') {
  const zips = [...(files || [])].filter((f) => f.name.toLowerCase().endsWith('.zip'));
  if (!zips.length) {
    toast(tr('actions.new_versions_zip'), 'error');
    return false;
  }
  const body = new FormData();
  for (const f of zips) body.append('files', f, f.name);
  let res;
  try {
    res = await api('POST', `/api/repo/upload?slug=${encodeURIComponent(slug)}${replace ? '&replace=1' : ''}`, body);
  } catch (err) {
    fail(err);
    return false;
  }
  const done = res.results.filter((r) => r.ok);
  const conflicts = res.results.filter((r) => r.conflict);
  const failed = res.results.filter((r) => !r.ok && !r.conflict);
  if (done.length) toast(done.length === 1 ? done[0].message : tr('actions.n_versions_uploaded', { done: done.length }));
  // What is to happen right after: the outcome of each step follows as its own message.
  if (mode !== 'upload') {
    for (const r of done) {
      const after = await followUp(r, mode);
      if (after.text) toast(after.text);
    }
  }
  if (failed.length) fail({ message: failed.map((r) => `${r.file}: ${r.message}`).join(' ') });
  if (conflicts.length && !replace) {
    const names = conflicts.map((r) => r.version).join(', ');
    const ok = await confirmAction({ title: tr('actions.replace_version'), message: tr('actions.version_exists_replace', { names }), action: tr('common.replace'), danger: true });
    if (ok) return (await uploadVersions(slug, zips.filter((f) => conflicts.some((r) => r.file === f.name)), true, mode)) || done.length > 0;
  } else if (conflicts.length) {
    fail({ message: conflicts.map((r) => `${r.file}: ${r.message}`).join(' ') });
  }
  return done.length > 0;
}

/** Adds documents to a plugin of the repository. Returns true when one arrived. */
export async function uploadDocs(pluginId, files) {
  if (!files?.length) return false;
  const body = new FormData();
  for (const f of files) body.append('files', f, f.name);
  try {
    const res = await api('POST', `/api/repo/plugins/${pluginId}/docs`, body);
    const failed = res.results.filter((r) => !r.ok);
    if (failed.length) fail({ message: failed.map((r) => `${r.file}: ${r.message}`).join(' ') });
    const done = res.results.length - failed.length;
    if (done) toast(done === 1 ? tr('actions.document_added') : tr('actions.n_documents_added', { done }));
    return done > 0;
  } catch (err) {
    fail(err);
    return false;
  }
}

/** Takes back the rules that keep the update of a plugin or theme of a site out of "all updates". */
export async function restoreUpdate(site, kind, row) {
  const rules = (await get('/api/update-ignores')).filter((r) => r.kind === kind && r.slug === row.slug && (r.site_id === '' || r.site_id === site.id) && (r.version === '' || r.version === row.update_version));
  for (const r of rules) await del('/api/update-ignores/' + r.id);
  toast(tr('ignore_update.restored'));
}

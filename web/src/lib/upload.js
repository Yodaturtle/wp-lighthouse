// What happens after an upload of plugin packages: nothing more, an update of the sites on the
// test channel, or the release of the version and an update of every site that runs the plugin.
import { tr } from './i18n.js';
import { get, post } from './api.js';
import { startJob } from './actions.js';

export const UPLOAD_ONLY = 'upload';
export const UPLOAD_TEST = 'test';
export const UPLOAD_RELEASE = 'release';

export const uploadModes = () => [
  { value: UPLOAD_ONLY, label: tr('upload_mode.only'), hint: tr('upload_mode.only_hint') },
  { value: UPLOAD_TEST, label: tr('upload_mode.test'), hint: tr('upload_mode.test_hint') },
  { value: UPLOAD_RELEASE, label: tr('upload_mode.release'), hint: tr('upload_mode.release_hint') }
];

// The last choice is kept in this browser; a browser without storage starts with "upload only".
const KEY = 'lh-upload-mode';
export function rememberedMode() {
  try {
    const v = localStorage.getItem(KEY);
    return [UPLOAD_ONLY, UPLOAD_TEST, UPLOAD_RELEASE].includes(v) ? v : UPLOAD_ONLY;
  } catch {
    return UPLOAD_ONLY;
  }
}
export function rememberMode(mode) {
  try {
    localStorage.setItem(KEY, mode);
  } catch {
    // Without storage the choice is simply asked for again next time.
  }
}

/**
 * Carries out the chosen step for one accepted upload and returns what happened: a line for the
 * result and the job it started, if any. Releasing asks for a confirmed sign-in like everywhere
 * else; the job plans and checks every site itself and names the ones it leaves out.
 */
export async function followUp(result, mode) {
  if (mode === UPLOAD_ONLY || !result?.ok || !result.version_id) return { text: '', job: null };
  try {
    if (mode === UPLOAD_RELEASE) {
      const detail = await get('/api/repo/plugins/' + result.plugin_id);
      const version = detail.versions.find((v) => v.id === result.version_id);
      if (version && version.stage !== 'stable') await post(`/api/repo/versions/${result.version_id}/release`);
      const targets = detail.installs.filter((i) => i.version !== result.version);
      if (!targets.length) return { text: tr('upload_mode.released_nowhere'), job: null };
      const job = await startJob({ action: 'repo.install', version_id: result.version_id, site_ids: [...new Set(targets.map((i) => i.site_id))] }, { open: false });
      return { text: job ? tr('upload_mode.released_job', { id: job, count: new Set(targets.map((i) => i.site_id)).size }) : tr('upload_mode.released_only'), job };
    }
    const detail = await get('/api/repo/plugins/' + result.plugin_id);
    const targets = detail.installs.filter((i) => i.channel === 'test' && i.version !== result.version);
    if (!targets.length) return { text: tr('upload_mode.test_nowhere'), job: null };
    const job = await startJob({ action: 'repo.install', version_id: result.version_id, site_ids: [...new Set(targets.map((i) => i.site_id))] }, { open: false });
    return { text: job ? tr('upload_mode.test_job', { id: job, count: new Set(targets.map((i) => i.site_id)).size }) : '', job };
  } catch (err) {
    if (err?.code === 'STEPUP_CANCELLED') return { text: tr('upload_mode.not_released'), job: null };
    return { text: err?.message || tr('common.unexpected_error'), job: null };
  }
}

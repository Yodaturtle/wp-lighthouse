import { tr } from './i18n.js';
import { post } from './api.js';
import { app, confirmAction, fail, refreshRunning, toast } from './app.svelte.js';

// Work that leaves a site incomplete when it is ended halfway.
const RISKY = {
  'backup.restore': tr('job_dialog.risky_restore'),
  'core.update': tr('job_dialog.risky_core'),
  'site.move': tr('job_dialog.risky_move'),
  'staging.publish': tr('job_dialog.risky_publish')
};

function confirmCancel(count, commands) {
  const risky = [...new Set(commands.map((c) => RISKY[c]).filter(Boolean))];
  return confirmAction({
    title: tr('job_dialog.cancel_jobs', { count }),
    message: tr('job_dialog.cancel_text') + (risky.length ? ' ' + tr('job_dialog.cancel_risky', { what: risky.join(', ') }) : ''),
    action: count === 1 ? tr('job_dialog.cancel') : tr('job_dialog.cancel_many'),
    cancel: tr('job_dialog.keep_running'),
    danger: true
  });
}

/** Ends jobs after a confirmation. jobs are the entries of app.running or of a job list. */
export async function cancelJobs(jobs) {
  const commands = jobs.flatMap((j) => [j.kind, ...(j.items || app.running.find((r) => r.id === j.id)?.items || []).filter((it) => it.status === 'queued' || it.status === 'running').map((it) => it.command)]);
  if (!(await confirmCancel(jobs.length, commands))) return false;
  try {
    const res = await post('/api/jobs/cancel', { ids: jobs.map((j) => j.id) });
    toast(res.cancelled ? tr('job_dialog.cancelled_jobs', { count: res.cancelled }) : tr('job_dialog.cancelled_none'));
    refreshRunning();
    return true;
  } catch (err) {
    fail(err);
    return false;
  }
}

/** Ends one part of a job after a confirmation. */
export async function cancelPart(jobId, part) {
  if (!(await confirmCancel(1, [part.command]))) return false;
  try {
    const res = await post(`/api/jobs/${jobId}/cancel`, { items: [part.id] });
    toast(res.cancelled ? tr('job_dialog.cancelled_jobs', { count: 1 }) : tr('job_dialog.cancelled_none'));
    refreshRunning();
    return true;
  } catch (err) {
    fail(err);
    return false;
  }
}

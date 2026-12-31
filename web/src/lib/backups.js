// Downloading backups: one archive or the one-file backup, encrypted as it is kept or decrypted.
import { get, post } from './api.js';
import { tr } from './i18n.js';

// downloadBackup asks for a ticket, waits until the archives are put together and lets the browser
// save the file. onprogress gets the bytes done and in total; stopped tells that nobody waits any
// more. Returns whether the download started.
export async function downloadBackup(backup, archive, { plain = false, password = '', onprogress = null, stopped = () => false } = {}) {
  let { ticket, ready } = await post('/api/backups/' + backup.id + '/ticket', { archive, plain, password });
  while (!ready) {
    await new Promise((resolve) => setTimeout(resolve, 700));
    if (stopped()) return false;
    const state = await get('/api/backups/tickets/' + encodeURIComponent(ticket), { quiet: true });
    ready = state.ready;
    onprogress?.(state.done, state.total);
  }
  if (stopped()) return false;
  const a = document.createElement('a');
  a.href = '/api/backups/download?ticket=' + encodeURIComponent(ticket);
  a.download = '';
  document.body.append(a);
  a.click();
  a.remove();
  return true;
}

export const weekdays = () => [
  { value: -1, label: tr('settings.daily') },
  { value: 1, label: tr('settings.monday') },
  { value: 2, label: tr('settings.tuesday') },
  { value: 3, label: tr('settings.wednesday') },
  { value: 4, label: tr('settings.thursday') },
  { value: 5, label: tr('settings.friday') },
  { value: 6, label: tr('settings.saturday') },
  { value: 0, label: tr('settings.sunday') }
];

export const hours = () => Array.from({ length: 24 }, (_, h) => ({ value: h, label: String(h).padStart(2, '0') + tr('settings.hour_suffix') }));

const dayText = (weekday) => (weekday < 0 ? tr('settings.daily_lower') : [tr('settings.sun_short'), tr('settings.mon_short'), tr('settings.tue_short'), tr('settings.wed_short'), tr('settings.thu_short'), tr('settings.fri_short'), tr('settings.sat_short')][weekday]);
const when = (weekday, hour) => `${dayText(weekday)} ${String(hour).padStart(2, '0')}:00`;

// scheduleText describes when a site is backed up.
export function scheduleText(row) {
  if (row.schedule === 'off') return tr('common.off');
  if (row.schedule === 'own') return when(row.weekday, row.hour);
  return row.group_on ? tr('backup_settings.as_group_at', { when: when(row.group_weekday, row.group_hour) }) : tr('backup_settings.as_group_off');
}

// keepText says how many backups a site keeps.
export function keepText(row) {
  const keep = row.keep || (row.schedule === 'own' ? 0 : row.group_keep);
  return keep ? tr('settings.backup_keep_n', { n: keep }) : tr('backup_settings.keep_by_age');
}

// checkBackup lets Lighthouse read every content of a backup and compare it with its checksum.
export async function checkBackup(backup) {
  await post('/api/backups/' + backup.id + '/check', {});
}

// checkable: a backup whose contents can be checked.
export const checkable = (row) => row.status === 'ok' && row.format === 2 && !row.checking;

import { tr } from './i18n.js';
import { olderThan } from './format.js';

// Connectors from this version on install themes of the repository.
export const THEMES_REPO_CONNECTOR = '0.30.0';
// Rows for the site picker: which sites can take an action and why the others cannot.

// Sites that can receive a version from the repository. installs: where the plugin already is.
export function repoCandidates(sites, installs, version) {
  const byId = new Map(installs.map((i) => [i.site_id, i]));
  return sites
    // Sites of a coupled instance take part when that instance accepts packages from here.
    .filter((s) => s.status === 'paired' && (!s.remote_id || s.remote_packages > 0))
    .map((s) => {
      const inst = byId.get(s.id);
      let blocked = '';
      const same = inst?.version === version.version;
      if (version.kind === 'theme' && !s.remote_id && olderThan(s.connector_version, THEMES_REPO_CONNECTOR)) blocked = tr('candidates.connector_too_old', { version: THEMES_REPO_CONNECTOR });
      else if (s.channel === 'stable' && version.stage !== 'stable') blocked = tr('candidates.stable_not_released');
      else if (s.level < (inst ? 2 : 3)) blocked = tr('common.no_permission');
      else if (!s.caps.includes(inst ? 'updates' : 'plugins')) blocked = tr('candidates.not_allowed_by_site');
      // The same version can be installed again, for example to repair a broken copy.
      return { id: s.id, name: s.remote_id ? `${s.name} (${s.remote_name})` : s.name, group: s.group_name, channel: s.channel, current: inst?.version || '', blocked, same, note: same && !blocked ? tr('candidates.same_version_reinstall') : '' };
    });
}

// Sites that can install a plugin from WordPress.org. installed: site id -> installed version.
export function wporgCandidates(sites, installed) {
  return sites
    .filter((s) => s.status === 'paired')
    .map((s) => {
      let blocked = '';
      if (installed.has(s.id)) blocked = tr('common.already_installed');
      else if (s.level < 3) blocked = tr('common.no_permission');
      else if (!s.caps.includes('plugins')) blocked = tr('candidates.not_allowed_by_site');
      return { id: s.id, name: s.name, group: s.group_name, channel: s.channel, current: installed.get(s.id) || '', blocked };
    });
}

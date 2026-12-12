<script>
  import { tr } from '../lib/i18n.js';
  // Distributing a version of a repository plugin: the sites that can take it, with the way to
  // release a test version for sites in the stable channel. Shared by the plugin view and page.
  import { post } from '../lib/api.js';
  import { fail, toast, confirmAction, canRepo } from '../lib/app.svelte.js';
  import { startJob } from '../lib/actions.js';
  import { repoCandidates } from '../lib/candidates.js';
  import SitePicker from './SitePicker.svelte';

  // installs: where the plugin runs ({ site_id, version }); onreleased: the version was released here.
  let { plugin, version, installs, sites, onclose, ondone = null, onreleased = null } = $props();

  // A plugin from the repository of another instance goes to the own sites only; nothing is passed on.
  const candidates = $derived(repoCandidates(plugin.remote_id ? sites.filter((s) => !s.remote_id) : sites, installs, version));
  const unreleasedBlocked = $derived(version.stage !== 'stable' ? candidates.filter((c) => c.channel === 'stable').length : 0);

  async function start(targets, activate) {
    const reinstall = candidates.some((c) => c.same && targets.includes(c.id));
    const jobId = await startJob({ action: 'repo.install', site_ids: targets, version_id: version.id, activate, reinstall });
    if (jobId) (ondone || onclose)?.();
  }

  async function release() {
    const ok = await confirmAction({ title: tr('plugin_page.release_version'), message: tr('plugin_page.release_version_question', { version: version.version }), action: tr('common.release') });
    if (!ok) return;
    try {
      await post(`/api/repo/versions/${version.id}/release`);
      toast(tr('plugin_page.version_released'));
      onreleased?.();
    } catch (err) {
      fail(err);
    }
  }
</script>

{#snippet releaseBanner()}
  <span>{tr('plugin_page.not_released_hint', { version: version.version, v: unreleasedBlocked === 1 ? ' ' + tr('plugin_page.one_site_blocked') : ' ' + tr('plugin_page.n_sites_blocked', { unreleasedBlocked }) })}</span>
  {#if canRepo() && !plugin.remote_id}<button class="btn primary" type="button" onclick={release}>{tr('plugin_page.release_now')}</button>{/if}
{/snippet}

<SitePicker title={tr('plugin_page.distribute_name_version', { name: plugin.name, version: version.version })} {candidates} verb={tr('plugin_page.distribute_lower')} preselect={installs.filter((i) => i.version !== version.version).map((i) => i.site_id)}
  activateOption={plugin.kind !== 'theme'} banner={unreleasedBlocked ? releaseBanner : null} onconfirm={start} {onclose} />

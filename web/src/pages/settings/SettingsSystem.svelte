<script>
  // Settings of the system.
  import { tr } from '../../lib/i18n.js';
  import Loading from '../../components/Loading.svelte';
  import { fmtDate, fmtAgo, fmtSize, fmtNumber } from '../../lib/format.js';
  import Tiles from '../../components/Tiles.svelte';

  let { system } = $props();

  const pct = (part, whole) => (whole ? Math.round((part / whole) * 100) : 0);
  const systemTiles = $derived(system ? [
    { num: system.load.length ? fmtNumber(system.load[0], 2) : '–', cap: tr('settings.load_cpus', { cpus: system.cpus, v: system.cpus === 1 ? tr('settings.core') : tr('settings.cores') }), kind: system.load[0] > system.cpus ? 'warn' : 'ok' },
    { num: system.mem_total ? `${pct(system.mem_total - system.mem_available, system.mem_total)} %` : '–', cap: tr('settings.memory_used_of', { fmtSize: fmtSize(system.mem_total - system.mem_available), fmtSize2: fmtSize(system.mem_total) }), kind: pct(system.mem_total - system.mem_available, system.mem_total) > 90 ? 'warn' : 'ok' },
    { num: fmtSize(system.app_rss || system.app_heap), cap: tr('settings.lighthouse_uses') },
    { num: system.disk_total ? `${pct(system.disk_total - system.disk_free, system.disk_total)} %` : '–', cap: tr('settings.disk_free', { fmtSize: fmtSize(system.disk_free) }), kind: system.disk_total && system.disk_free / system.disk_total < 0.1 ? 'warn' : 'ok' },
    { num: fmtSize(system.packages_size + system.docs_size), cap: tr('settings.repo_with_documents') },
    { num: fmtSize(system.backups_size), cap: tr('settings.backups_tile', { n: system.backups }), href: '#/backups' }
  ] : []);
</script>

<div class="pad-block">
  {#if system}
    <Tiles items={systemTiles} />
    <dl class="facts">
      <dt>{tr('common.version')}</dt>
      <dd>{tr('settings.version_go', { version: system.version, go_version: system.go_version })}</dd>
      <dt>{tr('settings.uptime')}</dt>
      <dd>{fmtDate(system.started_at)} ({fmtAgo(system.started_at)})</dd>
      <dt>{tr('settings.load')}</dt>
      <dd>{system.load.length ? system.load.map((v) => fmtNumber(v, 2)).join(' · ') + " " + tr('settings.load_minutes') : '–'}</dd>
      <dt>{tr('settings.memory')}</dt>
      <dd>{tr('settings.memory_total_available', { fmtSize: fmtSize(system.mem_total), fmtSize2: fmtSize(system.mem_available) })}{#if system.mem_limit} {tr('settings.container_limit', { fmtSize: fmtSize(system.mem_limit), fmtSize2: fmtSize(system.mem_cgroup) })}{/if}</dd>
      <dt>{tr('shell.product')}</dt>
      <dd>{tr('settings.lighthouse_memory', { fmtSize: fmtSize(system.app_rss), fmtSize2: fmtSize(system.app_heap), goroutines: system.goroutines })}</dd>
      <dt>{tr('settings.disk')}</dt>
      <dd>{tr('settings.disk_total_free', { fmtSize: fmtSize(system.disk_total), fmtSize2: fmtSize(system.disk_free) })}</dd>
      <dt>{tr('common.database')}</dt>
      <dd>{fmtSize(system.database_size)}</dd>
      <dt>{tr('common.repository')}</dt>
      <dd>{tr('settings.repo_size', { fmtSize: fmtSize(system.packages_size), versions: system.versions, plugins: system.plugins })}</dd>
      <dt>{tr('common.documents')}</dt>
      <dd>{fmtSize(system.docs_size)}</dd>
      <dt>{tr('site_backups.title')}</dt>
      <dd id="system-backups">{tr('settings.backups_size', { n: system.backups, size: fmtSize(system.backups_size) })}</dd>
      <dt>{tr('common.sites')}</dt>
      <dd>{system.sites}</dd>
    </dl>
  {:else}
    <Loading />
  {/if}
</div>

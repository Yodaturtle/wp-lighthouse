<script>
  import { untrack } from 'svelte';
  import { tr } from '../lib/i18n.js';
  // Selects the sites an action applies to. Rows with a reason in "blocked" cannot be selected.
  // Used wherever something goes to several sites: distributing, installing from WordPress.org.
  import Dialog from './Dialog.svelte';
  import DataTable from './DataTable.svelte';
  import { channelLabel } from '../lib/format.js';

  let { title, candidates = [], verb = tr('common.install_lower'), preselect = [], banner, columns: customColumns = null, activateOption = true, onconfirm, onclose } = $props();

  let targets = $state(untrack(() => preselect.filter((id) => candidates.some((c) => c.id === id && !c.blocked))));
  let activate = $state(false);
  let busy = $state(false);

  const defaultColumns = [
    { key: 'name', label: tr('common.site'), strong: true },
    { key: 'group', label: tr('common.group') },
    { key: 'channel', label: tr('common.channel'), text: (r) => channelLabel(r.channel) },
    { key: 'current', label: tr('common.installed') },
    { key: 'blocked', label: tr('common.note'), text: (r) => r.blocked || r.note || '' }
  ];

  const columns = $derived(customColumns || defaultColumns);

  async function confirm() {
    busy = true;
    await onconfirm(targets, activate);
    busy = false;
  }
</script>

<Dialog {title} size="l" {onclose} flush>
  {#if banner}<div class="banner inset">{@render banner()}</div>{/if}
  <DataTable rows={candidates} {columns} bind:selected={targets} selectable={(r) => !r.blocked} sortKey="name" searchPlaceholder={tr('common.search_site')} empty={tr('common.no_paired_sites')} />
  {#snippet footer()}
    {#if activateOption}
      <label class="check" style="margin-right: auto"><input type="checkbox" bind:checked={activate} /> {tr('common.activate_after_install')}</label>
    {/if}
    <button class="btn" type="button" onclick={() => onclose?.()}>{tr('common.cancel')}</button>
    <button class="btn primary" type="button" disabled={!targets.length || busy} onclick={confirm}>{tr('site_picker.verb_on_targets', { count: targets.length, verb })}</button>
  {/snippet}
</Dialog>

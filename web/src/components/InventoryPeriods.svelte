<script>
  import { tr } from '../lib/i18n.js';
  // Which site has its inventory read again how often: the general period, or one of its own.
  // A site of a coupled instance is read by that instance; a period of its own asks it more often.
  import { onMount } from 'svelte';
  import { get, put } from '../lib/api.js';
  import { fail } from '../lib/app.svelte.js';
  import { fmtDate } from '../lib/format.js';
  import Dialog from './Dialog.svelte';
  import DataTable from './DataTable.svelte';
  import Combobox from './Combobox.svelte';
  import Loading from './Loading.svelte';

  // hours: the general period; scope: 'own' or 'all'.
  let { hours, scope, onclose } = $props();

  let sites = $state(null);
  const steps = [1, 2, 4, 6, 12, 24, 48, 168];
  const hoursText = (n) => (n === 0 ? tr('inventory_periods.never') : tr('inventory_periods.every_hours', { count: n }));
  const lower = (s) => s.charAt(0).toLowerCase() + s.slice(1);
  const general = (site) => (site.remote_id && scope !== 'all' ? 0 : hours);
  const effective = (site) => (site.inventory_hours >= 0 ? site.inventory_hours : general(site));
  const choices = (site) => [
    { value: '-1', label: tr('inventory_periods.default', { period: lower(hoursText(general(site))) }) },
    { value: '0', label: tr('inventory_periods.never') },
    ...steps.map((n) => ({ value: String(n), label: hoursText(n) }))
  ];

  const columns = [
    { key: 'name', label: tr('common.site'), strong: true },
    { key: 'remote_name', label: tr('common.instance'), text: (r) => r.remote_name || tr('inventory_periods.own_instance'), filter: tr('inventory_periods.all_instances') },
    { key: 'report_at', label: tr('inventory_periods.last_inventory'), text: (r) => fmtDate(r.report_at), sort: (r) => r.report_at },
    { key: 'period', label: tr('inventory_periods.period'), custom: true, text: (r) => hoursText(effective(r)), sort: (r) => effective(r), filter: tr('inventory_periods.all_periods') }
  ];

  onMount(async () => {
    try {
      sites = (await get('/api/sites')).filter((s) => s.status === 'paired');
    } catch (err) {
      fail(err);
      sites = [];
    }
  });

  // An emptied field goes back to the general period.
  let redraw = $state({});
  async function setPeriod(site, value) {
    const n = value === '' ? -1 : Number(value);
    try {
      if (!Number.isNaN(n) && n !== site.inventory_hours) {
        await put(`/api/sites/${site.id}/inventory-hours`, { hours: n });
        site.inventory_hours = n;
      }
    } catch (err) {
      fail(err);
    }
    redraw[site.id] = (redraw[site.id] || 0) + 1;
  }
</script>

<Dialog title={tr('inventory_periods.title')} size="l" {onclose} flush guard={false}>
  <div id="inventory-periods">
    {#if sites === null}
      <Loading />
    {:else}
      <DataTable rows={sites} {columns} sortKey="name" searchPlaceholder={tr('common.search_site')}>
        {#snippet cell(row)}
          <div class="period-pick" data-site={row.name} data-own={row.inventory_hours >= 0}>
            {#key redraw[row.id]}
              <Combobox id={'ip-' + row.id} items={choices(row)} value={String(row.inventory_hours)} onchange={(v) => setPeriod(row, v)} />
            {/key}
          </div>
        {/snippet}
      </DataTable>
    {/if}
  </div>
  {#snippet footer()}
    <button class="btn" type="button" onclick={onclose}>{tr('common.close')}</button>
  {/snippet}
</Dialog>

<script>
  // The comments of all sites in numbers: where new ones are accepted, how many wait, and the
  // switch that turns comments off on several sites at once.
  import { tr } from '../lib/i18n.js';
  import { onMount } from 'svelte';
  import { get } from '../lib/api.js';
  import { fail, go } from '../lib/app.svelte.js';
  import { noZero, fmtNumber } from '../lib/format.js';
  import { COMMENT_STATES, commentState, canSwitchComments, switchComments } from '../lib/comments.js';
  import DataTable from '../components/DataTable.svelte';
  import Tiles from '../components/Tiles.svelte';

  let sites = $state(null);
  let selected = $state([]);
  let busy = $state(false);

  async function load() {
    try {
      sites = (await get('/api/sites')).filter((s) => s.status === 'paired');
    } catch (err) {
      sites ??= [];
      fail(err);
    }
  }
  onMount(() => {
    load();
    window.addEventListener('lh-sites', load);
    window.addEventListener('lh-job-closed', load);
    return () => {
      window.removeEventListener('lh-sites', load);
      window.removeEventListener('lh-job-closed', load);
    };
  });

  const rows = $derived(sites || []);
  const sum = (key) => rows.reduce((n, s) => n + (s.comments?.[key] || 0), 0);
  const inState = (key) => rows.filter((s) => commentState(s.comments) === key).length;
  const tiles = $derived(sites ? [
    { key: 'hold', num: fmtNumber(sum('hold')), cap: tr('comments.tile_hold'), kind: sum('hold') ? 'warn' : 'ok' },
    { key: 'spam', num: fmtNumber(sum('spam')), cap: tr('comments.tile_spam') },
    { key: 'open', num: inState('open'), cap: tr('comments.tile_open') },
    { key: 'off', num: inState('off'), cap: tr('comments.tile_off') }
  ] : []);

  const number = (key, label) => ({ key, label, num: true, text: (r) => (r.comments ? fmtNumber(r.comments[key]) : '–'), sort: (r) => r.comments?.[key] ?? -1 });
  const columns = [
    { key: 'name', label: tr('common.site'), strong: true },
    { key: 'group_name', label: tr('common.site_group'), filter: tr('backups.all_groups') },
    { key: 'state', label: tr('comments.state'), custom: true, text: (r) => COMMENT_STATES[commentState(r.comments)].text, filter: tr('comments.all_states') },
    number('hold', tr('comments.s_hold')),
    number('approve', tr('comments.s_approve')),
    number('spam', tr('comments.s_spam')),
    number('trash', tr('comments.s_trash'))
  ];

  const chosen = $derived(rows.filter((s) => selected.includes(s.id)));
  const toOff = $derived(chosen.filter((s) => commentState(s.comments) !== 'off'));
  const toOn = $derived(chosen.filter((s) => ['off', 'unknown'].includes(commentState(s.comments))));
  async function change(list, off) {
    busy = true;
    if (await switchComments(list, off)) selected = [];
    busy = false;
  }
</script>

<div class="page-head">
  <div class="title-block"><h1>{tr('comments.title')}</h1></div>
</div>
<Tiles items={tiles} />
<div class="card" id="comments-sites">
  {#snippet selectionTools()}
    <button class="btn" type="button" data-bulk="off" disabled={busy || !toOff.length} onclick={() => change(toOff, true)}>{noZero(tr('comments.n_action', { label: tr('comments.switch_off'), n: toOff.length }))}</button>
    <button class="btn" type="button" data-bulk="on" disabled={busy || !toOn.length} onclick={() => change(toOn, false)}>{noZero(tr('comments.n_action', { label: tr('comments.switch_on'), n: toOn.length }))}</button>
  {/snippet}
  <DataTable {rows} {columns} sortKey="hold" sortDir={-1} persist="comments-sites" loading={sites === null} searchPlaceholder={tr('common.search_site')} empty={tr('comments.no_sites')} onrow={(r) => go(`sites/${encodeURIComponent(r.id)}${r.level >= 3 ? '/comments' : ''}`)} bind:selected selectable={canSwitchComments} selection={selectionTools} selectionId="comments-sites-bulk">
    {#snippet cell(row)}
      {@const state = COMMENT_STATES[commentState(row.comments)]}
      <span class="badge {state.cls}">{state.text}</span>
    {/snippet}
  </DataTable>
</div>

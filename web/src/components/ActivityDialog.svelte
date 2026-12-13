<script>
  import { tr } from '../lib/i18n.js';
  // One entry of the activity log in full. What a site noted is shown as plain text; a changed
  // text is fetched from the site only when it is asked for.
  import { get } from '../lib/api.js';
  import { fail, go } from '../lib/app.svelte.js';
  import { fmtDate, fmtSize } from '../lib/format.js';
  import Dialog from './Dialog.svelte';

  let { entry, siteId, showSite = false, onclose } = $props();

  const d = $derived(entry.data || {});
  let diff = $state(null);
  let loading = $state(false);
  let textOnly = $state(true);

  const pair = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : null);
  const list = (v) => (Array.isArray(v) ? v.filter((x) => typeof x === 'string') : []);
  const keyed = (prefix, v) => (tr(prefix + v) !== prefix + v ? tr(prefix + v) : v);
  const field = (f) => keyed('activity.f_', f);
  const status = (s) => (s ? keyed('activity.s_', s) : '–');
  const option = (o) => (tr('activity.o_' + o.toLowerCase()) !== 'activity.o_' + o.toLowerCase() ? tr('activity.o_' + o.toLowerCase()) : o);

  // Changed values: label, before, after.
  const changes = $derived.by(() => {
    const out = [];
    for (const [key, labelKey] of [['title', 'f_title'], ['slug', 'f_slug'], ['author', 'f_author']]) {
      const p = pair(d[key]);
      if (p) out.push({ label: tr('activity.' + labelKey), from: p.from || '–', to: p.to || '–' });
    }
    const st = pair(d.status);
    if (st && entry.cat !== 'comments') out.push({ label: tr('activity.f_status'), from: status(st.from), to: status(st.to) });
    const user = pair(d.changes);
    if (user) {
      for (const k of ['email', 'display_name', 'url', 'nicename']) {
        const p = pair(user[k]);
        if (p) out.push({ label: field(k), from: p.from || '–', to: p.to || '–' });
      }
    }
    if (entry.kind === 'role_changed') out.push({ label: tr('activity.roles'), from: list(d.from).join(', ') || '–', to: list(d.to).join(', ') || '–' });
    if (entry.kind === 'comment_status') out.push({ label: tr('activity.f_status'), from: keyed('activity.cs_', d.from), to: keyed('activity.cs_', d.to) });
    const values = pair(d.values);
    if (values) {
      for (const k of Object.keys(values).sort()) {
        const p = pair(values[k]);
        if (p) out.push({ label: option(k), hint: k, from: p.from === '' ? '–' : p.from, to: p.to === '' ? '–' : p.to });
      }
    }
    return out;
  });
  const fields = $derived(list(d.fields).map(field));
  const meta = $derived(list(d.meta));
  const names = $derived(list(d.names).map(option));

  async function showDiff() {
    loading = true;
    try {
      diff = (await get(`/api/sites/${encodeURIComponent(siteId)}/activity/${entry.id}/diff`)).diff || {};
    } catch (err) {
      fail(err);
    }
    loading = false;
  }

  // Markup and shortcodes are pieces of their own; "text only" leaves them out.
  const markup = (line) => /^(<[^<>]*>|\[[^[\]]*\])$/.test(line);
  const shown = (lines) => (textOnly ? lines.filter((l) => !markup(l)) : lines);

  function openSite() {
    onclose();
    go('sites/' + entry.site_id);
  }
</script>

<Dialog title={entry.text} size="l" {onclose} guard={false}>
  <div class="form" id="activity-detail">
    <dl class="facts">
      <dt>{tr('common.time')}</dt>
      <dd>{fmtDate(entry.ts, true)}</dd>
      {#if showSite}<dt>{tr('common.site')}</dt><dd>{entry.site_name}</dd>{/if}
      <dt>{tr('activity.col_cat')}</dt>
      <dd>{tr('activity.cat_' + entry.cat)}</dd>
      {#if entry.object}
        <dt>{tr('activity.col_object')}</dt>
        <dd>{entry.object_text || entry.object}{#if d.type}<span class="muted"> · {d.type}</span>{/if}{#if entry.object_id}<span class="muted"> · #{entry.object_id}</span>{/if}</dd>
      {/if}
      {#if entry.actor}<dt>{tr('activity.col_actor')}</dt><dd id="activity-actor-value">{entry.actor}</dd>{/if}
      {#if entry.via}<dt>{tr('activity.col_via')}</dt><dd>{tr('activity.via_' + entry.via)}{#if d.by}<span class="muted"> · {tr('activity.by_person', { by: d.by })}</span>{/if}{#if d.embed}<span class="muted"> · {tr('activity.embedded')}</span>{/if}</dd>{/if}
      {#if fields.length}<dt>{tr('activity.fields')}</dt><dd>{fields.join(', ')}</dd>{/if}
      {#if meta.length}<dt>{tr('activity.meta')}</dt><dd><code>{meta.join(', ')}</code></dd>{/if}
      {#if names.length}<dt>{tr('activity.settings')}</dt><dd>{names.join(', ')}{#if d.more}<span class="muted"> {tr('activity.and_more', { count: d.more })}</span>{/if}</dd>{/if}
      {#if d.version}<dt>{tr('common.version')}</dt><dd>{d.version}</dd>{/if}
      {#if d.mime}<dt>{tr('activity.mime')}</dt><dd>{d.mime}</dd>{/if}
      {#if d.size}<dt>{tr('activity.size')}</dt><dd>{fmtSize(d.size)}</dd>{/if}
      {#if d.count && entry.kind === 'login_failed'}<dt>{tr('activity.attempts')}</dt><dd>{d.count}</dd>{/if}
      {#if list(d.roles).length && entry.kind !== 'role_changed'}<dt>{tr('activity.roles')}</dt><dd>{list(d.roles).join(', ')}</dd>{/if}
      {#if d.reassign}<dt>{tr('activity.reassign')}</dt><dd>{d.reassign}</dd>{/if}
      {#if d.name}<dt>{tr('common.name')}</dt><dd>{d.name}</dd>{/if}
      {#if d.owner}<dt>{tr('activity.owner')}</dt><dd>{d.owner}</dd>{/if}
      {#if pair(d.changes)?.password}<dt>{tr('activity.f_password')}</dt><dd>{tr('activity.changed')}</dd>{/if}
    </dl>

    {#if changes.length}
      <table class="data activity-changes" id="activity-changes">
        <thead><tr><th>{tr('activity.col_field')}</th><th>{tr('activity.before')}</th><th>{tr('activity.after')}</th></tr></thead>
        <tbody>
          {#each changes as c, i (i)}
            <tr><td title={c.hint || undefined}>{c.label}</td><td class="removed-value">{c.from}</td><td class="added-value">{c.to}</td></tr>
          {/each}
        </tbody>
      </table>
    {/if}

    {#if entry.diff}
      {#if !diff}
        <div class="row"><button class="btn" type="button" id="activity-show-diff" disabled={loading} onclick={showDiff}>{loading ? tr('common.loading') : tr('activity.show_diff')}</button></div>
      {:else if diff.too_large}
        <p class="muted" id="activity-diff-large">{tr('activity.diff_too_large')}</p>
      {:else}
        <div class="row">
          <h3>{tr('activity.diff')}</h3>
          <span class="spacer"></span>
          <label class="check"><input type="checkbox" id="activity-text-only" bind:checked={textOnly} /> {tr('activity.text_only')}</label>
        </div>
        <div class="activity-diff" id="activity-diff">
          {#each diff.parts || [] as part, i (i)}
            {#if part[0] === '…'}
              <div class="skip">{tr('activity.diff_skipped', { count: part[1] })}</div>
            {:else}
              {#each shown(part[1]) as line, j (j)}
                <div class={part[0] === '+' ? 'add' : part[0] === '-' ? 'del' : 'same'}><span class="mark">{part[0] === '=' ? ' ' : part[0]}</span>{line}</div>
              {/each}
            {/if}
          {/each}
          {#if diff.cut}<div class="skip">{tr('activity.diff_cut')}</div>{/if}
        </div>
      {/if}
    {/if}
  </div>
  {#snippet footer()}
    {#if showSite}<button class="btn" type="button" id="activity-open-site" onclick={openSite}>{tr('notifications.open_site')}</button>{/if}
    <button class="btn primary" type="button" onclick={onclose}>{tr('common.close')}</button>
  {/snippet}
</Dialog>

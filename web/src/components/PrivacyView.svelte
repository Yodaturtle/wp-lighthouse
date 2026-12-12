<script>
  import { tr } from '../lib/i18n.js';
  // A privacy report laid out by the server: header, scope, the notices on top, then one card
  // per category under its type. A report without the structure shows the sections of the
  // privacy tab of its plugin instead. Nothing can be set here.
  let { view, extra = [] } = $props();
  // Flags that call for attention are set apart from those nearly every report carries.
  const QUIET = ['free_text', 'identifier'];
</script>

<div class="privacy-view" data-structure={view.structure}>
  <dl class="facts">
    {#each view.head as f (f.label)}<dt>{f.label}</dt><dd>{f.value}</dd>{/each}
    {#if !view.head.length && view.version}<dt>{tr('common.version')}</dt><dd>{view.version}</dd>{/if}
    {#each extra as f (f.label)}<dt>{f.label}</dt><dd>{f.value}</dd>{/each}
    {#if view.structure !== 'privacy-report/1'}<dt>{tr('privacy.structure')}</dt><dd><span class="badge {view.structure ? 'error' : 'warn'}" data-unstructured>{view.structure ? tr('privacy.structure_unknown') : tr('privacy.unstructured')}</span></dd>{/if}
    {#if view.problems}<dt>{tr('privacy.problems')}</dt><dd class="privacy-problems">{view.problems}</dd>{/if}
    {#if view.scope}<dt>{tr('privacy.meta_scope')}</dt><dd class="privacy-scope">{view.scope}</dd>{/if}
  </dl>
  {#if view.structure === 'privacy-report/1'}
    <div class="section privacy-notices" data-notices={view.notices.length}>
      <h3 class="privacy-heading">{tr('privacy.notices')}</h3>
      {#if view.notices.length}
        <dl class="facts">{#each view.notices as n (n.label)}<dt>{n.label}</dt><dd>{n.value}</dd>{/each}</dl>
      {:else}
        <p class="muted">{tr('privacy.notices_none')}</p>
      {/if}
    </div>
    {#each view.groups as g (g.type)}
      <h3 class="privacy-type" data-type={g.type}>{g.label}</h3>
      {#each g.categories as c (c.id)}
        <div class="privacy-card" data-category={c.id}>
          <div class="privacy-card-head">
            <h4>{c.title}</h4>
            {#each c.flags as f (f.label)}<span class="badge {QUIET.includes(f.label) ? '' : 'warn'}" data-flag={f.label}>{f.value}</span>{/each}
          </div>
          <dl class="facts">{#each c.pairs as p (p.label)}<dt>{p.label}</dt><dd>{p.value || '–'}</dd>{/each}</dl>
        </div>
      {/each}
    {/each}
  {:else}
    {#each view.sections as s, i (i)}
      <h3 class="privacy-heading">{s.title}</h3>
      {#each s.blocks as b, j (j)}
        {#if b.table}
          <div class="table-wrap"><table class="data"><thead><tr>{#each b.table.columns as c, k (k)}<th>{c}</th>{/each}</tr></thead>
            <tbody>{#each b.table.rows as row, k (k)}<tr>{#each row as v, m (m)}<td>{v}</td>{/each}</tr>{/each}</tbody></table></div>
        {:else if b.pairs}
          <dl class="facts">{#each b.pairs as p, k (k)}<dt>{p.label}</dt><dd>{p.value || '–'}</dd>{/each}</dl>
        {:else if b.text}
          <p>{b.text}</p>
        {/if}
      {/each}
    {/each}
  {/if}
</div>

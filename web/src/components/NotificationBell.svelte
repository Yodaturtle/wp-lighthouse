<script>
  import { tr } from '../lib/i18n.js';
  import { app, go, notesSeen } from '../lib/app.svelte.js';
  import { fmtAgo } from '../lib/format.js';
  import NotificationDialog from './NotificationDialog.svelte';

  // The bell of the top bar: how many notifications are unseen, and the newest ones in a panel.
  // Opening the panel marks them as seen; what was unseen stays marked while it is open.
  const SHOWN = 12;
  let open = $state(false);
  let wasSeen = $state(0);
  let detail = $state(null);
  let root = $state();

  const items = $derived(app.notes.items.slice(0, SHOWN));
  const count = $derived(app.notes.unread > 99 ? '99+' : String(app.notes.unread));

  function toggle() {
    open = !open;
    if (open) {
      wasSeen = app.notes.seen;
      notesSeen();
    }
  }
  function outside(e) {
    if (open && root && !root.contains(e.target)) open = false;
  }
  function keys(e) {
    if (e.key === 'Escape' && open) {
      e.stopPropagation();
      open = false;
    }
  }
  function all() {
    open = false;
    go('notifications');
  }
</script>

<svelte:window onclick={outside} />

<div class="bell" bind:this={root} onkeydown={keys} role="presentation">
  <button class="bell-button" type="button" id="bell" aria-haspopup="dialog" aria-expanded={open} aria-label={app.notes.unread ? tr('notifications.bell_unread', { count: app.notes.unread }) : tr('notifications.title')} title={tr('notifications.title')} onclick={toggle}>
    <svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M6 9a6 6 0 0 1 12 0c0 6 2.5 7.5 2.5 7.5h-17S6 15 6 9" /><path d="M10 20a2.2 2.2 0 0 0 4 0" /></svg>
    {#if app.notes.unread}<span class="bell-count" id="bell-count">{count}</span>{/if}
  </button>
  {#if open}
    <div class="bell-panel" id="bell-panel" role="dialog" aria-label={tr('notifications.title')}>
      <div class="bell-head"><strong>{tr('notifications.title')}</strong></div>
      {#if items.length}
        <ul class="bell-list">
          {#each items as n (n.id)}
            <li>
              <button type="button" class="bell-item" class:unseen={n.id > wasSeen} data-note={n.id} onclick={() => { detail = n; open = false; }}>
                <span class="note-dot {n.level}" aria-hidden="true"></span>
                <span class="bell-text">
                  <span class="bell-subject" title={n.subject}>{n.subject}</span>
                  <span class="bell-meta">{n.site_name ? n.site_name + ' · ' : ''}{fmtAgo(n.ts)}</span>
                </span>
              </button>
            </li>
          {/each}
        </ul>
      {:else}
        <p class="bell-empty muted">{tr('notifications.none')}</p>
      {/if}
      <div class="bell-foot"><button class="btn small" type="button" id="bell-all" onclick={all}>{tr('notifications.show_all')}</button></div>
    </div>
  {/if}
</div>

{#if detail}
  <NotificationDialog note={detail} onclose={() => (detail = null)} />
{/if}

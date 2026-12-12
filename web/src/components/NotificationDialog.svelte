<script>
  import { tr } from '../lib/i18n.js';
  import { go } from '../lib/app.svelte.js';
  import { fmtDate, NOTE_EVENTS } from '../lib/format.js';
  import Dialog from './Dialog.svelte';

  // One notification in full. Its text may come from a site and is shown as plain text.
  let { note, onclose } = $props();

  function openSite() {
    const id = note.site_id;
    onclose();
    go('sites/' + id);
  }
</script>

<Dialog title={tr('notifications.one')} size="m" {onclose} guard={false}>
  <div class="form" id="note-detail">
    <h2 class="note-subject"><span class="note-dot {note.level}" aria-hidden="true"></span> {note.subject}</h2>
    <dl class="facts">
      <dt>{tr('common.time')}</dt>
      <dd>{fmtDate(note.ts)}</dd>
      <dt>{tr('notifications.kind')}</dt>
      <dd>{NOTE_EVENTS[note.event] || note.event}</dd>
      {#if note.site_name}
        <dt>{tr('common.site')}</dt>
        <dd>{note.site_name}</dd>
      {/if}
      {#if note.actor}
        <dt>{tr('common.by')}</dt>
        <dd>{note.actor}</dd>
      {/if}
    </dl>
    {#if note.body}<pre class="note-body">{note.body}</pre>{/if}
  </div>
  {#snippet footer()}
    {#if note.site_id}<button class="btn" type="button" id="note-site" onclick={openSite}>{tr('notifications.open_site')}</button>{/if}
    <button class="btn primary" type="button" onclick={onclose}>{tr('common.close')}</button>
  {/snippet}
</Dialog>

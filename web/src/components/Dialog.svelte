<script module>
  import { tr } from '../lib/i18n.js';
  // Only the topmost dialog reacts to Escape. Other layers above the page join the same stack.
  export const stack = [];
</script>

<script>
  import { onMount } from 'svelte';
  import { confirmAction } from '../lib/app.svelte.js';

  // guard: closing without saving asks first once something was entered in the dialog.
  let { title, size = 'm', onclose, children, footer, tabs, flush = false, guard = true } = $props();
  const token = {};
  let dirty = $state(false);
  let asking = false;

  // Search and filter fields of tables only narrow a view; they change nothing.
  function noteInput(e) {
    const t = e.target;
    if (!guard || !t || t.type === 'search' || t.closest?.('.filter-field, .table-tools, [data-pristine]')) return;
    dirty = true;
  }

  async function close() {
    if (dirty && guard) {
      if (asking) return;
      asking = true;
      const ok = await confirmAction({ title: tr('dialog.discard_title'), message: tr('dialog.discard_question'), action: tr('dialog.discard'), danger: true });
      asking = false;
      if (!ok) return;
    }
    onclose?.();
  }

  // A cancel button in the footer closes through the same check.
  function footerClick(e) {
    const b = e.target.closest?.('button');
    if (!b || !dirty || !guard || b.innerText.trim() !== tr('common.cancel')) return;
    e.preventDefault();
    e.stopImmediatePropagation();
    close();
  }

  onMount(() => {
    stack.push(token);
    const saved = () => (dirty = false);
    window.addEventListener('lh-saved', saved);
    return () => {
      window.removeEventListener('lh-saved', saved);
      const i = stack.indexOf(token);
      if (i >= 0) stack.splice(i, 1);
    };
  });

  function onkeydown(e) {
    if (e.key === 'Escape' && stack[stack.length - 1] === token) {
      e.stopPropagation();
      close();
    }
  }
</script>

<svelte:window {onkeydown} />

<div class="overlay" role="presentation" onmousedown={(e) => e.target === e.currentTarget && close()}>
  <div class="dialog {size}" class:tabbed={!!tabs} role="dialog" aria-modal="true" aria-label={title} oninput={noteInput} onchange={noteInput}>
    <div class="dialog-head">
      <h2 {title}>{title}</h2>
      <button class="icon-btn" type="button" aria-label={tr('common.close')} onclick={close}>✕</button>
    </div>
    {#if tabs}<div class="dialog-tabs">{@render tabs()}</div>{/if}
    <div class="dialog-body" class:flush>{@render children?.()}</div>
    {#if footer}<div class="dialog-foot" onclickcapture={footerClick}>{@render footer()}</div>{/if}
  </div>
</div>

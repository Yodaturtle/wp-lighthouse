<script>
  import { tr } from '../lib/i18n.js';
  // A button whose action is chosen with the arrow on its right edge. The button carries the
  // label of the chosen action; hovering over it or over an entry shows what the action does.
  import { tick } from 'svelte';
  import { placeFor, applyPlace, follow } from '../lib/float.js';

  let { items = [], value = $bindable(), onclick, disabled = false, primary = true, id = undefined } = $props();

  let open = $state(false);
  let list = $state();
  let root = $state();
  let active = $state(0);
  const current = $derived(items.find((i) => i.value === value) || items[0]);

  async function toggle() {
    open = !open;
    if (!open) return;
    active = Math.max(0, items.findIndex((i) => i.value === current?.value));
    await tick();
    position();
    list?.querySelectorAll('[role="option"]')[active]?.focus();
  }
  // The list lies above everything else, aligned with the right edge of the button, and opens
  // upwards or downwards depending on the room in the window.
  function position() {
    if (!root || !list) return;
    applyPlace(list, placeFor(root, { align: 'end', minHeight: 160, maxHeight: 320, width: list.offsetWidth }));
  }
  $effect(() => {
    if (!open) return;
    return follow(position, list);
  });
  function choose(item) {
    value = item.value;
    open = false;
  }
  function onkeydown(e) {
    if (!open) return;
    const move = (to) => {
      e.preventDefault();
      active = (to + items.length) % items.length;
      list?.querySelectorAll('[role="option"]')[active]?.focus();
    };
    if (e.key === 'ArrowDown') move(active + 1);
    else if (e.key === 'ArrowUp') move(active - 1);
    else if (e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      open = false;
    }
  }
  // A click elsewhere closes the list.
  function outside(node) {
    const away = (e) => {
      if (open && !node.contains(e.target)) open = false;
    };
    document.addEventListener('pointerdown', away, true);
    return { destroy: () => document.removeEventListener('pointerdown', away, true) };
  }
</script>

<div class="split" bind:this={root} use:outside {onkeydown} role="presentation">
  <button class="btn split-main" class:primary {id} type="button" title={current?.hint} {disabled} onclick={() => onclick?.(current?.value)}>{current?.label}</button>
  <button class="btn split-toggle" class:primary type="button" aria-haspopup="listbox" aria-expanded={open} aria-label={tr('split_button.choose')} title={tr('split_button.choose')} {disabled} onclick={toggle}>▾</button>
  {#if open}
    <ul class="split-list" role="listbox" bind:this={list}>
      {#each items as item, i (item.value)}
        <li role="option" tabindex="-1" aria-selected={item.value === current?.value} class:chosen={item.value === current?.value} data-value={item.value} title={item.hint}
          onclick={() => choose(item)} onkeydown={(e) => (e.key === 'Enter' || e.key === ' ') && (e.preventDefault(), choose(item))} onmousemove={() => (active = i)}>
          {item.label}
        </li>
      {/each}
    </ul>
  {/if}
</div>

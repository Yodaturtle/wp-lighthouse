<script>
  import { tr } from '../lib/i18n.js';
  // The menu of a right click. It lies above everything, takes the keyboard while it is open
  // and closes with Escape, a click elsewhere, scrolling or a change of the page.
  import { tick } from 'svelte';
  import { menu, openMenu, closeMenu } from '../lib/menu.svelte.js';
  import { stack } from './Dialog.svelte';

  let box = $state(null);
  let place = $state({ left: 0, top: 0 });
  let before = null; // what had the focus when the menu opened
  const token = {};

  const entries = () => [...(box?.querySelectorAll('[role="menuitem"]:not([aria-disabled="true"])') || [])];

  // The menu stays inside the window: it opens to the left or upwards where space runs out.
  $effect(() => {
    if (!menu.open) return;
    menu.x;
    menu.y;
    menu.groups;
    tick().then(() => {
      if (!box) return;
      const { width, height } = box.getBoundingClientRect();
      const left = menu.x + width + 8 > window.innerWidth ? Math.max(8, menu.x - width) : menu.x;
      const top = menu.y + height + 8 > window.innerHeight ? Math.max(8, window.innerHeight - height - 8) : menu.y;
      place = { left, top };
      box.focus({ preventScroll: true });
    });
  });

  // While it is open the menu is the topmost layer, so Escape closes it and no dialog below.
  $effect(() => {
    if (!menu.open) return;
    before = document.activeElement;
    stack.push(token);
    return () => {
      const i = stack.indexOf(token);
      if (i >= 0) stack.splice(i, 1);
      if (before instanceof HTMLElement && document.contains(before)) before.focus({ preventScroll: true });
      before = null;
    };
  });

  function choose(item) {
    if (item.disabled) return;
    closeMenu();
    // After the menu is gone, so a dialog the entry opens gets the focus.
    setTimeout(item.run, 0);
  }

  function onkeydown(e) {
    if (!menu.open) return;
    const list = entries();
    const at = list.indexOf(document.activeElement);
    const move = (to) => {
      e.preventDefault();
      list[(to + list.length) % list.length]?.focus();
    };
    if (e.key === 'Escape' || e.key === 'Tab') {
      e.preventDefault();
      e.stopPropagation();
      closeMenu();
    } else if (e.key === 'ArrowDown') move(at + 1);
    else if (e.key === 'ArrowUp') move(at < 0 ? list.length - 1 : at - 1);
    else if (e.key === 'Home') move(0);
    else if (e.key === 'End') move(list.length - 1);
  }

  function oncontextmenu(e) {
    // On the menu itself nothing opens, neither this menu nor the one of the browser.
    if (box?.contains(e.target)) {
      e.preventDefault();
      return;
    }
    // The menu of the browser is only left to fields one types into.
    if (!openMenu(e)) closeMenu();
  }
  const outside = (e) => menu.open && !box?.contains(e.target) && closeMenu();
</script>

<svelte:window onkeydowncapture={onkeydown} onresize={closeMenu} onblur={closeMenu} onhashchange={closeMenu} />
<svelte:document {oncontextmenu} onpointerdowncapture={outside} onwheelcapture={outside} />

{#if menu.open}
  <div class="ctx-menu" role="menu" tabindex="-1" aria-label={menu.title || tr('menu.label')} bind:this={box} style:left={place.left + 'px'} style:top={place.top + 'px'}>
    {#if menu.title}<div class="ctx-title" title={menu.title}>{menu.title}</div>{/if}
    {#each menu.groups as group, g (g)}
      {#if g > 0 || menu.title}<div class="ctx-sep" role="separator"></div>{/if}
      {#each group as item, i (i)}
        <button class="ctx-item" class:danger={item.danger} type="button" role="menuitem" aria-disabled={item.disabled ? 'true' : undefined} title={item.hint || ''} onclick={() => choose(item)}>{item.label}</button>
      {/each}
    {/each}
  </div>
{/if}

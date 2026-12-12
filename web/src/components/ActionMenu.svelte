<script>
  import { tr } from '../lib/i18n.js';
  import { toggleMenu } from '../lib/bars.js';

  // One button "Actions" for everything that can be done with a list. The actions are written
  // as ordinary buttons and links inside; they are not shown but offered as the entries of the
  // menu, with their label, their state and their order. <span data-menu-heading> sets a heading
  // between groups. The button is greyed out while no action is possible.
  let { children, id = undefined, label = tr('common.actions') } = $props();

  let box = $state(null);
  let idle = $state(true);

  const entries = () => [...box.querySelectorAll('button, a.btn, [data-menu-heading]')];
  const usable = (el) => !el.hasAttribute('data-menu-heading') && !el.disabled;

  $effect(() => {
    if (!box) return;
    const check = () => (idle = !entries().some(usable));
    check();
    const mo = new MutationObserver(check);
    mo.observe(box, { childList: true, subtree: true, attributes: true, attributeFilter: ['disabled'] });
    return () => mo.disconnect();
  });
</script>

<span class="action-menu">
  <button class="btn action-trigger" type="button" {id} data-actions aria-haspopup="menu" aria-expanded="false" disabled={idle} onclick={(e) => toggleMenu(e.currentTarget, entries())}>{label}<span class="caret" aria-hidden="true">▾</span></button>
  <span class="action-items" bind:this={box} hidden>{@render children()}</span>
</span>

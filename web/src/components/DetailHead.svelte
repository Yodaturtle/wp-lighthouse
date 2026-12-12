<script>
  // Head of a detail page (site, plugin): way back, title with badges, a link or note below,
  // a search and the actions on the right. Every detail page uses it, so they all look and behave the same.
  let { crumb, href, title, badges, sub, search, actions } = $props();
</script>

<div class="page-head">
  <div class="title-block">
    <a class="crumb" {href}>{crumb}</a>
    <h1 class="row" style="flex-wrap: nowrap">
      <span class="cell-clip" {title}>{title}</span>
      {@render badges?.()}
    </h1>
    {#if sub}<div class="sub">{@render sub()}</div>{/if}
  </div>
  {#if search}<div class="page-search">{@render search()}</div>{/if}
  {#if actions}<div class="page-actions">{@render actions()}</div>{/if}
</div>

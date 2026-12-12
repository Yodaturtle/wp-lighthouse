<script>
  // Takes files dropped anywhere on its content. While files are dragged over it, a frame and a
  // short label say what will happen with them.
  let { label = '', enabled = true, fill = false, ondrop, children } = $props();
  let depth = $state(0);
  const carriesFiles = (e) => [...(e.dataTransfer?.types || [])].includes('Files');

  function enter(e) {
    if (!enabled || !carriesFiles(e)) return;
    e.preventDefault();
    depth += 1;
  }
  function over(e) {
    if (!enabled || !carriesFiles(e)) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = 'copy';
  }
  function leave(e) {
    if (!enabled || !carriesFiles(e)) return;
    depth = Math.max(0, depth - 1);
  }
  function drop(e) {
    if (!enabled || !carriesFiles(e)) return;
    e.preventDefault();
    depth = 0;
    if (e.dataTransfer.files?.length) ondrop?.(e.dataTransfer.files);
  }
</script>

<div class="drop-target" class:fill role="presentation" ondragenter={enter} ondragover={over} ondragleave={leave} ondrop={drop}>
  {@render children()}
  {#if enabled && depth > 0}
    <div class="drop-overlay"><span>{label}</span></div>
  {/if}
</div>

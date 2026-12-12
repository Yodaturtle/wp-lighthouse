<script>
  // Coupled instances: the ones bound in here and the accesses given to others.
  import { tr } from '../../lib/i18n.js';
  import { post, patch, del } from '../../lib/api.js';
  import { fail, confirmAction } from '../../lib/app.svelte.js';
  import { fmtDate, fmtAgo, readableUrl } from '../../lib/format.js';
  import { copyText } from '../../lib/actions.js';
  import DataTable from '../../components/DataTable.svelte';
  import Combobox from '../../components/Combobox.svelte';
  import Dialog from '../../components/Dialog.svelte';

  let { groups, coupling, ownPlugins, load, save } = $props();

  let tokenDialog = $state(null); // { name, level, login, group_ids, expires, token }
  let remoteDialog = $state(null); // { id, name, url, token, group_id }
  // The three rights on sites build on each other; the same names are used wherever a right is chosen.
  const tokenLevels = [
    { value: 1, label: tr('settings.level_read'), hint: tr('settings.level_read_hint') },
    { value: 2, label: tr('settings.level_maintain'), hint: tr('settings.level_maintain_hint') },
    { value: 3, label: tr('settings.level_manage'), hint: tr('settings.level_manage_hint') }
  ];
  const releaseModes = [
    { value: 1, label: tr('settings.release_here'), hint: tr('settings.release_here_hint') },
    { value: 2, label: tr('settings.adopt_release'), hint: tr('settings.adopt_release_hint') }
  ];
  const pushModes = [
    { value: 0, label: tr('settings.push_none') },
    { value: 1, label: tr('common.all'), hint: tr('settings.push_all_hint') },
    { value: 2, label: tr('settings.push_selected') }
  ];
  const groupNames = (ids) => (ids.length ? ids.map((id) => groups.find((g) => g.id === id)?.name || '?').join(', ') : tr('common.all'));
  async function saveToken(e) {
    e.preventDefault();
    const t = tokenDialog;
    try {
      const res = await post('/api/coupling/tokens', {
        name: t.name,
        level: t.level,
        login: t.login,
        group_ids: t.byGroup ? t.group_ids : [],
        packages: t.accept ? t.packages : 0,
        sites: t.sites,
        repo: t.repo,
        expires_at: t.limited && t.expires ? Math.floor(new Date(t.expires + 'T23:59:59').getTime() / 1000) : 0
      });
      tokenDialog = { ...t, token: res.token };
      await load();
    } catch (err) {
      fail(err);
    }
  }
  function togglePushPlugin(id) {
    const ids = remoteDialog.push_plugin_ids;
    remoteDialog.push_plugin_ids = ids.includes(id) ? ids.filter((x) => x !== id) : [...ids, id];
  }
  // A coupling is shown for one of its parts: the sites of the other instance or its repository.
  // Couplings from before 0.19 cover both and appear in both lists.
  const repoRow = (r) => r.use_repo || r.push_mode > 0 || !r.use_sites;
  const repoAccess = (t) => t.repo || t.packages > 0;
  const openRemote = (r, part = 'sites') =>
    (remoteDialog = r
      ? { id: r.id, part, name: r.name, url: r.url, token: '', group_id: r.group_id, site_count: r.site_count, use_sites: r.use_sites, use_repo: r.use_repo, grant_sites: r.grant_sites, grant_repo: r.grant_repo, repo_note: r.repo_note, packages: r.packages, push_mode: r.push_mode, push_plugin_ids: [...r.push_plugin_ids], push_note: r.push_note, skipped: r.skipped || [] }
      : { id: 0, part, name: '', url: '', token: '', group_id: groups[0]?.id || '', use_sites: part === 'sites', use_repo: part === 'repo', push_mode: 0, push_plugin_ids: [] });
  const newToken = (part) => (tokenDialog = { name: '', limited: false, expires: '', sites: part === 'sites', level: 2, login: false, byGroup: false, group_ids: [], repo: part === 'repo', accept: false, packages: 1, token: '' });
  const remoteReady = $derived(
    !!remoteDialog &&
      (remoteDialog.id
        ? true
        : remoteDialog.use_sites || remoteDialog.use_repo || remoteDialog.push_mode > 0) &&
      (remoteDialog.push_mode !== 2 || remoteDialog.push_plugin_ids.length > 0)
  );
  const tokenReady = $derived(
    !!tokenDialog && (tokenDialog.sites || tokenDialog.repo || tokenDialog.accept) && (!tokenDialog.limited || !!tokenDialog.expires) && (!tokenDialog.sites || !tokenDialog.byGroup || tokenDialog.group_ids.length > 0)
  );
  function toggleTokenGroup(id) {
    const ids = tokenDialog.group_ids;
    tokenDialog.group_ids = ids.includes(id) ? ids.filter((x) => x !== id) : [...ids, id];
  }
  async function removeToken(t, part) {
    const what = part === 'sites' ? tr('settings.to_sites') : tr('settings.to_repository');
    if (await confirmAction({ title: tr('settings.remove_access'), message: tr('settings.remove_access_question', { name: t.name, what }), action: tr('common.remove'), danger: true })) save(() => del(`/api/coupling/tokens/${t.id}?part=${part}`), tr('common.removed'));
  }
  async function saveRemote(e) {
    e.preventDefault();
    const r = remoteDialog;
    const repo = { use_repo: r.use_repo, push_mode: r.push_mode, push_plugin_ids: r.push_mode === 2 ? r.push_plugin_ids : [] };
    // An existing coupling is changed for the part that was opened; the other part stays as it is.
    const body = r.id ? { name: r.name, token: r.token, ...(r.part === 'sites' ? {} : repo) } : { name: r.name, url: r.url, token: r.token, use_sites: r.use_sites, ...repo };
    if (await save(() => (r.id ? patch(`/api/coupling/remotes/${r.id}`, body) : post('/api/coupling/remotes', body)))) remoteDialog = null;
  }
  async function syncRemote() {
    const r = remoteDialog;
    remoteDialog = null;
    await save(() => post(`/api/coupling/remotes/${r.id}/sync`, {}), tr('settings.synced'));
  }
  async function removeRemote() {
    const r = remoteDialog;
    const message = r.part === 'sites' ? tr('settings.remove_remote_question', { name: r.name }) : tr('settings.remove_repo_question', { name: r.name });
    if (!(await confirmAction({ title: r.part === 'sites' ? tr('common.remove_instance') : tr('settings.remove_repository'), message, action: tr('common.remove'), danger: true }))) return;
    remoteDialog = null;
    save(() => del(`/api/coupling/remotes/${r.id}?part=${r.part}`), tr('common.removed'));
  }
  const stand = { key: 'synced_at', label: tr('common.state'), custom: true, text: (r) => r.last_error || fmtAgo(r.synced_at), sort: (r) => r.synced_at };
  const address = { key: 'url', label: tr('common.address'), text: (r) => readableUrl(r.url).replace(/^https?:\/\//, '') };
  const remoteColumns = [
    { key: 'name', label: tr('common.name'), strong: true },
    address,
    { key: 'site_count', label: tr('common.sites'), text: (r) => (r.grant_sites ? String(r.site_count) + (r.skipped?.length ? ` (+${r.skipped.length})` : '') : tr('settings.not_granted')), sort: (r) => r.site_count },
    stand
  ];
  const repoColumns = [
    { key: 'name', label: tr('common.name'), strong: true },
    address,
    { key: 'plugin_count', label: tr('settings.plugins_from_there'), text: (r) => (!r.use_repo ? '–' : r.grant_repo ? `${r.plugin_count} ${r.plugin_count === 1 ? tr('common.plugin') : tr('common.plugins')}` : tr('settings.not_granted')), sort: (r) => r.plugin_count },
    { key: 'push_mode', label: tr('settings.push_there'), custom: true, text: (r) => pushText(r) },
    stand
  ];
  const pushText = (r) => (r.push_mode === 1 ? tr('settings.all_own_plugins') : r.push_mode === 2 ? `${r.push_plugin_ids.length} ${r.push_plugin_ids.length === 1 ? tr('common.plugin') : tr('common.plugins')}` : r.packages > 0 ? tr('settings.on_distribution') : '–');
  const validity = [
    { key: 'expires_at', label: tr('settings.valid_until'), text: (r) => (r.expires_at ? fmtDate(r.expires_at) : tr('settings.unlimited')), sort: (r) => r.expires_at || Infinity },
    { key: 'last_used_at', label: tr('settings.last_used'), text: (r) => fmtAgo(r.last_used_at), sort: (r) => r.last_used_at }
  ];
  const tokenColumns = [
    { key: 'name', label: tr('common.name'), strong: true },
    { key: 'level', label: tr('settings.right'), text: (r) => tokenLevels.find((l) => l.value === r.level)?.label + (r.login ? tr('settings.backend_login_suffix') : '') },
    { key: 'group_ids', label: tr('settings.tab_groups'), text: (r) => groupNames(r.group_ids) },
    ...validity
  ];
  const repoTokenColumns = [
    { key: 'name', label: tr('common.name'), strong: true },
    { key: 'repo', label: tr('settings.fetch_plugins'), text: (r) => (r.repo ? tr('settings.allowed') : '–') },
    { key: 'packages', label: tr('settings.push_plugins'), text: (r) => (r.packages === 1 ? tr('settings.allowed_release_here') : r.packages === 2 ? tr('settings.allowed_release_adopted') : '–') },
    ...validity
  ];
</script>

{#snippet syncState(row, col)}
  {#if col.key === 'push_mode'}
    {pushText(row)}{#if row.push_note} <span class="badge warn" title={row.push_note}>{tr('common.note')}</span>{/if}
  {:else if row.last_error}<span class="badge error" title={row.last_error}>{tr('common.error')}</span> <span class="cell-clip wide" title={row.last_error}>{row.last_error}</span>{:else}{fmtAgo(row.synced_at)}{/if}
{/snippet}
<div class="table-title" id="cp-remotes"><h2>{tr('settings.remotes')}</h2></div>
<DataTable rows={coupling.remotes.filter((r) => r.use_sites)} columns={remoteColumns} sortKey="name" search={false} empty={tr('settings.no_remotes')} onrow={(r) => openRemote(r, 'sites')} cell={syncState}>
  {#snippet tools()}
    <span class="spacer"></span>
    <button class="btn primary" type="button" onclick={() => openRemote(null, 'sites')}>{tr('settings.add_remote')}</button>
  {/snippet}
</DataTable>
<div class="table-title sep" id="cp-tokens"><h2>{tr('settings.tokens')}</h2></div>
<DataTable rows={coupling.tokens.filter((t) => t.sites)} columns={tokenColumns} sortKey="name" search={false} empty={tr('settings.no_tokens')}>
  {#snippet tools()}
    <span class="spacer"></span>
    <button class="btn primary" type="button" onclick={() => newToken('sites')}>{tr('settings.create_token')}</button>
  {/snippet}
  {#snippet actions(row)}
    <button class="btn small danger" type="button" onclick={() => removeToken(row, 'sites')}>{tr('common.remove')}</button>
  {/snippet}
</DataTable>
<div class="table-title sep" id="cp-repos"><h2>{tr('settings.repo_remotes')}</h2></div>
<DataTable rows={coupling.remotes.filter(repoRow)} columns={repoColumns} sortKey="name" search={false} empty={tr('settings.no_repo_remotes')} onrow={(r) => openRemote(r, 'repo')} cell={syncState}>
  {#snippet tools()}
    <span class="spacer"></span>
    <button class="btn primary" type="button" onclick={() => openRemote(null, 'repo')}>{tr('settings.add_repo_remote')}</button>
  {/snippet}
</DataTable>
<div class="table-title sep" id="cp-repo-tokens"><h2>{tr('settings.repo_tokens')}</h2></div>
<DataTable rows={coupling.tokens.filter(repoAccess)} columns={repoTokenColumns} sortKey="name" search={false} empty={tr('settings.no_tokens')}>
  {#snippet tools()}
    <span class="spacer"></span>
    <button class="btn primary" type="button" onclick={() => newToken('repo')}>{tr('settings.create_token')}</button>
  {/snippet}
  {#snippet actions(row)}
    <button class="btn small danger" type="button" onclick={() => removeToken(row, 'repo')}>{tr('common.remove')}</button>
  {/snippet}
</DataTable>

{#if remoteDialog}
  {@const fresh = !remoteDialog.id}
  {@const sitesPart = fresh || remoteDialog.part === 'sites'}
  {@const repoPart = fresh || remoteDialog.part === 'repo'}
  <Dialog title={fresh ? tr('settings.add_other_instance') : remoteDialog.part === 'sites' ? tr('common.coupled_instance') : tr('settings.coupled_repository')} size="m" onclose={() => (remoteDialog = null)}>
    <form class="form" id="remote-form" onsubmit={saveRemote}>
      <div class="form-grid">
        <div class="form-row">
          <label for="rm-name">{tr('common.name')}</label>
          <!-- svelte-ignore a11y_autofocus -->
          <input class="field" id="rm-name" required autofocus bind:value={remoteDialog.name} />
        </div>
        <div class="form-row">
          <label for="rm-url">{tr('common.address')}</label>
          <input class="field" id="rm-url" type="url" required disabled={!fresh} placeholder={tr('settings.ph_remote_url')} bind:value={remoteDialog.url} />
        </div>
      </div>
      <div class="form-row">
        <label for="rm-token">{tr('common.key')}</label>
        <input class="field mono" id="rm-token" type="password" autocomplete="off" required={fresh} placeholder={fresh ? tr('settings.created_in_other_instance') : tr('common.stored_keep_empty')} bind:value={remoteDialog.token} />
      </div>
      {#if sitesPart}
        <fieldset class="settings-section">
          <legend>{tr('common.sites')}</legend>
          {#if fresh}
            <label class="check" title={tr('settings.use_sites_hint')}><input type="checkbox" id="rm-sites" bind:checked={remoteDialog.use_sites} /> {tr('settings.use_sites')}</label>
          {:else}
            <span title={tr('settings.sites_in_groups_hint')}>{remoteDialog.grant_sites ? (remoteDialog.site_count === 1 ? tr('settings.one_site_included') : tr('settings.n_sites_included', { site_count: remoteDialog.site_count })) : tr('settings.token_grants_no_sites')}</span>
            {#if remoteDialog.skipped?.length}<p class="hint" id="rm-skipped">{tr('settings.skipped_direct', { names: remoteDialog.skipped.join(', ') })}</p>{/if}
          {/if}
        </fieldset>
      {/if}
      {#if repoPart}
        <fieldset class="settings-section">
          <legend>{tr('common.repository')}</legend>
          <label class="check" title={tr('settings.use_repo_hint')}><input type="checkbox" id="rm-repo" bind:checked={remoteDialog.use_repo} /> {tr('settings.use_repo')}</label>
          {#if !fresh && remoteDialog.use_repo && !remoteDialog.grant_repo}<span class="hint">{tr('settings.token_grants_no_repo')}</span>{/if}
          {#if remoteDialog.repo_note}<span class="hint">{tr('settings.repo_note', { repo_note: remoteDialog.repo_note })}</span>{/if}
          <div class="form-row" title={tr('settings.push_hint')}>
            <label for="rm-push">{tr('settings.push_own_plugins')}</label>
            <Combobox id="rm-push" items={pushModes} bind:value={remoteDialog.push_mode} />
          </div>
          {#if remoteDialog.push_mode === 2}
            <div class="check-list" role="group" aria-label={tr('common.plugins')}>
              {#each ownPlugins as pl (pl.id)}
                <label class="check"><input type="checkbox" checked={remoteDialog.push_plugin_ids.includes(pl.id)} onchange={() => togglePushPlugin(pl.id)} /> {pl.name}</label>
              {:else}
                <span class="muted">{tr('settings.own_repo_empty')}</span>
              {/each}
            </div>
          {/if}
          {#if remoteDialog.push_mode > 0 && remoteDialog.push_note}<span class="hint">{remoteDialog.push_note}</span>{/if}
        </fieldset>
      {/if}
    </form>
    {#snippet footer()}
      {#if !fresh}
        <button class="btn danger" type="button" onclick={removeRemote}>{tr('common.remove')}</button>
        <button class="btn" type="button" style="margin-right: auto" onclick={syncRemote}>{tr('settings.sync_now')}</button>
      {/if}
      <button class="btn" type="button" onclick={() => (remoteDialog = null)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="submit" form="remote-form" disabled={!remoteReady}>{fresh ? tr('settings.include') : tr('common.save')}</button>
    {/snippet}
  </Dialog>
{/if}

{#if tokenDialog}
  <Dialog title={tokenDialog.token ? tr('common.key') : tr('settings.token_for_instance')} size="m" onclose={() => (tokenDialog = null)}>
    {#if tokenDialog.token}
      <div class="form">
        <p>{tr('settings.token_shown_once')}</p>
        <div class="secret mono">{tokenDialog.token}</div>
        <div class="row"><button class="btn" type="button" onclick={() => copyText(tokenDialog.token)}>{tr('common.copy')}</button></div>
        {#if tokenDialog.token.includes('+')}<p class="hint">{tr('settings.token_holds_two_keys')}</p>{/if}
      </div>
    {:else}
      <form class="form" id="token-form" onsubmit={saveToken}>
        <div class="form-row">
          <label for="tk-name">{tr('settings.other_instance_name')}</label>
          <!-- svelte-ignore a11y_autofocus -->
          <input class="field" id="tk-name" required autofocus bind:value={tokenDialog.name} />
        </div>
        <label class="check"><input type="checkbox" bind:checked={tokenDialog.limited} /> {tr('settings.set_expiry')}</label>
        {#if tokenDialog.limited}
          <div class="form-row">
            <label for="tk-expires">{tr('settings.valid_until')}</label>
            <input class="field" id="tk-expires" type="date" required bind:value={tokenDialog.expires} />
          </div>
        {/if}
        <fieldset class="settings-section">
          <legend>{tr('common.sites')}</legend>
          <label class="check" title={tr('settings.serve_sites_hint')}><input type="checkbox" id="tk-sites" bind:checked={tokenDialog.sites} /> {tr('settings.serve_sites')}</label>
          {#if tokenDialog.sites}
            <div class="form-row">
              <label for="tk-level">{tr('settings.right')}</label>
              <Combobox id="tk-level" items={tokenLevels} bind:value={tokenDialog.level} />
            </div>
            <label class="check" title={tr('settings.allow_login_hint')}><input type="checkbox" bind:checked={tokenDialog.login} /> {tr('settings.allow_login')}</label>
            <label class="check" title={tr('settings.all_groups_hint')}><input type="checkbox" bind:checked={tokenDialog.byGroup} /> {tr('settings.limit_to_groups')}</label>
            {#if tokenDialog.byGroup}
              <div class="check-list" role="group" aria-label={tr('settings.tab_groups')}>
                {#each groups as g (g.id)}
                  <label class="check"><input type="checkbox" checked={tokenDialog.group_ids.includes(g.id)} onchange={() => toggleTokenGroup(g.id)} /> {g.name}</label>
                {/each}
              </div>
            {/if}
          {/if}
        </fieldset>
        <fieldset class="settings-section">
          <legend>{tr('common.repository')}</legend>
          <label class="check" title={tr('settings.serve_repo_hint')}><input type="checkbox" id="tk-repo" bind:checked={tokenDialog.repo} /> {tr('settings.serve_repo')}</label>
          <label class="check" title={tr('settings.accept_pushes_hint')}><input type="checkbox" id="tk-accept" bind:checked={tokenDialog.accept} /> {tr('settings.accept_pushes')}</label>
          {#if tokenDialog.accept}
            <div class="form-row">
              <label for="tk-release">{tr('settings.pushed_versions')}</label>
              <Combobox id="tk-release" items={releaseModes} bind:value={tokenDialog.packages} />
            </div>
          {/if}
        </fieldset>
      </form>
    {/if}
    {#snippet footer()}
      {#if tokenDialog.token}
        <button class="btn primary" type="button" onclick={() => (tokenDialog = null)}>{tr('common.close')}</button>
      {:else}
        <button class="btn" type="button" onclick={() => (tokenDialog = null)}>{tr('common.cancel')}</button>
        <button class="btn primary" type="submit" form="token-form" disabled={!tokenReady}>{tr('common.create')}</button>
      {/if}
    {/snippet}
  </Dialog>
{/if}

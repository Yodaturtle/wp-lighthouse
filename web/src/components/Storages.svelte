<script>
  import { tr } from '../lib/i18n.js';
  // Storages outside Lighthouse for backups: central ones for system administrators, ones of a
  // site group for whoever manages the group. Central storages show to the others without settings.
  // With repository the copy of the plugin repository is chosen as well.
  import { onMount } from 'svelte';
  import { get, post, put, del } from '../lib/api.js';
  import { fail, toast, confirmAction } from '../lib/app.svelte.js';
  import { fmtAgo } from '../lib/format.js';
  import { copyText } from '../lib/actions.js';
  import DataTable from './DataTable.svelte';
  import Dialog from './Dialog.svelte';
  import Loading from './Loading.svelte';
  import Combobox from './Combobox.svelte';
  import SecretField from './SecretField.svelte';

  let { repository = false, back = 'settings/storages' } = $props();

  let data = $state(null);
  let edit = $state(null);
  let busy = $state(false);

  const OAUTH = ['drive', 'dropbox', 'onedrive'];
  // A gateway keeps files for central storages only.
  const kindItems = $derived((data?.kinds || []).filter((k) => k !== 'gateway' || (data?.central && !Number(edit?.group_id))).map((k) => ({ value: k, label: tr('storages.kind_' + k) })));
  const gatewayItems = $derived((data?.gateways || []).map((g) => ({ value: g.id, label: g.name })));
  const vendorItems = ['nextcloud', 'owncloud', 'sharepoint', 'other'].map((v) => ({ value: v, label: tr('storages.vendor_' + v) }));
  const providerItems = [
    { value: 'AWS', label: 'Amazon S3' },
    { value: 'Cloudflare', label: 'Cloudflare R2' },
    { value: 'DigitalOcean', label: 'DigitalOcean Spaces' },
    { value: 'IDrive', label: 'IDrive e2' },
    { value: 'Minio', label: 'MinIO' },
    { value: 'Wasabi', label: 'Wasabi' },
    { value: 'Other', label: tr('storages.vendor_other') }
  ];
  const scopeItems = $derived([...(data?.central ? [{ value: 0, label: tr('storages.central') }] : []), ...(edit?.kind === 'gateway' ? [] : (data?.groups || []).map((g) => ({ value: g.id, label: tr('storages.of_group', { group: g.name }) })))]);
  const groupName = (id) => (data?.groups || []).find((g) => g.id === id)?.name || '';
  const scopeText = (r) => (r.group_id ? tr('storages.of_group', { group: groupName(r.group_id) || r.group_id }) : tr('storages.central'));
  const useText = (r) => (r.read_only ? '' : [r.used_groups ? tr('storages.used_groups', { count: r.used_groups }) : '', r.used_sites ? tr('storages.used_sites', { count: r.used_sites }) : ''].filter(Boolean).join(' · '));
  const stateText = (r) => {
    if (r.read_only) return '';
    if (OAUTH.includes(r.kind) && !r.connected) return tr('storages.not_connected');
    if (r.check_error) return r.check_error;
    return r.checked_at ? tr('storages.ok_since', { ago: fmtAgo(r.checked_at) }) : tr('storages.not_checked');
  };
  const columns = [
    { key: 'name', label: tr('common.name'), strong: true },
    { key: 'kind', label: tr('storages.kind'), text: (r) => tr('storages.kind_' + r.kind), filter: tr('storages.all_kinds') },
    { key: 'group_id', label: tr('storages.scope'), text: scopeText, filter: tr('storages.all_scopes') },
    { key: 'used', label: tr('storages.target_of'), text: useText, sort: (r) => (r.used_groups || 0) * 1000 + (r.used_sites || 0) },
    { key: 'pools', label: tr('storages.backed_up'), num: true, sort: (r) => r.pools || 0, text: (r) => (r.read_only ? '' : String(r.pools || 0)) },
    { key: 'checked_at', label: tr('common.state'), custom: true, text: stateText, sort: (r) => (r.check_error ? -1 : r.checked_at || 0) }
  ];
  const centralItems = $derived([{ value: '', label: tr('storages.repository_none') }, ...(data?.storages || []).filter((s) => !s.group_id && !s.read_only).map((s) => ({ value: s.id, label: s.name }))]);
  let repoChoice = $state('');

  async function load() {
    try {
      data = await get('/api/storages');
      repoChoice = data.repository || '';
    } catch (err) {
      fail(err);
      data = { storages: [], groups: [], kinds: [] };
    }
  }
  onMount(() => {
    load();
    window.addEventListener('lh-storages', load);
    return () => window.removeEventListener('lh-storages', load);
  });

  const blank = () => ({ folder: 'lighthouse', url: 'https://', vendor: 'nextcloud', user: '', host: '', port: 22, provider: 'AWS', endpoint: '', region: '', bucket: '', access_key: '', client_id: '', tenant: '', site: '', gateway_id: '' });
  const noSecrets = () => ({ password: '', private_key: '', secret_key: '', client_secret: '' });
  function create() {
    edit = { name: '', kind: 'webdav', group_id: data.central ? 0 : data.groups[0]?.id, config: blank(), secrets: noSecrets(), view: null };
  }
  function open(r) {
    if (r.read_only) return;
    edit = { id: r.id, name: r.name, kind: r.kind, group_id: r.group_id, config: { ...blank(), ...r.config }, secrets: noSecrets(), view: r };
  }

  async function save(e) {
    e?.preventDefault();
    busy = true;
    const body = { name: edit.name, kind: edit.kind, group_id: Number(edit.group_id) || 0, config: { ...edit.config, port: Number(edit.config.port) || 0 }, secrets: edit.secrets };
    try {
      const res = edit.id ? await put(`/api/storages/${edit.id}`, body) : await post('/api/storages', body);
      toast(tr('common.saved'));
      await load();
      const v = res.storage;
      // A storage with an account goes on to the sign-in; the others are tested.
      if (OAUTH.includes(v.kind) && !v.connected) edit = { id: v.id, name: v.name, kind: v.kind, group_id: v.group_id, config: { ...blank(), ...v.config }, secrets: noSecrets(), view: v };
      else {
        edit = null;
        await check(v);
      }
    } catch (err) {
      fail(err);
    }
    busy = false;
  }

  async function check(r) {
    busy = true;
    try {
      const res = await post(`/api/storages/${r.id}/check`);
      res.storage.check_error ? toast(res.storage.check_error, 'error') : toast(tr('storages.check_ok', { name: r.name }));
      await load();
    } catch (err) {
      fail(err);
    }
    busy = false;
  }

  async function connect(r) {
    try {
      const res = await post(`/api/storages/${r.id}/connect`, { back });
      window.location.href = res.url;
    } catch (err) {
      fail(err);
    }
  }

  async function remove(r) {
    if (!(await confirmAction({ title: tr('common.remove'), message: tr('storages.remove_question', { name: r.name }), action: tr('common.remove'), danger: true }))) return;
    try {
      await del(`/api/storages/${r.id}`);
      toast(tr('storages.removed'));
      edit = null;
      await load();
    } catch (err) {
      fail(err);
    }
  }

  async function setRepository(id) {
    try {
      await put('/api/storages/repository', { id });
      toast(tr('common.saved'));
      await load();
    } catch (err) {
      fail(err);
      repoChoice = data.repository || '';
    }
  }

  async function syncRepository() {
    try {
      await post('/api/storages/repository/sync');
      toast(tr('storages.repository_sync_started'));
      await load();
    } catch (err) {
      fail(err);
    }
  }
  const syncText = (s) => (s?.running ? tr('storages.repository_running') : s?.problem ? s.problem : s?.at ? tr('storages.repository_synced', { ago: fmtAgo(s.at), up: s.uploaded, removed: s.removed }) : '');
</script>

{#snippet stateCell(row)}
  {#if row.read_only}<span class="badge">{tr('storages.read_only')}</span>
  {:else if ['drive', 'dropbox', 'onedrive'].includes(row.kind) && !row.connected}<span class="badge warn">{tr('storages.not_connected')}</span>
  {:else if row.check_error}<span class="badge error">{tr('common.error')}</span> <span class="cell-clip wide" title={row.check_error}>{row.check_error}</span>
  {:else if row.checked_at}<span class="badge ok">{tr('storages.reachable')}</span> {stateText(row)}
  {:else}<span class="muted">{tr('storages.not_checked')}</span>{/if}
{/snippet}

{#if data === null}
  <Loading />
{:else}
  <div class="table-title"><h2>{tr('storages.title')}</h2></div>
  {#if repository}
    <div class="form-row table-title" id="st-repository">
      <label for="st-repo">{tr('storages.repository')}</label>
      <div class="row" style="flex-wrap: nowrap">
        <Combobox id="st-repo" items={centralItems} bind:value={repoChoice} onchange={(v) => setRepository(v)} />
        <button class="btn" type="button" id="st-repo-sync" disabled={!data.repository || data.repository_sync?.running} onclick={syncRepository}>{tr('storages.repository_sync')}</button>
      </div>
      {#if data.repository}<span class="muted" id="st-repo-state" class:error-text={!!data.repository_sync?.problem}>{syncText(data.repository_sync)}</span>{/if}
    </div>
  {/if}
  <DataTable rows={data.storages} {columns} sortKey="name" persist="storages" searchPlaceholder={tr('storages.search')} empty={tr('storages.none')} onrow={open} cell={stateCell}>
    {#snippet tools()}
      <span class="spacer"></span>
      {#if scopeItems.length}<button class="btn primary" type="button" id="st-add" onclick={create}>{tr('storages.add')}</button>{/if}
    {/snippet}
    {#snippet actions(row)}
      {#if !row.read_only}
        {#if ['drive', 'dropbox', 'onedrive'].includes(row.kind) && !row.connected}<button class="btn small" type="button" onclick={() => connect(row)}>{tr('storages.connect')}</button>
        {:else}<button class="btn small" type="button" disabled={busy} onclick={() => check(row)}>{tr('storages.check')}</button>{/if}
      {/if}
    {/snippet}
  </DataTable>
{/if}

{#if edit}
  {@const c = edit.config}
  {@const v = edit.view}
  <Dialog title={edit.id ? tr('storages.edit') : tr('storages.add')} size="m" onclose={() => (edit = null)}>
    <form class="form" id="st-form" onsubmit={save} autocomplete="off">
      <div class="form-grid">
        <div class="form-row"><label for="st-name">{tr('common.name')}</label><input id="st-name" class="field" bind:value={edit.name} maxlength="80" required /></div>
        <div class="form-row">
          <label for="st-kind">{tr('storages.kind')}</label>
          {#if edit.id}<input class="field" id="st-kind" readonly value={tr('storages.kind_' + edit.kind)} />{:else}<Combobox id="st-kind" items={kindItems} bind:value={edit.kind} />{/if}
        </div>
      </div>
      <div class="form-grid">
        <div class="form-row">
          <label for="st-scope">{tr('storages.scope')}</label>
          {#if edit.id}<input class="field" id="st-scope" readonly value={scopeText(edit)} />{:else}<Combobox id="st-scope" items={scopeItems} bind:value={edit.group_id} />{/if}
        </div>
        <div class="form-row"><label for="st-folder">{tr('storages.f_folder')}</label><input id="st-folder" class="field" bind:value={c.folder} placeholder="lighthouse" /></div>
      </div>

      {#if edit.kind === 'webdav'}
        <div class="form-grid">
          <div class="form-row"><label for="st-url">{tr('storages.f_url')}</label><input id="st-url" class="field" bind:value={c.url} required placeholder="https://cloud.example.org/remote.php/dav/files/backup" /></div>
          <div class="form-row"><label for="st-vendor">{tr('storages.f_vendor')}</label><Combobox id="st-vendor" items={vendorItems} bind:value={c.vendor} /></div>
        </div>
        <div class="form-grid">
          <div class="form-row"><label for="st-user">{tr('storages.f_user')}</label><input id="st-user" class="field" bind:value={c.user} autocomplete="off" /></div>
          <SecretField id="st-pass" label={tr('storages.f_password')} stored={!!v?.has_password} bind:value={edit.secrets.password} />
        </div>
      {:else if edit.kind === 'sftp'}
        <div class="form-grid">
          <div class="form-row"><label for="st-host">{tr('storages.f_host')}</label><input id="st-host" class="field" bind:value={c.host} required placeholder="nas.example.org" /></div>
          <div class="form-row"><label for="st-port">{tr('storages.f_port')}</label><input id="st-port" class="field" type="number" min="1" max="65535" bind:value={c.port} /></div>
        </div>
        <div class="form-grid">
          <div class="form-row"><label for="st-user">{tr('storages.f_user')}</label><input id="st-user" class="field" bind:value={c.user} required autocomplete="off" /></div>
          <SecretField id="st-pass" label={tr('storages.f_password_only')} stored={!!v?.has_password} bind:value={edit.secrets.password} />
        </div>
        {#if v?.has_key}
          <SecretField id="st-key" label={tr('storages.f_private_key')} stored={true} bind:value={edit.secrets.private_key} />
        {:else}
          <div class="form-row"><label for="st-key">{tr('storages.f_private_key')}</label><textarea id="st-key" class="field mono" rows="4" bind:value={edit.secrets.private_key} placeholder="-----BEGIN OPENSSH PRIVATE KEY-----"></textarea></div>
        {/if}
        {#if v?.fingerprint}<div class="form-row"><label for="st-fp">{tr('storages.f_host_key')}</label><input id="st-fp" class="field mono" readonly value={v.fingerprint} /></div>{/if}
      {:else if edit.kind === 'gateway'}
        <div class="form-row"><label for="st-gateway">{tr('storages.f_gateway')}</label><Combobox id="st-gateway" items={gatewayItems} bind:value={c.gateway_id} /></div>
      {:else if edit.kind === 's3'}
        <div class="form-grid">
          <div class="form-row"><label for="st-provider">{tr('storages.f_provider')}</label><Combobox id="st-provider" items={providerItems} bind:value={c.provider} /></div>
          <div class="form-row"><label for="st-bucket">{tr('storages.f_bucket')}</label><input id="st-bucket" class="field" bind:value={c.bucket} required /></div>
        </div>
        <div class="form-grid">
          <div class="form-row"><label for="st-endpoint">{tr('storages.f_endpoint')}</label><input id="st-endpoint" class="field" bind:value={c.endpoint} placeholder="https://s3.example.org" /></div>
          <div class="form-row"><label for="st-region">{tr('storages.f_region')}</label><input id="st-region" class="field" bind:value={c.region} placeholder="eu-central-1" /></div>
        </div>
        <div class="form-grid">
          <div class="form-row"><label for="st-access">{tr('storages.f_access_key')}</label><input id="st-access" class="field" bind:value={c.access_key} required autocomplete="off" /></div>
          <SecretField id="st-secret" label={tr('storages.f_secret_key')} stored={!!v?.has_secret} bind:value={edit.secrets.secret_key} />
        </div>
      {:else}
        <div class="form-grid">
          <div class="form-row"><label for="st-client">{tr('storages.f_client_id')}</label><input id="st-client" class="field" bind:value={c.client_id} required autocomplete="off" /></div>
          <SecretField id="st-client-secret" label={tr('storages.f_client_secret')} stored={!!v?.has_secret} bind:value={edit.secrets.client_secret} />
        </div>
        {#if edit.kind === 'onedrive'}
          <div class="form-grid">
            <div class="form-row"><label for="st-tenant">{tr('storages.f_tenant')}</label><input id="st-tenant" class="field" bind:value={c.tenant} placeholder="contoso.onmicrosoft.com" /></div>
            <div class="form-row"><label for="st-site">{tr('storages.f_site')}</label><input id="st-site" class="field" bind:value={c.site} placeholder="https://contoso.sharepoint.com/sites/backup" /></div>
          </div>
        {/if}
        <div class="form-row">
          <label for="st-redirect">{tr('storages.f_redirect')}</label>
          <div class="row" style="flex-wrap: nowrap">
            <input id="st-redirect" class="field mono" readonly value={data.redirect || tr('storages.redirect_missing')} />
            {#if data.redirect}<button class="btn" type="button" onclick={() => copyText(data.redirect)}>{tr('common.copy')}</button>{/if}
          </div>
        </div>
        {#if edit.id}
          <div class="form-row">
            <label for="st-connected">{tr('storages.account')}</label>
            <div class="row" style="flex-wrap: nowrap">
              <input id="st-connected" class="field" readonly value={v?.connected ? tr('storages.connected') : tr('storages.not_connected')} />
              <button class="btn primary" type="button" id="st-connect" onclick={() => connect(edit)}>{v?.connected ? tr('storages.reconnect') : tr('storages.connect')}</button>
            </div>
          </div>
        {/if}
      {/if}
    </form>
    {#snippet footer()}
      {#if edit.id}
        <button class="btn danger" type="button" onclick={() => remove(edit)}>{tr('common.remove')}</button>
        <span class="spacer"></span>
      {/if}
      <button class="btn" type="button" onclick={() => (edit = null)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="submit" form="st-form" id="st-save" disabled={busy}>{tr('common.save')}</button>
    {/snippet}
  </Dialog>
{/if}

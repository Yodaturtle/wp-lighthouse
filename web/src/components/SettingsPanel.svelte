<script>
  import { tr, locale } from '../lib/i18n.js';
  // Settings of plugins that describe themselves through the settings interface of the connector:
  // the plugins on the left under the name WordPress shows, the tabs of the open one below it, its
  // sections and fields on the right.
  // Used for one site and for several sites at once. In the second case a field may carry
  // mixed: [{ site, text }] – the sites disagree, and the field stays untouched until it is set.
  import { tick, untrack } from 'svelte';
  import { confirmAction, fail } from '../lib/app.svelte.js';
  import Combobox from './Combobox.svelte';
  import Dialog from './Dialog.svelte';
  import Loading from './Loading.svelte';
  import MultiChoice from './MultiChoice.svelte';
  import RowsField from './RowsField.svelte';
  import { cleanRows, contrastRatio, rowText, rowsDiff } from '../lib/settings.js';
  import { fileBase64, saveFile } from '../lib/actions.js';
  import { fmtSize } from '../lib/format.js';

  // target names where the changes go (one site, or a count of sites); sites lists them when there are several.
  // loadOptions(provider, field, column, query) fetches choices loaded on demand (interface 2.2).
  // extraTabs(provider) adds tabs of the own kind to a plugin (the roles of WordPress); the snippet
  // extra(provider, key) draws them, extraDirty says that unsaved changes would be lost there.
  // runAction(provider, field, dirty, file) runs an action field (interface 2.3) and returns the
  // result; file is { name, data } for an action that takes one (interface 2.5).
  // The snippet tabActions(provider, tab) adds buttons for the open tab to the bar.
  let {
    providers = [],
    save,
    target = '',
    sites = [],
    initial = '',
    initialTab = '',
    loadOptions = null,
    empty = tr('settings_panel.no_plugin_settings'),
    extraTabs = null,
    extra = null,
    extraDirty = false,
    runAction = null,
    tabActions = null,
    onopen = null,
    single = false,
    // focus asks for a field: { plugin, tab, field }; the plugin and tab open and the field is marked.
    focus = null,
    // More plugins are still being read: the list on the left shows that below its entries.
    more = '',
    // keepTyped: what was typed stays while the state of the open plugin does, whatever else is read.
    keepTyped = false
  } = $props();

  // initial opens a plugin straight away, for example the connector from the rights of a site.
  let slug = $state(untrack(() => initial));
  let tab = $state(untrack(() => initialTab));
  let values = $state({}); // only what was touched: key -> new value
  let review = $state(false);
  let busy = $state(false);

  const provider = $derived(providers.find((p) => p.slug === slug) || providers[0]);
  // The state of a plugin that what was typed belongs to; empty while it is being read.
  const stateOf = (p) => (!p || p.pending || !p.hash ? '' : `${p.slug}|${p.hash}`);
  let typedOver = '';
  $effect(() => {
    // A reload keeps the plugin that is open; what was typed belongs to the old state and goes.
    providers;
    untrack(() => {
      if (!providers.some((p) => p.slug === slug)) slug = providers[0]?.slug || '';
      const now = stateOf(providers.find((p) => p.slug === slug));
      if (keepTyped && now && now === typedOver) return;
      typedOver = now;
      values = {};
      seen = {};
    });
  });

  // A field asked for from outside: its plugin and tab open, and once it is drawn it is scrolled
  // to and marked for a moment.
  let wanted = $state(null);
  let sought = null; // the request dealt with last
  $effect(() => {
    const f = focus;
    // A plugin that is not listed yet is waited for.
    if (!f?.plugin || f === sought || !providers.some((p) => p.slug === f.plugin)) return;
    sought = f;
    untrack(async () => {
      if (f.plugin !== slug && !(await choose(f.plugin))) return;
      if (f.tab) tab = f.tab;
      wanted = f.field || null;
    });
  });
  $effect(() => {
    const key = wanted;
    if (!key || !provider || provider.pending) return;
    const field = (provider.fields || []).find((x) => x.key === key);
    untrack(async () => {
      if (field && ownTabs.length) tab = field.tab || ownTabs[0].key;
      await tick();
      const row = document.querySelector(`.settings-main [data-field="${CSS.escape(key)}"]`);
      wanted = null;
      if (!row) return;
      row.scrollIntoView({ block: 'center', behavior: 'smooth' });
      row.classList.add('found');
      setTimeout(() => row.classList.remove('found'), 2400);
    });
  });

  // onopen(provider) learns which plugin is shown; one marked pending is read by its owner then.
  $effect(() => {
    const p = provider;
    if (p && onopen) untrack(() => onopen(p));
  });

  const ownTabs = $derived(provider?.tabs || []);
  const added = $derived(provider && extraTabs ? extraTabs(provider) : []);
  const tabs = $derived([...ownTabs, ...added]);
  const isExtra = $derived(added.some((t) => t.key === currentTab));
  const currentTab = $derived(tabs.some((t) => t.key === tab) ? tab : tabs[0]?.key || '');
  const listTypes = ['multiselect', 'checkboxes', 'list', 'rows'];
  const isMixed = (f) => !!f.mixed && !(f.key in values);
  const valueOf = (f) => (f.key in values ? values[f.key] : f.mixed ? (listTypes.includes(f.type) ? [] : f.type === 'bool' ? false : '') : f.type === 'secret' ? '' : f.value);
  const set = (f, v) => (values[f.key] = v);

  // A colour may name another colour it has to stand out from (interface 2.4). The check runs on
  // what the form shows now; it is a hint and never stops saving. The ratio is rounded down.
  function lowContrast(f) {
    const other = provider?.fields?.find((x) => x.key === f.contrast?.with && x.type === 'color');
    const ratio = other ? contrastRatio(valueOf(f), valueOf(other)) : null;
    const min = Number(f.contrast?.min) || 4.5;
    if (ratio === null || ratio >= min) return null;
    const number = (n, digits) => new Intl.NumberFormat(locale, { minimumFractionDigits: digits, maximumFractionDigits: 1 }).format(n);
    return { ratio: number(Math.floor(ratio * 10) / 10, 1), min: number(min, 0), field: other.label };
  }

  // Choices loaded on demand: the names of stored values come with the form (labels), those
  // picked since are remembered here. Nothing of it is stored.
  let seen = $state({}); // "field|column" -> entries
  const seenKey = (f, c) => `${f.key}|${c?.key || ''}`;
  const knownFor = (f, c) => [...((c ? c.labels : f.labels) || []), ...(seen[seenKey(f, c)] || [])];
  const remember = (f, c, item) => {
    if (item) seen[seenKey(f, c)] = [...(seen[seenKey(f, c)] || []).filter((x) => x.value !== item.value), item];
  };
  const lazy = (x) => x?.options_load === 'lazy';
  // A multiselect is a search field with the chosen entries; checkboxes stay boxes up to this many choices.
  const CHOICE_ROWS = 12;
  const loader = (f, c) => (loadOptions && lazy(c || f) ? (q) => loadOptions(provider, f, c || null, q) : null);
  const choiceLabel = (f, c, x) => [...((c || f).options || []), ...knownFor(f, c)].find((o) => o.value === String(x))?.label ?? String(x);
  const rowLabel = (f) => (c, x) => choiceLabel(f, c, x);

  const same = (f, v) => {
    if (f.mixed) return false;
    if (f.type === 'secret') return !v;
    if (f.type === 'rows') return JSON.stringify(cleanRows(v)) === JSON.stringify(cleanRows(f.value));
    if (f.type === 'list') return JSON.stringify(v || []) === JSON.stringify(f.value || []);
    if (listTypes.includes(f.type)) return JSON.stringify([...(v || [])].sort()) === JSON.stringify([...(f.value || [])].sort());
    if (f.type === 'number') return v !== '' && v !== null && Number(v) === Number(f.value);
    return v === f.value;
  };
  const changes = $derived((provider?.fields || []).filter((f) => f.key in values && !f.readonly && !(f.type === 'secret' && !values[f.key]) && !same(f, values[f.key])));

  // A field can depend on the value of another one.
  const visible = (f) => {
    if (!f.show_if) return true;
    const other = provider.fields.find((x) => x.key === f.show_if.field);
    if (!other) return true;
    if (isMixed(other)) return true;
    const v = valueOf(other);
    if (Array.isArray(v)) return v.some((x) => f.show_if.values.includes(String(x)));
    return f.show_if.values.includes(other.type === 'bool' ? (v ? '1' : '0') : String(v ?? ''));
  };
  const inTab = (f) => !ownTabs.length || (f.tab || ownTabs[0].key) === currentTab;
  const sections = $derived.by(() => {
    const out = [];
    for (const f of provider?.fields || []) {
      if (!inTab(f) || !visible(f)) continue;
      let s = out.find((x) => x.key === (f.section || ''));
      if (!s) {
        const def = (provider.sections || []).find((x) => x.key === f.section);
        out.push((s = { key: f.section || '', label: def?.label ?? f.section ?? '', description: def?.description || '', fields: [] }));
      }
      s.fields.push(f);
    }
    return out;
  });
  const changedIn = (key) => changes.filter((f) => (f.tab || ownTabs[0]?.key) === key).length;

  // Leaving a tab of the own kind with unsaved changes needs a confirmation.
  async function chooseTab(key) {
    if (key === currentTab) return;
    if (isExtra && extraDirty && !(await confirmAction({ title: tr('settings_panel.discard_changes'), message: tr('settings_panel.discard_tab_question'), action: tr('settings_panel.discard'), danger: true }))) return;
    tab = key;
  }

  // Action fields run on the site without saving; their message stays below the button.
  let actionBusy = $state('');
  let actionResult = $state({}); // field key -> { ok, text }
  // An action can take a file (interface 2.5): it is read here and travels with the action.
  // A file the action hands out is saved by the browser and never shown.
  let picked = $state({}); // field key -> File
  function pick(f, input) {
    const file = input.files?.[0];
    input.value = '';
    if (!file) return;
    if (!f.upload.extensions.includes(file.name.split('.').pop().toLowerCase()) || file.size > f.upload.max_bytes) {
      actionResult = { ...actionResult, [f.key]: { ok: false, text: tr('settings_panel.file_refused', { types: f.upload.extensions.join(', '), size: fmtSize(f.upload.max_bytes) }) } };
      return;
    }
    const { [f.key]: _, ...rest } = actionResult;
    actionResult = rest;
    picked = { ...picked, [f.key]: file };
  }
  async function act(f) {
    if (f.confirm && !(await confirmAction({ title: f.label, message: f.confirm, action: f.button || f.label, danger: !!f.danger }))) return;
    actionBusy = f.key;
    try {
      const file = f.upload && picked[f.key] ? { name: picked[f.key].name, data: await fileBase64(picked[f.key]) } : null;
      const res = await runAction(provider, f, Object.keys(values).length > 0, file);
      if (res?.file) saveFile(res.file.name, res.file.data);
      if (file) picked = { ...picked, [f.key]: undefined };
      actionResult = { ...actionResult, [f.key]: { ok: true, text: res?.message || '' } };
    } catch (err) {
      actionResult = { ...actionResult, [f.key]: { ok: false, text: err.message } };
    }
    actionBusy = '';
  }

  // A setting is a row: its name on the left, its control on the right. What needs the whole
  // width (long texts, lists, tables, many choices) stands below its name.
  const stacked = (f) => f.width === 'full' || ['textarea', 'code', 'multiselect', 'checkboxes', 'list', 'rows'].includes(f.type) || ((f.type === 'info' || f.readonly) && String(f.type === 'info' ? f.value || '' : before(f)).length > 60);
  const inputType = { email: 'email', url: 'url', date: 'date', time: 'time' };

  const label = (f, x) => choiceLabel(f, null, x);
  const display = (f, v) => {
    if (f.type === 'secret') return v ? tr('settings_panel.will_be_replaced') : f.has_value ? tr('common.stored') : tr('common.empty');
    if (f.type === 'bool') return v ? tr('common.yes') : tr('common.no');
    if (f.type === 'rows') {
      const n = cleanRows(v).length;
      return n === 1 ? tr('settings_panel.one_row') : tr('settings_panel.n_rows', { n });
    }
    if (f.type === 'list') return v?.length ? v.join(', ') : '–';
    if (listTypes.includes(f.type)) return v?.length ? v.map((x) => label(f, x)).join(', ') : '–';
    if (f.type === 'select' || f.type === 'radio') return label(f, v);
    return v === '' || v === null || v === undefined ? '–' : String(v);
  };
  const before = (f) => (f.mixed ? tr('settings_panel.differs') : display(f, f.type === 'secret' ? '' : f.value));

  function toggle(f, option) {
    const list = valueOf(f);
    set(f, list.includes(option) ? list.filter((x) => x !== option) : [...list, option]);
  }

  // Opens another plugin and reports whether that happened.
  async function choose(next, nextTab = '') {
    if (next === slug) {
      if (nextTab) chooseTab(nextTab);
      return true;
    }
    if (!providers.some((p) => p.slug === next)) return false;
    if ((changes.length || (isExtra && extraDirty)) && !(await confirmAction({ title: tr('settings_panel.discard_changes'), message: tr('settings_panel.discard_question', { title: provider.title }), action: tr('settings_panel.discard'), danger: true }))) return false;
    slug = next;
    tab = nextTab;
    values = {};
    typedOver = stateOf(providers.find((p) => p.slug === next));
    return true;
  }

  async function submit() {
    busy = true;
    try {
      // A save that hands over to a job returns true: the form starts afresh.
      if ((await save(provider, Object.fromEntries(changes.map((f) => [f.key, values[f.key]])))) === true) values = {};
      review = false;
    } catch (err) {
      fail(err);
      review = false;
    }
    busy = false;
  }
</script>

{#snippet head(withActions)}
  <div class="settings-head" class:settings-bar={withActions}>
    <div class="settings-title">
      <h2>{provider.title}</h2>
      {#if provider.description}<p class="hint">{provider.description}</p>{/if}
    </div>
    {#if withActions}
      <div class="settings-actions" role="toolbar" aria-label={tr('settings_panel.actions')}>
        {#if tabActions}{@render tabActions(provider, currentTab)}{/if}
        <button class="btn" type="button" id="settings-reset" disabled={!Object.keys(values).length} onclick={() => (values = {})}>{tr('settings_panel.reset')}</button>
        <button class="btn primary" type="submit" id="settings-review" disabled={!changes.length}>{tr('settings_panel.review_changes_v', { v: changes.length ? ` (${changes.length})` : '' })}</button>
      </div>
    {/if}
  </div>
  {#if single && tabs.length}
    <div class="tabs" role="tablist">
      {#each tabs as t (t.key)}
        <button class="tab" class:active={t.key === currentTab} role="tab" aria-selected={t.key === currentTab} type="button" data-settings-tab={t.key} onclick={() => chooseTab(t.key)}>{t.label}{changedIn(t.key) ? ` (${changedIn(t.key)})` : ''}</button>
      {/each}
    </div>
  {:else if tabs.length > 1}
    <div class="settings-crumb">{provider.title} › {tabs.find((t) => t.key === currentTab)?.label}</div>
  {/if}
{/snippet}

{#if !providers.length}
  <div class="empty">{empty}</div>
{:else}
  <div class="settings-layout" class:single>
    {#if !single}
    <nav class="settings-nav" aria-label={tr('common.plugins')}>
      {#each providers as p (p.slug)}
        <button type="button" class="provider" class:active={p.slug === provider.slug} class:open={p.slug === provider.slug && tabs.length > 1} onclick={() => choose(p.slug)}>
          <span class="name" title={p.title}>{p.title}</span>
          <span class="meta">
            {#if p.count}{p.count}{:else if p.plugin}{p.plugin.version}{#if !p.plugin.active} {tr('settings_panel.inactive_suffix')}{/if}{/if}
          </span>
        </button>
        {#if p.slug === provider.slug && tabs.length > 1}
          <div class="nav-tabs" role="tablist" aria-label={p.title}>
            {#each tabs as t (t.key)}
              <button class="tab nav-tab" class:active={t.key === currentTab} role="tab" aria-selected={t.key === currentTab} type="button" data-settings-tab={t.key} onclick={() => chooseTab(t.key)}>{t.label}{changedIn(t.key) ? ` (${changedIn(t.key)})` : ''}</button>
            {/each}
          </div>
        {/if}
      {/each}
      {#if more}<div class="nav-loading" id="settings-more"><Loading inline label={more} /></div>{/if}
    </nav>
    {/if}
    {#if isExtra && extra && !provider.failed && !provider.gone}
      <div class="settings-main form">
        {@render head(false)}
        {@render extra(provider, currentTab)}
      </div>
    {:else if provider.pending}
      <div class="settings-main form">
        {@render head(false)}
        <Loading />
      </div>
    {:else if provider.failed || provider.gone}
      <div class="settings-main form">
        {@render head(false)}
        <div class="empty">{provider.failed || tr('settings_panel.plugin_gone')}</div>
      </div>
    {:else}
    <form class="settings-main form" onsubmit={(e) => { e.preventDefault(); review = true; }}>
      {@render head(true)}
      {#each sections as section (section.key)}
        <fieldset class="settings-section">
          {#if section.label}<legend>{section.label}</legend>{/if}
          {#if section.description}<p class="hint">{section.description}</p>{/if}
          <div class="setting-list">
            {#each section.fields as f (f.key)}
              {@const id = 'ps-' + f.key}
              {@const v = valueOf(f)}
              {@const plain = f.type === 'info' || f.type === 'action' || f.readonly || f.type === 'radio' || ((f.type === 'multiselect' || f.type === 'checkboxes') && !(lazy(f) || f.type === 'multiselect' || (f.options || []).length > CHOICE_ROWS))}
              <div class="form-row setting" class:changed={changes.includes(f)} class:stack={stacked(f)} data-field={f.key} data-type={f.type}>
                <div class="setting-text">
                  {#if plain}<span class="label">{f.label}</span>{:else}<label for={id}>{f.label}{f.required ? ' *' : ''}</label>{/if}
                  {#if f.help}<span class="hint">{f.help}</span>{/if}
                  {#if f.notice && !(f.key in values)}<span class="hint" class:warn={f.notice.level === 'warning'} data-notice={f.notice.level}>{f.notice.text}</span>{/if}
                  {#if f.type === 'color' && f.contrast}
                    {@const low = lowContrast(f)}
                    {#if low}<span class="hint warn" data-contrast={f.key} role="status">{tr('settings_panel.contrast_low', low)}</span>{/if}
                  {/if}
                  {#if f.mixed}<span class="hint" title={f.mixed.map((m) => `${m.site}: ${m.text}`).join('\n')}>{tr('settings_panel.differs_list', { join: f.mixed.slice(0, 3).map((m) => `${m.site}: ${m.text}`).join(' · '), v: f.mixed.length > 3 ? " " + tr('settings_panel.and_n_more', { v: f.mixed.length - 3 }) : '' })}</span>{/if}
                  {#if sites.length > 1 && f.key in values && !f.readonly}<span><button class="btn small quiet keep" type="button" data-keep={f.key} onclick={() => delete values[f.key]}>{tr('settings_panel.keep_unchanged')}</button></span>{/if}
                </div>
                <div class="setting-control">
                  {#if f.type === 'info'}
                    <div class="info-value">{f.value || '–'}</div>
                  {:else if f.type === 'action'}
                    <div class="action-field">
                      {#if f.upload}
                        <label class="btn file-pick" title={picked[f.key]?.name || ''}>
                          <input type="file" class="sr-only" data-action-file={f.key} accept={f.upload.extensions.map((x) => '.' + x).join(',')} disabled={!runAction || actionBusy !== ''} onchange={(e) => pick(f, e.currentTarget)} />
                          <span class="clip">{picked[f.key]?.name || tr('settings_panel.choose_file')}</span>
                        </label>
                      {/if}
                      <button class="btn {f.danger ? 'danger' : ''}" type="button" data-action={f.key} disabled={!runAction || actionBusy !== '' || (f.upload?.required && !picked[f.key])} onclick={() => act(f)}>{actionBusy === f.key ? tr('settings_panel.action_running') : f.button || f.label}</button>
                    </div>
                  {:else if f.readonly && f.type === 'rows'}
                    <RowsField id={'ps-' + f.key} field={f} value={f.value} known={Object.fromEntries(f.columns.map((c) => [c.key, knownFor(f, c)]))} readonly />
                  {:else if f.readonly}
                    <div class="info-value">{before(f)}</div>
                  {:else if f.type === 'bool'}
                    <span class="check"><input class="switch" {id} type="checkbox" role="switch" checked={!!v} indeterminate={isMixed(f)} onchange={(e) => set(f, e.currentTarget.checked)} /></span>
                  {:else if f.type === 'textarea' || f.type === 'code'}
                    <textarea class="field" class:mono={f.type === 'code'} {id} rows={f.rows || (f.type === 'code' ? 8 : 3)} maxlength={f.maxlength} placeholder={isMixed(f) ? tr('settings_panel.differs') : f.placeholder || ''} value={v} oninput={(e) => set(f, e.currentTarget.value)}></textarea>
                  {:else if f.type === 'list'}
                    <textarea class="field" {id} rows={f.rows || 4} placeholder={isMixed(f) ? tr('settings_panel.differs') : f.placeholder || tr('settings_panel.one_entry_per_line')} value={(v || []).join('\n')} oninput={(e) => set(f, e.currentTarget.value.split('\n').map((x) => x.trim()).filter(Boolean))}></textarea>
                  {:else if f.type === 'number'}
                    <div class="with-unit">
                      <input class="field" {id} type="number" step={f.step ?? 'any'} min={f.min} max={f.max} placeholder={isMixed(f) ? tr('settings_panel.differs') : f.placeholder || ''} value={v} oninput={(e) => set(f, e.currentTarget.value === '' ? '' : Number(e.currentTarget.value))} />
                      {#if f.unit}<span class="muted">{f.unit}</span>{/if}
                    </div>
                  {:else if f.type === 'rows'}
                    <RowsField
                      {id}
                      field={f}
                      value={v}
                      known={Object.fromEntries(f.columns.map((c) => [c.key, knownFor(f, c)]))}
                      loadOptions={loadOptions ? (c, q) => loadOptions(provider, f, c, q) : null}
                      onseen={(c, item) => remember(f, c, item)}
                      onchange={(rows) => set(f, rows)}
                    />
                  {:else if f.type === 'select'}
                    <Combobox {id} items={f.options} load={loader(f)} serverSearch={f.search === 'server'} known={knownFor(f)} value={v} placeholder={isMixed(f) ? tr('settings_panel.differs') : f.placeholder || ''} onchange={(x, item) => { remember(f, null, item); set(f, x); }} />
                  {:else if f.type === 'radio'}
                    <div class="row" role="radiogroup" aria-label={f.label}>
                      {#each f.options as o (o.value)}
                        <label class="check"><input type="radio" name={id} checked={!isMixed(f) && v === o.value} onchange={() => set(f, o.value)} /> {o.label}</label>
                      {/each}
                    </div>
                  {:else if (f.type === 'multiselect' || f.type === 'checkboxes') && (lazy(f) || f.type === 'multiselect' || (f.options || []).length > CHOICE_ROWS)}
                    <MultiChoice {id} value={v} items={lazy(f) ? [] : f.options} load={loader(f)} serverSearch={f.search === 'server'} known={knownFor(f)} placeholder={isMixed(f) ? tr('settings_panel.differs_add') : tr('common.add_more')} onchange={(list, item) => { remember(f, null, item); set(f, list); }} />
                  {:else if f.type === 'multiselect' || f.type === 'checkboxes'}
                    <div class="choice-grid">
                      {#each f.options as o (o.value)}
                        <label class="check" title={o.label}><input type="checkbox" value={o.value} checked={v.includes(o.value)} indeterminate={isMixed(f)} onchange={() => toggle(f, o.value)} /> <span class="clip">{o.label}</span></label>
                      {/each}
                    </div>
                  {:else if f.type === 'secret'}
                    <input class="field" {id} type="password" autocomplete="new-password" placeholder={f.mixed ? tr('settings_panel.partly_stored') : f.has_value ? tr('common.stored_keep_empty') : f.placeholder || ''} value={v} oninput={(e) => set(f, e.currentTarget.value)} />
                  {:else if f.type === 'color'}
                    <div class="with-unit">
                      <input class="field" {id} maxlength="7" placeholder={isMixed(f) ? tr('settings_panel.differs') : '#000000'} value={v} oninput={(e) => set(f, e.currentTarget.value)} />
                      <input class="swatch" type="color" aria-label={f.label + " " + tr('settings_panel.choose')} value={/^#[0-9a-fA-F]{6}$/.test(v) ? v : '#000000'} oninput={(e) => set(f, e.currentTarget.value)} />
                    </div>
                  {:else}
                    <div class="with-unit">
                      <input class="field" {id} type={inputType[f.type] || 'text'} maxlength={f.maxlength} placeholder={isMixed(f) ? tr('settings_panel.differs') : f.placeholder || ''} value={v} oninput={(e) => set(f, e.currentTarget.value)} />
                      {#if f.unit}<span class="muted">{f.unit}</span>{/if}
                    </div>
                  {/if}
                </div>
                {#if f.type === 'action' && actionResult[f.key]}<div class="action-result" class:error={!actionResult[f.key].ok} data-action-result={f.key} role="status">{actionResult[f.key].text}</div>{/if}
              </div>
            {/each}
          </div>
        </fieldset>
      {:else}
        <div class="empty">{tr('settings_panel.no_settings_in_tab')}</div>
      {/each}
    </form>
    {/if}
  </div>
{/if}

{#if review}
  <Dialog title={target ? tr('settings_panel.save_on_target', { title: provider.title, target }) : tr('settings_panel.save_changes', { title: provider.title })} size={sites.length > 1 ? 'l fit' : 'm'} onclose={() => (review = false)} flush>
    {#if sites.length > 1}<p class="dialog-note" id="sp-sites" title={sites.join(', ')}>{sites.join(', ')}</p>{/if}
    <div class="change-list">
      {#each changes as f (f.key)}
        <div class="change">
          <div class="change-label">{f.label}</div>
          <div class="change-values">
            <span class="change-old">{before(f) || '–'}</span>
            <span class="change-arrow" aria-label={tr('settings_panel.becomes')}>→</span>
            <span class="change-new">{display(f, values[f.key]) || '–'}</span>
          </div>
          {#if f.type === 'rows'}
            {#if f.mixed}
              <p class="hint">{tr('settings_panel.list_replaced_hint')}</p>
            {:else}
              <ul class="change-rows">
                {#each rowsDiff(f, f.value, values[f.key]) as d, i (i)}
                  <li class={d.kind}>
                    <span class="kind">{{ added: tr('common.added'), removed: tr('settings_panel.removed'), changed: tr('common.changed'), moved: tr('settings_panel.moved_to', { position: d.position }) }[d.kind]}</span>
                    {#if d.kind === 'changed'}<span class="row-text">{rowText(f, d.before, rowLabel(f))}</span> → {/if}<span class="row-text">{rowText(f, d.row, rowLabel(f))}</span>
                  </li>
                {/each}
              </ul>
            {/if}
          {/if}
        </div>
      {/each}
    </div>
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => (review = false)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="button" disabled={busy} onclick={submit}>{busy ? tr('common.saving') : tr('common.save')}</button>
    {/snippet}
  </Dialog>
{/if}

<script>
  // The comments of a site, read live from it: moderate one or many, edit and answer them,
  // empty spam and trash, and switch comments off for the whole site.
  import { tr } from '../../lib/i18n.js';
  import { onMount, untrack } from 'svelte';
  import { fail, toast, confirmAction, manyCheck } from '../../lib/app.svelte.js';
  import { manage, backend } from '../../lib/actions.js';
  import { fmtSiteTime, siteLink, noZero } from '../../lib/format.js';
  import { COMMENT_STATUS, commentState, commentNote, canSwitchComments, switchComments } from '../../lib/comments.js';
  import DataTable from '../../components/DataTable.svelte';
  import Dialog from '../../components/Dialog.svelte';
  import Combobox from '../../components/Combobox.svelte';
  import ExtLink from '../../components/ExtLink.svelte';
  import FilterSelect from '../../components/FilterSelect.svelte';
  import Loading from '../../components/Loading.svelte';

  let { site } = $props();

  const PER_PAGE = 100;

  let status = $state(untrack(() => (site.comments?.hold ? 'hold' : '')));
  let search = $state('');
  let items = $state([]);
  let total = $state(0);
  let pages = $state(0);
  let page = $state(1);
  let summary = $state(untrack(() => site.comments));
  let hasTrash = $state(true);
  let loading = $state(true);
  let error = $state('');
  let selected = $state([]);
  let busy = $state(false);
  let seq = 0;
  let timer;

  async function load(more = false) {
    const mine = ++seq;
    loading = true;
    try {
      const res = await manage(site.id, 'comments.list', { status, search: search.trim(), page: more ? page + 1 : 1, per_page: PER_PAGE });
      if (mine !== seq) return;
      // A comment that came in meanwhile moves the pages on; none is shown twice.
      const known = new Set(more ? items.map((r) => r.id) : []);
      items = more ? [...items, ...res.items.filter((r) => !known.has(r.id))] : res.items;
      page = more ? page + 1 : 1;
      total = res.total;
      pages = res.pages;
      summary = res.summary;
      hasTrash = res.trash !== false;
      error = '';
    } catch (err) {
      if (mine !== seq) return;
      error = err.message;
      if (!more) items = [];
    }
    if (mine === seq) loading = false;
  }
  onMount(() => {
    load();
    const again = () => load();
    window.addEventListener('lh-frame-closed', again);
    window.addEventListener('lh-job-closed', again);
    return () => {
      clearTimeout(timer);
      window.removeEventListener('lh-frame-closed', again);
      window.removeEventListener('lh-job-closed', again);
    };
  });

  const choose = (v) => {
    status = v;
    selected = [];
    load();
  };
  function onsearch() {
    clearTimeout(timer);
    timer = setTimeout(() => {
      selected = [];
      load();
    }, 350);
  }

  const filters = $derived(Object.entries(COMMENT_STATUS).map(([value, s]) => ({ value, label: s.text, hint: `${summary?.[value] ?? 0}` })));
  const nameOf = (r) => r.author || tr('comments.no_name');
  const KINDS = { pingback: tr('comments.type_pingback'), trackback: tr('comments.type_trackback'), review: tr('comments.type_review') };
  // The text as it reads on the site, without its mark-up. A document of its own neither runs nor loads anything.
  const plain = (text) => (new DOMParser().parseFromString(text, 'text/html').body.textContent || text).trim();

  const columns = [
    { key: 'author', label: tr('comments.col_author'), strong: true, custom: true, text: nameOf, sortable: false },
    { key: 'content', label: tr('comments.col_text'), custom: true, sortable: false },
    { key: 'post', label: tr('comments.col_post'), sortable: false },
    { key: 'status', label: tr('common.status'), custom: true, sortable: false },
    { key: 'date', label: tr('comments.date'), text: (r) => fmtSiteTime(r.date), sortable: false }
  ];

  const chosen = $derived(items.filter((r) => selected.includes(r.id)));
  // Chosen comments can also be deleted for good straight away; a single one goes by way of the trash.
  const reach = (r, to) => to === 'delete' || fits(r, to);
  const count = (to) => chosen.filter((r) => reach(r, to)).length;
  // What can be done with a comment follows from where it is.
  function fits(r, to) {
    if (to === 'approve') return r.status === 'hold';
    if (to === 'hold') return r.status === 'approve';
    if (to === 'spam') return r.status === 'hold' || r.status === 'approve';
    if (to === 'trash') return hasTrash && r.status !== 'trash';
    if (to === 'restore') return r.status === 'spam' || r.status === 'trash';
    return r.status === 'spam' || r.status === 'trash' || !hasTrash;
  }

  // Moves comments; the site takes a limited number with one command.
  async function move(rows, to) {
    const ids = rows.filter((r) => reach(r, to)).map((r) => r.id);
    if (!ids.length) return false;
    if (to === 'delete' && !(await confirmAction({ title: tr('comments.delete'), message: tr('comments.delete_question', { count: ids.length, site: site.name }), action: tr('common.delete'), danger: true, check: manyCheck(ids.length) }))) return false;
    busy = true;
    let done = 0;
    let failed = 0;
    let queued = '';
    try {
      for (let i = 0; i < ids.length; i += 200) {
        const res = await manage(site.id, 'comments.set', { ids: ids.slice(i, i + 200), to });
        // A site that only polls makes the change with its next poll.
        if (res.queued) queued = res.message;
        else {
          done += res.done;
          failed += res.failed;
        }
      }
      if (queued) toast(queued);
      else if (failed) toast(tr('comments.changed_partly', { count: done, failed }), 'error');
      else toast(tr('comments.changed', { count: done }));
    } catch (err) {
      fail(err);
    }
    busy = false;
    selected = [];
    await load();
    return done > 0 || !!queued;
  }

  // Empties the spam or the trash, in as many steps as the site needs.
  async function clear(which) {
    const n = summary?.[which] || 0;
    const label = which === 'spam' ? tr('comments.clear_spam') : tr('comments.clear_trash');
    if (!(await confirmAction({ title: label, message: tr('comments.clear_question', { count: n, site: site.name }), action: tr('common.delete'), danger: true }))) return;
    busy = true;
    let done = 0;
    let queued = '';
    try {
      for (;;) {
        const res = await manage(site.id, 'comments.clear', { status: which });
        if (res.queued) {
          queued = res.message;
          break;
        }
        done += res.done;
        if (!res.done || !res.summary?.[which]) break;
      }
      toast(queued || tr('comments.cleared', { count: done }));
    } catch (err) {
      fail(err);
    }
    busy = false;
    selected = [];
    load();
  }

  const switchable = $derived(canSwitchComments(site));
  let switching = $state(false);
  async function toggleSite() {
    switching = true;
    await switchComments([site], commentState(summary) !== 'off');
    switching = false;
  }

  // ---- one comment ------------------------------------------------------------------------
  let edit = $state(null); // the comment in the dialog
  let tab = $state('comment');
  let answer = $state({ text: '', user: '' });
  const USER_KEY = $derived('lh-comment-user-' + site.id);
  let authors = $state(null);

  async function open(row) {
    edit = { ...row, loading: row.cut };
    tab = 'comment';
    answer = { text: '', user: answer.user };
    if (!authors) loadAuthors();
    if (!row.cut) return;
    try {
      const full = await manage(site.id, 'comments.get', { id: row.id });
      if (edit?.id === row.id) edit = { ...full, loading: false };
    } catch (err) {
      if (edit?.id === row.id) edit = null;
      fail(err);
    }
  }
  const asItems = (list) => list.map((u) => ({ value: String(u.id), label: u.name }));
  async function loadAuthors() {
    try {
      authors = asItems((await manage(site.id, 'comments.authors')).items);
      let last = '';
      try {
        last = localStorage.getItem(USER_KEY) || '';
      } catch {
        // Nothing remembered then.
      }
      if (!answer.user) answer.user = authors.some((a) => a.value === last) ? last : authors.length === 1 ? authors[0].value : '';
    } catch (err) {
      authors = null;
      fail(err);
    }
  }
  const findAuthors = async (query) => asItems((await manage(site.id, 'comments.authors', { search: query || '' })).items);

  async function save(e) {
    e.preventDefault();
    busy = true;
    try {
      const res = await manage(site.id, 'comments.save', { id: edit.id, content: edit.content, author: edit.author, email: edit.email, url: edit.url });
      toast(res.queued ? res.message : tr('common.saved'));
      edit = null;
      load();
    } catch (err) {
      fail(err);
    }
    busy = false;
  }
  async function send(e) {
    e.preventDefault();
    busy = true;
    try {
      const res = await manage(site.id, 'comments.reply', { id: edit.id, content: answer.text, user: Number(answer.user) });
      try {
        localStorage.setItem(USER_KEY, answer.user);
      } catch {
        // The choice then lasts for this view only.
      }
      toast(res.queued ? res.message : tr('comments.sent'));
      edit = null;
      load();
    } catch (err) {
      fail(err);
    }
    busy = false;
  }
  async function moveOpen(to) {
    if (await move([edit], to)) edit = null;
  }
  const answerable = $derived(edit && (edit.status === 'hold' || edit.status === 'approve') && edit.type !== 'pingback' && edit.type !== 'trackback' && !summary?.off);
</script>

{#snippet moves(row, run, cls)}
  {#if fits(row, 'approve')}<button class="btn {cls}" type="button" data-move="approve" disabled={busy} onclick={() => run('approve')}>{tr('comments.approve')}</button>{/if}
  {#if fits(row, 'hold')}<button class="btn {cls}" type="button" data-move="hold" disabled={busy} onclick={() => run('hold')}>{tr('comments.hold')}</button>{/if}
  {#if fits(row, 'restore')}<button class="btn {cls}" type="button" data-move="restore" disabled={busy} onclick={() => run('restore')}>{row.status === 'spam' ? tr('comments.not_spam') : tr('comments.restore')}</button>{/if}
  {#if fits(row, 'spam')}<button class="btn {cls}" type="button" data-move="spam" disabled={busy} onclick={() => run('spam')}>{tr('comments.spam')}</button>{/if}
  {#if fits(row, 'trash') && row.status !== 'spam'}<button class="btn {cls}" type="button" data-move="trash" disabled={busy} onclick={() => run('trash')}>{tr('comments.s_trash')}</button>{/if}
  {#if fits(row, 'delete')}<button class="btn danger {cls}" type="button" data-move="delete" disabled={busy} onclick={() => run('delete')}>{tr('comments.delete')}</button>{/if}
{/snippet}

{#snippet selectionTools()}
  {#each [['approve', tr('comments.approve')], ['hold', tr('comments.hold')], ['spam', tr('comments.spam')], ['restore', tr('comments.restore')], ...(hasTrash ? [['trash', tr('comments.trash')]] : [])] as [to, label] (to)}
    <button class="btn" type="button" data-bulk={to} disabled={busy || !count(to)} onclick={() => move(chosen, to)}>{noZero(tr('comments.n_action', { label, n: count(to) }))}</button>
  {/each}
  <button class="btn danger" type="button" data-bulk="delete" disabled={busy || !count('delete')} onclick={() => move(chosen, 'delete')}>{noZero(tr('comments.n_action', { label: tr('comments.delete'), n: count('delete') }))}</button>
{/snippet}

{#if error}
  <div class="banner inset"><span>{error}</span><button class="btn small" type="button" onclick={() => load()}>{tr('common.retry')}</button></div>
{/if}
{#if summary}
  <div class="comment-state" id="comment-state">
    <span>{commentNote(summary)}</span>
    {#if switchable}<button class="btn" type="button" id="comments-switch" disabled={switching} onclick={toggleSite}>{commentState(summary) === 'off' ? tr('comments.switch_on') : tr('comments.switch_off')}</button>{/if}
  </div>
{/if}
<DataTable rows={items} {columns} search={false} sortKey="" empty={search.trim() ? tr('common.no_matches') : tr('comments.none')} loading={loading && tr('common.loading_from_site')} working={(loading || busy) && items.length > 0} onrow={open} bind:selected selection={selectionTools} selectionId="comments-bulk" selectionNote={chosen.length && items.length < total ? ' ' + tr('site_content.loaded_of_total', { items: items.length, total }) : ''}>
  {#snippet tools()}
    <div class="filter-field" data-filter="status"><FilterSelect items={filters} multiple={false} value={status} onchange={(v) => choose(v || '')} all={tr('comments.all_open')} /></div>
    <input class="field search" type="search" id="comments-search" placeholder={tr('comments.search')} aria-label={tr('comments.search')} bind:value={search} oninput={onsearch} />
    <span class="spacer"></span>
    <button class="btn" type="button" id="comments-clear-spam" disabled={busy || !summary?.spam} onclick={() => clear('spam')}>{noZero(tr('comments.n_action', { label: tr('comments.clear_spam'), n: summary?.spam || 0 }))}</button>
    <button class="btn" type="button" id="comments-clear-trash" disabled={busy || !summary?.trash} onclick={() => clear('trash')}>{noZero(tr('comments.n_action', { label: tr('comments.clear_trash'), n: summary?.trash || 0 }))}</button>
  {/snippet}
  {#snippet cell(row, col)}
    {#if col.key === 'author'}
      <span class="cell-clip strong" title={nameOf(row)}>{nameOf(row)}</span>
      {#if row.email}<span class="cell-clip muted comment-mail" title={row.email}>{row.email}</span>{/if}
    {:else if col.key === 'content'}
      <span class="comment-text">{#if KINDS[row.type]}<span class="badge">{KINDS[row.type]}</span> {/if}{#if row.parent}<span class="muted">{tr('comments.reply_to', { name: row.parent_by || tr('comments.no_name') })}: </span>{/if}{plain(row.content)}{row.cut ? ' …' : ''}</span>
    {:else}
      <span class="badge {COMMENT_STATUS[row.status]?.cls || ''}">{COMMENT_STATUS[row.status]?.text || row.status}</span>
    {/if}
  {/snippet}
  {#snippet actions(row)}
    {@render moves(row, (to) => move([row], to), 'small')}
  {/snippet}
</DataTable>
{#if items.length}
  <div class="list-foot">
    <span class="muted">{tr('common.items_of_total', { items: items.length, total, v: '' })}</span>
    {#if page < pages}<button class="btn small" type="button" disabled={loading} onclick={() => load(true)}>{tr('common.load_more')}</button>{/if}
  </div>
{/if}

{#if edit}
  <Dialog title={tr('comments.by', { name: nameOf(edit) })} size="l" onclose={() => (edit = null)}>
    {#snippet tabs()}
      {#if answerable}
        <div class="tabs" role="tablist">
          <button class="tab" class:active={tab === 'comment'} role="tab" aria-selected={tab === 'comment'} type="button" data-tab="comment" onclick={() => (tab = 'comment')}>{tr('comments.tab_comment')}</button>
          <button class="tab" class:active={tab === 'reply'} role="tab" aria-selected={tab === 'reply'} type="button" data-tab="reply" onclick={() => (tab = 'reply')}>{tr('comments.tab_reply')}</button>
        </div>
      {/if}
    {/snippet}
    {#if edit.loading}
      <Loading label={tr('common.loading_from_site')} />
    {:else if tab === 'reply' && answerable}
      <form class="form" id="comment-reply" onsubmit={send}>
        <blockquote class="comment-quote">{plain(edit.content)}</blockquote>
        <div class="form-row">
          <label for="cm-user">{tr('comments.answer_as')}</label>
          {#if authors}
            <Combobox id="cm-user" items={authors} load={findAuthors} serverSearch known={authors} bind:value={answer.user} placeholder={tr('common.choose')} />
          {:else}
            <Loading inline />
          {/if}
        </div>
        <div class="form-row">
          <label for="cm-answer">{tr('comments.answer')}</label>
          <textarea class="field" id="cm-answer" rows="8" required bind:value={answer.text}></textarea>
        </div>
      </form>
    {:else}
      <form class="form" id="comment-form" onsubmit={save}>
        <dl class="facts">
          <dt>{tr('common.status')}</dt>
          <dd><span class="badge {COMMENT_STATUS[edit.status]?.cls || ''}">{COMMENT_STATUS[edit.status]?.text || edit.status}</span>{#if KINDS[edit.type]} <span class="badge">{KINDS[edit.type]}</span>{/if}{#if edit.registered} <span class="badge">{tr('comments.registered')}</span>{/if}</dd>
          <dt>{tr('comments.date')}</dt>
          <dd>{fmtSiteTime(edit.date)}</dd>
          <dt>{tr('comments.col_post')}</dt>
          <dd>{#if siteLink(edit.link, site.url)}<ExtLink href={siteLink(edit.link, site.url)} text={edit.post || tr('site_content.untitled')} />{:else}{edit.post || '–'}{/if}</dd>
          {#if edit.parent}
            <dt>{tr('comments.answer')}</dt>
            <dd>{tr('comments.reply_to', { name: edit.parent_by || tr('comments.no_name') })}</dd>
          {/if}
          {#if edit.ip}
            <dt>{tr('comments.ip')}</dt>
            <dd><code>{edit.ip}</code></dd>
          {/if}
        </dl>
        <div class="form-row">
          <label for="cm-text">{tr('comments.text')}</label>
          <textarea class="field" id="cm-text" rows="8" required bind:value={edit.content}></textarea>
        </div>
        <div class="form-grid">
          <div class="form-row">
            <label for="cm-author">{tr('common.name')}</label>
            <input class="field" id="cm-author" maxlength="245" autocomplete="off" bind:value={edit.author} />
          </div>
          <div class="form-row">
            <label for="cm-email">{tr('common.email')}</label>
            <input class="field" id="cm-email" type="email" maxlength="100" autocomplete="off" bind:value={edit.email} />
          </div>
        </div>
        <div class="form-row">
          <label for="cm-url">{tr('comments.website')}</label>
          <input class="field" id="cm-url" type="url" maxlength="200" autocomplete="off" bind:value={edit.url} />
        </div>
      </form>
    {/if}
    {#snippet footer()}
      {#if !edit.loading && tab === 'comment'}{@render moves(edit, moveOpen, '')}{/if}
      <span class="spacer"></span>
      <button class="btn" type="button" onclick={() => (edit = null)}>{tr('common.cancel')}</button>
      {#if !edit.loading}
        {#if tab === 'reply' && answerable}
          <button class="btn primary" type="submit" form="comment-reply" id="cm-send" disabled={busy || !answer.user || !answer.text.trim()}>{edit.status === 'hold' ? tr('comments.send_approve') : tr('comments.send')}</button>
        {:else}
          <button class="btn primary" type="submit" form="comment-form" id="cm-save" disabled={busy}>{tr('common.save')}</button>
        {/if}
      {/if}
    {/snippet}
  </Dialog>
{/if}

<script>
  import { tick } from 'svelte';
  import { childPath, dropPosition, inBranch, occupiedMoveTarget, siblings } from './folders.js';
  import { send } from './api.js';
  import { feedName } from './format.js';
  import FeedIcon from './FeedIcon.svelte';
  import Icon from './Icon.svelte';

  let { tree, revision, reload, activePath, selected, loading, failed, goSource, showAddFeed, delFeed, removeFolder, onChange } = $props();
  let collapsed = $state([]);
  try {
    const stored = JSON.parse(localStorage.getItem('collapsed-folders'));
    if (Array.isArray(stored)) collapsed = stored.filter((p) => typeof p === 'string');
  } catch { /* Storage may be disabled. */ }
  $effect(() => {
    try { localStorage.setItem('collapsed-folders', JSON.stringify(collapsed)); } catch { /* Session only. */ }
  });
  const grouped = $derived(tree.paths.length > 0);
  let creating = $state(null);
  let rename = $state(null);
  let draft = $state('');
  let busy = $state(false);
  let error = $state('');
  const target = $derived(rename ? (rename.parent ? rename.parent.path + '/' : '') + draft.trim()
    : (creating ? creating + '/' : '') + draft.split('/').map((s) => s.trim()).join('/'));
  const duplicate = $derived(target && target !== rename?.path && tree.nodes.has(target));
  const message = $derived(error || (duplicate ? 'Папка с таким названием уже есть на этом уровне'
    : rename && draft.includes('/') ? 'Название не должно содержать /'
    : rename && !draft.trim() ? 'Введите название папки' : ''));
  function renameKey(e) {
    if (e.key === 'Escape' && !e.isComposing) {
      e.stopPropagation();
      cancelRename();
    }
  }
  function cancelRename() {
    if (busy) return;
    const path = rename?.path || creating;
    creating = null;
    rename = null;
    tick().then(() => focusFolder(path));
  }
  let list;
  function focusFolder(path) {
    list?.querySelector(`.folder-row button.navi[title="${CSS.escape(path)}"]`)?.focus({ preventScroll: true });
  }
  async function edit(node = null, parent = '') {
    if (busy) return;
    moveError = '';
    rename = node;
    creating = node ? null : parent;
    if (parent) collapsed = collapsed.filter((p) => p !== parent && !parent.startsWith(p + '/'));
    draft = node?.label ?? '';
    error = '';
    await tick();
    const field = list?.querySelector('.inline-rename input');
    field?.focus();
    field?.select();
  }
  async function submit(e) {
    e.preventDefault();
    if (!draft.trim() || busy || duplicate || (rename && draft.includes('/'))) return;
    if (target === rename?.path) return cancelRename();
    busy = true;
    error = '';
    try {
      const old = rename?.path;
      await send(old ? 'PATCH' : 'POST', '/folders', old ? { path: old, name: draft.trim() } : { path: target });
      const saved = target;
      const remap = (p) => old && (p === old || p.startsWith(old + '/')) ? saved + p.slice(old.length) : p;
      collapsed = old ? collapsed.map(remap) : collapsed.filter((p) => p !== target && !target.startsWith(p + '/'));
      if (old) rename = null;
      else creating = null;
      onChange(old, saved, remap);
      if (old) await tick().then(() => focusFolder(saved));
    } catch (e) {
      error = e.message;
    } finally {
      busy = false;
    }
  }

  let drag = $state(null);
  let hover = $state(null);
  let moving = $state(null);
  let parent = $state('');
  let before = $state('');
  let moveError = $state('');
  let dialog;
  const conflict = $derived(moving ? occupiedMoveTarget(tree, moving.path, parent) : '');
  const canMove = $derived(!!revision && !busy && !rename && creating === null && !moving);
  const destinations = $derived(moving ? tree.paths.filter((path) => !inBranch(path, moving.path)) : []);
  const missingParent = $derived(!!moving && !!parent && !destinations.includes(parent));
  const missingBefore = $derived(!!moving && !!before && !siblings(tree, parent, moving.path).some(n => n.path === before));
  const invalidMove = $derived(!moving ? '' : !tree.nodes.has(moving.path)
    ? 'Исходная папка больше не существует. Закройте окно и выберите её заново.'
    : missingParent ? 'Папка назначения больше не существует. Выберите другое место.'
    : missingBefore ? 'Выбранное положение больше недоступно. Выберите новое.' : '');


  function startDrag(e, node) {
    if (!canMove || !node.path) return e.preventDefault();
    e.dataTransfer.effectAllowed = 'move';
    e.dataTransfer.setData('text/plain', node.path);
    moveError = '';
    drag = { path: node.path, revision };
  }

  function stopDrag() {
    drag = null;
    hover = null;
  }

  function over(e, node) {
    if (!drag) return;
    const row = e.currentTarget.getBoundingClientRect();
    const offset = (e.clientY - row.top) / row.height;
    const zone = !node ? 'root' : offset < 0.27 ? 'before' : offset > 0.73 ? 'after' : 'inside';
    const destination = dropPosition(tree, drag.path, node, zone);
    if (!destination) {
      hover = null;
      return;
    }
    e.preventDefault();
    const blocked = occupiedMoveTarget(tree, drag.path, destination.parent);
    e.dataTransfer.dropEffect = blocked ? 'none' : 'move';
    hover = { path: node?.path ?? '', zone, blocked, ...destination };
  }

  function drop(e, node) {
    if (!drag) return;
    over(e, node);
    if (hover) move(drag, hover);
    stopDrag();
  }

  function openMove(node) {
    moveError = '';
    moving = { path: node.path, revision };
    parent = node.parent?.path ?? '';
    const peers = siblings(tree, parent);
    before = peers[peers.findIndex((n) => n.path === node.path) + 1]?.path ?? '';
    tick().then(() => dialog.showModal());
  }

  async function move({ path, revision }, { parent, before }) {
    if (busy) return;
    const blocked = occupiedMoveTarget(tree, path, parent);
    if (blocked) {
      moveError = 'Папка «' + blocked + '» уже существует. Выберите другое место.';
      return;
    }
    const saved = childPath(parent, path.split('/').at(-1));
    busy = true;
    moveError = '';
    try {
      const result = await send('PUT', '/folders', { path, parent, before, revision });
      const remap = (p) => inBranch(p, path) ? saved + p.slice(path.length) : p;
      collapsed = collapsed.map(remap).filter((p) => !saved.startsWith(p + '/'));
      onChange(path, saved, remap, result);
      if (!moving) await tick().then(() => focusFolder(saved));
      return saved;
    } catch (e) {
      moveError = e.message;
      // A failed response may also mean another editor changed the tree.
      await reload();
      return null;
    } finally {
      busy = false;
    }
  }
  async function submitMove(e) {
    e.preventDefault();
    if (busy || conflict || invalidMove || !moving) return;
    const path = moving.path;
    const saved = await move(moving, { parent, before });
    if (saved != null) {
      dialog.close();
      await tick();
      focusFolder(saved);
    } else if (moving?.path === path) {
      // Retry only on the user's explicit submit, using the fresh tree's
      // revision. Missing destinations are never converted to root silently.
      moving.revision = revision;
    }
  }
</script>

<div class="section-label mt-5 flex items-center justify-between" class:drag-header={!!drag}>
  {#if drag}
    <button class="root-drop" class:over={hover?.zone === 'root' && !hover.blocked} ondragover={(e) => over(e, null)}
      ondragleave={() => hover = null} ondrop={(e) => drop(e, null)}>{hover?.zone === 'root' && hover.blocked ? 'Имя занято в корне' : 'В корень списка'}</button>
  {:else}
    Фиды
    <div class="flex">
      <button class="tree-action" title="Добавить фид" aria-label="Добавить фид" onclick={() => showAddFeed()}>
        <Icon name="add" size={20} />
      </button>
      <button class="tree-action" title={activePath ? 'Добавить подпапку' : 'Добавить папку'}
        aria-label={activePath ? 'Добавить подпапку' : 'Добавить папку'} onclick={() => edit(null, activePath)}>
        <Icon name="create_new_folder" size={20} />
      </button>
    </div>
  {/if}
</div>
{#if moveError && !moving}<p class="px-3 pb-2 text-sm text-error" role="alert">{moveError}</p>{/if}
<dialog class="modal" bind:this={dialog} aria-labelledby="move-title"
  oncancel={e => { if (busy) e.preventDefault(); }}
  onclose={() => { moving = null; moveError = ''; }}>
  {#if moving}
    <form class="modal-box grid gap-4" onsubmit={submitMove} aria-busy={busy}>
      <h2 id="move-title" class="text-lg font-bold wrap-anywhere">Переместить «{moving.path}»</h2>
      <label>Куда
        <select class="select w-full" bind:value={parent} disabled={busy}
          aria-invalid={!!(conflict || missingParent)} aria-describedby={conflict ? 'folder-move-conflict' : invalidMove ? 'folder-move-invalid' : undefined}
          onchange={() => { before = ''; moveError = ''; }}>
          {#if missingParent}<option value={parent} disabled>{parent} (недоступна)</option>{/if}
          <option value="">В корень списка</option>
          {#each destinations as path}<option value={path}>{path}</option>{/each}
        </select>
      </label>
      {#if conflict}
        <p id="folder-move-conflict" role="alert" class="text-error wrap-anywhere">Папка «{conflict}» уже существует. Выберите другое место.</p>
      {/if}
      <label>Положение
        <select class="select w-full" bind:value={before} disabled={busy || missingParent}
          aria-invalid={missingBefore} aria-describedby={missingBefore ? 'folder-move-invalid' : undefined}
          onchange={() => moveError = ''}>
          {#if missingBefore}<option value={before} disabled>{before} (недоступно)</option>{/if}
          {#each siblings(tree, parent, moving.path) as peer}
            <option value={peer.path}>Перед «{peer.label}»</option>
          {/each}
          <option value="">В конец</option>
        </select>
      </label>
      {#if invalidMove}<p id="folder-move-invalid" role="alert" class="text-error wrap-anywhere">{invalidMove}</p>{/if}
      {#if moveError}<p role="alert" class="text-error wrap-anywhere">{moveError}</p>{/if}
      <div class="flex justify-end gap-2">
        <button class="btn btn-ghost" type="button" disabled={busy} onclick={() => dialog.close()}>Отмена</button>
        <button class="btn btn-neutral" type="submit" disabled={busy || !!conflict || !!invalidMove}>{busy ? 'Перемещение…' : 'Переместить'}</button>
      </div>
    </form>
  {/if}
</dialog>
{#snippet editor(open)}
  <form class="inline-rename" onsubmit={submit}>
    <Icon name={!open ? 'folder' : 'folder_open'} size={18} />
    <input onkeydown={renameKey} aria-label="Название папки" maxlength={rename ? 80 : 512} bind:value={draft}
      readonly={busy} aria-invalid={!!message} aria-describedby={message ? 'rename-error' : undefined}
      oninput={() => error = ''} />
    <button class="tree-action" onkeydown={renameKey} type="submit" title="Сохранить (Enter)" aria-label={rename ? 'Переименовать' : 'Создать'}
      disabled={busy || duplicate || !draft.trim() || (rename && draft.includes('/'))}><Icon name="check" size={18} /></button>
    <button class="tree-action" onkeydown={renameKey} type="button" title="Отмена (Esc)" aria-label="Отмена"
      disabled={busy} onclick={cancelRename}><Icon name="close" size={17} /></button>
  </form>
{/snippet}
{#snippet newFolder()}
  <li>
    <div class="folder-row"><span class="folder-toggle"></span>{@render editor(false)}</div>
    {#if message}<p class="ml-6 pb-1 text-sm text-error" id="rename-error" role="alert">{message}</p>{/if}
  </li>
{/snippet}
{#snippet items(node)}
  {#each node.members as f (f.id)}
    <li class="feed-item">
      <div class="feed-row" class:selected={selected === f.id}>
        <button class="navi min-w-0" aria-current={selected === f.id ? 'page' : undefined}
          title={f.last_error || [node.path, feedName(f), f.route].filter(Boolean).join(' · ')} onclick={() => goSource(f.id)}>
          <span class="press-content">
            <FeedIcon feed={f} />
            <span class="flex-1 truncate">{feedName(f)}</span><span class="num">{f.articles}</span>
          </span>
        </button>
        <button class="remove edit" aria-label="Редактировать фид {feedName(f)}" title="Редактировать фид" onclick={() => showAddFeed(f)}>
          <Icon name="edit" size={16} />
        </button>
        <button class="remove" title="Удалить фид" aria-label="Удалить фид {f.route}" onclick={() => delFeed(f)}>
          <Icon name="delete" size={16} />
        </button>
      </div>
    </li>
  {/each}
{/snippet}
{#snippet branch(node)}
  {@const key = 'folder:' + node.path}
  {@const folded = collapsed.includes(node.path)}
  {@const populated = node.members.length || node.children.length || creating === node.path}
  {@const editing = rename?.path === node.path}
  <li>
    <div class="folder-row" class:selected={selected === key} role="presentation"
      class:dragging={drag?.path === node.path} data-drop={hover?.path === node.path ? hover.blocked ? 'conflict' : hover.zone : undefined}
      ondragover={(e) => over(e, node)} ondrop={(e) => drop(e, node)}
      ondragleave={(e) => { if (!e.currentTarget.contains(e.relatedTarget)) hover = null; }}>
      {#if populated}
        <button class="folder-toggle" aria-label="{folded ? 'Развернуть' : 'Свернуть'} папку {node.path || node.label}"
          aria-expanded={!folded} onclick={() => collapsed = folded ? collapsed.filter((p) => p !== node.path) : [...collapsed, node.path]}>
          <Icon name="chevron_left" size={18} class={folded ? 'rotate-180' : '-rotate-90'} />
        </button>
      {:else}<span class="folder-toggle"></span>{/if}
      {#if editing}
        {@render editor(!folded && populated)}
      {:else}
        <button class="navi min-w-0 font-bold" title={node.path || node.label} aria-current={selected === key ? 'page' : undefined}
          draggable={!!node.path && canMove} ondragstart={(e) => startDrag(e, node)} ondragend={stopDrag}
          onclick={() => goSource(key)} onkeydown={(e) => { if (e.key === 'F2' && node.path) {e.preventDefault(); edit(node);} }}>
          <Icon name={folded || !populated ? 'folder' : 'folder_open'} size={18} />
          <span class="flex-1 truncate">{node.label}</span>
          {#if hover?.path === node.path && hover.blocked}
            <span class="text-sm">Имя занято</span>
          {:else if hover?.path === node.path && hover.zone === 'inside'}
            <span class="text-sm">Внутрь</span>
          {:else}
            <span class="num">{node.count}</span>
          {/if}
        </button>
        {#if node.path}
          <button class="rename move tree-action" aria-haspopup="dialog" disabled={!canMove}
            title="Переместить папку" aria-label="Переместить папку {node.path}" onclick={() => openMove(node)}>
            <Icon name="drive_file_move" size={16} />
          </button>
          <button class="rename edit tree-action" title="Переименовать папку (F2)" aria-label="Переименовать папку {node.path}" onclick={() => edit(node)}>
            <Icon name="edit" size={16} />
          </button>
          <button class="rename tree-action" title="Удалить папку" aria-label="Удалить папку {node.path}" disabled={busy} onclick={() => removeFolder(node)}>
            <Icon name="delete" size={16} />
          </button>
        {/if}
      {/if}
    </div>
    {#if editing && message}
      <p class="ml-6 pb-1 text-sm text-error" id="rename-error" role="alert">{message}</p>
    {/if}
    {#if !folded && populated}
      <ul aria-label="Содержимое папки {node.path || node.label}">
        {#if creating && creating === node.path}{@render newFolder()}{/if}
        {@render items(node)}
        {#each node.children as child (child.path)}{@render branch(child)}{/each}
      </ul>
    {/if}
  </li>
{/snippet}
<ul bind:this={list} class="feed-tree" class:reordering={!!drag} aria-busy={busy} aria-label="Подписки">
  {#if creating === ''}{@render newFolder()}{/if}
  {#each tree.roots as node (node.path)}
    {#if grouped}{@render branch(node)}{:else}{@render items(node)}{/if}
  {:else}
    {#if creating === null}<li class="px-3 py-2 text-sm text-mute">{failed ? 'Фиды недоступны' : loading ? 'Загружаем…' : 'Фидов пока нет'}</li>{/if}
  {/each}
</ul>

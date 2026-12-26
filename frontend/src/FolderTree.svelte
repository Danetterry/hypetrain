<script>
  import { tick } from 'svelte';
  import { send } from './api.js';
  import { feedName } from './format.js';
  import FeedIcon from './FeedIcon.svelte';
  import Icon from './Icon.svelte';

  let { tree, activePath, selected, loading, failed, goSource, showAddFeed, delFeed, removeFolder, onChange } = $props();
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
</script>

<div class="section-label mt-5 flex items-center justify-between">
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
</div>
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
    <div class="folder-row" class:selected={selected === key}>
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
          onclick={() => goSource(key)} onkeydown={(e) => { if (e.key === 'F2' && node.path) {e.preventDefault(); edit(node);} }}>
          <Icon name={folded || !populated ? 'folder' : 'folder_open'} size={18} />
          <span class="flex-1 truncate">{node.label}</span>
          <span class="num">{node.count}</span>
        </button>
        {#if node.path}
          <button class="rename edit tree-action" title="Переименовать папку (F2)" aria-label="Переименовать папку {node.path}" onclick={() => edit(node)}>
            <Icon name="edit" size={16} />
          </button>
          <button class="rename tree-action" title="Удалить папку" aria-label="Удалить папку {node.path}" onclick={() => removeFolder(node)}>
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
<ul bind:this={list} class="feed-tree" aria-label="Подписки">
  {#if creating === ''}{@render newFolder()}{/if}
  {#each tree.roots as node (node.path)}
    {#if grouped}{@render branch(node)}{:else}{@render items(node)}{/if}
  {:else}
    {#if creating === null}<li class="px-3 py-2 text-sm text-mute">{failed ? 'Фиды недоступны' : loading ? 'Загружаем…' : 'Фидов пока нет'}</li>{/if}
  {/each}
</ul>

<script>
  import Icon from './Icon.svelte';
  import { tick } from 'svelte';
  let { list, selected, choose, label, plural, missingLabel } = $props();
  const batch = 100;
  let search = $state(''), visible = $state(batch);
  const query = $derived(search.toLowerCase().trim());
  const active = $derived(list.find(([id]) => id === selected)?.[1]);
  const matches = $derived(
    query ? list.filter(([id, b]) => `${id} ${b.name} ${b.uri ?? ''}`.toLowerCase().includes(query)) : list,
  );
  let open = $state(false), cursor = $state(0), trigger = $state(), filter = $state(), options = $state();

  async function reveal() {
    search = '';
    cursor = Math.max(0, list.findIndex(([id]) => id === selected));
    visible = cursor + batch;
    open = true;
    await tick();
    filter?.focus();
    options?.children[cursor]?.scrollIntoView({ block: 'nearest' });
  }
  function close() {
    open = false;
    trigger.focus({ preventScroll: true });
  }
  function pick(id) {
    choose(id);
    close();
  }
  async function navigate(e) {
    if (e.isComposing || !['ArrowDown', 'ArrowUp', 'Enter', 'Escape'].includes(e.key)) return;
    e.preventDefault();
    if (e.key === 'Escape') return close();
    if (!matches.length) return;
    if (e.key === 'Enter') return pick(matches[cursor][0]);
    cursor = (cursor + (e.key === 'ArrowDown' ? 1 : -1) + matches.length) % matches.length;
    if (cursor >= visible) {
      visible = cursor + batch;
      await tick();
    }
    options?.children[cursor]?.scrollIntoView({ block: 'nearest' });
  }
</script>

<div class="grid min-w-0 gap-1.5" onfocusout={(e) => {
  if (!e.currentTarget.contains(e.relatedTarget)) open = false;
}}>
  <label for="adapter-trigger">{label}</label>
  <button id="adapter-trigger" type="button" class="select w-full text-left truncate" bind:this={trigger}
    aria-expanded={open} aria-controls="adapter-menu" onclick={() => open ? close() : reveal()}
    onkeydown={(e) => { if (e.key === 'ArrowDown') { e.preventDefault(); reveal(); } }}>
    {active?.name ?? missingLabel ?? 'Выберите сайт'}
  </button>
  {#if open}
    <div id="adapter-menu" class="rounded-lg border border-line bg-card overflow-hidden min-w-0">
      <div class="catalog-search flex items-center gap-2 border-b border-line">
        <Icon name="search" />
        <input type="text" role="combobox" aria-label="Поиск по каталогу" aria-expanded="true"
          aria-controls="adapter-options" aria-autocomplete="list" autocomplete="off"
          aria-activedescendant={matches.length ? `adapter-${cursor}` : undefined}
          class="min-w-0 flex-1 catalog-input" placeholder="Поиск по каталогу" bind:this={filter}
          bind:value={search} onkeydown={navigate} oninput={() => { cursor = 0; visible = batch; options.scrollTop = 0; }} />
        <span class="text-sm text-mute num" aria-live="polite">{matches.length}</span>
      </div>
      <div id="adapter-options" role="listbox" aria-label={plural} bind:this={options}
        onscroll={({ currentTarget: el }) => {
          if (visible < matches.length && el.scrollTop + el.clientHeight >= el.scrollHeight - 200) visible += batch;
        }}
        class="max-h-[min(32dvh,18rem)] overflow-y-auto overscroll-contain">
        {#each matches.slice(0, visible) as [id, b], i (id)}
          <button type="button" role="option" id="adapter-{i}" aria-selected={id === selected} tabindex="-1"
            class="flex items-center justify-between text-left w-full px-4 py-3 wrap-anywhere hover:bg-hover"
            class:highlight={cursor === i} onmousedown={(e) => e.preventDefault()} onclick={() => pick(id)}>
            <span>{b.name}
              {#if b.detail}<small class="block text-mute">{b.detail}</small>{/if}
            </span>
            {#if id === selected}<Icon name="check" />{/if}
          </button>
        {/each}
      </div>
      {#if !matches.length}<p class="text-mute text-sm p-4" role="status">{plural} не найдены</p>{/if}
    </div>
  {/if}
</div>

<style>
  .highlight { background: var(--color-base-200); }
  label { font-weight: bold; }
  .select { background-color: var(--color-base-200); border-color: transparent; min-width: 0; }
  .select:hover { border-color: var(--rule); }
</style>

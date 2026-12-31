<script>
  import { api } from './api.js';
  import SourcePicker from './SourcePicker.svelte';
  import { onMount } from 'svelte';
  let { bridge = $bindable(), params = $bindable() } = $props();
  let list = $state([]),
    problem = $state(''),
    loading = $state(false),
    context = $state('');
  const active = $derived(list.find(([id]) => id === bridge)?.[1]);
  const groups = $derived(Object.keys(active?.parameters ?? {}).filter((k) => k !== 'global'));
  const fields = $derived({ ...active?.parameters?.[context], ...active?.parameters?.global });
  function defaults() {
    params = {};
    for (const [key, field] of Object.entries(fields)) {
      if (field.type === 'checkbox') params[key] = [true, 'checked', 1, '1'].includes(field.defaultValue) ? 'on' : '';
      else if (field.defaultValue != null) params[key] = String(field.defaultValue);
    }
  }
  function choose(id) {
    if (id && id === bridge) return;
    bridge = id;
    context = groups[0] ?? '';
    defaults();
  }
  let catalogRequest;
  async function load() {
    catalogRequest?.abort();
    const controller = new AbortController();
    catalogRequest = controller;
    loading = true;
    problem = '';
    try {
      const data = await api('/bridges', { signal: AbortSignal.any([controller.signal, AbortSignal.timeout(30000)]) });
      if (controller.signal.aborted || catalogRequest !== controller) return;
      list = Object.entries(data)
        .filter(([, b]) => b.status === 'active')
        .sort((a, b) => a[1].name.localeCompare(b[1].name));
      if (!list.length) problem = 'Нет активных адаптеров RSS-Bridge.';
      // A partial catalogue is not evidence that the user's saved adapter or
      // draft no longer exists. Only choosing a different adapter resets it.
      if (bridge && active)
        context = groups.find((g) => Object.keys(active.parameters[g]).some((k) => k in params)) ?? groups[0] ?? '';
    } catch (e) {
      if (!controller.signal.aborted && catalogRequest === controller) problem = e.message;
    } finally {
      if (!controller.signal.aborted && catalogRequest === controller) loading = false;
    }
  }
  onMount(() => {
    load();
    return () => catalogRequest?.abort();
  });
</script>

{#if loading}
  <p role="status"><span class="loading loading-sm"></span> Загружаем каталог…</p>
{:else if problem}
  <p role="alert" class="text-error">{problem}</p>
  <button type="button" class="btn" onclick={load}>Повторить</button>
{:else}
  <SourcePicker {list} selected={bridge} {choose} label="Адаптер" plural="Адаптеры"
    missingLabel={bridge && !active ? bridge + ' (нет в каталоге)' : undefined} />
  {#if active}
    <p class="text-sm text-mute wrap-anywhere">{active.description}</p>
    {#if groups.length > 1}
      <label>
        Способ получения
        <select
          class="select w-full"
          value={context}
          onchange={(e) => {
            context = e.currentTarget.value;
            defaults();
          }}
        >
          {#each groups as group}<option value={group}>{group}</option>{/each}
        </select>
      </label>
    {/if}
    {#each Object.entries(fields) as [key, f] (key)}
      <label>
        {#if f.type === 'checkbox'}
          <span class="flex items-center gap-2">
            <input
              type="checkbox"
              class="checkbox checkbox-sm"
              checked={!!params[key]}
              onchange={(e) => (params[key] = e.currentTarget.checked ? 'on' : '')}
            />{f.name || key}
          </span>
        {:else}
          {f.name || key}{f.required ? ' *' : ''}
          {#if f.values}
            <select class="select w-full" required={!!f.required} bind:value={params[key]}>
              <option value="">По умолчанию</option>
              {#each Object.entries(f.values) as [label, v]}
                {#if typeof v === 'object' && v}
                  <optgroup {label}>
                    {#each Object.entries(v) as [n, x]}<option value={String(x)}>{n}</option>{/each}
                  </optgroup>
                {:else}<option value={String(v)}>{label}</option>{/if}
              {/each}
            </select>
          {:else}
            <input
              class="field"
              required={!!f.required}
              inputmode={f.type === 'number' ? 'numeric' : 'text'}
              placeholder={String(f.exampleValue ?? key)}
              bind:value={params[key]}
            />
          {/if}
        {/if}
        {#if f.title}<small class="text-mute">{f.title}</small>{/if}
      </label>
    {/each}
  {/if}
{/if}
{#if !loading && bridge && !active}
  <p class="text-mute text-sm wrap-anywhere" role="status">Адаптер {bridge} отсутствует в каталоге. Сохранённые параметры не изменены.</p>
  {#if !problem}<button type="button" class="btn" onclick={load}>Обновить каталог RSS-Bridge</button>{/if}
{/if}

<style>
  label {
    display: grid;
    gap: 6px;
    min-width: 0;
    overflow-wrap: anywhere;
    font-weight: bold;
  }
  input.field,
  .select {
    background-color: var(--color-base-200);
    border-color: transparent;
    font-weight: 400;
    min-width: 0;
  }
  input.field:hover,
  .select:hover {
    border-color: var(--rule);
  }
  small {
    font-weight: 400;
  }
</style>

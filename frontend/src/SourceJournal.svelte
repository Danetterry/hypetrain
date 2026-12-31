<script>
  import { onMount, tick } from 'svelte';
  import { api } from './api.js';
  import Icon from './Icon.svelte';
  import { safeJournal, copyJournalEntry, operations, sources, transports, categories } from './sourceJournal.js';

  let { pageHead } = $props();
  let entries = $state([]);
  let loading = $state(false);
  let failed = $state(false);
  let outcome = $state('all');
  let source = $state('all');
  let transport = $state('all');
  let status = $state('');
  let copyText = $state('');
  let copyInput = $state();
  let controller;
  let active = true;

  const errors = $derived(entries.filter((entry) => entry.outcome === 'error').length);
  const filtered = $derived(entries.filter((entry) =>
    (outcome === 'all' || entry.outcome === outcome) &&
    (source === 'all' || entry.source === source) &&
    (transport === 'all' || entry.transport === transport)));
  const sourceOptions = $derived(Object.entries(sources).filter(([value]) => entries.some(entry => entry.source === value)));
  const transportOptions = $derived(Object.entries(transports).filter(([value]) => entries.some(entry => entry.transport === value)));

  function localTime(value) {
    if (!value) return 'Время неизвестно';
    return new Date(value).toLocaleString('ru-RU', {
      year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit',
    });
  }

  async function refresh() {
    if (loading) return;
    loading = true;
    failed = false;
    controller = new AbortController();
    const timeout = AbortSignal.timeout(30000);
    const combined = AbortSignal.any([controller.signal, timeout]);
    try {
      const records = safeJournal(await api('/source-journal', { signal: combined }));
      if (!active) return;
      entries = records;
      if (source !== 'all' && !records.some(entry => entry.source === source)) source = 'all';
      if (transport !== 'all' && !records.some(entry => entry.transport === transport)) transport = 'all';
    } catch {
      if (active) failed = true;
    } finally {
      if (active) loading = false;
    }
  }

  async function copy(entry) {
    const text = copyJournalEntry(entry);
    status = '';
    copyText = '';
    try {
      if (!navigator.clipboard?.writeText) throw new Error();
      await navigator.clipboard.writeText(text);
      status = 'Запись скопирована.';
    } catch {
      // On HTTP / local LAN the Clipboard API may be unavailable.
      copyText = text;
      status = 'Автоматическое копирование недоступно. Скопируйте выделенный текст.';
      await tick();
      copyInput?.focus();
      copyInput?.select();
      try {
        if (document.execCommand('copy')) {
          status = 'Запись скопирована.';
          copyText = '';
        }
      } catch { /* Keep selected text for manual copy. */ }
    }
  }

  onMount(() => {
    refresh();
    return () => {
      active = false;
      controller?.abort();
    };
  });
</script>

<section class="source-journal" aria-label="Журнал источников">
  <div class="flex flex-wrap items-center justify-between gap-4 page-header px-4 md:px-10 border-b border-line">
    {@render pageHead('Журнал источников', entries.length ? errors + ' ошибок / ' + entries.length : '', 'Предпросмотр, добавление и обновление фидов, загрузка каталогов адаптеров.')}
    <button class="btn" onclick={refresh} disabled={loading} aria-label="Обновить журнал">
      <Icon name="refresh" size={19} class={loading ? 'animate-spin' : ''} />{loading ? 'Загружаем…' : 'Обновить журнал'}
    </button>
  </div>

  <div class="px-4 md:px-10 py-6 flex flex-col gap-4">
    <div class="card panel-body">
      <div class="grid grid-cols-1 min-[360px]:grid-cols-2 md:grid-cols-[repeat(auto-fit,minmax(min(100%,180px),1fr))] gap-3 items-end">
        <label class="flex flex-col gap-2">
          <span class="font-medium">Результат</span>
          <select class="field" bind:value={outcome}>
            <option value="all">Все события</option>
            <option value="error">Только ошибки</option>
            <option value="ok">Успешные</option>
          </select>
        </label>
        <label class="flex flex-col gap-2">
          <span class="font-medium">Источник</span>
          <select class="field" bind:value={source}>
            <option value="all">Все</option>
            {#each sourceOptions as [value, label]}<option {value}>{label}</option>{/each}
          </select>
        </label>
        <label class="flex flex-col gap-2">
          <span class="font-medium">Транспорт</span>
          <select class="field" bind:value={transport}>
            <option value="all">Все</option>
            {#each transportOptions as [value, label]}<option {value}>{label}</option>{/each}
          </select>
        </label>
        <button class="btn filter-reset" disabled={outcome === 'all' && source === 'all' && transport === 'all'}
          onclick={() => { outcome = source = transport = 'all'; }}>
          Сбросить фильтры
        </button>
      </div>
      <p class="mt-4 text-sm text-mute">Последние 180 событий. Журнал хранится в памяти сервера до перезапуска; адреса и секреты не сохраняются. Показано {filtered.length} из {entries.length}.</p>
    </div>

    <p class="text-sm text-mute" aria-live="polite">{status}</p>
    {#if copyText}
      <div class="card panel-body">
        <label class="font-bold flex flex-col gap-2">
          Текст безопасной записи
          <textarea bind:this={copyInput} readonly value={copyText} rows="10" class="textarea w-full font-mono text-sm"></textarea>
        </label>
        <button class="btn mt-2" onclick={() => copyText = ''}>Закрыть текст записи</button>
      </div>
    {/if}

    {#if failed}
      <div class="alert alert-error" role="alert">
        <Icon name="warning" />
        <span>Не удалось загрузить журнал. {entries.length ? 'Показаны ранее полученные события.' : 'Проверьте соединение или обновите сервер Hypetrain.'}</span>
        <button class="btn" onclick={refresh} disabled={loading}>Повторить</button>
      </div>
    {/if}

    <div class="card" aria-busy={loading}>
      {#if loading && !entries.length}
        <p class="panel-body text-mute"><span class="loading loading-sm"></span> Загружаем события…</p>
      {:else if !filtered.length && !failed}
        <p class="panel-body text-mute">{entries.length ? 'Нет событий по выбранным фильтрам.' : 'Журнал пока пуст. Проверьте или обновите источник.'}</p>
      {:else}
        <ol aria-label="События журнала" class="divide-y divide-line">
          {#each filtered as entry}
            <li class="panel-body min-w-0 journal-event">
              <div class="flex flex-wrap justify-between items-start gap-3">
                <div class="flex flex-wrap gap-2 items-center">
                  <span class="pill {entry.outcome === 'error' ? 'text-error' : entry.outcome === 'ok' ? 'text-ok' : 'text-mute'}">
                    {entry.outcome === 'error' ? 'Ошибка' : entry.outcome === 'ok' ? 'Успешно' : 'Неизвестно'}
                  </span>
                  {#if entry.category}<span class="pill">{categories[entry.category]}</span>{/if}
                  {#if entry.http_status}<span class="pill num">HTTP {entry.http_status}</span>{/if}
                </div>
                <time class="text-sm text-mute num" datetime={entry.time ?? undefined}>{localTime(entry.time)}</time>
              </div>
              <div class="mt-3 font-bold text-lg wrap-anywhere">{entry.message || (entry.outcome === 'ok' ? 'Источник обработан' : 'Подробности недоступны')}</div>
              <dl class="mt-3 grid grid-cols-[repeat(auto-fit,minmax(min(100%,140px),1fr))] gap-3">
                <div><dt>Операция</dt><dd>{operations[entry.operation] ?? 'Не определена'}</dd></div>
                <div><dt>Источник</dt><dd>{sources[entry.source]}</dd></div>
                <div><dt>Транспорт</dt><dd>{transports[entry.transport]}</dd></div>
                {#if entry.feed_id != null}<div><dt>Фид</dt><dd class="num">#{entry.feed_id}</dd></div>{/if}
              </dl>
              {#if entry.action}
                <div class="mt-3 rounded-md bg-well p-3 wrap-anywhere">
                  <p class="text-sm font-bold">Что делать</p>
                  <p class="mt-1">{entry.action}</p>
                </div>
              {/if}
              <button class="btn mt-3" onclick={() => copy(entry)}>Копировать запись</button>
            </li>
          {/each}
        </ol>
      {/if}
    </div>
  </div>
</section>

<style>
  dt { color: var(--muted); font-size: 0.875rem; }
  dd { font-weight: 700; overflow-wrap: anywhere; }
  .journal-event { overflow-wrap: anywhere; }
</style>

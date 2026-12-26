<script>
  import { send } from './api.js';

  let { status, onupdate } = $props();
  const modes = { direct: 'Напрямую', auto: 'Автовыбор', http: 'HTTP CONNECT', socks5: 'SOCKS5', tor: 'Tor', xray: 'Xray' };
  const choices = [['direct', 'Напрямую'], ['proxy', 'Прокси'], ['tor', 'Tor'], ['xray', 'Xray'], ['env', 'Из .env']];
  const result = $derived(status.result === 'ok' ? 'Ответ получен'
    : status.result === 'failed' ? 'Нет ответа через прокси' : status.result || 'Ещё нет данных');
  let selected = $state(null);
  const mode = $derived(selected ?? status.setting);
  let values = $state({ fixed: '', list: '', bridges: '', xray: '' });
  let remove = $state({ fixed: false, list: false, bridges: false, xray: false });
  let pending = $state(false);
  let error = $state('');
  let message = $state('');
  const keys = $derived(mode === 'proxy' ? ['fixed', 'list'] : mode === 'tor' ? ['bridges'] : mode === 'xray' && status.managed_xray ? ['xray'] : []);
  const changed = $derived(mode !== status.setting || keys.some((k) => values[k].trim() || remove[k]));

  function reset() {
    selected = null;
    values = { fixed: '', list: '', bridges: '', xray: '' };
    remove = { fixed: false, list: false, bridges: false, xray: false };
    error = message = '';
  }

  async function apply() {
    pending = true;
    error = message = '';
    try {
      const body = { mode };
      for (const key of keys) {
        if (remove[key]) body[key] = '';
        else if (values[key].trim()) body[key] = values[key].trim();
      }
      if (body.xray) {
        try { JSON.parse(body.xray); }
        catch { throw new Error('Проверьте JSON Xray. Уберите комментарии и лишние запятые.'); }
      }
      const saved = await send('PUT', '/proxy', body);
      onupdate(saved);
      reset();
      message = saved.setting === 'tor' ? 'Сохранено. Подключение Tor может занять несколько минут.' : 'Маршрут сохранён';
    } catch (e) {
      error = e.message;
    } finally {
      pending = false;
    }
  }
</script>

{#snippet entry(key, label, hint, placeholder, rows)}
  <div class="grid min-w-0 gap-1.5">
    <label class="font-bold" for="proxy-{key}">{label}</label>
    <textarea id="proxy-{key}" class="field py-2.5 font-mono text-sm" style:height="{rows * 1.4 + 1.5}rem"
      {rows} autocomplete="off" spellcheck="false" maxlength={key === 'xray' ? 262144 : 16000} disabled={remove[key]}
      placeholder={status['has_' + key] ? 'Сохранено. Вставьте новое значение для замены.' : placeholder}
      bind:value={values[key]} oninput={() => (error = message = '')}></textarea>
    <span class="text-mute text-sm">{hint}</span>
    {#if status['has_' + key]}
      <label class="flex gap-2 items-center py-1"><input type="checkbox" bind:checked={remove[key]} /> Удалить сохранённое значение</label>
    {/if}
  </div>
{/snippet}

<details class="border-t border-line text-sm">
  <summary class="cursor-pointer px-[22px] py-4 hover:bg-hover">
    <span class="font-semibold">Прокси для лент</span>
    <span class="badge ml-2">{modes[status.mode] || 'Неизвестно'}</span>
    {#if status.list_failed || status.result === 'failed'}<span class="text-star ml-2">Ошибка подключения</span>{/if}
  </summary>
  <fieldset disabled={pending} class="min-w-0 grid gap-4 border-t border-line px-[22px] py-5">
    {#if status.mode !== 'direct'}
      <div class="flex flex-wrap gap-x-6 gap-y-2">
        {#if status.mode === 'auto'}
          <span>Свои прокси: {status.fixed}</span>
          {#if status.list}<span>Из списка: {status.listed}</span>{/if}
        {/if}
        <span class="text-mute">Последний запрос: <strong class="text-ink">{result}</strong></span>
      </div>
      {#if status.list_failed}<p class="text-star">Список не обновился. {status.listed ? 'Используется предыдущая копия.' : 'Проверьте адрес списка.'}</p>{/if}
    {/if}
    <div class="presets flex-wrap max-w-xl" role="group" aria-label="Маршрут для лент">
      {#each choices as [id, name]}
        <button type="button" class="min-w-[92px] font-semibold" aria-pressed={mode === id}
          onclick={() => { selected = id; error = message = ''; }}>{name}</button>
      {/each}
    </div>
    {#if mode === 'proxy'}
      <div class="grid min-w-0 gap-4 grid-cols-[repeat(auto-fit,minmax(min(100%,300px),1fr))]">
        {@render entry('fixed', 'Свои прокси', 'HTTP CONNECT или SOCKS5, по одному на строку. При ошибке попробуем следующий.', 'http://proxy.example.org:8080\nsocks5://user:password@proxy.example.org:1080', 3)}
        {@render entry('list', 'Публичный список', 'HTTPS-адрес текстового списка. Обновляется напрямую каждую минуту, используется только для HTTPS.', 'https://example.org/proxies.txt', 3)}
      </div>
    {:else if mode === 'xray'}
      {#if status.managed_xray}
        {@render entry('xray', 'Конфигурация Xray (JSON)', 'Вставьте клиентский JSON с массивом outbounds. Вход SOCKS5 и параметры журнала задаются автоматически. После проверки Xray перезапустится.', '{"outbounds": [{"protocol": "wireguard", "settings": {…}}]}', 10)}
        {#if remove.xray}
          <p class="text-star">После удаления будет использован xray/config.json. Без этого файла маршрут Xray перестанет работать.</p>
        {:else if !status.has_xray}
          <p class="text-mute">Оставьте поле пустым, если на сервере уже есть xray/config.json.</p>
        {/if}
      {:else}
        <p>Используется внешний Xray. Конфигурация задаётся на сервере с SOCKS5-входом.</p>
      {/if}
    {:else if mode === 'tor'}
      {#if status.managed_tor}
        {@render entry('bridges', 'Мосты obfs4', 'По одному мосту на строку. Без сохранённых мостов Tor подключается к сети напрямую.', 'obfs4 IP:PORT FINGERPRINT cert=… iat-mode=0', 4)}
        <a class="underline justify-self-start" href="https://bridges.torproject.org/bridges?transport=obfs4" target="_blank" rel="noreferrer">Получить мосты у Tor Project ↗</a>
      {:else}
        <p>Используется внешний Tor. Мосты настраиваются в его torrc.</p>
      {/if}
    {:else if mode === 'env'}
      <p>Использовать FEED_PROXIES и FEED_PROXY_LIST из окружения сервера. Если они не заданы, подключение будет прямым.</p>
    {:else}
      <p>Загружать ленты и статьи без прокси.</p>
    {/if}
    <p class="text-mute leading-relaxed">
      {status.adapters ? 'RSSHub и RSS-Bridge используют этот маршрут, если в Compose для них не задан отдельный прокси.' : 'RSSHub и RSS-Bridge настраиваются отдельно.'}
      {#if keys.length} Сохранённые поля скрыты. Пустое поле оставляет прежнее значение.{/if}
    </p>
    <div class="flex flex-wrap gap-3 items-center">
      <button type="button" class="btn btn-primary" disabled={!changed} onclick={apply}>{pending ? 'Сохранение…' : 'Применить маршрут'}</button>
      {#if changed}<button type="button" class="btn" onclick={reset}>Отменить</button>{/if}
      {#if error}<span class="text-star" role="alert">{error}</span>{/if}
      {#if message}<span role="status">{message}</span>{/if}
    </div>
  </fieldset>
</details>

<script>
  import { onDestroy, tick, untrack } from 'svelte';
  import { api, send } from './api.js';
  import NumberControl from './NumberControl.svelte';
  import Icon from './Icon.svelte';
  import HubFields from './HubFields.svelte';
  import BridgeFields from './BridgeFields.svelte';
  import { fly } from 'svelte/transition';
  import { cubicOut } from 'svelte/easing';
  let { folders, defaultFolder, proxyStatus, pageHead, t, editing, onSaved, goSource, progressHeight } = $props();
  const modes = [
    [
      'auto',
      'Авто',
      'Вставьте адрес сайта или ленты. Проверим RSS, Atom, JSON Feed, разметку страницы и маршруты RSSHub.',
    ],
    ['feed', 'RSS / Atom', 'Прямая ссылка на RSS, Atom или JSON Feed.'],
    ['html', 'HTML', 'Укажите повторяющийся блок публикации. Остальные селекторы ищутся внутри него.'],
    [
      'json',
      'JSON API',
      'Укажите путь к массиву и поля внутри записи через точку. Для массива в корне оставьте путь пустым. Поддерживаются индексы, например authors.0.name.',
    ],
    ['hub', 'RSSHub', 'Выберите источник и замените параметры примера на свои или введите маршрут вручную.'],
    ['reddit', 'Reddit API', 'Независимый официальный API Reddit. Требует одобренного приложения и серверной настройки OAuth2. Выберите прямое подключение.'],
    ['bridge', 'RSS-Bridge', 'Выберите адаптер для сайта и заполните его параметры. Не указывайте пароли и токены.'],
  ];
  const selectors = [
    ['row', 'Блок публикации', 'article, .post'],
    ['headline', 'Заголовок', 'h2, .title'],
    ['link', 'Ссылка', 'a[href]'],
    ['attribute', 'Атрибут ссылки', 'href'],
    ['summary', 'Анонс', '.excerpt'],
    ['author', 'Автор', '.author'],
    ['date', 'Дата', 'time'],
  ];
  const jsonFields = [
    ['row', 'Путь к массиву', 'data.posts'],
    ['headline', 'Поле заголовка', 'title'],
    ['link', 'Поле ссылки', 'link.href'],
    ['summary', 'Поле текста', 'description'],
    ['author', 'Поле автора', 'authors.0.name'],
    ['date', 'Поле даты', 'published_at'],
  ];
  // Each editor is keyed by feed. Keep its draft independent of background refreshes.
  const initial = untrack(() => editing?.source ?? (editing ? { kind: 'hub', url: editing.route } : {}));
  const fields = (list) => Object.fromEntries(list.map(([key]) => [key, initial[key] ?? '']));
  let paths = $state(initial.kind === 'json' ? fields(jsonFields) : { headline: 'title', link: 'url' }),
    previewBody = $state(),
    expanded = $state(false),
    form = $state(),
    checkButton = $state();
  let mode = $state(initial.kind ?? 'auto'),
    address = $state(initial.kind === 'hub' ? '' : initial.url ?? ''),
    route = $state(initial.kind === 'hub' ? initial.url : ''),
    bridge = $state(initial.bridge ?? ''),
    params = $state({ ...initial.params }),
    css = $state(initial.kind === 'html' ? fields(selectors) : {});
  let originalFolder = $state(untrack(() => editing ? editing.folder ?? '' : defaultFolder));
  let folder = $state(untrack(() => originalFolder));
  export function renameFolder(remap) {
    originalFolder = remap(originalFolder);
    folder = remap(folder);
  }
  let moveError = $state('');
  async function move() {
    saving = true;
    moveError = '';
    try {
      await send('PATCH', '/feeds/' + editing.id, { folder: folder.trim() });
      onSaved(editing, editing.title || editing.route);
      goSource(editing.id);
    } catch (e) {
      moveError = e.message;
    } finally {
      saving = false;
    }
  }
  let name = $state(initial.name || untrack(() => editing?.title) || ''),
    include = $state(initial.include ?? ''),
    exclude = $state(initial.exclude ?? ''),
    limit = $state(initial.limit || 30),
    full = $state(initial.full ?? false),
    body = $state(initial.body ?? ''),
    remove = $state(initial.remove ?? ''),
    run = $state(true);
  let checking = $state(false),
    saving = $state(false),
    problem = $state(''),
    result = $state(null),
    checked = $state(''),
    saved = $state(null),
    radar = $state([]),
    radarError = $state(''),
    searching = $state(false);
  const kind = $derived(mode === 'auto' && address.trim().startsWith('/') ? 'hub' : mode);
  let proxy = $state(initial.proxy ?? '');
  const adapter = $derived(kind === 'hub' || kind === 'bridge');
  const servers = $derived(adapter ? [] : proxyStatus?.servers ?? []);
  const missing = $derived(proxy.startsWith('fixed:') && !servers.some((server) => server.id === proxy));
  const previewBlock = $derived(missing
    ? adapter ? 'Выберите другой маршрут. Отдельные серверы доступны только без адаптера.'
      : 'Выберите другой маршрут. Сохранённый прокси недоступен.'
    : mode === 'reddit' && proxy !== 'direct' ? 'Для Reddit API выберите прокси «Напрямую».'
    : mode === 'bridge' && !bridge ? 'Выберите адаптер RSS-Bridge.' : '');

  const url = $derived(
    mode === 'reddit'
      ? address.trim()
      : mode === 'bridge'
      ? ''
      : mode === 'hub'
        ? route.trim()
        : kind === 'hub' || address.includes('://')
          ? address.trim()
          : 'https://' + address.trim(),
  );
  const source = $derived({
    kind,
    proxy,
    url,
    name: name.trim(),
    limit,
    full,
    body: full ? body.trim() : '',
    remove: full || mode === 'html' || mode === 'auto' ? remove.trim() : '',
    include: include.trim(),
    exclude: exclude.trim(),
    ...(mode === 'html' ? css : mode === 'json' ? paths : {}),
    ...(mode === 'bridge' ? { bridge, params } : {}),
  });
  const key = $derived(JSON.stringify(source));
  const fresh = $derived(checked === key);
  const ready = $derived(fresh && result?.count > 0 && !previewBlock);
  let request = 0, controller;
  function invalidatePreview() {
    request++;
    controller?.abort();
    controller = null;
  }
  onDestroy(invalidatePreview);
  async function cancelCheck() {
    invalidatePreview();
    checked = '';
    checking = searching = expanded = false;
    result = null;
    radar = [];
    problem = radarError = '';
    await tick();
    checkButton?.focus({ preventScroll: true });
  }
  function select(value) {
    mode = value;
    if (value === 'reddit') {
      full = false;
      if (bridge === 'RedditBridge' && params.r) address = params.r;
    }
    checked = '';
    problem = '';
    result = null;
    radar = [];
    radarError = '';
    searching = false;
    invalidatePreview();
  }
  function validChoices(value) {
    return Array.isArray(value) && value.every(choice =>
      choice && typeof choice.route === 'string' && typeof choice.title === 'string');
  }
  function checkedPreview(data) {
    if (!data || !Number.isSafeInteger(data.count) || data.count < 0 ||
        (data.items != null && (!Array.isArray(data.items) || !data.items.every(item => item && typeof item === 'object'))) ||
        (data.count > 0 && !data.items?.length) || (data.items?.length ?? 0) > data.count ||
        (data.choices != null && !validChoices(data.choices))) {
      throw new Error('Сервер вернул некорректный предпросмотр. Повторите проверку.');
    }
    return { ...data, items: data.items ?? [] };
  }
  async function check() {
    if (checking || saving || previewBlock) return;
    invalidatePreview();
    const id = request;
    controller = new AbortController();
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(30000)]);
    expanded = true;
    checked = key;
    problem = '';
    result = null;
    checking = true;
    radar = [];
    radarError = '';
    searching = false;
    if (kind === 'auto') {
      searching = true;
      api('/resolve?url=' + encodeURIComponent(url), { signal })
        .then((data) => {
          if (request !== id) return;
          if (data != null && !validChoices(data)) throw new Error('Сервер вернул неожиданный каталог маршрутов.');
          radar = data ?? [];
        })
        .catch((e) => {
          if (request === id) radarError = 'Поиск RSSHub недоступен. ' + e.message;
        })
        .finally(() => {
          if (request === id) searching = false;
        });
    }
    try {
      const response = await send('POST', '/feeds/preview', source, { signal });
      if (id === request) result = checkedPreview(response);
    } catch (e) {
      if (id === request) problem = e.message;
    } finally {
      if (id === request) {
        checking = false;
        await tick();
        if (id === request && previewBody) previewBody.scrollTop = 0;
      }
    }
  }
  async function useChoice(value, isHub) {
    select(isHub ? 'hub' : 'feed');
    if (isHub) route = value;
    else address = value;
    await tick();
    // The chosen route uses a different set of native form constraints.
    if (!previewBlock) form?.requestSubmit();
  }
  async function save() {
    if (!ready || saving || !form?.reportValidity()) return;
    saving = true;
    problem = '';
    const title = name.trim() || result.title;
    try {
      const feed = editing;
      const payload = { source: { ...source, name: title }, folder: folder.trim(), run };
      const id = await send(feed ? 'PUT' : 'POST', feed ? '/feeds/' + feed.id : '/feeds', payload);
      saved = { title, run, id: feed?.id ?? id };
      onSaved(feed, title);
    } catch (e) {
      problem = e.message;
    } finally {
      saving = false;
    }
  }
  function reset() {
    select('auto');
    saved = null;
    proxy = '';
    address = route = bridge = name = include = exclude = body = remove = '';
    params = {};
    css = {};
    paths = { headline: 'title', link: 'url' };
    limit = 30;
    full = false;
    run = true;
  }
</script>

<div class="add-feed" in:fly|global={{ y: 10, duration: t(320), easing: cubicOut }}>
  <div class="page-header px-4 md:px-10 border-b border-line">
    {@render pageHead(editing ? 'Редактировать фид' : 'Добавить фид', '', editing ? 'Изменения затронут новые публикации. Сохранённые статьи и оценки останутся.' : 'Проверьте источник и выберите, какие публикации попадут в ленту.')}
    {#if editing && !saved}
      <button class="btn mt-3" disabled={saving} onclick={() => goSource(editing.id)}>Отмена</button>
    {/if}
  </div>
  {#if saved}
    <section class="card m-4 md:mx-10 md:my-6 p-6 gap-4" role="status">
      <h2 class="flex items-center gap-2 text-xl font-bold wrap-anywhere">
        <Icon name="check" />{editing ? 'Обновлён' : 'Добавлен'} фид «{saved.title}»
      </h2>
      <p>
        {saved.run
          ? 'Обновление поставлено в очередь. Статьи появятся после обработки.'
          : 'Статьи появятся после следующего запуска обработки.'}
      </p>
      <div class="flex gap-3 flex-wrap">
        <button class="btn btn-primary" onclick={() => goSource(saved.id)}>Открыть фид</button>
        {#if !editing}<button
          class="btn"
          onclick={reset}
        >
          Добавить ещё
        </button>{/if}
      </div>
    </section>
  {:else}
    <div class="layout px-4 md:px-10 py-6" style:--progress="{progressHeight}px">
      <form
        bind:this={form}
        onsubmit={(e) => {
          e.preventDefault();
          check();
        }}
      >
        <fieldset class="grid gap-5 min-w-0" disabled={checking || saving}>
          <section class="card">
            <h2 class="card-h"><Icon name="rss_feed" />Источник</h2>
            <div class="fields">
              <label>
                Папка<input class="field" list="feed-folders" placeholder="Без папки" maxlength="512" bind:value={folder} />
              </label>
              <datalist id="feed-folders">
                {#each folders as label}<option value={label}></option>{/each}
              </datalist>
              <p class="text-sm text-mute">Выберите папку или введите путь, например «Технологии/Разработка/Go». Пустое поле — без папки.</p>
              {#if editing && folder.trim() !== originalFolder}
                <button class="btn" type="button" onclick={move}>Изменить только папку</button>
                {#if moveError}<p role="alert" class="text-error">{moveError}</p>{/if}
              {/if}
              <div class="modes" role="group" aria-label="Способ добавления">
                {#each modes as [value, title]}
                  <button class="press-whole" type="button" aria-pressed={mode === value} onclick={() => select(value)}>
                    {title}
                  </button>
                {/each}
              </div>
              <p class="text-sm text-mute">{modes.find((m) => m[0] === mode)[2]}</p>
              {#if mode === 'bridge'}
                <BridgeFields bind:bridge bind:params />
              {:else if mode === 'reddit'}
                <label>Сабреддит<input class="field" required placeholder="r/LocalLLaMA" maxlength="24" bind:value={address} /></label>
                <p class="text-sm text-mute">OAuth на сервере; секреты в форме вводить не нужно. RSS-Bridge и Arctic Shift не используются.</p>
              {:else if mode === 'hub'}
                <HubFields bind:route />
                <label>
                  Маршрут RSSHub<input required class="field" placeholder="/hackernews/best" bind:value={route} />
                </label>
              {:else}
                <label>
                  Адрес {mode === 'feed' ? 'ленты' : 'сайта'}<input
                    class="field"
                    required
                    maxlength="2000"
                    inputmode="url"
                    placeholder="https://example.com/news"
                    bind:value={address}
                  />
                </label>
              {/if}
              <div class="grid gap-2 min-w-0">
                <label>Прокси источника
                  <select class="field" bind:value={proxy}>
                    <option value="">По общим настройкам</option>
                    <option value="direct">Напрямую</option>
                    <option value="tor">Tor</option>
                    <option value="xray">Xray</option>
                    <option value="proxy">Автовыбор из сохранённых прокси</option>
                    {#each servers as server}
                      <option value={server.id}>{server.label}</option>
                    {/each}
                    {#if missing}<option value={proxy} disabled>Сервер недоступен</option>{/if}
                  </select>
                </label>
                <p class="text-sm text-mute" aria-live="polite">
                  {#if previewBlock}{previewBlock}
                  {:else if !proxy}Используются общие настройки подключения, в том числе при их изменении.
                  {:else if proxy === 'xray'}Используется SOCKS5-вход Xray. WireGuard настраивается на сервере в Xray.
                  {:else if proxy === 'tor'}Используются общие мосты Tor. Первый запуск может занять несколько минут.
                  {:else if proxy === 'direct'}Запросы к сайту пойдут без прокси, даже если в настройках включён Tor.
                  {:else if proxy === 'proxy'}Серверы и список задаются в настройках «Прокси для лент».
                  {:else}Номер соответствует порядку серверов в настройках. Без переключения на другие прокси.{/if}
                </p>
                {#if adapter && (proxy === 'direct' || proxy === 'tor')}
                  <p class="text-sm text-mute">Для этого маршрута запустите профиль Docker Compose <code>feed-{proxy}</code>.</p>
                {/if}
              </div>
              {#if mode === 'html'}
                <div class="selectors">
                  {#each selectors as [field, title, example]}
                    <label>
                      {title}{field === 'row' ? ' *' : ''}<input
                        class="field"
                        placeholder={example}
                        required={field === 'row'}
                        bind:value={css[field]}
                      />
                    </label>
                  {/each}
                </div>
              {/if}
              {#if mode === 'json'}
                <div class="selectors">
                  {#each jsonFields as [field, title, example]}
                    {@const required = field === 'headline' || field === 'link'}
                    <label>
                      {title}{required ? ' *' : ''}<input
                        class="field"
                        placeholder={example}
                        {required}
                        bind:value={paths[field]}
                      />
                    </label>
                  {/each}
                </div>
              {/if}
              <label>
                Название фида<input class="field" placeholder="Из источника" maxlength="200" bind:value={name} />
              </label>
              <button class="btn btn-primary" bind:this={checkButton} disabled={!!previewBlock}>
                <Icon name="search" />{checking
                  ? 'Проверяем…'
                  : fresh && result
                    ? 'Проверить снова'
                    : 'Проверить источник'}
              </button>
            </div>
          </section>
          <section class="card">
            <h2 class="card-h"><Icon name="tune" />Публикации</h2>
            <NumberControl
              name="feed_limit"
              title="Лимит за обновление"
              hint="От 1 до 200 публикаций после фильтрации"
              min={1}
              max={200}
              step={1}
              bind:value={limit}
              disabled={checking || saving}
            />
            <div class="fields border-t border-line">
              <label>Включать слова<input class="field" bind:value={include} placeholder="Дизайн, интерфейсы" /></label>
              <label>
                Исключать слова<input class="field" bind:value={exclude} placeholder="Реклама, партнёрский материал" />
              </label>
              <p class="text-sm text-mute">
                Разделяйте фразы запятыми. Ищем любое совпадение в заголовке и анонсе без учёта регистра. Исключения
                важнее.
              </p>
              <label class="switch-line">
                Загружать полный текст<input type="checkbox" class="toggle" bind:checked={full} disabled={mode === 'reddit'} />
              </label>
              {#if full}
                <label>
                  CSS-селектор текста статьи<input
                    class="field"
                    placeholder="Автоматически · article, main"
                    bind:value={body}
                  />
                </label>
                <p class="text-sm text-mute">
                  Если в ленте есть поле full-text, используем его. Заданный CSS-селектор всегда загружает страницу статьи.
                </p>
              {/if}
              {#if mode === 'html' || full || mode === 'auto'}
                <label>
                  Убирать элементы по CSS<input
                    class="field"
                    placeholder=".ad, .promo, .comments"
                    bind:value={remove}
                  />
                </label>
              {/if}
              <button class="btn" disabled={!!previewBlock}>Обновить предпросмотр</button>
            </div>
          </section>
        </fieldset>
      </form>
      <aside class="preview card" class:expanded aria-label="Предпросмотр фида">
        <h2 class="card-h preview-title">
          <Icon name="menu_book" />Предпросмотр
          {#if fresh && result}<span class="pill ml-auto">{result.count}</span>{/if}
        </h2>
        <button class="preview-toggle card-h" type="button" aria-expanded={expanded} aria-controls="preview-content"
          onclick={() => (expanded = !expanded)}>
          <Icon name="menu_book" />Предпросмотр
          {#if fresh && result}<span class="pill">{result.count}</span>{/if}
          <span class="ml-auto"><Icon name={expanded ? 'arrow_downward' : 'arrow_upward'} size={18} /></span>
        </button>
        <div id="preview-content">
          <div class="preview-body" bind:this={previewBody} aria-live="polite">
            {#if fresh && (searching || radar.length || radarError || result?.choices?.length)}
              <section class="border-b border-line">
                <h3 class="card-h"><Icon name="hub" />Найденные источники</h3>
                {#if searching}<p class="panel-inset py-3 text-mute" role="status">Ищем маршруты RSSHub…</p>{/if}
                {#if radarError}
                  <p class="panel-inset py-3 text-mute wrap-anywhere">{radarError} <a class="underline" href="#journal" target="_blank" rel="noopener noreferrer">Журнал источников</a></p>
                {/if}
                <div>
                  {#each [...(result?.choices ?? []), ...radar] as choice}
                    {@const hub = choice.route.startsWith('/')}
                    <button disabled={checking || saving} class="choice" onclick={() => useChoice(choice.route, hub)}>
                      <span class="press-content">
                        <strong>{hub ? 'RSSHub · ' : ''}{choice.title}</strong><small class="text-mute">
                          {choice.route}
                        </small>
                      </span>
                    </button>
                  {/each}
                </div>
              </section>
            {/if}
            {#if checking}
              <div class="fields">
                <progress class="progress w-full" aria-label="Проверка источника"></progress>Получаем публикации…
                <button type="button" class="btn" onclick={cancelCheck}>Отменить проверку</button>
              </div>
            {:else if !fresh}
              <div class="fields text-mute">
                <p>
                  {checked
                    ? 'Параметры изменились. Обновите предпросмотр перед сохранением.'
                    : 'Здесь появятся первые пять публикаций. Проверка не сохраняет изменения.'}
                </p>
                {#if checked}<button class="btn" disabled={!!previewBlock} onclick={() => form.requestSubmit()}>Проверить изменения</button>{/if}
              </div>
            {:else}
              {#if problem}
                <div class="panel-body border-b border-line">
                  <p role="alert" class="text-error font-bold wrap-anywhere">{problem}</p>
                  {#if !result}<button type="button" class="btn mt-3" disabled={!!previewBlock} onclick={() => form.requestSubmit()}>Повторить проверку</button>{/if}
                  <a class="btn mt-3" href="#journal" target="_blank" rel="noopener noreferrer">Открыть журнал источников <Icon name="open_in_new" size={16} /></a>
                  <p class="mt-2 text-sm text-mute">Журнал откроется в новой вкладке, параметры фида останутся здесь.</p>
                </div>
              {/if}
              {#if result?.warning}<p class="panel-body text-mute wrap-anywhere">{result.warning}</p>{/if}
              {#if result?.count}
                <div class="panel-body border-b border-line">
                  <strong class="text-lg wrap-anywhere">{result.title}</strong>
                  <p class="text-sm text-mute">Показано {result.items.length} из {result.count}</p>
                </div>
                <ol>
                  {#each result.items as item}
                    <li class="panel-inset py-4 border-b border-line wrap-anywhere">
                      {#if item.url}<a
                          class="font-bold hover:underline"
                          href={item.url}
                          target="_blank"
                          rel="noopener noreferrer"
                        >
                          {item.title}
                          <Icon name="open_in_new" size={15} class="inline" />
                        </a>
                      {:else}<strong>{item.title}</strong>{/if}
                      <p class="text-sm text-mute">
                        {item.authors?.[0]?.name ?? ''}
                        {item.date_published ? new Date(item.date_published).toLocaleDateString('ru') : ''}
                      </p>
                      {#if item.content_text !== item.title}<p class="mt-1 text-sm line-clamp-3">
                          {item.content_text}
                        </p>{/if}
                    </li>
                  {/each}
                </ol>
              {:else if result}<p class="panel-body">Выберите одну из найденных лент для проверки.</p>{/if}
            {/if}
          </div>
          <div class="fields actions border-t border-line">
            <label class="switch-line">
              Запустить обработку сразу<input class="toggle" type="checkbox" disabled={saving} bind:checked={run} />
            </label>
            <button class="btn btn-primary" disabled={!ready || saving || checking} onclick={save}>
              {#if editing}
                <Icon name="check" />{saving ? 'Сохраняем…' : 'Сохранить изменения'}
              {:else}
                <Icon name="add" />{saving ? 'Добавляем…' : 'Добавить в ленту'}
              {/if}
            </button>
          </div>
        </div>
      </aside>
    </div>
  {/if}
</div>

<style>
  .add-feed {
    container-type: inline-size;
  }
  .layout {
    display: grid;
    grid-template-columns: minmax(0, 1.15fr) minmax(0, 1fr);
    gap: var(--panel-gap);
    align-items: start;
  }
  .preview {
    position: sticky;
    top: calc(var(--progress) + 16px);
    max-height: calc(100dvh - var(--progress) - 32px);
    z-index: 5;
  }
  #preview-content {
    display: flex;
    flex-direction: column;
    min-height: 0;
  }
  .preview-title, .actions, .preview-toggle { flex: none; }
  .preview-body {
    overflow-y: auto;
    scrollbar-gutter: stable;
    overflow-wrap: anywhere;
  }
  .card-h {
    display: flex;
    align-items: center;
    gap: var(--s2);
  }
  .fields {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: var(--s4);
    padding: var(--panel-pad);
  }
  .modes {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 1px;
    border: 1px solid var(--rule);
    background: var(--rule);
    border-radius: 10px;
  }
  .modes button {
    border-radius: 7px;
    min-height: 44px;
    padding: var(--s2) var(--s1);
    background: var(--color-base-100);
    color: var(--color-base-content);
    font-weight: 500;
    font-size: var(--ui-body);
    line-height: var(--ui-control-line);
  }
  .modes button:last-child:nth-child(3n + 1) { grid-column: 1 / -1; }
  .modes button:last-child:nth-child(3n + 2) { grid-column: span 2; }
  .modes button:hover,
  .choice:hover {
    background: var(--color-base-300);
  }
  .modes button[aria-pressed='true'] {
    background: var(--color-base-content);
    color: var(--color-base-100);
    font-weight: 600;
  }
  .modes button[aria-pressed='true']:focus-visible { outline-color: var(--color-base-100); }
  .choice {
    display: flex;
    flex-direction: column;
    width: 100%;
    text-align: left;
    overflow-wrap: anywhere;
    padding: var(--s3) var(--panel-pad);
    border-bottom: 1px solid var(--rule);
  }
  label {
    display: grid;
    gap: var(--s2);
    font-weight: 500;
    min-width: 0;
  }
  select.field, input.field {
    background-color: var(--color-base-200);
    border-color: transparent;
    font-weight: 400;
  }
  select.field:hover, input.field:hover {
    border-color: var(--rule);
  }
  .switch-line {
    display: flex;
    align-items: center;
    justify-content: space-between;
    min-height: var(--control-size);
    cursor: pointer;
  }
  .selectors {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(min(100%, 180px), 1fr));
    gap: 12px;
  }
  @container (width < 365px) {
    .modes {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }
    .modes button:last-child:nth-child(n) { grid-column: auto; }
    .modes button:last-child:nth-child(2n + 1) { grid-column: 1 / -1; }
  }
  .preview-toggle { display: none; }
  @container (width < 870px) {
    .layout { grid-template-columns: minmax(0, 1fr); }
    .preview {
      top: auto;
      bottom: 8px;
      max-height: min(65dvh, calc(100dvh - var(--progress) - 76px));
      box-shadow: 0 4px 24px #0002;
    }
    .preview-title, .preview:not(.expanded) #preview-content { display: none; }
    .preview-toggle { display: flex; width: 100%; padding: var(--s3) var(--panel-pad); }
    .preview:not(.expanded) .preview-toggle { border: 0; }
    .actions { padding: var(--s3) var(--panel-pad); gap: 8px; }
    form :global(:is(input, button, select, textarea)) { scroll-margin-bottom: 76px; }
  }
  @media (max-height: 500px) {
    #preview-content { overflow-y: auto; }
    .preview-body { overflow: visible; }
  }
</style>

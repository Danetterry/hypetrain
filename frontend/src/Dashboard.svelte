<script>
  import { fly, fade, scale } from 'svelte/transition';
  import { flip } from 'svelte/animate';
  import { cubicOut, backOut } from 'svelte/easing';
  import Icon from './Icon.svelte';
  import { api } from './api.js';
  import { fmt, date, plural, feedName, desc } from './format.js';
  import Quality from './Quality.svelte';
  import Publications from './Publications.svelte';

  let {
    stats,
    feeds,
    articles,
    cfg,
    health,
    services,
    failures,
    openFrom,
    goSource,
    mapRevision,
    pageHead,
    starRow,
    dotStatus,
    t,
    loading,
    trigger,
    pending,
    onError,
  } = $props();
  let points = $state([]);
  let controls = $state();
  let editing = $state(false);
  const maxNN = $derived(Math.max(0, ...articles.map((a) => a.nn_dist ?? 0)));

  // modular dashboard, Inoreader-style: widgets can be added, removed, moved and resized; the layout lives in this browser
  const widgets = {
    kpi: 'Сводка',
    quality: 'Качество рекомендаций',
    map: 'Карта эмбеддингов и распределение рейтинга',
    top: 'Лучшее сейчас',
    unrated: 'Ждут вашей оценки',
    daily: 'Публикации по дням',
    outliers: 'Выбросы',
    runs: 'Запуски пайплайна',
    feeds: 'Фиды',
    services: 'Сервисы',
  };
  const defaults = [
    ['kpi', 12],
    ['daily', 8],
    ['services', 4],
    ['quality', 12],
    ['map', 12],
    ['top', 6],
    ['unrated', 6],
    ['outliers', 6],
    ['runs', 6],
  ].map(([id, w]) => ({ id, w }));
  const KEY = 'hypetrain.dashboard.v3';
  // Below 1100px all widgets stack without changing the saved desktop widths.
  const span = {
    4: 'lg:col-span-4',
    6: 'lg:col-span-6',
    8: 'md:col-span-2 lg:col-span-8',
    12: 'md:col-span-2 lg:col-span-12',
  };
  const widths = { 4: '⅓', 6: '½', 8: '⅔', 12: '1' };
  const wider = { 4: 6, 6: 8, 8: 12, 12: 4 };
  let layout = $state(defaults.map((x) => ({ ...x })));
  try {
    const stored = localStorage.getItem(KEY);
    const s = JSON.parse(stored ?? localStorage.getItem('hypetrain.dashboard.v2'));
    if (!stored && Array.isArray(s)) s.splice(1, 0, { id: 'quality', w: 12 });
    if (Array.isArray(s))
      layout = s.filter(
        (x, i) =>
          x && Object.hasOwn(widgets, x.id) && Object.hasOwn(span, x.w) && s.findIndex((w) => w?.id === x.id) === i,
      );
  } catch {}
  $effect(() => {
    try {
      localStorage.setItem(KEY, JSON.stringify(layout));
    } catch {
      onError('Не удалось сохранить расположение виджетов');
    }
  });
  const hidden = $derived(Object.keys(widgets).filter((id) => !layout.some((x) => x.id === id)));
  let adding = $state(false);
  let dragged = $state(null);
  const move = (i, d) => {
    const j = i + d;
    if (j < 0 || j >= layout.length) return;
    [layout[i], layout[j]] = [layout[j], layout[i]];
  };
  const drop = (i) => {
    const from = layout.findIndex((x) => x.id === dragged);
    if (from < 0 || from === i) return;
    const [w] = layout.splice(from, 1);
    layout.splice(i, 0, w);
    dragged = null;
  };

  // the map is a PCA over every vector, so it reloads only when vectors or ratings change
  let pointIndex = $state(0);
  function navigateMap(event, index) {
    const delta = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }[event.key];
    if (!delta) return;
    event.preventDefault();
    pointIndex = (index + delta + points.length) % points.length;
    event.currentTarget.parentElement.children[pointIndex]?.focus();
  }
  let retry = $state(0);
  let mapStatus = $state('');
  const mapKey = $derived(
    stats ? `${stats.embedded}/${stats.rated}/${stats.runs?.[0]?.finished_at}/${mapRevision}/${retry}` : '',
  );
  $effect(() => {
    if (!mapKey || !layout.some((x) => x.id === 'map')) return;
    let active = true;
    mapStatus = 'Загрузка карты…';
    api('/map')
      .then((data) => {
        if (!active) return;
        points = data ?? [];
        pointIndex = 0;
        mapStatus = '';
      })
      .catch((e) => {
        if (active) mapStatus = 'Карта недоступна — ' + e.message;
      });
    return () => {
      active = false;
    };
  });
  const shades = [35, 48, 61, 74, 87, 100].map(
    (level) => `color-mix(in srgb, var(--color-base-content) ${level}%, var(--color-base-100))`,
  );
  const tint = (s) => (s == null ? 'var(--off)' : shades[Math.min(5, Math.max(0, Math.floor(((s - 1) / 4) * 6)))]);
  // a sparkline over a 260×48 box
  const spark = (v) =>
    v.map((n, i) => `${(i / Math.max(1, v.length - 1)) * 260},${45 - (n / Math.max(1, ...v)) * 40}`).join(' ');
  const total = (v) => v.reduce((s, n) => s + n, 0);

  const top = (filter, key, n = 5) => articles.filter(filter).sort(desc(key)).slice(0, n);
</script>

<svelte:window
  onkeydown={(e) => {
    if (e.key === 'Escape') adding = false;
  }}
  onclick={(e) => {
    if (!controls?.contains(e.target)) adding = false;
  }}
/>

<!-- a score out of 5 as stars, filled to the exact fraction -->
{#snippet stars(s, cls = 'size-3.5')}
  <span class="relative flex flex-none text-off" role="img" aria-label={s == null ? 'нет оценки' : `${fmt(s, 1)} из 5`}>
    {@render starRow(cls)}
    <span
      class="absolute inset-y-0 left-0 flex overflow-hidden text-star"
      style="width:{s == null ? 0 : (s / 5) * 100}%"
    >
      {@render starRow(cls)}
    </span>
  </span>
{/snippet}

{#snippet bar(frac, cls = '')}
  <span class="track {cls}">
    <span class="grow-x" style="width:{Math.max(0, Math.min(1, frac || 0)) * 100}%"></span>
  </span>
{/snippet}

{#snippet close(size = 16)}
  <Icon name="close" {size} />
{/snippet}

{#snippet rows(items, value)}
  <div class="px-[22px] pt-1.5 pb-2.5">
    {#each items as a (a.id)}
      <button
        onclick={() => openFrom(a.id)}
        class="-mx-[22px] px-[22px] w-[calc(100%+44px)] flex items-center gap-4 min-h-[52px] border-b border-rule last:border-0 text-left font-medium cursor-pointer hover:bg-hover"
      >
        <span class="press-content">
          <span class="flex-1 min-w-0 truncate">{a.title}</span>
          {@render value(a)}
        </span>
      </button>
    {:else}
      <p class="py-4 text-mute">Пока пусто.</p>
    {/each}
  </div>
{/snippet}

<div in:fly={{ y: 10, duration: t(320), easing: cubicOut }}>
  <div class="flex flex-wrap items-center justify-between gap-4 px-4 md:px-10 pt-7 pb-6 border-b border-line">
    {@render pageHead(
      'Дашборд',
      `${feeds.length} ${plural(feeds.length, ['фид', 'фида', 'фидов'])}`,
      'Сводка включает датасет. В подборках до 300 статей из ленты.',
    )}
    <div class="flex flex-wrap gap-2 relative" bind:this={controls}>
      <button
        class="btn"
        aria-pressed={editing}
        onclick={() => {
          editing = !editing;
          adding = false;
        }}
      >
        <Icon name="tune" size={16} />{editing ? 'Готово' : 'Настроить'}
      </button>
      {#if editing}
        <button
          class="btn btn-square"
          onclick={() => (layout = defaults.map((x) => ({ ...x })))}
          aria-label="Сбросить виджеты"
          title="Сбросить виджеты"
        >
          <Icon name="restart_alt" size={16} />
        </button>{/if}
      <button
        class="btn btn-primary px-4"
        onclick={() => (adding = !adding)}
        aria-expanded={adding}
        disabled={!hidden.length}
      >
        <Icon name="add" size={18} class="transition-transform duration-200 {adding ? 'rotate-45' : ''}" />
        Добавить виджет
      </button>
      {#if adding && hidden.length}
        <div
          transition:fly={{ y: -6, duration: t(220), easing: cubicOut }}
          class="absolute right-0 top-full z-30 w-64 max-w-full p-1.5 rounded-xl bg-control border border-edge shadow-[0_12px_28px_rgba(0,0,0,.6)] grid"
        >
          <!-- taste-skill-ignore: a floating menu -->
          {#each hidden as id}
            <button
              class="navi min-h-10"
              onclick={() => {
                layout.push({ id, w: 6 });
                adding = false;
              }}
            >
              <span class="press-content"> {widgets[id]} </span>
            </button>
          {/each}
        </div>
      {/if}
    </div>
  </div>

  <div class="flex items-center gap-3 flex-wrap px-4 md:px-10 pt-5">
    <button
      class="btn"
      disabled={stats?.running || stats?.progress?.pulling || pending['Запуск']}
      onclick={() => trigger('/run')}
    >
      {#if stats?.running || pending['Запуск']}<span class="loading loading-sm"></span>Обработка…
      {:else}<Icon name="play_arrow_fill" size={15} />Запустить{/if}
    </button>
    {#if stats?.runs?.[0]?.finished_at}
      {@const last = stats.runs[0]}
      <span class="text-sm">
        {last.error ? 'Ошибка' : 'Завершено'} · {date(last.finished_at)} · +{last.fetched} статей · {last.embedded} новых
        векторов · {last.scored} прогнозов
      </span>
    {/if}
    <span class="text-mute text-sm" role="status">
      {#if stats?.next_run}Следующий запуск {date(stats.next_run)}
      {:else if loading}Обновление…{:else if stats}Расписание не задано{:else}Нет связи с сервером{/if}
    </span>
  </div>
  <div class="dashboard grid md:grid-cols-2 lg:grid-cols-12 gap-4 px-4 md:px-10 pt-5 pb-12">
    {#each layout as wd, i (wd.id)}
      <section
        animate:flip={{ duration: t(420), easing: cubicOut }}
        in:scale={{ start: 0.92, duration: t(380), easing: backOut }}
        out:fade={{ duration: t(160) }}
        class="card {span[wd.w]} transition-opacity {dragged === wd.id ? 'opacity-40' : ''}"
        ondragover={(e) => e.preventDefault()}
        ondrop={() => drop(i)}
        aria-label={widgets[wd.id]}
      >
        <!-- svelte-ignore a11y_no_static_element_interactions (drag is a mouse shortcut; the ← → buttons move it from the keyboard) -->
        <header
          class="group card-h py-1.5 min-h-[52px] flex items-center gap-2.5 flex-wrap"
          draggable={editing}
          ondragstart={() => (dragged = wd.id)}
          ondragend={() => (dragged = null)}
        >
          <h2 class="m-0 text-[17px] font-semibold">{widgets[wd.id]}</h2>
          {#if wd.id === 'unrated'}<span class="pill pill-sm text-ink num">
              {articles.filter((a) => a.user_rating == null).length}
            </span>{/if}
          {#if editing}<span class="ml-auto flex">
              <button class="icon-btn size-9" disabled={!i} onclick={() => move(i, -1)} aria-label="Сдвинуть раньше">
                <Icon name="arrow_back" />
              </button>
              <button
                class="icon-btn size-9"
                disabled={i === layout.length - 1}
                onclick={() => move(i, 1)}
                aria-label="Сдвинуть позже"
              >
                <Icon name="arrow_forward" />
              </button>
              <button
                class="icon-btn hidden min-[1100px]:grid size-9 w-auto px-2 text-sm num"
                onclick={() => (wd.w = wider[wd.w])}
                aria-label="Ширина: {widths[wd.w]}"
              >
                {widths[wd.w]}
              </button>
              <button class="icon-btn size-9" onclick={() => layout.splice(i, 1)} aria-label="Убрать виджет">
                {@render close()}
              </button>
            </span>{/if}
        </header>

        {#if wd.id === 'kpi'}
          {@const daily = stats?.daily?.map((d) => d.n) ?? []}
          <div class="kpi-grid grid">
            <div class="cell min-h-[150px] flex flex-col">
              <div class="px-[22px] pt-[18px] flex flex-col gap-1.5">
                <span class="text-mute text-sm">Статей из фидов</span><span class="text-[30px] font-semibold num">
                  {stats?.articles ?? '—'}
                </span>
              </div>
              <svg
                viewBox="0 0 260 48"
                preserveAspectRatio="none"
                class="block w-full h-12 mt-auto"
                aria-label="Публикации за 14 дней"
              >
                <polygon points="0,48 {spark(daily)} 260,48" fill="currentColor" fill-opacity="0.16" /><polyline
                  points={spark(daily)}
                  fill="none"
                  stroke="currentColor"
                  stroke-width="1.5"
                  vector-effect="non-scaling-stroke"
                />
              </svg>
            </div>
            <div class="cell min-h-[150px] flex flex-col">
              <div class="px-[22px] pt-[18px] flex flex-col gap-1.5">
                <span class="text-mute text-sm">С эмбеддингом</span><span class="text-[30px] font-semibold num">
                  {stats?.embedded ?? '—'}
                </span>
              </div>
              <span class="mt-auto px-[22px] pb-4 text-mute text-[13px] truncate">{cfg?.embed_model ?? ''}</span>
            </div>
            <div class="cell min-h-[150px] flex flex-col">
              <div class="px-[22px] pt-[18px] flex flex-col gap-1.5">
                <span class="text-mute text-sm">Оценено</span><span class="flex flex-wrap items-baseline gap-1.5">
                  <span class="text-[30px] font-semibold num">{stats?.rated ?? '—'}</span><span
                    class="text-mute text-sm num"
                  >
                    с датасетом
                  </span>
                </span>
              </div>
              <span class="mt-auto mx-[22px] mb-[22px]">
                {@render bar(stats?.embedded ? stats.rated / Math.max(stats.rated, stats.embedded) : 0)}
              </span>
            </div>
            <div class="cell min-h-[150px] flex flex-col">
              <div class="px-[22px] pt-[18px] flex flex-col gap-1.5">
                <span class="text-mute text-sm">Выбросов</span><span
                  class="text-[30px] font-semibold num {stats?.outliers ? 'text-star' : ''}"
                >
                  {stats?.outliers ?? '—'}
                </span>
              </div>
              <div class="mt-auto pb-4 flex items-center">
                <span class="flex-1 h-px bg-track"></span>
                <span class="pill font-normal text-mute num">
                  {stats?.outliers ? `порог ${cfg?.outlier_sigma ?? '—'}σ` : 'Не найдено'}
                </span>
                <span class="flex-1 h-px bg-track"></span>
              </div>
            </div>
            <div class="cell min-h-[150px] flex flex-col">
              <div class="px-[22px] pt-[18px] flex flex-col gap-1.5">
                <span class="text-mute text-sm">Средний рейтинг</span><span
                  class="flex flex-wrap items-baseline gap-1.5"
                >
                  <span class="text-[30px] font-semibold num">{fmt(stats?.avg_score)}</span>{@render stars(
                    stats?.avg_score,
                  )}
                </span>
              </div>
              <svg
                viewBox="0 0 260 48"
                preserveAspectRatio="none"
                class="block w-full h-12 mt-auto"
                aria-label="Распределение рейтинга от 1 до 5"
              >
                <polygon
                  points="0,48 {spark(stats?.hist ?? [])} 260,48"
                  fill="currentColor"
                  fill-opacity="0.16"
                /><polyline
                  points={spark(stats?.hist ?? [])}
                  fill="none"
                  stroke="currentColor"
                  stroke-width="1.5"
                  vector-effect="non-scaling-stroke"
                />
              </svg>
            </div>
          </div>
        {:else if wd.id === 'quality'}<Quality {stats} {cfg} />
        {:else if wd.id === 'map'}
          {@const hist = stats?.hist ?? []}
          <div class="flex flex-wrap">
            <div class="flex-[3_1_420px] min-w-0 flex flex-col bg-well">
              <div
                aria-label="Карта эмбеддингов: {points.length} {plural(points.length, [
                  'пост',
                  'поста',
                  'постов',
                ])}, чем контрастнее точка, тем выше рейтинг"
                class="map-grid relative flex-1 min-h-[330px]"
              >
                {#if failures['Статистика'] && !stats}
                  <p class="p-4 text-mute">Нет данных о статьях</p>
                {:else if mapStatus}
                  <p role="status" class="absolute inset-0 grid place-content-center p-4 wrap-anywhere">
                    {mapStatus}
                    {#if mapStatus.startsWith('Карта')}<button class="btn" onclick={() => retry++}>
                        Повторить
                      </button>{/if}
                  </p>
                {:else}
                  {#each points as p, k (p.id)}
                    <button
                      class="dot"
                      tabindex={k === pointIndex ? 0 : -1}
                      onkeydown={(e) => navigateMap(e, k)}
                      aria-label={p.title}
                      title="{p.title} · {fmt(p.score, 1)}"
                      onclick={() => openFrom(p.id)}
                      style="left:{4 + p.x * 92}%;top:{8 + p.y * 84}%;width:{8 +
                        Math.round((p.score ?? 1) * 1.5)}px;height:{8 +
                        Math.round((p.score ?? 1) * 1.5)}px;background:{tint(p.score)};animation-delay:{Math.min(
                        k * 6,
                        600,
                      )}ms"
                    ></button>
                  {:else}
                    <p class="absolute inset-0 grid place-items-center text-mute">
                      Векторов пока нет — запустите пайплайн.
                    </p>
                  {/each}{/if}
              </div>
              <div
                class="flex flex-wrap items-center gap-2.5 px-[22px] py-3 border-t border-rule text-mute text-[13px]"
              >
                <span>Рейтинг ниже</span>
                <span class="flex gap-1" aria-hidden="true">
                  {#each shades as c}<span class="w-[18px] h-2 rounded-sm" style="background:{c}"></span>{/each}
                </span>
                <span>выше</span>
                <span class="flex-1 text-right num">
                  {points.length}
                  {plural(points.length, ['пост', 'поста', 'постов'])} · 2D-проекция
                </span>
              </div>
            </div>
            <div
              class="flex-[2_1_300px] min-w-0 px-[22px] py-3 lg:border-l border-line flex flex-col"
              aria-label="Распределение рейтинга"
            >
              {#each hist.map((n, k) => [(1 + k * 0.5).toFixed(1), n]) as [label, n] (label)}
                <div class="flex items-center gap-4 min-h-10" animate:flip={{ duration: t(380), easing: cubicOut }}>
                  <span class="flex-1 font-semibold num">{label}–{(+label + 0.5).toFixed(1)}</span>
                  {@render bar(n / Math.max(1, total(hist)), 'w-[150px] max-w-[45%]')}
                  <span class="w-7 text-right num">{n}</span>
                </div>
              {:else}
                <p class="py-3 text-mute">{failures['Статистика'] ? 'Статистика недоступна' : 'Загрузка…'}</p>
              {/each}
            </div>
          </div>
        {:else if wd.id === 'top'}
          {#snippet final(a)}{@render stars(a.final_score, 'size-3')}<span class="w-7 text-right font-semibold num">
              {fmt(a.final_score, 1)}
            </span>{/snippet}
          {@render rows(
            top((a) => a.final_score != null, 'final_score'),
            final,
          )}
        {:else if wd.id === 'unrated'}
          {#snippet knn(a)}{@render bar(a.knn_score / 5, 'w-[110px] max-w-[25%] flex-none')}<span
              class="w-[76px] text-right num"
            >
              <span class="text-mute">KNN</span>
              {fmt(a.knn_score)}
            </span>{/snippet}
          {@render rows(
            top((a) => a.user_rating == null, 'knn_score'),
            knn,
          )}
        {:else if wd.id === 'outliers'}
          {#snippet dist(a)}{@render bar(maxNN ? a.nn_dist / maxNN : 0, 'w-[110px] max-w-[25%] flex-none')}<span
              class="w-[76px] text-right num"
            >
              <span class="text-mute">NN</span>
              {fmt(a.nn_dist, 3)}
            </span>{/snippet}
          {@render rows(
            top((a) => a.is_outlier, 'nn_dist'),
            dist,
          )}
        {:else if wd.id === 'daily'}
          <Publications daily={stats?.daily} />
        {:else if wd.id === 'runs'}
          <div class="px-[22px] pt-1.5 pb-2.5">
            {#each (stats?.runs ?? []).slice(0, 6) as r (r.id)}
              <div class="flex items-center gap-3 min-h-[52px] border-b border-rule last:border-0" title={r.error}>
                {#if !r.finished_at}<span class="size-2 flex-none rounded-full bg-star animate-pulse"
                  ></span>{:else}{@render dotStatus(r.error, false)}{/if}
                <span class="num font-medium">
                  {date(r.started_at)} · {r.error
                    ? 'Ошибка'
                    : r.finished_at
                      ? 'Готово'
                      : stats?.running
                        ? 'В работе'
                        : 'Прервано'}
                </span>
                <span class="ml-auto num text-mute text-sm truncate">
                  +{r.fetched} · {r.embedded} эмб. · {r.scored} оц.
                </span>
              </div>
              {#if r.error}<p class="text-error wrap-anywhere py-2">{r.error}</p>{/if}
            {:else}
              <p class="py-4 text-mute">Запусков ещё не было.</p>
            {/each}
          </div>
        {:else if wd.id === 'feeds'}
          <div class="px-[22px] pt-1.5 pb-2.5">
            {#each feeds ?? [] as f (f.id)}
              <button
                onclick={() => goSource(feedName(f))}
                title={f.last_error}
                class="-mx-[22px] px-[22px] w-[calc(100%+44px)] flex items-center gap-3 min-h-[52px] border-b border-rule last:border-0 text-left font-medium cursor-pointer hover:bg-hover"
              >
                <span class="press-content">
                  {@render dotStatus(f.last_error, !f.last_fetched)}
                  <span class="flex-1 min-w-0 truncate">{feedName(f)}</span><span class="num text-mute">
                    {f.articles}
                  </span>
                </span>
              </button>
            {:else}
              <p class="py-4 text-mute">Фидов пока нет.</p>
            {/each}
          </div>
        {:else if wd.id === 'services'}
          <div class="px-[22px] pt-1.5 pb-2.5">
            {#each services as [name, err]}
              <div class="flex items-center gap-3 min-h-[52px] border-b border-rule">
                {@render dotStatus(err, health == null)}
                <span class="font-medium">{name}</span>
                <span class="ml-auto truncate max-w-[60%] text-sm {err ? 'text-star' : 'text-mute'}" title={err}>
                  {failures['Сервисы'] ? 'Нет связи' : health == null ? 'Проверка…' : err || 'Доступен'}
                </span>
              </div>
            {/each}
            <div class="flex items-center gap-3 min-h-[52px]">
              {@render dotStatus(!health?.model_ready, health == null)}
              <span class="font-medium">Модель</span><span
                class="ml-auto truncate text-sm text-mute"
                title={cfg?.embed_model}
              >
                {!health
                  ? 'Нет данных'
                  : health.pulling
                    ? 'Скачивается…'
                    : health.model_ready
                      ? cfg?.embed_model
                      : 'Не загружена'}
              </span>
            </div>
          </div>
        {/if}
      </section>
    {:else}
      <p class="md:col-span-2 lg:col-span-12 p-6 rounded-xl border border-dashed border-edge text-mute">
        Виджетов нет. Добавьте их кнопкой «Добавить виджет».
      </p>
    {/each}
  </div>
</div>

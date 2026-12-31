<script>
  import { fmt, date, ago, feedName } from './format.js';
  import { api, send } from './api.js';
  import { trackReading } from './reading-engagement.js';
  import { observationQueue, visiblePosts } from './fast-observations.js';
  import ProxyStatus from './ProxyStatus.svelte';
  import Progress from './Progress.svelte';
  import NumberControl from './NumberControl.svelte';
  import AlgorithmSettings from './AlgorithmSettings.svelte';
  import FontSettings from './FontSettings.svelte';
  import FolderTree from './FolderTree.svelte';
  import { folderTree } from './folders.js';
  import AddFeed from './AddFeed.svelte';
  import Dashboard from './Dashboard.svelte';
  import SourceJournal from './SourceJournal.svelte';
  import BuildVersion from './BuildVersion.svelte';
  import Reader from './Reader.svelte';
  import Icon from './Icon.svelte';

  import { onMount, tick } from 'svelte';
  import { fly } from 'svelte/transition';
  import { flip } from 'svelte/animate';
  import { Spring, prefersReducedMotion } from 'svelte/motion';
  import { cubicOut } from 'svelte/easing';

  const reduce = $derived(prefersReducedMotion.current);
  const t = (ms) => (reduce ? 0 : ms);

  const views = [
    ['read', 'Чтение'],
    ['dash', 'Дашборд'],
    ['journal', 'Журнал источников'],
    ['add', 'Добавить фид'],
    ['settings', 'Настройки'],
  ];
  let view = $state(views.some(([v]) => '#' + v === location.hash) ? location.hash.slice(1) : 'read');
  $effect(() =>
    history.replaceState(null, '', location.pathname + location.search + (view === 'read' ? '' : '#' + view)),
  );
  let source = $state('all');
  let stats = $state(null);
  let articles = $state([]);
  let feeds = $state([]);
  let health = $state(null);
  let progressHeight = $state(0);
  let cfg = $state(null);
  let mapRevision = $state(0);
  let q = $state('');
  let sort = $state('rank');
  let sel = $state(null);
  // rating in tenths, Letterboxd-style: the pointer's x over the stars picks 1.0–5.0, a spring eases the fill
  let preview = $state(null);
  let popped = $state(0);
  const fill = new Spring(0, { stiffness: 0.12, damping: 0.42 });
  $effect(() => {
    fill.set(preview ?? sel?.article.user_rating ?? 0, { instant: reduce });
  });
  const clamp = (v) => Math.min(5, Math.max(1, Math.round(v * 10) / 10));
  const pick = (e) => {
    const r = e.currentTarget.getBoundingClientRect();
    return clamp(Math.ceil(((e.clientX - r.left) / r.width) * 50) / 10);
  };
  const nudge = (e, a) => {
    if (pending['Оценка'] || opening) {
      if (['Enter', 'ArrowRight', 'ArrowUp', 'ArrowLeft', 'ArrowDown', 'PageUp', 'PageDown'].includes(e.key)) e.preventDefault();
      return;
    }
    if (e.key === 'Enter' && preview != null) return rate(preview);
    const d = { ArrowRight: 0.1, ArrowUp: 0.1, ArrowLeft: -0.1, ArrowDown: -0.1, PageUp: 1, PageDown: -1 }[e.key];
    if (!d) return;
    e.preventDefault();
    preview = clamp((preview ?? a.user_rating ?? 3) + d);
  };
  let editing = $state(null);
  function showAddFeed(feed = null) {
    editing = feed;
    view = 'add';
    menu = false;
  }
  let menu = $state(false);

  let finder = $state();
  let error = $state('');
  let dark = $state(document.documentElement.dataset.theme === 'dark');
  function switchTheme(event) {
    if (reduce || !document.startViewTransition) return applyTheme();
    const rect = event.currentTarget.getBoundingClientRect();
    const root = document.documentElement;
    root.style.setProperty('--theme-x', rect.left + rect.width / 2 + 'px');
    root.style.setProperty('--theme-y', rect.top + rect.height / 2 + 'px');
    document.startViewTransition(applyTheme);
  }
  function applyTheme() {
    dark = !dark;
    document.documentElement.dataset.theme = dark ? 'dark' : 'light';
    try {
      localStorage.setItem('hypetrain.theme', document.documentElement.dataset.theme);
    } catch {
      error = 'Не удалось сохранить тему в браузере';
    }
  }
  let notice = $state('');
  $effect(() => {
    const title = view === 'add' && editing ? 'Редактировать фид' : views.find(([id]) => id === view)[1];
    document.title = title + ' · Hypetrain';
  });
  let timer;
  function notify(text) {
    clearTimeout(timer);
    notice = text;
    timer = setTimeout(() => (notice = ''), 3500);
  }
  let pending = $state({});
  async function act(fn, name = 'Фид') {
    if (pending[name]) return;
    pending[name] = true;
    notice = error = '';
    try {
      await fn();
    } catch (e) {
      error = name + ' — ' + e.message;
    } finally {
      pending[name] = false;
    }
  }

  // Only visible positions in the unfiltered rank view count as impressions.
  const sessionID = () =>
    Array.from(crypto.getRandomValues(new Uint32Array(4)), (n) => n.toString(16).padStart(8, '0')).join('');
  let session = $state(sessionID());
  let slate = $state('');
  const tracking = $derived(savedRankingMode !== 'fast' && view === 'read' && sort === 'rank' && source === 'all' && !q.trim() && !menu);
  const reasons = { rank: 'По интересам', diversity: 'Разнообразие', control: 'Контроль', thompson: 'Исследование', cold: 'Адаптация' };
  const fastReasons = { rated_interest: 'По вашим оценкам', rated: 'Ваша оценка', explicit_low: 'Низкая оценка',
    fresh: 'Свежее', archive: 'Из непрочитанного архива', new_source: 'Мало показов источника',
    diversity: 'Разнообразие', baseline: 'По прогнозу' };
  function fastDetails(r) {
    const f = (x) => Number(x || 0).toFixed(2);
    return 'Оценки похожих статей: ' + f(r.rating) + ' · База: ' + f(r.baseline) +
      ' · Свежесть: ' + f(r.freshness) + ' · Без оценки: ' + f(r.unrated) +
      ' · Повтор: −' + f(r.repeat_cost) + ' · Источник: −' + f(r.source_cost) +
      ' · Разнообразие: −' + f(r.diversity_cost) + ' · Приоритет: ' + f(r.priority);
  }
  const fastViewTracking = $derived(savedRankingMode === 'fast' && view === 'read' && archiveQuery == null && !menu && online);
  const fastObservations = observationQueue(body => send('POST', '/fast-engagement', body),
    () => savedRankingMode === 'fast');
  const fastVisible = visiblePosts(id => { if (fastViewTracking) fastObservations.enqueue(id, 'seen'); });
  function watchFast(node, id) { return fastVisible.watch(node, id); }
  // A bounded delivered prefix, independently of actual viewability. New
  // deliveries alone affect neither ratings nor repeat suppression.
  function trackDelivered() {
    if (!fastViewTracking || !document.hasFocus()) return;
    for (const item of articles.slice(0, 30)) fastObservations.enqueue(item.id, 'served');
  }
  $effect(trackDelivered);
  const seen = new Set();
  const visible = new Set();
  let flushTimer;
  let online = $state(!document.hidden);
  async function flushImpressions() {
    const ids = [...visible];
    visible.clear();
    if (!ids.length) return;
    const key = slate;
    try {
      await send('POST', '/impressions', { session: key, ids });
      delete failures['Показы'];
    } catch (e) {
      if (key === slate) {
        ids.forEach((id) => seen.delete(id));
        failures['Показы'] = e.message;
      }
    }
  }
  function track(id) {
    if (!slate || seen.has(id) || !online) return;
    seen.add(id);
    visible.add(id);
    clearTimeout(flushTimer);
    flushTimer = setTimeout(flushImpressions, 120);
  }
  function watch(node, value) {
    let id = value?.id;
    let timer;
    const io = new IntersectionObserver(
      ([entry]) => {
        clearTimeout(timer);
        if (id != null && entry.intersectionRatio >= 0.5 && !document.hidden) {
          timer = setTimeout(() => {
            if (id != null && !document.hidden) track(id);
          }, 350);
        }
      },
      { threshold: 0.5 },
    );
    io.observe(node);
    return {
      update(next) {
        clearTimeout(timer);
        id = next?.id;
        io.disconnect();
        if (id != null) io.observe(node);
      },
      destroy() {
        clearTimeout(timer);
        io.disconnect();
      },
    };
  }
  let progress = $state(null);
  const busy = $derived(progress?.running || progress?.pulling);
  let polling = false;
  // /stats and /progress both carry this snapshot. Never let the response to
  // an earlier request rewind the bar (or hide a newly started job).
  let nextProgressRequest = 0, lastProgressRequest = 0;
  function acceptProgress(snapshot, sequence) {
    if (!snapshot || sequence <= lastProgressRequest) return false;
    lastProgressRequest = sequence;
    progress = snapshot;
    return true;
  }
  async function poll() {
    if (polling) return;
    polling = true;
    const sequence = ++nextProgressRequest;
    try {
      const status = await api('/progress');
      const completed = busy && !status.running && !status.pulling;
      const applied = acceptProgress(status, sequence);
      delete failures['Прогресс'];
      if (applied && completed) await load();
    } catch (e) {
      failures['Прогресс'] = e.message;
    } finally {
      polling = false;
    }
  }
  let failures = $state({});
  let updated = $state('');
  let loading = $state(true);
  let refreshId = 0;
  let original = $state('');
  let savedRankingMode = $state('classic');
  let dirty = $derived(cfg && JSON.stringify(cfg) !== original);
  function setRankingMode(mode) {
    if (!['classic', 'fast'].includes(mode) || savedRankingMode === mode) return;
    savedRankingMode = mode;
    fastObservations.reset();
    sentReads.clear();
    readCandidate = null;
    if (sel) sel.fromSession = '';
    if (cfg && !dirty) {
      cfg = { ...cfg, ranking_mode: mode };
      original = JSON.stringify(cfg);
    }
  }
  function setConfig(data) {
    data = { ...data, ranking_mode: data.ranking_mode ?? 'classic' };
    setRankingMode(data.ranking_mode);
    original = JSON.stringify(data);
    cfg = data;
  }
  function applyArticles(data, requested) {
    if (slate !== requested) {
      seen.clear();
      visible.clear();
      slate = requested;
    }
    articles = data ?? [];
    const current = articles.find((a) => a.id === sel?.article.id);
    if (current) {
      sel.article = current;
      if (sel.fromSession && current.position) sel.fromSession = requested;
      else if (!current.position) sel.fromSession = '';
    }
  }
  let readerFlight = null;
  // A failed search belongs to that exact query, not every later archive or feed.
  let listFailure = $state(null);
  const activeListFailure = $derived(listFailure?.path === readerPath(view !== 'read') ? listFailure : null);
  let lastReaderRefresh = 0;
  function readerPath(forceGlobal = false) {
    const params = new URLSearchParams(forceGlobal || archiveQuery == null ? '' : archiveQuery);
    if (forceGlobal || archiveQuery == null) params.set('session', session);
    return '/articles?' + params;
  }
  async function refreshReader(forceGlobal = false, replace = false) {
    const query = forceGlobal ? null : archiveQuery;
    const path = readerPath(forceGlobal);
    if (readerFlight?.path === path && !readerFlight.controller.signal.aborted && !replace) return readerFlight.promise;
    readerFlight?.controller.abort();
    const controller = new AbortController();
    const key = session;
    scopeLoading = true;
    const request = { path, controller, promise: null };
    readerFlight = request;
    lastReaderRefresh = Date.now();
    request.promise = (async () => {
      const failure = query == null ? 'Статьи' : 'Подборка';
      try {
        let mode;
        const data = await api(path, {
          signal: AbortSignal.any([controller.signal, AbortSignal.timeout(30000)]),
          onResponse: r => mode = r.headers.get('X-Hypetrain-Ranking-Mode'),
        });
        if (controller.signal.aborted || readerFlight !== request || path !== readerPath(forceGlobal)) return;
        setRankingMode(mode);
        const anchor = savedRankingMode === 'fast' && scroller?.scrollTop > 2
          ? [...scroller.querySelectorAll('[data-post-id]')].find(n => n.getBoundingClientRect().bottom > scroller.getBoundingClientRect().top)
          : null;
        const anchorID = anchor?.dataset.postId;
        const offset = anchor && anchor.getBoundingClientRect().top - scroller.getBoundingClientRect().top;
        if (query == null) applyArticles(data, key);
        else {
          scopedKey = query;
          scoped = data ?? [];
          const current = scoped.find(a => a.id === sel?.article.id);
          if (current) sel.article = current;
        }
        if (anchorID && readerFlight === request) {
          await tick();
          const node = scroller?.querySelector('[data-post-id="' + anchorID + '"]');
          if (node && readerFlight === request && path === readerPath(forceGlobal))
            scroller.scrollTop += node.getBoundingClientRect().top - scroller.getBoundingClientRect().top - offset;
        }
        if (readerFlight !== request || controller.signal.aborted || path !== readerPath(forceGlobal)) return false;
        listFailure = null;
        return true;
      } catch (e) {
        if (!controller.signal.aborted && readerFlight === request && path === readerPath(forceGlobal))
          listFailure = { path, label: failure, message: e.message };
      } finally {
        if (readerFlight === request) {
          readerFlight = null;
          scopeLoading = false;
        }
      }
    })();
    return request.promise;
  }
  function refreshLiveFeed(force = false) {
    if (savedRankingMode !== 'fast' || !online || view !== 'read') return;
    if (!force && (readerFlight || Date.now() - lastReaderRefresh < 2500)) return;
    return refreshReader(false, force);
  }
  async function load(manual = false, replaceReader = false) {
    const id = ++refreshId;
    const progressSequence = ++nextProgressRequest;
    if (manual) {
      void flushImpressions();
      session = sessionID();
    }

    loading = true;
    const resources = [
      [
        'Статистика',
        '/stats',
        (data) => {
          if (stats?.running && !data.running && !data.runs?.[0]?.error && !data.job_error)
            notify('Обработка завершена');
          stats = data;
          acceptProgress(data.progress, progressSequence);
        },
      ],
      ['Папки', '/folders?tree=1', applyFolders],
      ['Фиды', '/feeds', (data) => (feeds = data ?? [])],
      ['Сервисы', '/health', (data) => (health = data)],
    ];
    if (!cfg || ((view === 'settings' || manual || failures['Настройки']) && !dirty && !pending['Настройки'])) {
      const before = original;
      resources.push([
        'Настройки',
        '/settings',
        (data) => {
          if (!dirty && original === before) setConfig(data);
        },
      ]);
    }
    const readerLoad = refreshReader(view !== 'read', replaceReader);
    await Promise.all([readerLoad, ...resources.map(async ([name, path, apply]) => {
        try {
          const data = await api(path);
          if (id !== refreshId) return;
          apply(data);
          delete failures[name];
        } catch (e) {
          if (id === refreshId) failures[name] = e.message;
        }
      }),
    ]);
    if (id !== refreshId) return;
    loading = false;
    if (!activeListFailure && !Object.keys(failures).length) {
      updated = new Date().toLocaleTimeString('ru');
      if (manual) mapRevision++;
      if (manual) notify('Данные обновлены');
    }
  }
  const storageFull = (f) => f.last_error_code === 'storage_full' ||
    (!f.last_error_code && f.last_error?.startsWith('Storage backend has reached its minimum free drive threshold'));
  const blockedFeeds = $derived(feeds.filter(storageFull).map(feedName));
  const problems = $derived(
    [
      activeListFailure && activeListFailure.label + ' — ' + activeListFailure.message,
      ...Object.entries(failures).map(([name, msg]) => name + ' — ' + msg),
      ...services.filter(([, err]) => err).map(([name, err]) => name + ' — ' + err),
      blockedFeeds.length > 0 &&
        'В MinIO не хватает места для новых статей. Освободите место на диске и повторите обработку. Фиды — ' +
          blockedFeeds.join(', '),
      ...feeds.filter((f) => f.last_error && !storageFull(f)).map((f) => feedName(f) + ' — ' + f.last_error),
      stats?.job_error && 'Обработка — ' + stats.job_error,
      health?.pull_error && !health.pulling && 'Загрузка модели — ' + health.pull_error,
      stats?.runs?.[0]?.error && 'Последний запуск — ' + stats.runs[0].error,
    ].filter(Boolean),
  );
  let dismissed = $state('');
  let issueKey = $derived(problems.join('\n'));
  $effect(() => {
    if (!issueKey) dismissed = '';
  });
  onMount(() => {
    load();
    const visibility = () => {
      online = !document.hidden;
      if (online) {
        if (!loading) void load();
        else if (view === 'read') void refreshReader();
      } else {
        readerFlight?.controller.abort();
      }
    };
    document.addEventListener('visibilitychange', visibility);
    window.addEventListener('focus', trackDelivered);
    const fast = setInterval(() => {
      if (online && (busy || failures['Прогресс'])) poll();
    }, 1000);
    const interval = setInterval(() => {
      if (online && !loading) load();
    }, 10000);
    const liveInterval = setInterval(() => refreshLiveFeed(), 3000);
    return () => {
      clearInterval(interval);
      clearInterval(fast);
      clearInterval(liveInterval);
      articleRequest?.abort();
      readerFlight?.controller.abort();
      clearTimeout(flushTimer);
      document.removeEventListener('visibilitychange', visibility);
      window.removeEventListener('focus', trackDelivered);
      fastVisible.dispose(); fastObservations.dispose();
      clearTimeout(timer);
    };
  });

  let reader = $state();
  let opening = $state(null);
  let articleRequest, articleRequestFeed;
  let detailFailure = $state(null);
  let readCandidate = $state(null);
  const sentReads = new Map();
  const engagementTarget = $derived(
    savedRankingMode === 'fast' && view === 'read' && !menu &&
    sel?.article.id === readCandidate ? readCandidate : null,
  );
  $effect(() => {
    const id = engagementTarget;
    if (id == null || !reader) return;
    const now = Date.now();
    for (const [seenID, value] of sentReads) if (now - value.time >= 3600000) sentReads.delete(seenID);
    const prior = sentReads.get(id) ?? {};
    if (prior.stage === 'done') return;
    return trackReading(reader, body => send('POST', '/articles/' + id + '/engagement', body), (next, fraction) => {
      if (savedRankingMode !== 'fast') return;
      const old = sentReads.get(id);
      if (old?.stage === 'done' && next !== 'done') return;
      sentReads.delete(id);
      sentReads.set(id, { stage: next, fraction: Math.max(fraction, old?.fraction ?? 0), time: Date.now() });
      while (sentReads.size > 1200) sentReads.delete(sentReads.keys().next().value);
      // No extra list request: the existing live refresh reflects the weak
      // repetition cost without jumping the active reader on every event.
    }, prior);
  });
  function cancelArticleRequest() {
    articleRequest?.abort();
    articleRequest = articleRequestFeed = null;
    opening = null;
  }
  function closeReader(restoreFocus = false) {
    const id = sel?.article.id ?? opening;
    autoOpened = true;
    cancelArticleRequest();
    detailFailure = null;
    sel = preview = readCandidate = null;
    if (restoreFocus && id != null) tick().then(() => {
      if (view !== 'read' || sel || opening != null) return;
      const row = scroller?.querySelector('[data-post-id="' + id + '"]');
      (row ?? finder)?.focus({ preventScroll: true });
    });
  }
  async function open(id, fromDashboard = false, deliberate = true) {
    if (opening === id) return;
    readCandidate = null;
    articleRequest?.abort();
    const controller = new AbortController();
    articleRequest = controller;
    const match = (fromDashboard ? articles : list).find((a) => a.id === id);
    articleRequestFeed = match?.feed_id;
    const fromSession = !fromDashboard && tracking && match?.position ? slate : '';
    if (fromSession && online) track(id);
    opening = id;
    detailFailure = null;
    notice = error = '';
    try {
      const data = await api('/articles/' + id, {
        signal: AbortSignal.any([controller.signal, AbortSignal.timeout(30000)]),
      });
      if (controller.signal.aborted) return;
      sel = { ...data, article: { ...match, ...data.article }, fromSession };
      if (deliberate && savedRankingMode === 'fast' && sel.article.feed_id != null)
        readCandidate = id;
      preview = null;
      popped = 0;
      if (reader) reader.scrollTop = 0;
    } catch (e) {
      if (!controller.signal.aborted && view === 'read')
        detailFailure = { id, fromDashboard, deliberate, feedId: match?.feed_id,
          title: match?.title, message: e.message, missing: e.status === 404 };
    } finally {
      if (articleRequest === controller) {
        articleRequest = articleRequestFeed = null;
        opening = null;
      }
    }
  }
  async function refreshMissingArticle() {
    const failed = detailFailure;
    if (!failed?.missing) return;
    detailFailure = null;
    const path = readerPath();
    const applied = await refreshReader(false, true);
    // A previously opened *different* story remains readable. Never mutate the
    // list from a failed details GET; only its own server response is authoritative.
    if (applied && view === 'read' && path === readerPath() && !opening &&
        sel?.article.id === failed.id && !list.some(a => a.id === failed.id)) closeReader(true);
  }
  let autoOpened = $state(false);
  $effect(() => {
    if (view !== 'read') {
      articleRequest?.abort();
      detailFailure = null;
    }
  });
  $effect(() => {
    if (view !== 'read' || autoOpened || sel || opening || !list.length || !matchMedia('(min-width: 1100px)').matches)
      return;
    autoOpened = true;
    open(list[0].id, false, false);
  });
  const openFrom = (id) => {
    autoOpened = true;
    view = 'read';
    open(id, true);
  };
  let ratingTarget = $state(null);
  const rate = (n) =>
    act(async () => {
      if (!sel || opening) return;
      const id = sel.article.id;
      ratingTarget = id;
      readCandidate = null;
      const adapting = (stats?.cold_weight ?? 1) > 0 || articles.some(a => a.id === id && a.selection_reason === 'cold');
      try {
        await send('POST', '/articles/' + id + '/rating', { rating: n, session: sel.fromSession });
        if (sel?.article.id === id) {
          sel.article.user_rating = n;
          popped++;
        }
        if (savedRankingMode === 'fast') await refreshReader(false, true);
        else void load(adapting);
      } finally {
        ratingTarget = null;
        if (sel?.article.id === id) preview = null;
      }
    }, 'Оценка');
  const trigger = (path) =>
    act(async () => {
      await send('POST', path);
      await poll();
      notify({ '/run': 'Запуск', '/pull': 'Скачивание модели', '/rescore': 'Пересчёт' }[path] + ' — запрос принят');
      await new Promise((resolve) => setTimeout(resolve, 600));
      await load();
    }, 'Запуск');
  const delFeed = (f) =>
    confirm(`Удалить ${f.route} вместе со статьями?`) &&
    act(async () => {
      await send('DELETE', '/feeds/' + f.id);
      // After a successful deletion, invalidate only reads belonging to this
      // feed. Do not cancel a newer article request for a surviving feed.
      if (articleRequestFeed === f.id) cancelArticleRequest();
      if (detailFailure?.feedId === f.id) detailFailure = null;
      if (sel?.article.feed_id === f.id) {
        autoOpened = true;
        sel = preview = readCandidate = null;
      }
      // The server confirmed deletion. Remove these rows immediately and
      // replace any pending pre-deletion slate; coalescing it would restore
      // stale buttons until the next background refresh.
      feeds = feeds.filter(feed => feed.id !== f.id);
      articles = articles.filter(a => a.feed_id !== f.id);
      scoped = scoped.filter(a => a.feed_id !== f.id);
      if (source === f.id || (source === 'folder:' && !tree.nodes.get('')?.members.length) ||
          (view === 'add' && editing?.id === f.id)) goSource('all');
      notify('Фид удалён');
      load(false, true);
    });
  function discardConfig() {
    if (!dirty || pending['Настройки']) return;
    // Restore just this form's saved snapshot. This is not a server reset and
    // does not affect separately saved proxy, theme or ranking state.
    cfg = JSON.parse(original);
    if (error.startsWith('Настройки — ')) error = '';
    notify('Несохранённые изменения отменены');
  }
  const saveCfg = () =>
    act(async () => {
      if (!dirty || busy) return;
      const before = JSON.parse(original);
      const reembed =
        before.embed_model !== cfg.embed_model ||
        before.embed_max_chars !== cfg.embed_max_chars ||
        before.ollama_url !== cfg.ollama_url;
      if (
        reembed &&
        stats?.embedded &&
        !confirm('Сохранить настройки и очистить старые векторы? Перестроение потребует нового запуска.')
      )
        return;
      setConfig(await send('PUT', '/settings', cfg));
      session = sessionID();
      if (reembed) closeReader();
      delete failures['Настройки'];
      notify(reembed ? 'Настройки сохранены. Загрузите модель или запустите обработку.' : 'Настройки сохранены');
      load();
    }, 'Настройки');
  const limits = { embed_max_chars: 100, knn_k: 1, min_train: 2, ridge_lambda: 0, outlier_sigma: 0.000001 };
  let mobile = $state(innerWidth < 768);
  let scroller = $state();

  let currentID = $derived(opening ?? sel?.article.id);
  let position = $derived(list.findIndex((a) => a.id === currentID));
  // Keep the last known neighbors in this particular list. An explicit rating
  // can remove the current post from "unrated" (or fast ranking can reorder it).
  // In that case the reader is still open and should remain navigable.
  let anchor = $state(null);
  $effect(() => {
    if (currentID == null) anchor = null;
    else if (position >= 0) anchor = { id: currentID, query: archiveQuery, position,
      prev: list[position - 1]?.id, next: list[position + 1]?.id };
  });
  function adjacent(step) {
    if (position >= 0) return list[position + step];
    if (anchor?.id !== currentID || anchor?.query !== archiveQuery) return step > 0 ? list[0] : undefined;
    const neighbor = step > 0 ? anchor.next : anchor.prev;
    if (neighbor == null) return undefined;
    // Prefer the same ID even when the server has changed ordering. Fall back
    // to its former index only if that neighboring item disappeared as well.
    return list.find(a => a.id === neighbor) ??
      list[step > 0 ? anchor.position : Math.min(list.length - 1, anchor.position - 1)];
  }
  const previousPost = $derived(adjacent(-1));
  const nextPost = $derived(adjacent(1));
  function stepArticle(step) {
    const next = step > 0 ? nextPost : previousPost;
    if (next) {
      open(next.id);
      scroller?.querySelector('[data-post-id="' + next.id + '"]')?.scrollIntoView({
        block: 'nearest',
        behavior: reduce ? 'instant' : 'smooth',
      });
    }
  }
  function goSource(id) {
    closeReader();
    q = '';
    source = id;
    view = 'read';
    menu = false;
    autoOpened = false;
    if (scroller) scroller.scrollTop = 0;
  }

  // sources, Feedbin-style: smart lists, then one entry per feed
  const smart = [
    ['all', 'Все статьи', () => true, 'Посты из всех фидов'],
    ['outliers', 'Выбросы', (a) => a.is_outlier, 'Посты, непохожие на всё прочитанное'],
    ['unrated', 'Ждут оценки', (a) => a.user_rating == null, 'Посты без вашей оценки'],
    ['rated', 'Мои оценки', (a) => a.user_rating != null, 'Посты, которые вы оценили'],
  ];
  let paths = $state([]);
  let folderRevision = $state('');
  function applyFolders(data) {
    paths = data.paths ?? [];
    folderRevision = data.revision ?? '';
  }
  async function reloadFolders() {
    await load();
    // A concurrent move can invalidate the selected path.
    if (!failures['Папки'] && activePath && !paths.includes(activePath)) goSource('all');
  }
  const tree = $derived(folderTree(paths, feeds));
  const folders = $derived(tree.paths);
  const activePath = $derived(typeof source === 'string' && source.startsWith('folder:') ? source.slice(7) : '');
  const activeFolder = $derived(activePath && tree.nodes.get(activePath));
  function folderChanged(old, target, remap, savedTree) {
    if (old) {
      if (savedTree) applyFolders(savedTree);
      else paths = paths.map(remap);
      for (const feed of feeds) if (feed.folder) feed.folder = remap(feed.folder);
      if (activePath) source = 'folder:' + remap(activePath);
      addFeedForm?.renameFolder(remap);
    } else {
      paths = [...paths, target];
      goSource('folder:' + target);
    }
    if (!savedTree) folderRevision = '';
    load();
  }
  let addFeedForm = $state();
  function removeFolder(node) {
    const inside = (path) => path === node.path || path?.startsWith(node.path + '/');
    const populated = feeds.some((feed) => inside(feed.folder));
    const descendants = tree.paths.filter(p => p.startsWith(node.path + '/')).length;
    if (populated || descendants) {
      const details = [
        descendants ? 'Вложенных папок: ' + descendants + '.' : '',
        populated ? 'Фиды перейдут в «Без папки», статьи сохранятся.' : '',
      ].filter(Boolean).join(' ');
      if (!confirm('Удалить папку «' + node.path + '»' + (descendants ? ' со всеми подпапками' : '') + '? ' + details)) return;
    }
    // Keep the server's separate feed-removal consent false when the user
    // approved only an empty hierarchy; a concurrently added feed is protected.
    act(async () => {
      await send('DELETE', '/folders', { path: node.path, confirmed: populated });
      addFeedForm?.renameFolder((path) => inside(path) ? '' : path);
      if (inside(activePath)) goSource(node.parent ? 'folder:' + node.parent.path : 'all');
      load();
    }, 'Папка');
  }
  const activeSmart = $derived(smart.find(([id]) => id === source));
  const activeFeed = $derived(feeds.find((f) => f.id === source));
  const breadcrumb = $derived(activeFeed?.folder || activeFolder?.parent?.path);
  const sourceTitle = $derived(activeSmart?.[1] ?? (typeof source === 'number'
    ? (activeFeed ? feedName(activeFeed) : 'Фид') : activeFolder?.label || activePath || 'Без папки'));
  const count = (s) => stats?.archive_counts?.[s] ??
    articles.filter(smart.find(([id]) => id === s)[2]).length;

  // Server-side filtering, search and sort precede the LIMIT.
  let scoped = $state([]);
  let scopeLoading = $state(false);
  let scopedKey = $state(null);
  const archiveQuery = $derived.by(() => {
    const params = new URLSearchParams();
    if (source !== 'all') {
      if (typeof source === 'number') params.set('feed_id', String(source));
      else if (source.startsWith('folder:')) params.set('folder', source.slice(7));
      else params.set('filter', source);
    }
    if (q.trim()) params.set('q', q.trim());
    if (sort !== 'rank') params.set('sort', sort);
    return params.size ? params.toString() : null;
  });
  let previousReaderPath;
  $effect(() => {
    const path = readerPath();
    const reading = view === 'read' && online;
    const delay = q.trim() ? 160 : 0;
    if (!reading) {
      // Other views may replace a pending scoped request with a global slate.
      previousReaderPath = undefined;
      return;
    }
    if (path === previousReaderPath) return;
    const timer = setTimeout(() => {
      // A cancelled debounce has not actually requested this path.
      previousReaderPath = path;
      if (readerFlight?.path !== path) void refreshReader();
    }, delay);
    return () => clearTimeout(timer);
  });
  const sortNames = [
    ['rank', 'Ранг', 'по рангу'],
    ['novelty', 'Новизна', 'по новизне'],
    ['date', 'Дата', 'по дате публикации'],
  ];
  const list = $derived(archiveQuery == null ? articles : scopedKey === archiveQuery ? scoped : []);
  // j / k walk the list like Feedbin, 1–5 rate the open article, Ctrl K jumps to search

  function keys(e) {
    // Focus can fall back to the body when a modal's active button becomes
    // disabled. Escape must still belong to the modal, not the mobile menu.
    if (e.target.closest('dialog') || document.querySelector('dialog:modal')) return;
    if (e.key === 'Escape') {
      if (menu) menu = false;
      else if (view === 'read') closeReader(true);
      return;
    }
    if ((e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey && e.code === 'KeyK') {
      e.preventDefault();
      menu = false;
      view = 'read';
      if (innerWidth < 1100) closeReader();
      return setTimeout(() => finder?.focus());
    }
    if (view !== 'read' || menu || e.ctrlKey || e.metaKey || e.altKey || e.target.closest('input, textarea, select'))
      return;
    if (sel && !opening && /^[1-5]$/.test(e.key)) return rate(+e.key);
    const step = { KeyJ: 1, KeyK: -1 }[e.code];
    if (step) stepArticle(step);
  }

  const fields = [
    ['cron', 'Расписание (cron)', 'text', 'Минута, час, день месяца, месяц, день недели', 0],
    ['rsshub_url', 'RSSHub URL', 'url', 'Источник JSON Feed', 0],
    ['ollama_url', 'Ollama URL', 'url', 'Сервер эмбеддингов', 0],
    ['embed_model', 'Embedding-модель', 'text', 'При смене модели все векторы пересчитаются', 0],
    ['embed_max_chars', 'Макс. символов в эмбеддинг', 'number', 'Лимит длины текста статьи', 1],
    ['knn_k', 'k соседей (KNN)', 'number', '1–100', 1],
    ['min_train', 'Обучающих оценок для Ridge', 'number', 'Плюс минимум 3 оценки для проверки', 1],
    ['ridge_lambda', 'λ ridge-регрессии', 'number', 'Регуляризация метаданных', 1],
    ['outlier_sigma', 'Порог выброса, σ', 'number', 'mean + σ·stddev расстояния до соседа', 1],
  ];
  const services = $derived([
    ['Ollama', health?.ollama, 'считает эмбеддинги'],
    ['RSSHub', health?.rsshub, 'отдаёт фиды'],
  ]);
</script>

<svelte:window
  onresize={() => {
    mobile = innerWidth < 768;
    if (!mobile) menu = false;
  }}
  onkeydown={keys}
/>

{#snippet starRow(cls)}
  {#each [1, 2, 3, 4, 5] as _}<Icon name="star_fill" class="{cls} flex-none" />{/each}
{/snippet}

{#snippet dotStatus(bad, unknown)}
  <span class="size-2 flex-none rounded-full {unknown ? 'bg-off' : bad ? 'bg-error' : 'bg-ok'}"></span>
{/snippet}

{#snippet pageHead(title, badge, sub)}
  <div class="flex flex-col gap-2">
    <div class="flex flex-wrap items-center gap-3">
      <h1 class="m-0 page-heading">{title}</h1>
      {#if badge}<span class="pill num page-badge">{badge}</span>{/if}
    </div>
    <p class="m-0 text-mute text-base">{sub}</p>
  </div>
{/snippet}

<div class="shell">
  <header class="mobile-bar">
    <button class="icon-btn" onclick={() => (menu = !menu)} aria-label="Меню" aria-expanded={menu}>
      {#if menu}<Icon name="close" />{:else}<Icon name="menu" />{/if}
    </button>
    <strong>Hypetrain</strong>
  </header>
  <nav aria-label="Основная навигация" class:expanded={menu}>
    <div class="brand"><strong>Hypetrain</strong></div>
    <div class="nav-scroll">
      <div class="section-label">Чтение</div>
      {#each smart as [id, label], i}
        {@const icon = ['menu_book', 'interests', 'schedule', 'star'][i]}
        <button
          class="navi press-whole"
          aria-current={view === 'read' && source === id ? 'page' : undefined}
          onclick={() => goSource(id)}
        >
          <Icon name={icon} size={20} /><span class="flex-1">{label}</span><span class="num">{count(id)}</span>
        </button>
      {/each}
      <FolderTree {tree} revision={folderRevision} reload={reloadFolders} {activePath} selected={view === 'read' ? source : null} {loading}
        failed={failures['Фиды']} {goSource} {showAddFeed} {delFeed} {removeFolder} onChange={folderChanged} />
    </div>
    <div class="nav-foot">
      {#each [['dash', 'Дашборд', 'dashboard'], ['journal', 'Журнал источников', 'schedule'], ['settings', 'Настройки', 'settings']] as [id, label, icon]}
        <button
          class="navi press-whole"
          aria-current={view === id ? 'page' : undefined}
          onclick={() => {
            view = id;
            menu = false;
          }}
        >
          <Icon name={icon} size={20} />{label}
          {#if id === 'settings' && dirty}<span class="badge badge-sm">Изменено</span>{/if}
        </button>
      {/each}
      <div class="sync">
        <button
          class="icon-btn"
          aria-label="Обновить"
          title="Обновить данные и собрать новую подборку"
          disabled={loading}
          onclick={() => load(true)}
        >
          <Icon name="refresh" size={20} class={loading ? 'animate-spin' : ''} />
        </button>
        <button
          class="sync-status"
          title={stats?.next_run ? 'Следующий запуск ' + date(stats.next_run) : 'Обновление данных'}
          onclick={() => {
            dismissed = '';
            view = issueKey ? 'journal' : 'dash';
            menu = false;
          }}
        >
          {#if issueKey}<span class="text-error">Ошибки ({problems.length})</span>
          {:else if busy}{progress.pulling ? 'Загрузка модели' : progress.work?.stage || 'Идёт обработка'}
          {:else if loading}Обновление…
          {:else}<span class="text-mute">Обновлено {updated}</span>{/if}
        </button>
        <button
          class="btn btn-primary btn-square"
          disabled={busy || pending['Запуск']}
          aria-label="Запустить"
          title="Запустить обработку"
          onclick={() => trigger('/run')}
        >
          <Icon name="play_arrow_fill" size={20} />
        </button>
      </div>
    </div>
  </nav>
  <div class="messages">
    {#if error || detailFailure || (issueKey && dismissed !== issueKey)}
      <div class="alert alert-error" role="alert" in:fly={{ y: 12, duration: t(240) }}>
        <Icon name="warning" size={19} />
        <div class="min-w-0 max-h-36 overflow-auto wrap-anywhere">
          {#if error}{error}
          {:else if detailFailure}
            {#if detailFailure.missing}
              Статья больше недоступна{detailFailure.title ? ': «' + detailFailure.title + '»' : ''}.
              <button class="underline" onclick={refreshMissingArticle}>Обновить список</button>
            {:else}
              Не удалось открыть {detailFailure.title ? '«' + detailFailure.title + '»' : 'статью'}: {detailFailure.message}
              <button class="underline" onclick={() => open(detailFailure.id, detailFailure.fromDashboard, detailFailure.deliberate)}>Повторить открытие</button>
            {/if}
          {:else}
            {#each problems as problem}<p>{problem}</p>{/each}
            {#if blockedFeeds.length}
              <button class="underline mr-3" disabled={busy || pending['Запуск']} onclick={() => trigger('/run')}>
                {pending['Запуск'] ? 'Запускаем…' : busy ? 'Идёт обработка…' : 'Повторить обработку'}
              </button>
            {/if}
            {#if activeListFailure && problems.length === 1}
              <button class="underline" disabled={scopeLoading} onclick={() => refreshReader(view !== 'read')}>Повторить загрузку списка</button>
            {:else}
              <button class="underline" disabled={loading} onclick={() => load(true)}>Проверить снова</button>
            {/if}
          {/if}
        </div>
        <button
          aria-label="Закрыть уведомление"
          class="icon-btn"
          onclick={() => {
            if (error) error = '';
            else if (detailFailure) detailFailure = null;
            else dismissed = issueKey;
          }}
        >
          <Icon name="close" size={18} />
        </button>
      </div>
    {:else if notice}
      <div class="alert pointer-events-none" role="status" transition:fly={{ y: 12, duration: t(240) }}>
        <Icon name="check" size={18} class="text-ok" />{notice}
      </div>
    {/if}
  </div>
  <main inert={menu && mobile} class:reading={view === 'read'}>
    {#if view === 'add'}
      <div class="sticky top-0 z-20" bind:clientHeight={progressHeight}><Progress status={progress} /></div>
    {:else if view !== 'read'}<Progress status={progress} />{/if}
    {#if view === 'read'}
      <section
        class="posts"
        class:concealed={!!sel}
        aria-label="Список статей"
        in:fly={{ x: -12, duration: t(280), easing: cubicOut }}
      >
        <Progress status={progress} />
        <div class="posts-head">
          {#if breadcrumb}
            <div class="folder-crumbs">
              {#each breadcrumb.split('/') as part, i}
                {@const path = breadcrumb.split('/').slice(0, i + 1).join('/')}
                {#if i}<span aria-hidden="true">/</span>{/if}
                <button title={path} onclick={() => goSource('folder:' + path)}>{part}</button>
              {/each}
            </div>
          {/if}
          <h1 title={sourceTitle} class="truncate">{sourceTitle}</h1>
          <div class="posts-summary">
            <span class="posts-count">Посты <span aria-hidden="true">·</span> <span class="num">{list.length}</span></span>
            {#if savedRankingMode === 'fast' && sort === 'rank' && !q.trim() && (!activeSmart || source === 'all')}
              <span class="posts-mode">Быстрая лента</span>
            {/if}
          </div>
          <label class="input w-full mt-4">
            <Icon name="search" size={17} />
            <input
              type="search"
              placeholder="Поиск по заголовку"
              aria-label="Поиск по заголовку"
              bind:value={q}
              bind:this={finder}
            />
            <kbd class="hidden md:inline kbd kbd-sm">Ctrl K</kbd>
          </label>
          <div class="sort" role="group" aria-label="Сортировка">
            {#each sortNames as [id, label, hint]}
              <button title={hint} onclick={() => (sort = id)} aria-pressed={sort === id}>
                <span class="press-content">{label}</span>
              </button>
            {/each}
          </div>
        </div>
        <div class="overflow-y-auto flex-1" bind:this={scroller}>
          {#each list as a (a.id)}
            <button
              class="post"
              data-post-id={a.id}
              use:watch={tracking && online && a.position ? { id: a.id, slate } : null}
              use:watchFast={fastViewTracking ? a.id : null}
              aria-current={sel?.article.id === a.id}
              onclick={() => open(a.id)}
              animate:flip={{ duration: t(savedRankingMode === 'fast' ? 0 : 300), easing: cubicOut }}
            >
              <span class="press-content">
                <span class="flex items-center gap-2">
                  <b class="flex-1 truncate">{a.feed || a.author || 'Источник'}</b>
                  <small>{ago(a.published_at)}</small>
                </span>
                <span class="line-clamp-2">{a.title}</span>
                <small class="post-meta">
                  {#if opening === a.id}<span class="post-score"><span class="loading loading-xs"></span><span>Открываем…</span></span>
                  {:else}
                    <span class="post-score">
                      <Icon name="star_fill" size={16} />
                      <span class:num={a.final_score != null}>{a.final_score == null
                        ? a.embedded
                          ? 'Нет прогноза'
                          : 'В очереди'
                        : fmt(a.final_score, 2)}</span>
                    </span>
                    {#if a.selection_reason && tracking && a.selection_reason !== 'rank'}
                      <span class="post-tag"><span aria-hidden="true">·</span><span>{reasons[a.selection_reason]}</span></span>
                    {/if}
                    {#if a.fast_reason && savedRankingMode === 'fast'}
                      <span class="post-tag" title={fastDetails(a.fast_reason)}><span aria-hidden="true">·</span><span>{fastReasons[a.fast_reason.kind] ?? 'По прогнозу'}</span></span>
                    {/if}
                    {#if a.is_outlier}
                      <span class="post-tag"><span aria-hidden="true">·</span><span>Выброс</span></span>
                    {/if}
                    {#if a.user_rating != null}
                      <span class="post-user-rating"><span>Моя оценка</span> <span class="num">{fmt(a.user_rating, 1)}</span></span>
                    {/if}
                  {/if}
                </small>
              </span>
            </button>
          {:else}
            <div class="px-5 py-6 text-mute">
              {#if activeListFailure}Не удалось загрузить статьи. <button class="underline" disabled={scopeLoading} onclick={() => refreshReader()}>
                  Повторить
                </button>
              {:else if loading || scopeLoading || (archiveQuery != null && scopedKey !== archiveQuery)}<span class="loading loading-sm"></span> Загружаем статьи…
              {:else if activeFolder && !activeFolder.members.length && !activeFolder.children.length}
                <p class="mb-3">Папка пока пуста.</p>
                <button class="btn" onclick={() => showAddFeed()}>Добавить фид</button>
              {:else if q}Ничего не найдено. <button class="underline" onclick={() => (q = '')}>Очистить поиск</button>
              {:else if articles.length}В этой подборке пока нет статей.
              {:else if !feeds.length}<button class="btn btn-primary" onclick={() => showAddFeed()}>
                  Добавить первый фид
                </button>
              {:else}<button class="btn" disabled={busy || pending['Запуск']} onclick={() => trigger('/run')}>
                  {stats?.running ? 'Получаем статьи…' : 'Загрузить статьи'}
                </button>{/if}
            </div>
          {/each}
        </div>
      </section>
      <article class:concealed={!sel} bind:this={reader} aria-busy={!!opening}>
        {#if sel}
          {@const a = sel.article}
          {@const shown = preview ?? a.user_rating}
          <div class="min-[1100px]:hidden"><Progress status={progress} /></div>
          <div class="reader-actions">
            <button class="icon-btn" onclick={() => closeReader(true)} aria-label="К списку">
              <Icon name="chevron_left" size={20} />
            </button>
            <span class="flex-1"></span>
            {#if opening}<span class="loading loading-sm"></span>{/if}
            {#if a.url}<a class="btn btn-ghost" href={a.url} target="_blank" rel="noopener noreferrer">
                Оригинал <Icon name="open_in_new" size={16} />
              </a>{/if}
            <button
              class="icon-btn"
              disabled={!previousPost}
              aria-label="Предыдущая статья"
              onclick={() => stepArticle(-1)}
            >
              <Icon name="arrow_upward" size={18} />
            </button>
            <button
              class="icon-btn"
              disabled={!nextPost}
              aria-label="Следующая статья"
              onclick={() => stepArticle(1)}
            >
              <Icon name="arrow_downward" size={18} />
            </button>
          </div>
          {#key a.id}
            <div class="paper">
              <div class="byline">
                <strong>{a.author || a.feed}</strong>
                <span>{a.author && a.feed && a.feed !== a.author ? a.feed + ' · ' : ''}{date(a.published_at)}</span>
              </div>
              {#if a.fast_reason && savedRankingMode === 'fast'}
                <details class="text-sm text-mute my-2">
                  <summary class="cursor-pointer">{fastReasons[a.fast_reason.kind] ?? 'По прогнозу'} · Почему в ленте</summary>
                  <p class="my-2">{fastDetails(a.fast_reason)}</p>
                </details>
              {/if}
              <Reader feedId={a.feed_id} url={a.url} item={sel.item} title={a.title} {dark} onShortcut={keys} />
              <div class="post-rating">
                <h2>Оцените пост</h2>
                <div
                  role="slider"
                  tabindex="0"
                  aria-label="Моя оценка"
                  aria-valuemin="1"
                  aria-valuemax="5"
                  aria-valuenow={shown ?? 1}
                  aria-valuetext={shown == null ? 'нет оценки' : `${shown.toFixed(1)} из 5`}
                  aria-disabled={!!pending['Оценка'] || !!opening}
                  class:opacity-60={pending['Оценка'] || opening}
                  class="relative flex py-2.5 cursor-pointer touch-none select-none rounded-lg transition-transform duration-300 ease-[cubic-bezier(.34,1.56,.64,1)] hover:scale-[1.04] active:scale-[0.98]"
                  onpointermove={(e) => {
                    if (!pending['Оценка'] && !opening && (e.pointerType === 'mouse' || e.buttons)) preview = pick(e);
                  }}
                  onpointerdown={(e) => {
                    if (pending['Оценка'] || opening || e.button !== 0 || !e.isPrimary) return;
                    e.currentTarget.setPointerCapture(e.pointerId);
                    preview = pick(e);
                  }}
                  onpointerup={(e) => {
                    if (!pending['Оценка'] && !opening && e.currentTarget.hasPointerCapture(e.pointerId)) rate(pick(e));
                  }}
                  onpointercancel={() => (preview = null)}
                  onpointerleave={() => (preview = null)}
                  onkeydown={(e) => nudge(e, a)}
                  onblur={() => (preview = null)}
                >
                  <span class="flex text-off">{@render starRow('size-[44px]')}</span>
                  <span
                    class="absolute inset-y-0 left-0 flex items-center overflow-hidden {preview != null
                      ? 'text-star-soft'
                      : 'text-star'} transition-colors duration-200"
                    style="width:{Math.max(0, Math.min(100, (fill.current / 5) * 100))}%"
                  >
                    {#key popped}
                      {#each [0, 1, 2, 3, 4] as k}
                        <Icon
                          name="star_fill"
                          class="size-[44px] flex-none {popped ? 'star-pop' : ''}"
                          style="animation-delay:{k * 55}ms"
                        />
                      {/each}
                    {/key}
                  </span>
                </div>

                <span class="num text-mute" role="status">
                  {pending['Оценка']
                    ? (ratingTarget === a.id ? 'Сохраняем…' : 'Сохраняем предыдущую оценку…')
                    : shown == null
                      ? 'Выберите от 1 до 5 звёзд'
                      : (preview == null && popped ? 'Сохранено · ' : '') + fmt(shown, 1) + ' из 5'}
                </span>
                <span class="text-sm text-mute mt-4">
                  Прогноз {fmt(a.final_score, 2)}
                  {#if a.confidence != null}
                    · Уверенность {Math.round(100 * a.confidence)}%{/if}
                  {#if a.selection_reason}
                    · {reasons[a.selection_reason]}{/if}
                  <br />KNN {fmt(a.knn_score)} · NN {fmt(a.nn_dist, 3)}
                </span>
              </div>
            </div>
          {/key}
        {:else}
          <div class="empty-reader">
            <Icon name="menu_book" size={42} />
            <h2>{opening || loading ? 'Открываем…' : 'Выберите статью'}</h2>
            <p><kbd class="kbd">J</kbd> <kbd class="kbd">K</kbd> листать · <kbd class="kbd">1–5</kbd> оценить</p>
          </div>
        {/if}
      </article>
    {:else if view === 'add'}
      {#key editing}
        <AddFeed bind:this={addFeedForm}
          {folders}
          defaultFolder={activePath}
          proxyStatus={health?.feed_proxy}
          {editing}
          {progressHeight}
          {pageHead}
          {t}
          onSaved={(feed, title) => {
            if (feed && sel?.article.feed_id === feed.id) sel.article.feed = title;
            load();
            poll();
          }}
          {goSource}
        />
      {/key}
    {:else if view === 'journal'}
      <SourceJournal {pageHead} />
    {:else if view === 'dash'}
      <Dashboard
        {stats}
        {feeds}
        {articles}
        {cfg}
        {health}
        {services}
        {failures}
        {openFrom}
        {goSource}
        {mapRevision}
        {pageHead}
        {starRow}
        {dotStatus}
        {t}
        {loading}
        {trigger}
        {pending}
        onError={(msg) => (error = msg)}
      />
    {:else}
      <form
        id="cfg"
        onsubmit={(e) => {
          e.preventDefault();
          saveCfg();
        }}
        in:fly={{ y: 10, duration: t(320), easing: cubicOut }}
      >
        <div
          class="settings-head page-header flex flex-wrap items-center justify-between gap-4 px-4 md:px-10 border-b border-line"
        >
          {@render pageHead('Настройки', '', 'Оформление, расписание, источники и параметры модели.')}
          <span class="flex flex-wrap items-center gap-2 max-w-full">
            <span aria-live="polite">
              {#if pending['Настройки']}Сохранение…{:else if dirty && busy}Сохранение будет доступно после завершения обработки.{:else if dirty}Есть изменения{/if}
            </span>
            {#if dirty}
              <button type="button" class="btn btn-ghost" disabled={pending['Настройки']} onclick={discardConfig}>Отменить изменения</button>
            {/if}
            <button class="btn btn-primary" disabled={!dirty || busy || pending['Настройки']}>
              Сохранить
            </button>
          </span>
        </div>

        <div class="settings-grid px-4 md:px-10 pt-6 pb-12">
          <div class="col-span-full">
            <section class="card">
              <h2 class="card-h"><Icon name="hub" />Сервисы</h2>
              <div class="grid grid-cols-[repeat(auto-fit,minmax(min(100%,220px),1fr))]">
                {#each services as [name, err, role]}
                  <div class="cell panel-inset py-5 flex flex-col gap-2 min-w-0">
                    <span class="text-mute text-sm">{name}</span>
                    <span class="flex items-center gap-2 text-2xl font-semibold">
                      {@render dotStatus(err, health == null)}{failures['Сервисы']
                        ? 'Нет связи'
                        : health == null
                          ? 'Проверка…'
                          : err
                            ? 'Недоступен'
                            : 'Доступен'}
                    </span>
                    <span class="text-sm break-all {err ? 'text-star' : 'text-mute'}">{err || role}</span>
                  </div>
                {/each}
                <div class="cell panel-inset py-5 flex flex-col gap-2 min-w-0">
                  <span class="text-mute text-sm">Модель</span>
                  <span class="flex items-center gap-2 text-2xl font-semibold min-w-0">
                    {@render dotStatus(!health?.model_ready, health == null)}<span class="truncate">
                      {health?.model || cfg?.embed_model || '—'}
                    </span>
                  </span>
                  {#if health && !health.model_ready}
                    <button
                      type="button"
                      class="btn self-start"
                      disabled={dirty || busy || pending['Запуск']}
                      onclick={() => trigger('/pull')}
                    >
                      {health.pulling ? 'Скачивается…' : 'Скачать в Ollama'}
                    </button>
                  {:else}
                    <span class="text-mute text-sm">
                      {health ? 'Загружена в Ollama' : 'Проверка…'}{health?.quantization
                        ? ' · ' + health.quantization
                        : ''}
                    </span>
                  {/if}
                  {#if health?.pull_msg}<span class="text-mute text-sm break-all">{health.pull_msg}</span>{/if}
                </div>
              </div>
              {#if health?.models?.length}<p class="m-0 panel-inset py-3 border-t border-line text-mute text-sm">
                  В Ollama: <span class="text-ink">{health.models.join(', ')}</span>
                </p>{/if}
              {#if health?.feed_proxy && !failures['Сервисы']}
                <ProxyStatus status={health.feed_proxy} onupdate={(next) => (health.feed_proxy = next)} />
              {/if}
            </section>
          </div>
          <div class="grid min-w-0 gap-5">
            <button
              type="button"
              role="switch"
              aria-checked={dark}
              aria-label="Тёмная тема"
              class="card flex-row items-center justify-between gap-3 panel-inset py-4 text-left hover:bg-hover"
              onclick={switchTheme}
            >
              <span class="press-content">
                <Icon name="dark_mode" />
                <span class="flex-1">
                  <strong class="block">Тёмная тема</strong>
                  <span class="text-sm text-mute">Сохраняется в этом браузере</span>
                </span>
                <span aria-hidden="true" class="toggle flex-none" aria-checked={dark}></span>
              </span>
            </button>

            <FontSettings />

            <section class="card">
              <h2 class="card-h"><Icon name="schedule" />Расписание и источники</h2>
              {#if cfg}
                <div class="grid gap-4 panel-body">
                  {#each fields.filter((f) => f[4] === 0) as [key, label, type, hint]}
                    <div class="min-w-0">
                      <label for="setting-{key}" class="font-bold">{label}</label>
                      {#if key === 'embed_model'}
                        <div class="presets" role="group" aria-label="Размер Qwen3 Embedding">
                          {#each [['0.6', '639 МБ'], ['4', '2,5 ГБ'], ['8', '4,7 ГБ']] as [size, weight]}
                            {@const model = 'qwen3-embedding:' + size + 'b'}
                            <button
                              type="button"
                              disabled={!!pending['Настройки']}
                              aria-pressed={cfg[key] === model}
                              onclick={() => (cfg[key] = model)}
                            >
                              <span class="press-content">
                                <strong>{size}B</strong><span class="text-xs">{weight}</span>
                              </span>
                            </button>
                          {/each}
                        </div>
                      {/if}
                      <input
                        {type}
                        id="setting-{key}"
                        name={key}
                        required
                        disabled={!!pending['Настройки']}
                        bind:value={cfg[key]}
                        aria-describedby="h-{key}"
                        class="field mt-2 num"
                      />
                      <span id="h-{key}" class="block mt-1 text-mute text-sm">{hint}</span>
                    </div>
                  {/each}
                </div>
              {:else}
                <p class="panel-body text-mute">{failures['Настройки'] ? 'Настройки недоступны' : 'Загрузка…'}</p>
              {/if}
            </section>
            {#if cfg}
              <section class="card">
                <h2 class="card-h"><Icon name="memory" />Параметры модели</h2>
                {#each fields.filter((f) => f[4] === 1) as [name, title, , hint]}
                  <NumberControl
                    {name}
                    {title}
                    {hint}
                    min={limits[name]}
                    max={name === 'knn_k' ? 100 : undefined}
                    step={['embed_max_chars', 'knn_k', 'min_train'].includes(name) ? 1 : 'any'}
                    disabled={!!pending['Настройки']}
                    bind:value={cfg[name]}
                  />
                {/each}
                <p class="text-mute text-sm panel-body border-t border-line">
                  После сохранения начнётся пересчёт. Смена модели требует полного запуска.
                </p>
              </section>
            {/if}
          </div>
          <div class="grid min-w-0 gap-5">
            {#if cfg}<AlgorithmSettings bind:cfg disabled={!!pending['Настройки']} />{/if}
            <section class="card">
              <h2 class="card-h"><Icon name="play_arrow_fill" />Действия</h2>
              <div class="flex flex-wrap items-center gap-3 panel-body">
                <button type="button" class="btn" disabled={busy || pending['Запуск']} onclick={() => trigger('/run')}>
                  Полный прогон
                </button>
                <button
                  type="button"
                  class="btn"
                  disabled={pending['Запуск'] || busy}
                  onclick={() => trigger('/rescore')}
                >
                  Пересчитать KNN и регрессию
                </button>
                <span class="text-mute text-sm">Прогон скачивает фиды, считает эмбеддинги и оценки.</span>
              </div>
            </section>
          </div>
        </div>
        <BuildVersion />
      </form>
    {/if}
  </main>
</div>
